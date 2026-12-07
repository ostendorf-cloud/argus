package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ostendorf-cloud/argus/internal/core"
)

// RunStatus is the state of a run.
type RunStatus string

const (
	RunRunning    RunStatus = "running"
	RunSucceeded  RunStatus = "succeeded"
	RunFailed     RunStatus = "failed"
	RunLost       RunStatus = "lost"
	RunOverBudget RunStatus = "over_budget"
	RunCancelled  RunStatus = "cancelled"
)

// Finished reports whether the status ends a run.
func (r RunStatus) Finished() bool {
	switch r {
	case RunSucceeded, RunFailed, RunLost, RunOverBudget, RunCancelled:
		return true
	}
	return false
}

// Usage is what one run consumed. The cost is an estimate, not an invoice.
type Usage struct {
	InputTokens         int64
	OutputTokens        int64
	CacheReadTokens     int64
	CacheCreationTokens int64
	EstimatedCostUSD    float64
	WallSeconds         float64
}

// Run is one session execution of a step on a device.
type Run struct {
	ID             string
	WorkItemID     string
	Step           core.StepType
	DeviceID       string
	SessionID      string
	Status         RunStatus
	LeaseExpiresAt time.Time
	HeartbeatAt    time.Time
	StartedAt      time.Time
	FinishedAt     *time.Time
	Usage          Usage
}

const runColumns = `id, work_item_id, step_type, device_id, session_id, status, lease_expires_at,
	heartbeat_at, started_at, finished_at, input_tokens, output_tokens, cache_read_tokens,
	cache_creation_tokens, estimated_cost_usd::float8, wall_seconds`

func scanRun(row pgx.Row) (Run, error) {
	var r Run
	var step, status string
	err := row.Scan(&r.ID, &r.WorkItemID, &step, &r.DeviceID, &r.SessionID, &status, &r.LeaseExpiresAt,
		&r.HeartbeatAt, &r.StartedAt, &r.FinishedAt, &r.Usage.InputTokens, &r.Usage.OutputTokens,
		&r.Usage.CacheReadTokens, &r.Usage.CacheCreationTokens, &r.Usage.EstimatedCostUSD, &r.Usage.WallSeconds)
	r.Step = core.StepType(step)
	r.Status = RunStatus(status)
	return r, err
}

// CreateRun starts a run with a lease of the given length. It leaves the work item alone:
// the scheduler sets StartedAt and the phase through EventStepStarted and SaveDecision.
func (s *Store) CreateRun(ctx context.Context, workItemID string, step core.StepType, deviceID, sessionID string, lease time.Duration) (Run, error) {
	if lease <= 0 {
		return Run{}, errors.New("create run: lease must be positive")
	}
	now := s.now()
	var run Run
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM work_item WHERE id = $1 AND workspace_id = $2)`,
			workItemID, s.workspaceID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrNotFound
		}
		var err error
		run, err = scanRun(tx.QueryRow(ctx, `INSERT INTO run (workspace_id, work_item_id, step_type, device_id,
				session_id, lease_expires_at, heartbeat_at, started_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $7) RETURNING `+runColumns,
			s.workspaceID, workItemID, string(step), deviceID, sessionID, now.Add(lease), now))
		return err
	})
	if err != nil {
		return Run{}, fmt.Errorf("create run for %s: %w", workItemID, err)
	}
	return run, nil
}

// Heartbeat extends the lease of a running run. It optionally records the session id,
// which the runner learns only after the session has started.
func (s *Store) Heartbeat(ctx context.Context, runID, sessionID string, lease time.Duration) error {
	now := s.now()
	tag, err := s.pool.Exec(ctx, `UPDATE run SET heartbeat_at = $3, lease_expires_at = $4,
			session_id = CASE WHEN $5 = '' THEN session_id ELSE $5 END
		WHERE id = $1 AND workspace_id = $2 AND status = 'running'`,
		runID, s.workspaceID, now, now.Add(lease), sessionID)
	if err != nil {
		return fmt.Errorf("heartbeat %s: %w", runID, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("heartbeat %s: %w", runID, ErrNotRunning)
	}
	return nil
}

// FinishRun ends a running run with a final status and its usage.
func (s *Store) FinishRun(ctx context.Context, runID string, status RunStatus, u Usage) error {
	if !status.Finished() {
		return fmt.Errorf("finish run %s: status %q does not end a run", runID, status)
	}
	tag, err := s.pool.Exec(ctx, `UPDATE run SET status = $3, finished_at = $4,
			input_tokens = $5, output_tokens = $6, cache_read_tokens = $7, cache_creation_tokens = $8,
			estimated_cost_usd = $9::float8, wall_seconds = $10
		WHERE id = $1 AND workspace_id = $2 AND status = 'running'`,
		runID, s.workspaceID, string(status), s.now(),
		u.InputTokens, u.OutputTokens, u.CacheReadTokens, u.CacheCreationTokens, u.EstimatedCostUSD, u.WallSeconds)
	if err != nil {
		return fmt.Errorf("finish run %s: %w", runID, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("finish run %s: %w", runID, ErrNotRunning)
	}
	return nil
}

// ExpiredRuns returns the running runs whose lease ended before now.
func (s *Store) ExpiredRuns(ctx context.Context, now time.Time) ([]Run, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+runColumns+` FROM run
		WHERE workspace_id = $1 AND status = 'running' AND lease_expires_at < $2
		ORDER BY lease_expires_at, id`, s.workspaceID, now)
	if err != nil {
		return nil, fmt.Errorf("expired runs: %w", err)
	}
	defer rows.Close()
	var out []Run
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetRun loads one run.
func (s *Store) GetRun(ctx context.Context, id string) (Run, error) {
	r, err := scanRun(s.pool.QueryRow(ctx,
		`SELECT `+runColumns+` FROM run WHERE id = $1 AND workspace_id = $2`, id, s.workspaceID))
	if err != nil {
		return Run{}, fmt.Errorf("get run %s: %w", id, notFound(err))
	}
	return r, nil
}
