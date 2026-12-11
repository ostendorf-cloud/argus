package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// PipelineSnapshot is the development pipeline a work item runs by: its name and the resolved
// definition as JSON. It is stored when the plan is approved, so a later state of the
// configuration repository changes nothing for an item in flight. The own steps are derived
// from the definition every time it is read, so the definition is stored once.
type PipelineSnapshot struct {
	Name       string
	Definition []byte
}

// ErrNoPipeline is returned for a work item that has no pipeline stored yet.
var ErrNoPipeline = errors.New("the work item has no pipeline")

// execer is the part of a pool and of a transaction that runs a statement.
type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

func setPipeline(ctx context.Context, tx execer, workspaceID, itemID string, snap PipelineSnapshot) error {
	_, err := tx.Exec(ctx, `UPDATE work_item SET pipeline_name = $3, pipeline = $4::jsonb
		WHERE id = $1 AND workspace_id = $2`, itemID, workspaceID, snap.Name, string(snap.Definition))
	return err
}

// SetPipeline stores the pipeline a work item runs by. An item that has one keeps it: the
// first writer wins, so a pass that runs twice changes nothing.
func (s *Store) SetPipeline(ctx context.Context, itemID string, snap PipelineSnapshot) error {
	if snap.Name == "" || len(snap.Definition) == 0 {
		return errors.New("set pipeline: a pipeline needs a name and a definition")
	}
	tag, err := s.pool.Exec(ctx, `UPDATE work_item SET
			pipeline_name = CASE WHEN pipeline IS NULL THEN $3 ELSE pipeline_name END,
			pipeline = COALESCE(pipeline, $4::jsonb)
		WHERE id = $1 AND workspace_id = $2`, itemID, s.workspaceID, snap.Name, string(snap.Definition))
	if err != nil {
		return fmt.Errorf("set pipeline of %s: %w", itemID, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("set pipeline of %s: %w", itemID, ErrNotFound)
	}
	return nil
}

// SetRefinement stores the refinement pipeline a work item plans by, when its plan step starts.
// An item that has one keeps it: the first writer wins.
func (s *Store) SetRefinement(ctx context.Context, itemID string, snap PipelineSnapshot) error {
	if snap.Name == "" || len(snap.Definition) == 0 {
		return errors.New("set refinement: a pipeline needs a name and a definition")
	}
	tag, err := s.pool.Exec(ctx, `UPDATE work_item SET
			refinement_name = CASE WHEN refinement IS NULL THEN $3 ELSE refinement_name END,
			refinement = COALESCE(refinement, $4::jsonb)
		WHERE id = $1 AND workspace_id = $2`, itemID, s.workspaceID, snap.Name, string(snap.Definition))
	if err != nil {
		return fmt.Errorf("set refinement pipeline of %s: %w", itemID, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("set refinement pipeline of %s: %w", itemID, ErrNotFound)
	}
	return nil
}

// GetRefinement returns the refinement pipeline a work item plans by, or ErrNoPipeline.
func (s *Store) GetRefinement(ctx context.Context, itemID string) (PipelineSnapshot, error) {
	var snap PipelineSnapshot
	err := s.pool.QueryRow(ctx, `SELECT refinement_name, refinement FROM work_item
		WHERE id = $1 AND workspace_id = $2 AND deleted_at IS NULL`, itemID, s.workspaceID).Scan(&snap.Name, &snap.Definition)
	if errors.Is(err, pgx.ErrNoRows) {
		return PipelineSnapshot{}, ErrNotFound
	}
	if err != nil {
		return PipelineSnapshot{}, fmt.Errorf("get refinement pipeline of %s: %w", itemID, err)
	}
	if len(snap.Definition) == 0 {
		return PipelineSnapshot{}, ErrNoPipeline
	}
	return snap, nil
}

// GetPipeline returns the pipeline a work item runs by, or ErrNoPipeline.
func (s *Store) GetPipeline(ctx context.Context, itemID string) (PipelineSnapshot, error) {
	var snap PipelineSnapshot
	err := s.pool.QueryRow(ctx, `SELECT pipeline_name, pipeline FROM work_item
		WHERE id = $1 AND workspace_id = $2 AND deleted_at IS NULL`, itemID, s.workspaceID).Scan(&snap.Name, &snap.Definition)
	if errors.Is(err, pgx.ErrNoRows) {
		return PipelineSnapshot{}, ErrNotFound
	}
	if err != nil {
		return PipelineSnapshot{}, fmt.Errorf("get pipeline of %s: %w", itemID, err)
	}
	if len(snap.Definition) == 0 {
		return PipelineSnapshot{}, ErrNoPipeline
	}
	return snap, nil
}
