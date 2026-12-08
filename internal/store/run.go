package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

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

// Cost kinds. They say where the cost of a run comes from.
const (
	CostReported  = "reported"
	CostEstimated = "estimated"
	CostUnknown   = "unknown"
)

// Usage is what one run consumed. The cost is not an invoice. CostKind says whether it is
// reported by the session, estimated from the tokens or unknown, in which case it is zero.
// For a sum over runs it is the weakest kind: unknown only when no run has a cost, estimated
// when a figure is missing or estimated, reported when all are reported.
type Usage struct {
	InputTokens         int64
	OutputTokens        int64
	CacheReadTokens     int64
	CacheCreationTokens int64
	EstimatedCostUSD    float64
	WallSeconds         float64
	CostKind            string
}

// NormalCostKind maps a value from outside to a known kind. An empty or odd value is unknown.
func NormalCostKind(k string) string {
	switch k {
	case CostReported, CostEstimated:
		return k
	}
	return CostUnknown
}

// CombineCostKinds merges the kinds of two sums. The empty string is the kind of an empty sum
// and does not change the other one.
func CombineCostKinds(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "":
		return a
	case a == b:
		return a
	}
	return CostEstimated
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
	cache_creation_tokens, estimated_cost_usd::float8, wall_seconds, cost_kind`

// runDest returns the scan targets in the order of runColumns.
func runDest(r *Run, step, status *string) []any {
	return []any{&r.ID, &r.WorkItemID, step, &r.DeviceID, &r.SessionID, status, &r.LeaseExpiresAt,
		&r.HeartbeatAt, &r.StartedAt, &r.FinishedAt, &r.Usage.InputTokens, &r.Usage.OutputTokens,
		&r.Usage.CacheReadTokens, &r.Usage.CacheCreationTokens, &r.Usage.EstimatedCostUSD, &r.Usage.WallSeconds, &r.Usage.CostKind}
}

// runFix converts what runDest scanned.
func runFix(r *Run, step, status string) {
	r.Step = core.StepType(step)
	r.Status = RunStatus(status)
	r.LeaseExpiresAt = r.LeaseExpiresAt.UTC()
	r.HeartbeatAt = r.HeartbeatAt.UTC()
	r.StartedAt = r.StartedAt.UTC()
	r.FinishedAt = utcPtr(r.FinishedAt)
}

func scanRun(row pgx.Row) (Run, error) {
	var r Run
	var step, status string
	err := row.Scan(runDest(&r, &step, &status)...)
	runFix(&r, step, status)
	return r, err
}

// leaseSeconds converts a lease to the seconds the SQL clock arithmetic takes.
func leaseSeconds(lease time.Duration) float64 { return lease.Seconds() }

// isConstraint reports whether err is a unique violation of the named constraint or index.
func isConstraint(err error, name string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == name
}

// isUnique reports whether err is any unique violation.
func isUnique(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// CreateRun starts a run with a lease of the given length, measured on the database clock.
// It locks the device row and refuses the run when no slot is free (ErrNoFreeSlot).
// A work item with a running run gets ErrRunExists. It leaves the work item alone:
// the scheduler sets StartedAt and the phase through EventStepStarted and Decide.
func (s *Store) CreateRun(ctx context.Context, workItemID string, step core.StepType, deviceID, sessionID string, lease time.Duration) (Run, error) {
	if lease <= 0 {
		return Run{}, errors.New("create run: lease must be positive")
	}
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
		// The device lock serialises the slot check of concurrent runs on one device.
		var slots, busy int
		var revoked bool
		if err := tx.QueryRow(ctx, `SELECT slots, revoked FROM device WHERE id = $1 AND workspace_id = $2 FOR UPDATE`,
			deviceID, s.workspaceID).Scan(&slots, &revoked); err != nil {
			return notFound(err)
		}
		if revoked {
			return ErrDeviceRevoked
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM run
			WHERE device_id = $1 AND workspace_id = $2 AND status = 'running'`,
			deviceID, s.workspaceID).Scan(&busy); err != nil {
			return err
		}
		if busy >= slots {
			return ErrNoFreeSlot
		}
		var err error
		run, err = scanRun(tx.QueryRow(ctx, `INSERT INTO run (workspace_id, work_item_id, step_type, device_id,
				session_id, lease_expires_at, heartbeat_at, started_at)
			VALUES ($1, $2, $3, $4, $5, clock_timestamp() + make_interval(secs => $6::float8),
				clock_timestamp(), clock_timestamp()) RETURNING `+runColumns,
			s.workspaceID, workItemID, string(step), deviceID, sessionID, leaseSeconds(lease)))
		if isConstraint(err, "run_one_running_per_work_item") {
			return ErrRunExists
		}
		return err
	})
	if err != nil {
		return Run{}, fmt.Errorf("create run for %s: %w", workItemID, err)
	}
	return run, nil
}

// Heartbeat extends the lease of a running run of the given device. It optionally records
// the session id, which the runner learns only after the session has started.
// It fails with ErrNotRunning when the run is unknown, finished, belongs to another device
// or its lease has already expired. An expired run is not revived, the scheduler handles it.
func (s *Store) Heartbeat(ctx context.Context, runID, deviceID, sessionID string, lease time.Duration) error {
	tag, err := s.pool.Exec(ctx, `UPDATE run SET heartbeat_at = clock_timestamp(),
			lease_expires_at = clock_timestamp() + make_interval(secs => $4::float8),
			session_id = CASE WHEN $5 = '' THEN session_id ELSE $5 END
		WHERE id = $1 AND workspace_id = $2 AND device_id = $3 AND status = 'running'
			AND lease_expires_at > clock_timestamp()`,
		runID, s.workspaceID, deviceID, leaseSeconds(lease), sessionID)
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
	tag, err := s.pool.Exec(ctx, `UPDATE run SET status = $3, finished_at = clock_timestamp(),
			input_tokens = $4, output_tokens = $5, cache_read_tokens = $6, cache_creation_tokens = $7,
			estimated_cost_usd = $8::float8, wall_seconds = $9, cost_kind = $10
		WHERE id = $1 AND workspace_id = $2 AND status = 'running'`,
		runID, s.workspaceID, string(status),
		u.InputTokens, u.OutputTokens, u.CacheReadTokens, u.CacheCreationTokens, u.EstimatedCostUSD, u.WallSeconds,
		NormalCostKind(u.CostKind))
	if err != nil {
		return fmt.Errorf("finish run %s: %w", runID, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("finish run %s: %w", runID, ErrNotRunning)
	}
	return nil
}

// ExpiredRuns returns the running runs whose lease ended before now on the database clock.
func (s *Store) ExpiredRuns(ctx context.Context) ([]Run, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+runColumns+` FROM run
		WHERE workspace_id = $1 AND status = 'running' AND lease_expires_at < clock_timestamp()
		ORDER BY lease_expires_at, id`, s.workspaceID)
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
