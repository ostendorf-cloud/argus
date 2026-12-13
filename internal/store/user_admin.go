package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// This file holds what the operator does to users with the command argus-api user. It works
// the same for every login way. RemoveUser, which the allowlist check calls, is a different
// thing: it is a suspension that a later sign-in of the same account undoes.

// removedSubjectPrefix starts the subject of a user the operator removed. No login presents
// such a subject, so the account gets a new user and a new workspace when it signs in again.
const removedSubjectPrefix = "removed:"

// UserRow is one line of the user list.
type UserRow struct {
	ID          string
	Kind        string
	Name        string
	WorkspaceID string
	CreatedAt   time.Time
	// LastLoginAt is nil for a user who never signed in again after the creation.
	LastLoginAt *time.Time
	// Removed is true for a user the operator removed or the allowlist removed.
	Removed bool
	// Devices counts the devices that are neither revoked nor removed.
	Devices       int
	Repositories  int
	OpenWorkItems int
}

// ListUsers returns every user, oldest first. It reads no secret.
func (d *DB) ListUsers(ctx context.Context) ([]UserRow, error) {
	rows, err := d.pool.Query(ctx, `SELECT u.id, u.kind, u.display_name, w.workspace_id, u.created_at, u.last_login_at,
			u.removed_at IS NOT NULL,
			(SELECT count(*) FROM device x WHERE x.workspace_id = w.workspace_id AND NOT x.revoked AND x.removed_at IS NULL),
			(SELECT count(*) FROM repository r WHERE r.workspace_id = w.workspace_id AND r.removed_at IS NULL),
			(SELECT count(*) FROM work_item i WHERE i.workspace_id = w.workspace_id AND i.deleted_at IS NULL
				AND i.phase NOT IN ('done', 'cancelled'))
		FROM app_user u JOIN user_workspace w ON w.user_id = u.id
		ORDER BY u.created_at, u.id`)
	out, err := collect(rows, err, func(row pgx.Row) (UserRow, error) {
		var u UserRow
		err := row.Scan(&u.ID, &u.Kind, &u.Name, &u.WorkspaceID, &u.CreatedAt, &u.LastLoginAt, &u.Removed,
			&u.Devices, &u.Repositories, &u.OpenWorkItems)
		u.CreatedAt = u.CreatedAt.UTC()
		if u.LastLoginAt != nil {
			t := u.LastLoginAt.UTC()
			u.LastLoginAt = &t
		}
		return u, err
	})
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	return out, nil
}

// HookRef is a webhook that Argus made at GitHub for a repository.
type HookRef struct {
	Repository string
	HookID     int64
}

// RemovalPlan is what removing a user would touch. It holds counts and names, no secret.
type RemovalPlan struct {
	User UserRow
	// Tombstoned is true when an earlier removal already cut the user off.
	Tombstoned bool
	// Clean is true when Tombstoned and nothing of the user is left to delete in the kept mode.
	Clean            bool
	Sessions         int
	Devices          int
	RunningRuns      int
	WorkItems        int
	Tokens           int
	Webhooks         int
	IntakeKeys       int
	PushSubscription int
	Hooks            []HookRef
}

