package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
)

// ---- repositories -------------------------------------------------------------------

// Repository is a connected GitHub repository. Name is "owner/repo".
type Repository struct {
	ID               string
	Name             string
	DefaultBranch    string
	Paused           bool
	ConceptUpdatedAt *time.Time
	CreatedAt        time.Time
}

const repositoryColumns = `id, name, default_branch, paused, concept_updated_at, created_at`

func scanRepository(row pgx.Row) (Repository, error) {
	var r Repository
	err := row.Scan(&r.ID, &r.Name, &r.DefaultBranch, &r.Paused, &r.ConceptUpdatedAt, &r.CreatedAt)
	r.ConceptUpdatedAt = utcPtr(r.ConceptUpdatedAt)
	r.CreatedAt = r.CreatedAt.UTC()
	return r, err
}

// GetRepository loads one repository.
func (s *Store) GetRepository(ctx context.Context, id string) (Repository, error) {
	r, err := scanRepository(s.pool.QueryRow(ctx,
		`SELECT `+repositoryColumns+` FROM repository
		WHERE id = $1 AND workspace_id = $2 AND removed_at IS NULL`, id, s.workspaceID))
	if err != nil {
		return Repository{}, fmt.Errorf("get repository %s: %w", id, notFound(err))
	}
	return r, nil
}

