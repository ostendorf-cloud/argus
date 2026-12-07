package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/scheduler"
)

// NewDevice describes a device to register.
type NewDevice struct {
	Name         string
	PublicKey    []byte
	Slots        int
	Repositories []string
}

// CreateDevice registers a device and returns its id.
func (s *Store) CreateDevice(ctx context.Context, d NewDevice) (string, error) {
	if d.Slots <= 0 {
		d.Slots = 1
	}
	repos := d.Repositories
	if repos == nil {
		repos = []string{}
	}
	var id string
	err := s.pool.QueryRow(ctx, `INSERT INTO device (workspace_id, name, public_key, slots, repositories)
		VALUES ($1, $2, $3, $4, $5) RETURNING id`, s.workspaceID, d.Name, d.PublicKey, d.Slots, repos).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("create device %s: %w", d.Name, err)
	}
	return id, nil
}

// TouchDevice records contact with the device.
func (s *Store) TouchDevice(ctx context.Context, id string) error {
	return s.deviceUpdate(ctx, id, `last_seen_at = $3`, s.now())
}

// RevokeDevice marks the device as revoked. The row stays for the audit trail.
func (s *Store) RevokeDevice(ctx context.Context, id string) error {
	return s.deviceUpdate(ctx, id, `revoked = $3`, true)
}

func (s *Store) deviceUpdate(ctx context.Context, id, set string, arg any) error {
	tag, err := s.pool.Exec(ctx, `UPDATE device SET `+set+` WHERE id = $1 AND workspace_id = $2`,
		id, s.workspaceID, arg)
	if err != nil {
		return fmt.Errorf("update device %s: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("update device %s: %w", id, ErrNotFound)
	}
	return nil
}

// ListDevices returns all devices. Busy counts the running runs of the device.
// A device is online when it was seen within OnlineWindow before now.
func (s *Store) ListDevices(ctx context.Context, now time.Time) ([]core.Device, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT d.id, d.slots, d.revoked, d.last_seen_at, d.repositories,
			(SELECT count(*) FROM run r WHERE r.device_id = d.id AND r.status = 'running')
		FROM device d WHERE d.workspace_id = $1 ORDER BY d.name, d.id`, s.workspaceID)
	if err != nil {
		return nil, fmt.Errorf("list devices: %w", err)
	}
	defer rows.Close()
	var out []core.Device
	for rows.Next() {
		var (
			d        core.Device
			lastSeen *time.Time
			repos    []string
		)
		if err := rows.Scan(&d.ID, &d.Slots, &d.Revoked, &lastSeen, &repos, &d.Busy); err != nil {
			return nil, err
		}
		d.Online = online(lastSeen, now, s.onlineWindow())
		d.Repositories = make(map[string]bool, len(repos))
		for _, r := range repos {
			d.Repositories[r] = true
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// online reports whether a device seen at lastSeen is online at now.
func online(lastSeen *time.Time, now time.Time, window time.Duration) bool {
	return lastSeen != nil && !lastSeen.Before(now.Add(-window))
}

// CreateRepository adds a repository and returns its id.
func (s *Store) CreateRepository(ctx context.Context, name string) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx, `INSERT INTO repository (workspace_id, name) VALUES ($1, $2) RETURNING id`,
		s.workspaceID, name).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("create repository %s: %w", name, err)
	}
	return id, nil
}

// GetConcept returns the concept document of a repository.
func (s *Store) GetConcept(ctx context.Context, repositoryID string) (string, error) {
	var text string
	err := s.pool.QueryRow(ctx, `SELECT concept FROM repository WHERE id = $1 AND workspace_id = $2`,
		repositoryID, s.workspaceID).Scan(&text)
	if err != nil {
		return "", fmt.Errorf("get concept of %s: %w", repositoryID, notFound(err))
	}
	return text, nil
}

// SetConcept replaces the concept document of a repository.
func (s *Store) SetConcept(ctx context.Context, repositoryID, text string) error {
	tag, err := s.pool.Exec(ctx, `UPDATE repository SET concept = $3, concept_updated_at = $4
		WHERE id = $1 AND workspace_id = $2`, repositoryID, s.workspaceID, text, s.now())
	if err != nil {
		return fmt.Errorf("set concept of %s: %w", repositoryID, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("set concept of %s: %w", repositoryID, ErrNotFound)
	}
	return nil
}

// SetGlobalPause switches the global pause.
func (s *Store) SetGlobalPause(ctx context.Context, paused bool) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO settings (workspace_id, global_pause) VALUES ($1, $2)
		ON CONFLICT (workspace_id) DO UPDATE SET global_pause = EXCLUDED.global_pause, updated_at = now()`,
		s.workspaceID, paused)
	if err != nil {
		return fmt.Errorf("set global pause: %w", err)
	}
	return nil
}

