package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ostendorf-cloud/argus/internal/forecast"
)

const (
	// SampleInterval is the least time between two samples of one window of a device.
	SampleInterval = 5 * time.Minute
	// MaxSamplesPerDevice is the hard cap of sample rows per device. The oldest go first.
	MaxSamplesPerDevice = 5000
)

// RateSample is one utilisation reading of a limit window of a device.
type RateSample struct {
	DeviceID    string
	Window      string
	At          time.Time
	Utilization float64
	ResetsAt    *time.Time
}

// recordSamples stores one sample per fresh window that has a utilisation. It runs in the
// transaction of RecordRateLimitsAt, which holds the lock of the device row, so two heartbeats
// cannot both pass the interval check.
//
// A sample dated after now comes from a clock that ran backwards and is removed. Samples older
// than the current window plus one go. The cap per device applies last.
func (s *Store) recordSamples(ctx context.Context, tx pgx.Tx, deviceID string, fresh map[string]RateLimit, now time.Time) error {
	for name, l := range fresh {
		if l.Utilization == nil {
			continue
		}
		if _, err := tx.Exec(ctx, `DELETE FROM rate_limit_sample
			WHERE device_id = $1 AND window_name = $2 AND sampled_at > $3 AND workspace_id = $4`,
			deviceID, name, now, s.workspaceID); err != nil {
			return err
		}
		var recent bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM rate_limit_sample
			WHERE device_id = $1 AND window_name = $2 AND sampled_at > $3 AND workspace_id = $4)`,
			deviceID, name, now.Add(-SampleInterval), s.workspaceID).Scan(&recent); err != nil {
			return err
		}
		if !recent {
			if _, err := tx.Exec(ctx, `INSERT INTO rate_limit_sample
				(workspace_id, device_id, window_name, sampled_at, utilization, resets_at)
				VALUES ($1, $2, $3, $4, $5, $6)`,
				s.workspaceID, deviceID, name, now, *l.Utilization, l.ResetsAt); err != nil {
				return err
			}
		}
	}
	if err := s.expireSamples(ctx, tx, deviceID, fresh, now); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `DELETE FROM rate_limit_sample WHERE device_id = $1 AND workspace_id = $3 AND id NOT IN (
			SELECT id FROM rate_limit_sample WHERE device_id = $1 AND workspace_id = $3
			ORDER BY sampled_at DESC, id DESC LIMIT $2)`,
		deviceID, MaxSamplesPerDevice, s.workspaceID)
	return err
}

// expireSamples deletes the samples past their retention for every window name the device has,
// not only the names of this request. It then keeps at most MaxRateLimitWindows names with
// samples: while there are more, the samples of the name seen longest ago go. A name of this
// request is never the one that goes while another name is left.
func (s *Store) expireSamples(ctx context.Context, tx pgx.Tx, deviceID string, fresh map[string]RateLimit, now time.Time) error {
	rows, err := tx.Query(ctx, `SELECT window_name, max(sampled_at) FROM rate_limit_sample
		WHERE device_id = $1 AND workspace_id = $2 GROUP BY window_name`, deviceID, s.workspaceID)
	if err != nil {
		return err
	}
	type seen struct {
		name string
		at   time.Time
	}
	var names []seen
	for rows.Next() {
		var n seen
		if err := rows.Scan(&n.name, &n.at); err != nil {
			rows.Close()
			return err
		}
		names = append(names, n)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	kept := names[:0]
	for _, n := range names {
		cutoff := now.Add(-forecast.Retention(n.name))
		if _, err := tx.Exec(ctx, `DELETE FROM rate_limit_sample
			WHERE device_id = $1 AND window_name = $2 AND sampled_at < $3 AND workspace_id = $4`,
			deviceID, n.name, cutoff, s.workspaceID); err != nil {
			return err
		}
		// A name whose newest sample is expired has no samples left.
		if !n.at.Before(cutoff) {
			kept = append(kept, n)
		}
	}
	names = kept
	for len(names) > MaxRateLimitWindows {
		oldest := -1
		for i, n := range names {
			if _, isFresh := fresh[n.name]; isFresh {
				continue
			}
			if oldest < 0 || n.at.Before(names[oldest].at) || (n.at.Equal(names[oldest].at) && n.name < names[oldest].name) {
				oldest = i
			}
		}
		if oldest < 0 {
			// Only names of this request are left, and a request carries at most the cap.
			break
		}
		if _, err := tx.Exec(ctx, `DELETE FROM rate_limit_sample
			WHERE device_id = $1 AND window_name = $2 AND workspace_id = $3`,
			deviceID, names[oldest].name, s.workspaceID); err != nil {
			return err
		}
		names = append(names[:oldest], names[oldest+1:]...)
	}
	return nil
}

// ListRateSamples returns the samples of all devices, ordered by device, window and time.
func (s *Store) ListRateSamples(ctx context.Context) ([]RateSample, error) {
	rows, err := s.pool.Query(ctx, `SELECT device_id, window_name, sampled_at, utilization, resets_at
		FROM rate_limit_sample WHERE workspace_id = $1 ORDER BY device_id, window_name, sampled_at`, s.workspaceID)
	out, err := collect(rows, err, func(row pgx.Row) (RateSample, error) {
		var r RateSample
		err := row.Scan(&r.DeviceID, &r.Window, &r.At, &r.Utilization, &r.ResetsAt)
		r.At = r.At.UTC()
		r.ResetsAt = utcPtr(r.ResetsAt)
		return r, err
	})
	if err != nil {
		return nil, fmt.Errorf("list rate samples: %w", err)
	}
	return out, nil
}