// UserRemovalPlan reads what RemoveUserFor would do. An unknown user gets ErrNotFound.
func (d *DB) UserRemovalPlan(ctx context.Context, id string) (RemovalPlan, error) {
	var p RemovalPlan
	users, err := d.ListUsers(ctx)
	if err != nil {
		return p, err
	}
	found := false
	for _, u := range users {
		if u.ID == id {
			p.User, found = u, true
		}
	}
	if !found {
		return p, fmt.Errorf("plan removal of user %s: %w", id, ErrNotFound)
	}
	var subject string
	var identities int
	err = d.pool.QueryRow(ctx, `SELECT u.subject,
			(SELECT count(*) FROM login_session s WHERE s.user_id = u.id),
			(SELECT count(*) FROM device x WHERE x.workspace_id = $2),
			(SELECT count(*) FROM run x WHERE x.workspace_id = $2 AND x.status = 'running'),
			(SELECT count(*) FROM work_item x WHERE x.workspace_id = $2 AND x.deleted_at IS NULL),
			(SELECT count(*) FROM user_token t WHERE t.user_id = u.id),
			(SELECT count(*) FROM repository_webhook x WHERE x.workspace_id = $2),
			(SELECT count(*) FROM intake_source x WHERE x.workspace_id = $2 AND x.key_hash IS NOT NULL),
			(SELECT count(*) FROM push_subscription x WHERE x.workspace_id = $2),
			(SELECT count(*) FROM profile x WHERE x.user_id = u.id AND (x.git_name <> '' OR x.git_email <> '' OR x.signing_key <> ''))
		FROM app_user u WHERE u.id = $1`, id, p.User.WorkspaceID).
		Scan(&subject, &p.Sessions, &p.Devices, &p.RunningRuns, &p.WorkItems, &p.Tokens, &p.Webhooks,
			&p.IntakeKeys, &p.PushSubscription, &identities)
	if err != nil {
		return p, fmt.Errorf("plan removal of user %s: %w", id, notFound(err))
	}
	p.Tombstoned = strings.HasPrefix(subject, removedSubjectPrefix)
	p.Clean = p.Tombstoned && p.Sessions == 0 && p.Tokens == 0 && p.Webhooks == 0 && p.IntakeKeys == 0 &&
		p.PushSubscription == 0 && identities == 0
	rows, err := d.pool.Query(ctx, `SELECT r.name, h.github_hook_id FROM repository_webhook h
		JOIN repository r ON r.workspace_id = h.workspace_id AND r.id = h.repository_id
		WHERE h.workspace_id = $1 AND h.github_hook_id IS NOT NULL ORDER BY r.name`, p.User.WorkspaceID)
	p.Hooks, err = collect(rows, err, func(row pgx.Row) (HookRef, error) {
		var h HookRef
		err := row.Scan(&h.Repository, &h.HookID)
		return h, err
	})
	if err != nil {
		return p, fmt.Errorf("plan removal of user %s: %w", id, err)
	}
	return p, nil
}

// UserGitHubToken opens the stored GitHub token of a user, for the removal of the webhooks.
// A user without a token gets ErrNotFound, a token no key opens an error that wraps ErrOpen.
func (d *DB) UserGitHubToken(ctx context.Context, userID string) (string, error) {
	if d.box == nil {
		return "", ErrNoVault
	}
	var sealed []byte
	err := d.pool.QueryRow(ctx, `SELECT sealed FROM user_token WHERE user_id = $1`, userID).Scan(&sealed)
	if err != nil {
		return "", fmt.Errorf("get token of user %s: %w", userID, notFound(err))
	}
	plain, err := d.box.Open(tokenAAD(userID), sealed)
	if err != nil {
		return "", fmt.Errorf("open token: %w", err)
	}
	return string(plain), nil
}

