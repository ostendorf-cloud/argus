package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ostendorf-cloud/argus/internal/core"
)

var (
	// ErrNotFinal means the work item, or one of its slices, is not done or cancelled.
	ErrNotFinal = errors.New("work item is not done or cancelled")
	// ErrDeleteBusy means a run or the cleanup at GitHub of the work item, or of one of its
	// slices, is not finished.
	ErrDeleteBusy = errors.New("work item still has a run or a cleanup to finish")
	// ErrHasDependants means open work items outside the deleted ones wait for them.
	ErrHasDependants = errors.New("open work items wait for this work item")
	// ErrParentOpen means the slice belongs to a work item that is not done or cancelled.
	ErrParentOpen = errors.New("the work item this one is a slice of is not finished")
	// ErrCleanupFailed means the cleanup at GitHub gave up. The pull request or the branch may
	// still exist. Only a forced delete goes on.
	ErrCleanupFailed = errors.New("the cleanup at GitHub failed")
	// ErrCleanupNotFailed means a retry of a cleanup that did not fail.
	ErrCleanupNotFailed = errors.New("the cleanup did not fail")
)

// Leftover is what a failed cleanup may have left at GitHub for one work item.
type Leftover struct {
	ID       string
	PRNumber int
	Branch   string
}

// CleanupFailedError is ErrCleanupFailed with the work items that have a leftover.
type CleanupFailedError struct{ Leftovers []Leftover }

func (e *CleanupFailedError) Error() string { return ErrCleanupFailed.Error() }
func (e *CleanupFailedError) Unwrap() error { return ErrCleanupFailed }