// ListRepositories returns all repositories that are not removed, by name.
func (s *Store) ListRepositories(ctx context.Context) ([]Repository, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT `+repositoryColumns+` FROM repository
		WHERE workspace_id = $1 AND removed_at IS NULL ORDER BY name, id`, s.workspaceID)
	out, err := collect(rows, err, scanRepository)
	if err != nil {
		return nil, fmt.Errorf("list repositories: %w", err)
	}
	return out, nil
}

// SetRepositoryDefaultBranch stores the branch pull requests of the repository target.
func (s *Store) SetRepositoryDefaultBranch(ctx context.Context, id, branch string) error {
	tag, err := s.pool.Exec(ctx, `UPDATE repository SET default_branch = $3
		WHERE id = $1 AND workspace_id = $2 AND removed_at IS NULL`,
		id, s.workspaceID, branch)
	if err != nil {
		return fmt.Errorf("set default branch of %s: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("set default branch of %s: %w", id, ErrNotFound)
	}
	return nil
}

// ---- devices ------------------------------------------------------------------------

// DeviceInfo is a device as the owner and the runner protocol see it.
type DeviceInfo struct {
	ID        string
	Name      string
	PublicKey []byte
	Slots     int
	Busy      int
	Online    bool
	Revoked   bool
	// LastSeenAt is nil for a device that never polled.
	LastSeenAt *time.Time
	// Inventory is the JSON the runner reported.
	Inventory []byte
	CreatedAt time.Time
	// RateLimits is the last state of each subscription limit window the device reported,
	// ordered by window name.
	RateLimits []RateLimit
}

// RateLimit is the state of one subscription limit window, as a runner reported it.
type RateLimit struct {
	// Type is the window, such as "seven_day".
	Type   string `json:"-"`
	Status string `json:"status"`
	// Utilization is nil when the stream gave none.
	Utilization *float64   `json:"utilization"`
	ResetsAt    *time.Time `json:"resets_at"`
	// SeenAt is when the server stored the state.
	SeenAt time.Time `json:"seen_at"`
}

const deviceInfoSelect = `SELECT d.id, d.name, d.public_key, d.slots,
		(SELECT count(*) FROM run r WHERE r.device_id = d.id AND r.status = 'running'),
		COALESCE(d.last_seen_at >= clock_timestamp() - make_interval(secs => $2::float8), false),
		d.revoked, d.last_seen_at, d.inventory, d.created_at, d.rate_limits
	FROM device d WHERE d.workspace_id = $1`

func scanDeviceInfo(row pgx.Row) (DeviceInfo, error) {
	var d DeviceInfo
	var limits []byte
	err := row.Scan(&d.ID, &d.Name, &d.PublicKey, &d.Slots, &d.Busy, &d.Online, &d.Revoked,
		&d.LastSeenAt, &d.Inventory, &d.CreatedAt, &limits)
	d.LastSeenAt = utcPtr(d.LastSeenAt)
	d.CreatedAt = d.CreatedAt.UTC()
	d.RateLimits = decodeRateLimits(limits)
	return d, err
}

// decodeRateLimits reads the stored object. Anything unreadable gives no limits.
func decodeRateLimits(raw []byte) []RateLimit {
	var m map[string]RateLimit
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	out := make([]RateLimit, 0, len(m))
	for k, v := range m {
		v.Type = k
		v.SeenAt = v.SeenAt.UTC()
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Type < out[j].Type })
	return out
}

// MaxRateLimitWindows is how many limit windows the store keeps per device.
const MaxRateLimitWindows = 8

var (
	windowName   = regexp.MustCompile(`^[a-z0-9_]{1,32}$`)
	windowStatus = regexp.MustCompile(`^[a-z_]{1,32}$`)
)

// CleanRateLimit checks a limit a runner reported. The session output behind it is untrusted.
// It returns false for a window name or status outside the allowed pattern. The utilisation is
// dropped when it is not a finite number and clamped to 0..1 otherwise. A reset time more than
// a day in the past or 60 days ahead of now is dropped.
func CleanRateLimit(l RateLimit, now time.Time) (RateLimit, bool) {
	if !windowName.MatchString(l.Type) || !windowStatus.MatchString(l.Status) {
		return RateLimit{}, false
	}
	if l.Utilization != nil {
		u := *l.Utilization
		switch {
		case math.IsNaN(u) || math.IsInf(u, 0):
			l.Utilization = nil
		default:
			u = math.Min(math.Max(u, 0), 1)
			l.Utilization = &u
		}
	}
	if l.ResetsAt != nil {
		if l.ResetsAt.Before(now.Add(-24*time.Hour)) || l.ResetsAt.After(now.Add(60*24*time.Hour)) {
			l.ResetsAt = nil
		} else {
			t := l.ResetsAt.UTC()
			l.ResetsAt = &t
		}
	}
	return l, true
}

// RecordRateLimits stores the latest state of the given limit windows of a device. Windows
// it does not name keep their state. The device keeps at most MaxRateLimitWindows windows. When
// a new window does not fit, the one seen longest ago goes. The read and the write happen in one
// transaction under a row lock, so two heartbeats cannot exceed the cap.
func (s *Store) RecordRateLimits(ctx context.Context, id string, limits []RateLimit) error {
	return s.RecordRateLimitsAt(ctx, id, limits, time.Now().UTC())
}

// RecordRateLimitsAt is RecordRateLimits with the time of the reading. It also keeps one
// utilisation sample per window, see recordSamples.
func (s *Store) RecordRateLimitsAt(ctx context.Context, id string, limits []RateLimit, now time.Time) error {
	now = now.UTC()
	fresh := map[string]RateLimit{}
	for _, l := range limits {
		l, ok := CleanRateLimit(l, now)
		if !ok {
			continue
		}
		l.SeenAt = now
		fresh[l.Type] = l
	}
	if len(fresh) == 0 {
		return nil
	}
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var raw []byte
		err := tx.QueryRow(ctx, `SELECT rate_limits FROM device WHERE id = $1 AND workspace_id = $2 FOR UPDATE`,
			id, s.workspaceID).Scan(&raw)
		if err != nil {
			return notFound(err)
		}
		stored := map[string]RateLimit{}
		if json.Unmarshal(raw, &stored) != nil {
			stored = map[string]RateLimit{}
		}
		for k, v := range fresh {
			stored[k] = v
		}
		for len(stored) > MaxRateLimitWindows {
			oldest := ""
			for k, v := range stored {
				if _, isFresh := fresh[k]; isFresh {
					continue
				}
				if oldest == "" || v.SeenAt.Before(stored[oldest].SeenAt) || (v.SeenAt.Equal(stored[oldest].SeenAt) && k < oldest) {
					oldest = k
				}
			}
			if oldest == "" {
				// Only fresh windows are left: keep the first names in order.
				keys := make([]string, 0, len(stored))
				for k := range stored {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				oldest = keys[len(keys)-1]
			}
			delete(stored, oldest)
		}
		out, err := json.Marshal(stored)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE device SET rate_limits = $3::jsonb WHERE id = $1 AND workspace_id = $2`,
			id, s.workspaceID, string(out))
		if err != nil {
			return err
		}
		return s.recordSamples(ctx, tx, id, fresh, now)
	})
	if err != nil {
		return fmt.Errorf("record rate limits of device %s: %w", id, err)
	}
	return nil
}

