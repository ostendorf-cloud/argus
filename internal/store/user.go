package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ostendorf-cloud/argus/internal/secretbox"
)

// User kinds. They name the way the user signs in.
const (
	// UserOIDC is a user who signed in through the OIDC provider.
	UserOIDC = "oidc"
	// UserOwner is the one fixed user of the owner token login.
	UserOwner = "owner"
	// UserGitHub is a user who signed in with GitHub. The subject is the numeric id of the account.
	UserGitHub = "github"
)

var (
	// ErrUserRemoved means the user is removed and cannot sign in.
	ErrUserRemoved = errors.New("user is removed")
	// ErrNoVault means the database has no key to seal tokens with.
	ErrNoVault = errors.New("the token vault has no key")
)

// User is one row of app_user with the workspace of the user.
type User struct {
	ID          string
	Kind        string
	Issuer      string
	Subject     string
	DisplayName string
	WorkspaceID string
}

// Identity names a user who signs in. A user is found by kind, issuer and subject, never by an
// email address.
type Identity struct {
	Kind        string
	Issuer      string
	Subject     string
	DisplayName string
}

// LoginUser finds the user of an identity or creates it with an own workspace, an empty
// profile and the step settings of DB.StepSeed, in one transaction. It records the login time
// and refreshes the display name. A removed user gets ErrUserRemoved.
func (d *DB) LoginUser(ctx context.Context, in Identity, now time.Time) (User, error) {
	if in.Subject == "" || (in.Kind != UserOIDC && in.Kind != UserOwner) {
		return User{}, errors.New("login user: the identity needs a kind and a subject")
	}
	// Two first logins of one user can meet. The loser of the insert reads the row of the winner.
	for range 3 {
		u, err := d.loginOnce(ctx, in, now, nil)
		if errors.Is(err, ErrExists) {
			continue
		}
		return u, err
	}
	return User{}, errors.New("login user: the user keeps changing")
}

// loginHook runs inside the transaction of a login, after the user exists. wasRemoved is true
// when the user was removed and this login brought it back.
type loginHook func(ctx context.Context, tx pgx.Tx, u User, wasRemoved bool) error

// loginOnce finds or creates the user. A removed user gets ErrUserRemoved, except when hook is
// set: a login with a hook is a login of a user whose access is decided elsewhere (the
// allowlist of Sign in with GitHub), and it reactivates a removed user.
func (d *DB) loginOnce(ctx context.Context, in Identity, now time.Time, hook loginHook) (User, error) {
	var u User
	// A Store only lends its transaction helper here. No workspace is read through it.
	err := newStore(d.pool, "login").inTx(ctx, func(tx pgx.Tx) error {
		var removed *time.Time
		err := tx.QueryRow(ctx, `SELECT u.id, u.kind, u.issuer, u.subject, w.workspace_id, u.removed_at
			FROM app_user u JOIN user_workspace w ON w.user_id = u.id
			WHERE u.kind = $1 AND u.issuer = $2 AND u.subject = $3 FOR UPDATE OF u`,
			in.Kind, in.Issuer, in.Subject).
			Scan(&u.ID, &u.Kind, &u.Issuer, &u.Subject, &u.WorkspaceID, &removed)
		switch {
		case err == nil:
			if removed != nil && hook == nil {
				return ErrUserRemoved
			}
			u.DisplayName = in.DisplayName
			_, err = tx.Exec(ctx, `UPDATE app_user SET display_name = $2, last_login_at = $3, removed_at = NULL WHERE id = $1`,
				u.ID, in.DisplayName, now)
			if err != nil {
				return err
			}
			if hook != nil {
				return hook(ctx, tx, u, removed != nil)
			}
			return nil
		case !errors.Is(err, pgx.ErrNoRows):
			return err
		}
		err = tx.QueryRow(ctx, `INSERT INTO app_user (kind, issuer, subject, display_name, last_login_at)
			VALUES ($1, $2, $3, $4, $5) RETURNING id, gen_random_uuid()::text`,
			in.Kind, in.Issuer, in.Subject, in.DisplayName, now).Scan(&u.ID, &u.WorkspaceID)
		if isUnique(err) {
			return ErrExists
		}
		if err != nil {
			return err
		}
		u.Kind, u.Issuer, u.Subject, u.DisplayName = in.Kind, in.Issuer, in.Subject, in.DisplayName
		if _, err := tx.Exec(ctx, `INSERT INTO workspace (id, name) VALUES ($1, $2)`, u.WorkspaceID, "user "+u.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO settings (workspace_id) VALUES ($1)`, u.WorkspaceID); err != nil {
			return err
		}
		if err := seedStepSettings(ctx, tx, u.WorkspaceID, d.StepSeed); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO user_workspace (user_id, workspace_id) VALUES ($1, $2)`, u.ID, u.WorkspaceID); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO profile (user_id) VALUES ($1)`, u.ID); err != nil {
			return err
		}
		if hook != nil {
			return hook(ctx, tx, u, false)
		}
		return nil
	})
	if err != nil {
		return User{}, err
	}
	return u, nil
}

// GetUser loads a user that is not removed, or ErrNotFound.
func (d *DB) GetUser(ctx context.Context, id string) (User, error) {
	var u User
	err := d.pool.QueryRow(ctx, `SELECT u.id, u.kind, u.issuer, u.subject, u.display_name, w.workspace_id
		FROM app_user u JOIN user_workspace w ON w.user_id = u.id
		WHERE u.id = $1 AND u.removed_at IS NULL`, id).
		Scan(&u.ID, &u.Kind, &u.Issuer, &u.Subject, &u.DisplayName, &u.WorkspaceID)
	if err != nil {
		return User{}, fmt.Errorf("get user %s: %w", id, notFound(err))
	}
	return u, nil
}

// RemoveUser marks the user removed, ends every session of the user at once, deletes the
// sealed GitHub token and suspends the workspace, all in one transaction. The profile (name and
// email) and the work of the workspace stay: they hold no credential. An unknown user gets
// ErrNotFound.
func (d *DB) RemoveUser(ctx context.Context, id string, now time.Time) error {
	err := newStore(d.pool, "login").inTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE app_user SET removed_at = $2 WHERE id = $1 AND removed_at IS NULL`, id, now)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		if _, err := tx.Exec(ctx, `DELETE FROM login_session WHERE user_id = $1`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM user_token WHERE user_id = $1`, id); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE workspace SET state = $2, state_reason = 'the user is removed'
			WHERE id = (SELECT workspace_id FROM user_workspace WHERE user_id = $1)`, id, WorkspaceSuspended)
		return err
	})
	if err != nil {
		return fmt.Errorf("remove user %s: %w", id, err)
	}
	return nil
}