// CloseUser is the first step of a removal. In one transaction it ends every session, makes
// the user unknown to every login (the subject becomes a value no login presents), revokes
// every device, ends the running runs, deletes unused enrolment tokens and suspends the
// workspace. It keeps the stored token, so the caller can still delete the webhooks at GitHub.
// It can run again. An unknown user gets ErrNotFound.
func (d *DB) CloseUser(ctx context.Context, id string, now time.Time) error {
	err := newStore(d.pool, "login").inTx(ctx, func(tx pgx.Tx) error {
		var ws string
		err := tx.QueryRow(ctx, `SELECT w.workspace_id FROM app_user u JOIN user_workspace w ON w.user_id = u.id
			WHERE u.id = $1 FOR UPDATE OF u`, id).Scan(&ws)
		if err != nil {
			return notFound(err)
		}
		steps := []struct {
			sql  string
			args []any
		}{
			{`UPDATE app_user SET removed_at = COALESCE(removed_at, $2), display_name = '', subject = '` + removedSubjectPrefix + `' || id WHERE id = $1`, []any{id, now}},
			{`DELETE FROM login_session WHERE user_id = $1`, []any{id}},
			{`UPDATE workspace SET state = '` + WorkspaceSuspended + `', state_reason = 'the user is removed' WHERE id = $1`, []any{ws}},
			{`UPDATE device SET revoked = true, revoked_at = COALESCE(revoked_at, $2) WHERE workspace_id = $1`, []any{ws, now}},
			{`UPDATE run SET status = 'cancelled', finished_at = $2 WHERE workspace_id = $1 AND status = 'running'`, []any{ws, now}},
			{`DELETE FROM enrolment_token WHERE workspace_id = $1 AND used_at IS NULL`, []any{ws}},
		}
		for _, st := range steps {
			if _, err := tx.Exec(ctx, st.sql, st.args...); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("close user %s: %w", id, err)
	}
	return nil
}

// Erased counts what EraseUser deleted or emptied.
type Erased struct {
	Tokens, Webhooks, IntakeKeys, PushSubscriptions int64
	// Purged is true when the workspace and the user are deleted with all rows.
	Purged bool
}

// EraseUser is the last step of a removal, after CloseUser. In one transaction it deletes the
// stored tokens, the webhook secrets, the intake keys and the push subscriptions, and empties
// the profiles. With purge it deletes the workspace with all its rows, the audit rows
// included, and the user. An unknown user gets ErrNotFound.
func (d *DB) EraseUser(ctx context.Context, id string, purge bool) (Erased, error) {
	var out Erased
	err := newStore(d.pool, "login").inTx(ctx, func(tx pgx.Tx) error {
		out = Erased{Purged: purge}
		// A purge of a large workspace outlasts the statement timeout of the pool.
		if _, err := tx.Exec(ctx, `SET LOCAL statement_timeout = 0`); err != nil {
			return err
		}
		// A lock that a busy server holds ends the purge at once instead of queueing behind it.
		if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '10s'`); err != nil {
			return err
		}
		var ws string
		err := tx.QueryRow(ctx, `SELECT w.workspace_id FROM app_user u JOIN user_workspace w ON w.user_id = u.id
			WHERE u.id = $1 FOR UPDATE OF u`, id).Scan(&ws)
		if err != nil {
			return notFound(err)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM login_session WHERE user_id = $1`, id); err != nil {
			return err
		}
		if purge {
			return purgeWorkspace(ctx, tx, id, ws)
		}
		count := func(dst *int64, q string, args ...any) error {
			tag, err := tx.Exec(ctx, q, args...)
			*dst = tag.RowsAffected()
			return err
		}
		if err := count(&out.Tokens, `DELETE FROM user_token WHERE user_id = $1`, id); err != nil {
			return err
		}
		if err := count(&out.Webhooks, `DELETE FROM repository_webhook WHERE workspace_id = $1`, ws); err != nil {
			return err
		}
		if err := count(&out.IntakeKeys, `UPDATE intake_source SET key_hash = NULL, key_hint = '', key_created_at = NULL,
			state = 'paused' WHERE workspace_id = $1 AND key_hash IS NOT NULL`, ws); err != nil {
			return err
		}
		if err := count(&out.PushSubscriptions, `DELETE FROM push_subscription WHERE workspace_id = $1`, ws); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE profile SET git_name = '', git_email = '', signing_key = '', confirmed_at = NULL
			WHERE user_id = $1`, id)
		return err
	})
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "55P03" {
		return Erased{}, fmt.Errorf("erase user %s: a table was busy for 10 seconds, nothing was changed, run the command in a quiet moment: %w", id, err)
	}
	if err != nil {
		return Erased{}, fmt.Errorf("erase user %s: %w", id, err)
	}
	return out, nil
}

// purgeWorkspace deletes every row of the workspace and then the workspace and the user. The
// tables come from the catalog: every table with a column workspace_id, children before the
// tables they point at. A table added by a later migration is covered without a change here.
// The audit log refuses deletes, so its guard is off for this transaction.
func purgeWorkspace(ctx context.Context, tx pgx.Tx, userID, workspaceID string) error {
	tables, err := workspaceTables(ctx, tx)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM user_workspace WHERE user_id = $1`, userID); err != nil {
		return err
	}
	for _, t := range tables {
		q := pgx.Identifier{t}.Sanitize()
		if t == "audit_log" {
			if _, err := tx.Exec(ctx, `ALTER TABLE audit_log DISABLE TRIGGER audit_log_no_change`); err != nil {
				return fmt.Errorf("lift the guard of the audit log: %w", err)
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM `+q+` WHERE workspace_id = $1`, workspaceID); err != nil {
			return fmt.Errorf("delete the rows of %s: %w", t, err)
		}
		if t == "audit_log" {
			if _, err := tx.Exec(ctx, `ALTER TABLE audit_log ENABLE TRIGGER audit_log_no_change`); err != nil {
				return err
			}
		}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM workspace WHERE id = $1`, workspaceID); err != nil {
		return fmt.Errorf("delete the workspace: %w", err)
	}
	// The user takes the profiles, the token and the sessions with it (on delete cascade).
	if _, err := tx.Exec(ctx, `DELETE FROM app_user WHERE id = $1`, userID); err != nil {
		return fmt.Errorf("delete the user: %w", err)
	}
	return nil
}

// workspaceTables lists the tables with a workspace_id column in the order a delete needs:
// a table comes after every table with a foreign key to it. A cycle is an error.
func workspaceTables(ctx context.Context, tx pgx.Tx) ([]string, error) {
	rows, err := tx.Query(ctx, `SELECT c.relname FROM pg_attribute a
		JOIN pg_class c ON c.oid = a.attrelid
		WHERE a.attname = 'workspace_id' AND NOT a.attisdropped AND c.relkind = 'r'
			AND c.relnamespace = current_schema()::regnamespace
			AND c.relname NOT IN ('user_workspace')`)
	names, err := collect(rows, err, func(row pgx.Row) (string, error) {
		var n string
		return n, row.Scan(&n)
	})
	if err != nil {
		return nil, fmt.Errorf("list the tables of a workspace: %w", err)
	}
	inSet := map[string]bool{}
	for _, n := range names {
		inSet[n] = true
	}
	// refs[child] lists the tables the child points at.
	rows, err = tx.Query(ctx, `SELECT DISTINCT child.relname, parent.relname FROM pg_constraint k
		JOIN pg_class child ON child.oid = k.conrelid
		JOIN pg_class parent ON parent.oid = k.confrelid
		WHERE k.contype = 'f' AND child.relnamespace = current_schema()::regnamespace AND child.oid <> parent.oid`)
	type edge struct{ child, parent string }
	edges, err := collect(rows, err, func(row pgx.Row) (edge, error) {
		var e edge
		return e, row.Scan(&e.child, &e.parent)
	})
	if err != nil {
		return nil, fmt.Errorf("list the foreign keys: %w", err)
	}
	// blockers[t] counts the tables in the set that point at t and are not deleted yet.
	blockers := map[string]int{}
	pointedBy := map[string][]string{}
	for _, e := range edges {
		if inSet[e.child] && inSet[e.parent] {
			blockers[e.parent]++
			pointedBy[e.child] = append(pointedBy[e.child], e.parent)
		}
	}
	var order []string
	done := map[string]bool{}
	for len(order) < len(names) {
		progress := false
		for _, n := range names {
			if done[n] || blockers[n] > 0 {
				continue
			}
			done[n], progress = true, true
			order = append(order, n)
			for _, p := range pointedBy[n] {
				blockers[p]--
			}
		}
		if !progress {
			return nil, errors.New("the tables of a workspace point at each other in a cycle, no delete order exists")
		}
	}
	return order, nil
}