// GetDeviceInfo loads one device.
func (s *Store) GetDeviceInfo(ctx context.Context, id string) (DeviceInfo, error) {
	d, err := scanDeviceInfo(s.pool.QueryRow(ctx, deviceInfoSelect+` AND d.id = $3`,
		s.workspaceID, s.onlineWindow().Seconds(), id))
	if err != nil {
		return DeviceInfo{}, fmt.Errorf("get device %s: %w", id, notFound(err))
	}
	return d, nil
}

// ListDeviceInfos returns all devices by name.
func (s *Store) ListDeviceInfos(ctx context.Context) ([]DeviceInfo, error) {
	rows, err := s.pool.Query(ctx, deviceInfoSelect+` ORDER BY d.name, d.id`, s.workspaceID, s.onlineWindow().Seconds())
	out, err := collect(rows, err, scanDeviceInfo)
	if err != nil {
		return nil, fmt.Errorf("list devices: %w", err)
	}
	return out, nil
}

// SeenDevice records contact with the device and the inventory it reported, as JSON.
func (s *Store) SeenDevice(ctx context.Context, id string, inventory []byte) error {
	return s.deviceUpdate(ctx, id, `last_seen_at = clock_timestamp(), inventory = $3::jsonb`, string(inventory))
}

// SetDeviceSlots sets how many sessions the device may run at once.
func (s *Store) SetDeviceSlots(ctx context.Context, id string, slots int) error {
	if slots <= 0 {
		return fmt.Errorf("set slots of device %s: slots must be positive", id)
	}
	return s.deviceUpdate(ctx, id, `slots = $3`, slots)
}

// UpdateDevice renames the device, changes its slots, or both in one statement. A nil
// field stays as it is. A name another device of the workspace has gets ErrExists.
func (s *Store) UpdateDevice(ctx context.Context, id string, name *string, slots *int) error {
	if slots != nil && *slots <= 0 {
		return fmt.Errorf("update device %s: slots must be positive", id)
	}
	err := s.deviceUpdate(ctx, id, `name = COALESCE($3, name), slots = COALESCE($4, slots)`, name, slots)
	if isUnique(err) {
		return fmt.Errorf("update device %s: %w", id, ErrExists)
	}
	return err
}