// RemoveUserOfWorkspace is RemoveUser for the user who owns the workspace.
func (d *DB) RemoveUserOfWorkspace(ctx context.Context, workspaceID string, now time.Time) error {
	var id string
	err := d.pool.QueryRow(ctx, `SELECT user_id FROM user_workspace WHERE workspace_id = $1`, workspaceID).Scan(&id)
	if err != nil {
		return fmt.Errorf("user of workspace %s: %w", workspaceID, notFound(err))
	}
	return d.RemoveUser(ctx, id, now)
}

// ---- sessions -----------------------------------------------------------------------

// CreateSession stores a login session. idHash is the SHA-256 of the random session id: the
// id itself is never stored.
func (d *DB) CreateSession(ctx context.Context, userID string, idHash []byte, expires time.Time) error {
	_, err := d.pool.Exec(ctx, `INSERT INTO login_session (id_hash, user_id, expires_at) VALUES ($1, $2, $3)`,
		idHash, userID, expires)
	if err != nil {
		return fmt.Errorf("create session: %w", err)
	}
	return nil
}

// SessionUser returns the user of a session that has not expired at now. A removed user, a
// deleted session and an expired one all give ErrNotFound.
func (d *DB) SessionUser(ctx context.Context, idHash []byte, now time.Time) (User, error) {
	var u User
	err := d.pool.QueryRow(ctx, `SELECT u.id, u.kind, u.issuer, u.subject, u.display_name, w.workspace_id
		FROM login_session s
		JOIN app_user u ON u.id = s.user_id
		JOIN user_workspace w ON w.user_id = u.id
		WHERE s.id_hash = $1 AND s.expires_at > $2 AND u.removed_at IS NULL`, idHash, now).
		Scan(&u.ID, &u.Kind, &u.Issuer, &u.Subject, &u.DisplayName, &u.WorkspaceID)
	if err != nil {
		return User{}, fmt.Errorf("get session: %w", notFound(err))
	}
	return u, nil
}

// DeleteSession ends one session. An unknown one is no error.
func (d *DB) DeleteSession(ctx context.Context, idHash []byte) error {
	if _, err := d.pool.Exec(ctx, `DELETE FROM login_session WHERE id_hash = $1`, idHash); err != nil {
		return fmt.Errorf("delete session: %w", err)
	}
	return nil
}

// DeleteUserSessions ends every session of a user at once and returns how many it ended.
func (d *DB) DeleteUserSessions(ctx context.Context, userID string) (int64, error) {
	tag, err := d.pool.Exec(ctx, `DELETE FROM login_session WHERE user_id = $1`, userID)
	if err != nil {
		return 0, fmt.Errorf("delete sessions of user %s: %w", userID, err)
	}
	return tag.RowsAffected(), nil
}

