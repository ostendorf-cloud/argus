package store

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/ostendorf-cloud/argus/internal/core"
)

// StepSettings returns the model and effort of every step that runs a session. A step
// without a row gets the built in default, so the answer is always complete.
func (s *Store) StepSettings(ctx context.Context) (map[core.StepType]core.StepSetting, error) {
	out := core.DefaultStepSettings()
	rows, err := s.pool.Query(ctx, `SELECT step_type, model, effort FROM step_setting WHERE workspace_id = $1`,
		s.workspaceID)
	if err != nil {
		return nil, fmt.Errorf("read step settings: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var step string
		var set core.StepSetting
		if err := rows.Scan(&step, &set.Model, &set.Effort); err != nil {
			return nil, fmt.Errorf("read step settings: %w", err)
		}
		out[core.StepType(step)] = set
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read step settings: %w", err)
	}
	return out, nil
}

// SetStepSettings replaces the settings of the given steps. It checks every value first and
// writes all of them or none.
func (s *Store) SetStepSettings(ctx context.Context, in map[core.StepType]core.StepSetting) error {
	for step, set := range in {
		if !step.NeedsSession() {
			return fmt.Errorf("set step settings: step %q runs no session", step)
		}
		if err := set.Validate(); err != nil {
			return fmt.Errorf("set step settings of %s: %w", step, err)
		}
	}
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		for step, set := range in {
			_, err := tx.Exec(ctx, `INSERT INTO step_setting (workspace_id, step_type, model, effort)
				VALUES ($1, $2, $3, $4)
				ON CONFLICT (workspace_id, step_type) DO UPDATE
				SET model = EXCLUDED.model, effort = EXCLUDED.effort, updated_at = now()`,
				s.workspaceID, string(step), set.Model, set.Effort)
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("set step settings: %w", err)
	}
	return nil
}

// SeedStepSettings stores the given settings for every step that has no row yet. It never
// overwrites a row, so the app stays the place to change a value. A step missing in seed
// gets the built in default.
func (s *Store) SeedStepSettings(ctx context.Context, seed map[core.StepType]core.StepSetting) error {
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		return seedStepSettings(ctx, tx, s.workspaceID, seed)
	})
	if err != nil {
		return fmt.Errorf("seed step settings: %w", err)
	}
	return nil
}

// seedStepSettings is SeedStepSettings inside a transaction, for one workspace.
func seedStepSettings(ctx context.Context, tx pgx.Tx, workspaceID string, seed map[core.StepType]core.StepSetting) error {
	all := core.DefaultStepSettings()
	for step, set := range seed {
		all[step] = set
	}
	for _, step := range core.SessionSteps {
		set := all[step]
		if err := set.Validate(); err != nil {
			return fmt.Errorf("%s: %w", step, err)
		}
		_, err := tx.Exec(ctx, `INSERT INTO step_setting (workspace_id, step_type, model, effort)
			VALUES ($1, $2, $3, $4) ON CONFLICT (workspace_id, step_type) DO NOTHING`,
			workspaceID, string(step), set.Model, set.Effort)
		if err != nil {
			return err
		}
	}
	return nil
}