// CreateEnrolmentToken stores the hash of a new enrolment token.
func (s *Store) CreateEnrolmentToken(ctx context.Context, hash []byte, expiresAt time.Time) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO enrolment_token (workspace_id, token_hash, expires_at)
		VALUES ($1, $2, $3)`, s.workspaceID, hash, expiresAt)
	if err != nil {
		return fmt.Errorf("create enrolment token: %w", err)
	}
	return nil
}

// Enrol registers a device with an enrolment token and marks the token used, in one
// transaction. A token that is unknown, used or expired at now gets ErrNotFound. A device
// name or key that exists gets ErrExists and leaves the token unused.
func (s *Store) Enrol(ctx context.Context, tokenHash []byte, d NewDevice, inventory []byte, now time.Time) (string, error) {
	if d.Slots <= 0 {
		d.Slots = 1
	}
	if len(inventory) == 0 {
		inventory = []byte("{}")
	}
	var id string
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var tokenID string
		if err := tx.QueryRow(ctx, `SELECT id FROM enrolment_token
			WHERE token_hash = $1 AND workspace_id = $2 AND used_at IS NULL AND expires_at > $3 FOR UPDATE`,
			tokenHash, s.workspaceID, now).Scan(&tokenID); err != nil {
			return notFound(err)
		}
		err := tx.QueryRow(ctx, `INSERT INTO device (workspace_id, name, public_key, slots, inventory)
			VALUES ($1, $2, $3, $4, $5::jsonb) RETURNING id`,
			s.workspaceID, d.Name, d.PublicKey, d.Slots, string(inventory)).Scan(&id)
		if isUnique(err) {
			return ErrExists
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE enrolment_token SET used_at = $2, device_id = $3 WHERE id = $1`, tokenID, now, id)
		return err
	})
	if err != nil {
		return "", fmt.Errorf("enrol device %s: %w", d.Name, err)
	}
	return id, nil
}

// ---- web push and secrets -----------------------------------------------------------

// PushSubscription is one browser subscription for web push.
type PushSubscription struct {
	Endpoint string
	P256dh   string
	Auth     string
}

// SavePushSubscription stores a subscription. A known endpoint gets the new keys.
func (s *Store) SavePushSubscription(ctx context.Context, p PushSubscription) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO push_subscription (workspace_id, endpoint, p256dh, auth)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (endpoint) DO UPDATE SET p256dh = EXCLUDED.p256dh, auth = EXCLUDED.auth`,
		s.workspaceID, p.Endpoint, p.P256dh, p.Auth)
	if err != nil {
		return fmt.Errorf("save push subscription: %w", err)
	}
	return nil
}

// DeletePushSubscription removes a subscription. An unknown endpoint is no error.
func (s *Store) DeletePushSubscription(ctx context.Context, endpoint string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM push_subscription WHERE endpoint = $1 AND workspace_id = $2`,
		endpoint, s.workspaceID)
	if err != nil {
		return fmt.Errorf("delete push subscription: %w", err)
	}
	return nil
}

// ListPushSubscriptions returns every subscription.
func (s *Store) ListPushSubscriptions(ctx context.Context) ([]PushSubscription, error) {
	rows, err := s.pool.Query(ctx, `SELECT endpoint, p256dh, auth FROM push_subscription
		WHERE workspace_id = $1 ORDER BY created_at, id`, s.workspaceID)
	out, err := collect(rows, err, func(row pgx.Row) (PushSubscription, error) {
		var p PushSubscription
		err := row.Scan(&p.Endpoint, &p.P256dh, &p.Auth)
		return p, err
	})
	if err != nil {
		return nil, fmt.Errorf("list push subscriptions: %w", err)
	}
	return out, nil
}

// Secret returns the named server secret. On first use it stores what create returns.
// Two servers that start at once end up with the same value.
func (s *Store) Secret(ctx context.Context, name string, create func() ([]byte, error)) ([]byte, error) {
	read := func() ([]byte, error) {
		var value []byte
		err := s.pool.QueryRow(ctx, `SELECT value FROM server_secret WHERE workspace_id = $1 AND name = $2`,
			s.workspaceID, name).Scan(&value)
		return value, err
	}
	value, err := read()
	if err == nil {
		return value, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("read secret %s: %w", name, err)
	}
	if value, err = create(); err != nil {
		return nil, fmt.Errorf("create secret %s: %w", name, err)
	}
	if _, err := s.pool.Exec(ctx, `INSERT INTO server_secret (workspace_id, name, value) VALUES ($1, $2, $3)
		ON CONFLICT DO NOTHING`, s.workspaceID, name, value); err != nil {
		return nil, fmt.Errorf("store secret %s: %w", name, err)
	}
	if value, err = read(); err != nil {
		return nil, fmt.Errorf("read secret %s: %w", name, err)
	}
	return value, nil
}
