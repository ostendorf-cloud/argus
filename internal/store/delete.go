package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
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
)

// RequestCleanup marks a cancelled work item for the cleanup at GitHub: its pull request is
// closed and its branch deleted once no run of it is left.
func (s *Store) RequestCleanup(ctx context.Context, id string) error {
	tag, err := s.pool.Exec(ctx, `UPDATE work_item SET cleanup_state = 'pending', cleanup_attempts = 0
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
	DefaultBranch  string
	// Branch and PRNumber are what Argus stored for the item. They may be empty and zero.
	Branch   string
	PRNumber int
	Attempts int
	// Running is true while a run of the item has not ended. The runner may still push.
	Running bool
}

// ListCleanups returns the cancelled work items whose cleanup is pending, oldest first.
func (s *Store) ListCleanups(ctx context.Context) ([]CleanupJob, error) {
	rows, err := s.pool.Query(ctx, `SELECT w.id, r.name, r.default_branch, w.branch, w.pr_number, w.cleanup_attempts,
			EXISTS (SELECT 1 FROM run x WHERE x.work_item_id = w.id AND x.status = 'running')
		FROM work_item w JOIN repository r ON r.id = w.repository_id
		WHERE w.workspace_id = $1 AND w.cleanup_state = 'pending' AND w.deleted_at IS NULL
			AND w.phase IN ('done', 'cancelled')
		ORDER BY w.created_at, w.id`, s.workspaceID)
	out, err := collect(rows, err, func(row pgx.Row) (CleanupJob, error) {
		var j CleanupJob
		err := row.Scan(&j.ID, &j.RepositoryName, &j.DefaultBranch, &j.Branch, &j.PRNumber, &j.Attempts, &j.Running)
		return j, err
	})
	if err != nil {
		return nil, fmt.Errorf("list cleanups: %w", err)
	}
	return out, nil
}

// FinishCleanup ends the cleanup of a work item as done.
func (s *Store) FinishCleanup(ctx context.Context, id string) error {
	return s.workItemUpdate(ctx, id, `cleanup_state = 'done'`)
}

// FailCleanup counts a failed try. The cleanup ends as failed with the maxAttempts-th try,
// and gaveUp is true then.
func (s *Store) FailCleanup(ctx context.Context, id string, maxAttempts int) (gaveUp bool, err error) {
	var state string
	err = s.pool.QueryRow(ctx, `UPDATE work_item SET cleanup_attempts = cleanup_attempts + 1,
			cleanup_state = CASE WHEN cleanup_attempts + 1 >= $3 THEN 'failed' ELSE cleanup_state END
		WHERE id = $1 AND workspace_id = $2 RETURNING cleanup_state`, id, s.workspaceID, maxAttempts).Scan(&state)
	if err != nil {
		return false, fmt.Errorf("fail cleanup of %s: %w", id, notFound(err))
	}
	return state == "failed", nil
}

// RequestDelete asks to delete the work item as soon as its cleanup is done.
func (s *Store) RequestDelete(ctx context.Context, id string) error {
	return s.workItemUpdate(ctx, id, `delete_requested = true`)
}

// ListDeleteRequests returns the ids of the work items the owner wants deleted and whose
// own cleanup is not pending, oldest first.
func (s *Store) ListDeleteRequests(ctx context.Context) ([]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT id FROM work_item
		WHERE workspace_id = $1 AND delete_requested AND deleted_at IS NULL AND cleanup_state <> 'pending'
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
func (s *Store) DeleteWorkItem(ctx context.Context, id string) error {
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var phase, cleanup string
		var parent *string
		err := tx.QueryRow(ctx, `SELECT phase, cleanup_state, parent_id FROM work_item
			WHERE id = $1 AND workspace_id = $2 AND deleted_at IS NULL FOR UPDATE`, id, s.workspaceID).
			Scan(&phase, &cleanup, &parent)
		if err != nil {
			return notFound(err)
		}
		if !finalPhase(phase) {
			return ErrNotFinal
		}
		if parent != nil {
			var parentPhase string
			if err := tx.QueryRow(ctx, `SELECT phase FROM work_item WHERE id = $1 FOR SHARE`, *parent).Scan(&parentPhase); err != nil {
				return err
			}
			if !finalPhase(parentPhase) {
				return ErrParentOpen
			}
		}
		family := []string{id}
		busy := cleanup == "pending"
		rows, err := tx.Query(ctx, `SELECT id, phase, cleanup_state FROM work_item
			WHERE parent_id = $1 AND deleted_at IS NULL ORDER BY id FOR UPDATE`, id)
		if err != nil {
			return err
		}
		open := false
		for rows.Next() {
			var child, childPhase, childCleanup string
			if err := rows.Scan(&child, &childPhase, &childCleanup); err != nil {
				rows.Close()
				return err
			}
			family = append(family, child)
			open = open || !finalPhase(childPhase)
			busy = busy || childCleanup == "pending"
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if open {
			return ErrNotFinal
		}
		var running bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM run WHERE work_item_id = ANY($1) AND status = 'running')`,
			family).Scan(&running); err != nil {
			return err
		}
		if busy || running {
			return ErrDeleteBusy
		}
		var waiting bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM work_item_dependency d
				JOIN work_item x ON x.id = d.work_item_id
				WHERE d.depends_on_id = ANY($1) AND NOT (x.id = ANY($1)) AND x.deleted_at IS NULL
					AND x.phase NOT IN ('done', 'cancelled'))`, family).Scan(&waiting); err != nil {
			return err
		}
		if waiting {
			return ErrHasDependants
		}
		if _, err := tx.Exec(ctx, `UPDATE work_item SET deleted_at = $2, delete_requested = false
			WHERE id = ANY($1)`, family, s.now()); err != nil {
			return err
		}
		for _, x := range family {
			if err := appendAudit(ctx, tx, s.workspaceID, x, "deleted", "", "the owner deleted the work item", nil); err != nil {
				return err
			}
		}
		return nil
	})
	switch {
	case errors.Is(err, ErrNotFinal), errors.Is(err, ErrParentOpen), errors.Is(err, ErrDeleteBusy),
		errors.Is(err, ErrHasDependants), errors.Is(err, ErrNotFound):
		return err
	case err != nil:
		return fmt.Errorf("delete work item %s: %w", id, err)
	}
	return nil
}

func finalPhase(phase string) bool { return phase == "done" || phase == "cancelled" }