// PurgeSessions deletes the sessions that expired before now and returns how many.
func (d *DB) PurgeSessions(ctx context.Context, now time.Time) (int64, error) {
	tag, err := d.pool.Exec(ctx, `DELETE FROM login_session WHERE expires_at <= $1`, now)
	if err != nil {
		return 0, fmt.Errorf("purge sessions: %w", err)
	}
	return tag.RowsAffected(), nil
}

// ---- profile and token vault, one user per workspace ---------------------------------

// Profile is the identity of the commits Argus makes for the user of the workspace.
type Profile struct {
	GitName  string
	GitEmail string
	// Confirmed is true once the user saved the identity. Only a GitHub user needs it.
	Confirmed bool
	UpdatedAt time.Time
}

// TokenRecord is what the vault keeps beside the sealed token. It is what GitHub reported
// when the token was stored.
type TokenRecord struct {
	// Kind is "classic" or "fine_grained".
	Kind        string
	GitHubLogin string
	GitHubID    int64
	Scopes      []string
	// Repositories is the number of repositories the token reached, Truncated whether more exist.
	Repositories int
	Truncated    bool
	VerifiedAt   time.Time
}

// userID returns the user of the workspace, or ErrNotFound for a workspace without one.
func (s *Store) userID(ctx context.Context) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx, `SELECT user_id FROM user_workspace WHERE workspace_id = $1`, s.workspaceID).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("user of workspace %s: %w", s.workspaceID, notFound(err))
	}
	return id, nil
}

// Profile returns the profile of the user of the workspace.
func (s *Store) Profile(ctx context.Context) (Profile, error) {
	var p Profile
	err := s.pool.QueryRow(ctx, `SELECT p.git_name, p.git_email, p.confirmed_at IS NOT NULL, p.updated_at
		FROM profile p JOIN user_workspace w ON w.user_id = p.user_id
		WHERE w.workspace_id = $1`, s.workspaceID).Scan(&p.GitName, &p.GitEmail, &p.Confirmed, &p.UpdatedAt)
	if err != nil {
		return Profile{}, fmt.Errorf("get profile: %w", notFound(err))
	}
	p.UpdatedAt = p.UpdatedAt.UTC()
	return p, nil
}

