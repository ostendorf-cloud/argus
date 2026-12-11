package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Ping checks that the database answers.
func (d *DB) Ping(ctx context.Context) error { return d.pool.Ping(ctx) }

// PoolStat returns the statistics of the connection pool.
func (d *DB) PoolStat() *pgxpool.Stat { return d.pool.Stat() }

// RunCount is the number of rows of the run table of one step type and status.
type RunCount struct {
	StepType string
	Status   string
	Count    int64
}

// Overview is what an operator watches, counted over all workspaces. It holds no names, no
// ids and no text of any work item.
type Overview struct {
	// OpenItems counts the work items that are not done, not cancelled and not deleted, by phase.
	OpenItems map[string]int64
	// Queue counts the work items in the phase ready that are not paused.
	Queue int64
	// DevicesOnline counts the devices seen within the online window. DevicesTotal counts
	// every device that is neither revoked nor removed.
	DevicesOnline int64
	DevicesTotal  int64
	Runs          []RunCount
}

// Overview reads the counts for the operator metrics. A device is online when it was seen
// within window.
func (d *DB) Overview(ctx context.Context, window time.Duration) (Overview, error) {
	o := Overview{OpenItems: map[string]int64{}}
	rows, err := d.pool.Query(ctx, `SELECT phase, count(*) FROM work_item
		WHERE phase NOT IN ('done', 'cancelled') AND deleted_at IS NULL GROUP BY phase`)
	if err != nil {
		return o, fmt.Errorf("count open work items: %w", err)
	}
	for rows.Next() {
		var phase string
		var n int64
		if err := rows.Scan(&phase, &n); err != nil {
			rows.Close()
			return o, fmt.Errorf("count open work items: %w", err)
		}
		o.OpenItems[phase] = n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return o, fmt.Errorf("count open work items: %w", err)
	}
	if err := d.pool.QueryRow(ctx, `SELECT count(*) FROM work_item
		WHERE phase = 'ready' AND NOT paused AND deleted_at IS NULL`).Scan(&o.Queue); err != nil {
		return o, fmt.Errorf("count the queue: %w", err)
	}
	if err := d.pool.QueryRow(ctx, `SELECT
		count(*) FILTER (WHERE last_seen_at >= clock_timestamp() - make_interval(secs => $1::float8)),
		count(*)
		FROM device WHERE NOT revoked AND removed_at IS NULL`, window.Seconds()).Scan(&o.DevicesOnline, &o.DevicesTotal); err != nil {
		return o, fmt.Errorf("count devices: %w", err)
	}
	runRows, err := d.pool.Query(ctx, `SELECT step_type, status, count(*) FROM run GROUP BY step_type, status`)
	if err != nil {
		return o, fmt.Errorf("count runs: %w", err)
	}
	defer runRows.Close()
	for runRows.Next() {
		var c RunCount
		if err := runRows.Scan(&c.StepType, &c.Status, &c.Count); err != nil {
			return o, fmt.Errorf("count runs: %w", err)
		}
		o.Runs = append(o.Runs, c)
	}
	if err := runRows.Err(); err != nil {
		return o, fmt.Errorf("count runs: %w", err)
	}
	return o, nil
}
