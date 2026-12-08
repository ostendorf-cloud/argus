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
			WHERE device_id = $1 AND window_name = $2 AND sampled_at > $3`, deviceID, name, now); err != nil {
			return err
		}
		var recent bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM rate_limit_sample
			WHERE device_id = $1 AND window_name = $2 AND sampled_at > $3)`,
			deviceID, name, now.Add(-SampleInterval)).Scan(&recent); err != nil {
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
		if _, err := tx.Exec(ctx, `DELETE FROM rate_limit_sample
			WHERE device_id = $1 AND window_name = $2 AND sampled_at < $3`,
			deviceID, name, now.Add(-forecast.Retention(name))); err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx, `DELETE FROM rate_limit_sample WHERE device_id = $1 AND id NOT IN (
			SELECT id FROM rate_limit_sample WHERE device_id = $1 ORDER BY sampled_at DESC, id DESC LIMIT $2)`,
		deviceID, MaxSamplesPerDevice)
	return err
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