// SetProfile stores the author name and email and marks the profile confirmed. The caller
// validates them.
func (s *Store) SetProfile(ctx context.Context, name, email string) error {
	tag, err := s.pool.Exec(ctx, `UPDATE profile SET git_name = $2, git_email = $3, confirmed_at = now(), updated_at = now()
		WHERE user_id = (SELECT user_id FROM user_workspace WHERE workspace_id = $1)`, s.workspaceID, name, email)
	if err != nil {
		return fmt.Errorf("set profile: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("set profile: %w", ErrNotFound)
	}
	return nil
}

// tokenAAD binds a sealed token to its row and field.
func tokenAAD(userID string) string { return "argus/user_token/sealed/" + userID }

// SaveToken seals the token and stores it with what GitHub reported, replacing a token that
// is there. It never logs or returns the token.
func (s *Store) SaveToken(ctx context.Context, token string, rec TokenRecord) error {
	if s.box == nil {
		return ErrNoVault
	}
	userID, err := s.userID(ctx)
	if err != nil {
		return err
	}
	sealed, err := s.box.Seal(tokenAAD(userID), []byte(token))
	if err != nil {
		return fmt.Errorf("seal token: %w", err)
	}
	if rec.Scopes == nil {
		rec.Scopes = []string{}
	}
	_, err = s.pool.Exec(ctx, `INSERT INTO user_token (user_id, sealed, kind, github_login, github_id, scopes, repositories, truncated, verified_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, now())
		ON CONFLICT (user_id) DO UPDATE SET sealed = EXCLUDED.sealed, kind = EXCLUDED.kind,
			github_login = EXCLUDED.github_login, github_id = EXCLUDED.github_id, scopes = EXCLUDED.scopes,
			repositories = EXCLUDED.repositories, truncated = EXCLUDED.truncated, verified_at = now(),
			sealed_refresh = NULL, expires_at = NULL, refresh_expires_at = NULL,
			version = gen_random_uuid()::text`,
		userID, sealed, rec.Kind, rec.GitHubLogin, rec.GitHubID, rec.Scopes, rec.Repositories, rec.Truncated)
	if err != nil {
		return fmt.Errorf("save token: %w", err)
	}
	return nil
}

// TokenRecord returns what GitHub reported about the stored token, without the token. A
// workspace without a token gets ErrNotFound.
func (s *Store) TokenRecord(ctx context.Context) (TokenRecord, error) {
	var r TokenRecord
	err := s.pool.QueryRow(ctx, `SELECT t.kind, t.github_login, t.github_id, t.scopes, t.repositories, t.truncated, t.verified_at
		FROM user_token t JOIN user_workspace w ON w.user_id = t.user_id
		WHERE w.workspace_id = $1`, s.workspaceID).
		Scan(&r.Kind, &r.GitHubLogin, &r.GitHubID, &r.Scopes, &r.Repositories, &r.Truncated, &r.VerifiedAt)
	if err != nil {
		return TokenRecord{}, fmt.Errorf("get token record: %w", notFound(err))
	}
	r.VerifiedAt = r.VerifiedAt.UTC()
	return r, nil
}

// Token opens the stored token. A workspace without a token gets ErrNotFound. A token that
// no key opens, for example after a key was dropped, gives an error that wraps
// secretbox.ErrOpen.
func (s *Store) Token(ctx context.Context) (string, error) {
	if s.box == nil {
		return "", ErrNoVault
	}
	var userID string
	var sealed []byte
	err := s.pool.QueryRow(ctx, `SELECT t.user_id, t.sealed FROM user_token t JOIN user_workspace w ON w.user_id = t.user_id
		WHERE w.workspace_id = $1`, s.workspaceID).Scan(&userID, &sealed)
	if err != nil {
		return "", fmt.Errorf("get token: %w", notFound(err))
	}
	plain, err := s.box.Open(tokenAAD(userID), sealed)
	if err != nil {
		return "", fmt.Errorf("open token: %w", err)
	}
	return string(plain), nil
}

// TokenVersion returns the version of the stored token: a value that changes with every
// SaveToken. A workspace without a token gets ErrNotFound.
func (s *Store) TokenVersion(ctx context.Context) (string, error) {
	var v string
	err := s.pool.QueryRow(ctx, `SELECT t.version FROM user_token t JOIN user_workspace w ON w.user_id = t.user_id
		WHERE w.workspace_id = $1`, s.workspaceID).Scan(&v)
	if err != nil {
		return "", fmt.Errorf("get token version: %w", notFound(err))
	}
	return v, nil
}

// DeleteToken removes the stored token. A workspace without one is no error.
func (s *Store) DeleteToken(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM user_token
		WHERE user_id = (SELECT user_id FROM user_workspace WHERE workspace_id = $1)`, s.workspaceID)
	if err != nil {
		return fmt.Errorf("delete token: %w", err)
	}
	return nil
}

// SetupComplete reports whether the profile has the author name and email and the vault has a
// token. Without all three the server refuses to create repositories and work items.
func (s *Store) SetupComplete(ctx context.Context) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM user_workspace w
		JOIN app_user u ON u.id = w.user_id
		JOIN profile p ON p.user_id = w.user_id AND p.git_name <> '' AND p.git_email <> ''
			AND (u.kind <> 'github' OR p.confirmed_at IS NOT NULL)
		JOIN user_token t ON t.user_id = w.user_id
		WHERE w.workspace_id = $1)`, s.workspaceID).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("check setup: %w", err)
	}
	return ok, nil
}

// RotateTokens seals every token that is not sealed under the current key again. A token no
// key opens is counted as unreadable and left alone: the user stores a new one. It returns
// both counts.
func (d *DB) RotateTokens(ctx context.Context) (rotated, unreadable int, err error) {
	if d.box == nil {
		return 0, 0, ErrNoVault
	}
	rows, err := d.pool.Query(ctx, `SELECT user_id, sealed FROM user_token`)
	if err != nil {
		return 0, 0, fmt.Errorf("rotate tokens: %w", err)
	}
	type row struct {
		id     string
		sealed []byte
	}
	var all []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.sealed); err != nil {
			rows.Close()
			return 0, 0, err
		}
		all = append(all, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, 0, err
	}
	for _, r := range all {
		plain, err := d.box.Open(tokenAAD(r.id), r.sealed)
		if err != nil {
			unreadable++
			continue
		}
		if !d.box.NeedsRotation(r.sealed) {
			continue
		}
		fresh, err := d.box.Seal(tokenAAD(r.id), plain)
		if err != nil {
			return rotated, unreadable, err
		}
		// The old value in the condition keeps a concurrent SaveToken from being overwritten.
		if _, err := d.pool.Exec(ctx, `UPDATE user_token SET sealed = $2 WHERE user_id = $1 AND sealed = $3`, r.id, fresh, r.sealed); err != nil {
			return rotated, unreadable, fmt.Errorf("rotate tokens: %w", err)
		}
		rotated++
	}
	r, u, err := d.rotateRefreshTokens(ctx)
	return rotated + r, unreadable + u, err
}

// ErrOpen is secretbox.ErrOpen, for callers that test a token error.
var ErrOpen = secretbox.ErrOpen