// SetRepositoryPause switches the pause of one repository.
func (s *Store) SetRepositoryPause(ctx context.Context, repositoryID string, paused bool) error {
	tag, err := s.pool.Exec(ctx, `UPDATE repository SET paused = $3 WHERE id = $1 AND workspace_id = $2`,
		repositoryID, s.workspaceID, paused)
	if err != nil {
		return fmt.Errorf("set repository pause: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("set repository pause %s: %w", repositoryID, ErrNotFound)
	}
	return nil
}

// SetWorkItemPause switches the pause of one work item.
func (s *Store) SetWorkItemPause(ctx context.Context, workItemID string, paused bool) error {
	tag, err := s.pool.Exec(ctx, `UPDATE work_item SET paused = $3 WHERE id = $1 AND workspace_id = $2`,
		workItemID, s.workspaceID, paused)
	if err != nil {
		return fmt.Errorf("set work item pause: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("set work item pause %s: %w", workItemID, ErrNotFound)
	}
	return nil
}

// Pauses returns the global and per repository switches in the form the scheduler reads.
func (s *Store) Pauses(ctx context.Context) (scheduler.Pauses, error) {
	p := scheduler.Pauses{Repositories: map[string]bool{}}
	err := s.pool.QueryRow(ctx, `SELECT global_pause FROM settings WHERE workspace_id = $1`,
		s.workspaceID).Scan(&p.Global)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return p, fmt.Errorf("read pauses: %w", err)
	}
	rows, err := s.pool.Query(ctx, `SELECT id FROM repository WHERE workspace_id = $1 AND paused`, s.workspaceID)
	if err != nil {
		return p, fmt.Errorf("read pauses: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return p, err
		}
		p.Repositories[id] = true
	}
	return p, rows.Err()
}

// Answered names what AnswerCard recorded.
type Answered struct {
	WorkItemID string
	DecisionID string
}

// AnswerCard stores the answer and the decision that belongs to it in one transaction.
// The caller then feeds scheduler.EventOwnerAnswered for Answered.WorkItemID.
func (s *Store) AnswerCard(ctx context.Context, cardID, answer string) (Answered, error) {
	var out Answered
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var question, repositoryID string
		var answeredAt *time.Time
		err := tx.QueryRow(ctx, `SELECT c.work_item_id, c.question, c.answered_at, w.repository_id
			FROM card c JOIN work_item w ON w.id = c.work_item_id
			WHERE c.id = $1 AND c.workspace_id = $2 FOR UPDATE OF c`, cardID, s.workspaceID).
			Scan(&out.WorkItemID, &question, &answeredAt, &repositoryID)
		if err != nil {
			return notFound(err)
		}
		if answeredAt != nil {
			return ErrAlreadyAnswered
		}
		now := s.now()
		if _, err := tx.Exec(ctx, `UPDATE card SET answer = $2, answered_at = $3 WHERE id = $1`,
			cardID, answer, now); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `INSERT INTO decision (workspace_id, repository_id, work_item_id, card_id,
				question, answer, decided_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id`,
			s.workspaceID, repositoryID, out.WorkItemID, cardID, question, answer, now).Scan(&out.DecisionID)
	})
	if err != nil {
		return Answered{}, fmt.Errorf("answer card %s: %w", cardID, err)
	}
	return out, nil
}