// RequestCleanup marks a cancelled work item for the cleanup at GitHub: its pull request is
// closed and its branch deleted once no run of it is left.
func (s *Store) RequestCleanup(ctx context.Context, id string) error {
	tag, err := s.pool.Exec(ctx, `UPDATE work_item SET cleanup_state = 'pending', cleanup_attempts = 0, cleanup_next_at = NULL
		WHERE id = $1 AND workspace_id = $2 AND deleted_at IS NULL AND phase = 'cancelled'`, id, s.workspaceID)
	if err != nil {
		return fmt.Errorf("request cleanup of %s: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("request cleanup of %s: %w", id, ErrNotFound)
	}
	return nil
}

// CleanupJob is a cancelled work item whose cleanup at GitHub is open.
type CleanupJob struct {
	ID             string
	RepositoryName string
	RepositoryID   string
	DefaultBranch  string
	// Branch and PRNumber are what Argus stored for the item. They may be empty and zero.
	Branch   string
	PRNumber int
	Attempts int
	// BranchCreated is true when a push of Argus created Branch. Only such a branch is deleted.
	BranchCreated bool
	// Verify is true for the one more look at the branch after the cleanup.
	Verify bool
	// Running is true while a run of the item has not ended. The runner may still push.
	Running bool
}

// ListCleanups returns the cancelled work items whose cleanup is pending or to be verified
// and whose next try is due at now, oldest first.
func (s *Store) ListCleanups(ctx context.Context, now time.Time) ([]CleanupJob, error) {
	rows, err := s.pool.Query(ctx, `SELECT w.id, r.name, r.id, r.default_branch, w.branch, w.pr_number, w.cleanup_attempts,
			w.branch_created, w.cleanup_state = 'verify',
			EXISTS (SELECT 1 FROM run x WHERE x.work_item_id = w.id AND x.status = 'running')
		FROM work_item w JOIN repository r ON r.id = w.repository_id
		WHERE w.workspace_id = $1 AND w.cleanup_state IN ('pending', 'verify') AND w.deleted_at IS NULL
			AND w.phase = 'cancelled' AND (w.cleanup_next_at IS NULL OR w.cleanup_next_at <= $2)
		ORDER BY w.created_at, w.id`, s.workspaceID, now)
	out, err := collect(rows, err, func(row pgx.Row) (CleanupJob, error) {
		var j CleanupJob
		err := row.Scan(&j.ID, &j.RepositoryName, &j.RepositoryID, &j.DefaultBranch, &j.Branch, &j.PRNumber, &j.Attempts, &j.BranchCreated, &j.Verify, &j.Running)
		return j, err
	})
	if err != nil {
		return nil, fmt.Errorf("list cleanups: %w", err)
	}
	return out, nil
}

// FinishCleanup ends the work at GitHub. The item stays in the cleanup for one more look at
// its branch on the next pass, see FinishVerify.
func (s *Store) FinishCleanup(ctx context.Context, id string) error {
	return s.workItemUpdate(ctx, id, `cleanup_state = 'verify', cleanup_next_at = NULL`)
}

// FinishVerify ends the cleanup of a work item as done.
func (s *Store) FinishVerify(ctx context.Context, id string) error {
	return s.workItemUpdate(ctx, id, `cleanup_state = 'done'`)
}

// FailCleanup counts a failed try and sets the time of the next one. The cleanup ends as
// failed with the maxAttempts-th try, and gaveUp is true then.
func (s *Store) FailCleanup(ctx context.Context, id string, maxAttempts int, next time.Time) (gaveUp bool, err error) {
	var state string
	err = s.pool.QueryRow(ctx, `UPDATE work_item SET cleanup_attempts = cleanup_attempts + 1,
			cleanup_state = CASE WHEN cleanup_attempts + 1 >= $3 THEN 'failed' ELSE cleanup_state END,
			cleanup_next_at = $4
		WHERE id = $1 AND workspace_id = $2 RETURNING cleanup_state`, id, s.workspaceID, maxAttempts, next).Scan(&state)
	if err != nil {
		return false, fmt.Errorf("fail cleanup of %s: %w", id, notFound(err))
	}
	return state == "failed", nil
}

// RetryCleanup puts a failed cleanup back to pending with fresh attempts, due at once.
func (s *Store) RetryCleanup(ctx context.Context, id string) error {
	tag, err := s.pool.Exec(ctx, `UPDATE work_item SET cleanup_state = 'pending', cleanup_attempts = 0, cleanup_next_at = NULL
		WHERE id = $1 AND workspace_id = $2 AND deleted_at IS NULL AND cleanup_state = 'failed'`, id, s.workspaceID)
	if err != nil {
		return fmt.Errorf("retry cleanup of %s: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		var exists bool
		if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM work_item WHERE id = $1 AND workspace_id = $2 AND deleted_at IS NULL)`,
			id, s.workspaceID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return fmt.Errorf("retry cleanup of %s: %w", id, ErrNotFound)
		}
		return fmt.Errorf("retry cleanup of %s: %w", id, ErrCleanupNotFailed)
	}
	return nil
}

// ClearDeleteRequest drops the request to delete a work item.
func (s *Store) ClearDeleteRequest(ctx context.Context, id string) error {
	return s.workItemUpdate(ctx, id, `delete_requested = false`)
}

// RequestDelete asks to delete the work item as soon as its cleanup is done.
func (s *Store) RequestDelete(ctx context.Context, id string) error {
	return s.workItemUpdate(ctx, id, `delete_requested = true`)
}

// ListDeleteRequests returns the ids of the work items the owner wants deleted and whose
// own cleanup is not open, oldest first.
func (s *Store) ListDeleteRequests(ctx context.Context) ([]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT id FROM work_item
		WHERE workspace_id = $1 AND delete_requested AND deleted_at IS NULL AND cleanup_state NOT IN ('pending', 'verify')
		ORDER BY created_at, id`, s.workspaceID)
	out, err := collect(rows, err, func(row pgx.Row) (string, error) {
		var id string
		err := row.Scan(&id)
		return id, err
	})
	if err != nil {
		return nil, fmt.Errorf("list delete requests: %w", err)
	}
	return out, nil
}

// DeleteWorkItem deletes a done or cancelled work item together with its slices. Only the
// rows of the work items are marked: runs, plans, cards, decisions and the audit log stay,
// so the usage statistics keep their totals. Deleted work items are hidden everywhere.
//
// It fails with ErrNotFinal while the item or a slice is open, with ErrParentOpen for a slice
// whose parent is open, with ErrDeleteBusy while a run or a cleanup is open, and with
// ErrHasDependants while open work items outside the deleted ones wait for one of them.
// A cleanup that gave up leaves a pull request or a branch at GitHub: without force that is a
// *CleanupFailedError, which says what is left.
func (s *Store) DeleteWorkItem(ctx context.Context, id string, force bool) error {
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var phase, cleanup, branch string
		var prNumber int
		var parent *string
		err := tx.QueryRow(ctx, `SELECT phase, cleanup_state, parent_id, branch, pr_number FROM work_item
			WHERE id = $1 AND workspace_id = $2 AND deleted_at IS NULL FOR UPDATE`, id, s.workspaceID).
			Scan(&phase, &cleanup, &parent, &branch, &prNumber)
		if err != nil {
			return notFound(err)
		}
		if !finalPhase(phase) {
			return ErrNotFinal
		}
		if parent != nil {
			var parentPhase string
			if err := tx.QueryRow(ctx, `SELECT phase FROM work_item WHERE id = $1 AND workspace_id = $2 FOR SHARE`,
				*parent, s.workspaceID).Scan(&parentPhase); err != nil {
				return err
			}
			if !finalPhase(parentPhase) {
				return ErrParentOpen
			}
		}
		family := []string{id}
		busy := cleanup == "pending" || cleanup == "verify"
		var failed []Leftover
		if cleanup == "failed" {
			failed = append(failed, Leftover{ID: id, PRNumber: prNumber, Branch: branch})
		}
		rows, err := tx.Query(ctx, `SELECT id, phase, cleanup_state, branch, pr_number FROM work_item
			WHERE parent_id = $1 AND workspace_id = $2 AND deleted_at IS NULL ORDER BY id FOR UPDATE`, id, s.workspaceID)
		if err != nil {
			return err
		}
		open := false
		for rows.Next() {
			var child, childPhase, childCleanup, childBranch string
			var childPR int
			if err := rows.Scan(&child, &childPhase, &childCleanup, &childBranch, &childPR); err != nil {
				rows.Close()
				return err
			}
			family = append(family, child)
			open = open || !finalPhase(childPhase)
			busy = busy || childCleanup == "pending" || childCleanup == "verify"
			if childCleanup == "failed" {
				failed = append(failed, Leftover{ID: child, PRNumber: childPR, Branch: childBranch})
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if open {
			return ErrNotFinal
		}
		var running bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM run
				WHERE work_item_id = ANY($1) AND workspace_id = $2 AND status = 'running')`,
			family, s.workspaceID).Scan(&running); err != nil {
			return err
		}
		if busy || running {
			return ErrDeleteBusy
		}
		if len(failed) > 0 && !force {
			return &CleanupFailedError{Leftovers: failed}
		}
		var waiting bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM work_item_dependency d
				JOIN work_item x ON x.id = d.work_item_id
				WHERE d.depends_on_id = ANY($1) AND NOT (x.id = ANY($1)) AND d.workspace_id = $2 AND x.workspace_id = $2
					AND x.deleted_at IS NULL AND x.phase NOT IN ('done', 'cancelled'))`,
			family, s.workspaceID).Scan(&waiting); err != nil {
			return err
		}
		if waiting {
			return ErrHasDependants
		}
		if _, err := tx.Exec(ctx, `UPDATE work_item SET deleted_at = $2, delete_requested = false
			WHERE id = ANY($1) AND workspace_id = $3`, family, s.now(), s.workspaceID); err != nil {
			return err
		}
		for _, x := range family {
			if err := appendAudit(ctx, tx, s.workspaceID, x, "deleted", "", "the owner deleted the work item",
				core.NewMsg("audit.deleted"), nil); err != nil {
				return err
			}
		}
		return nil
	})
	switch {
	case errors.Is(err, ErrNotFinal), errors.Is(err, ErrParentOpen), errors.Is(err, ErrDeleteBusy),
		errors.Is(err, ErrHasDependants), errors.Is(err, ErrNotFound), errors.Is(err, ErrCleanupFailed):
		return err
	case err != nil:
		return fmt.Errorf("delete work item %s: %w", id, err)
	}
	return nil
}

func finalPhase(phase string) bool { return phase == "done" || phase == "cancelled" }
