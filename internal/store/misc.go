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
	return s.deviceUpdate(ctx, id, `last_seen_at = clock_timestamp()`)
}

// RevokeDevice marks the device as revoked. The row stays for the audit trail.
func (s *Store) RevokeDevice(ctx context.Context, id string) error {
	return s.deviceUpdate(ctx, id, `revoked = $3, revoked_at = COALESCE(revoked_at, clock_timestamp())`, true)
}

// RemoveDevice hides a revoked device from the device list. The row stays, because runs
// reference it and the run history keeps the name. A device that is not revoked gets
// ErrDeviceActive, an unknown or already removed device ErrNotFound.
func (s *Store) RemoveDevice(ctx context.Context, id string) error {
	tag, err := s.pool.Exec(ctx, `UPDATE device SET removed_at = clock_timestamp()
		WHERE id = $1 AND workspace_id = $2 AND revoked AND removed_at IS NULL`, id, s.workspaceID)
	if err != nil {
		return fmt.Errorf("remove device %s: %w", id, err)
	}
	if tag.RowsAffected() == 1 {
		return nil
	}
	var exists bool
	err = s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM device
		WHERE id = $1 AND workspace_id = $2 AND removed_at IS NULL)`, id, s.workspaceID).Scan(&exists)
	if err != nil {
		return fmt.Errorf("remove device %s: %w", id, err)
	}
	if exists {
		return fmt.Errorf("remove device %s: %w", id, ErrDeviceActive)
	}
	return fmt.Errorf("remove device %s: %w", id, ErrNotFound)
}

func (s *Store) deviceUpdate(ctx context.Context, id, set string, args ...any) error {
	tag, err := s.pool.Exec(ctx, `UPDATE device SET `+set+` WHERE id = $1 AND workspace_id = $2 AND removed_at IS NULL`,
		append([]any{id, s.workspaceID}, args...)...)
	if err != nil {
		return fmt.Errorf("update device %s: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("update device %s: %w", id, ErrNotFound)
	}
	return nil
}

// ListDevices returns all devices. Busy counts the running runs of the device.
// A device is online when it was seen within OnlineWindow before now, on the database clock.
func (s *Store) ListDevices(ctx context.Context) ([]core.Device, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT d.id, d.slots, d.revoked,
			COALESCE(d.last_seen_at >= clock_timestamp() - make_interval(secs => $2::float8), false),
			d.repositories,
			(SELECT count(*) FROM run r WHERE r.device_id = d.id AND r.status = 'running')
		FROM device d WHERE d.workspace_id = $1 AND d.removed_at IS NULL ORDER BY d.name, d.id`,
		s.workspaceID, s.onlineWindow().Seconds())
	if err != nil {
		return nil, fmt.Errorf("list devices: %w", err)
	}
	defer rows.Close()
	var out []core.Device
	for rows.Next() {
		var (
			d     core.Device
			repos []string
		)
		if err := rows.Scan(&d.ID, &d.Slots, &d.Revoked, &d.Online, &repos, &d.Busy); err != nil {
			return nil, err
		}
		d.Repositories = make(map[string]bool, len(repos))
		for _, r := range repos {
			d.Repositories[r] = true
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// CreateRepository adds a repository and returns its id. A removed repository of the same
// name comes back with its old id, so its history stays attached. Its pause and default
// branch return to the defaults.
func (s *Store) CreateRepository(ctx context.Context, name string) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx, `INSERT INTO repository (workspace_id, name) VALUES ($1, $2)
		ON CONFLICT (workspace_id, name) DO UPDATE
			SET removed_at = NULL, paused = false, default_branch = 'main', profile_id = NULL,
				write_agent_files = true, change_instruction_files = true, write_skills = true, write_decisions = true, write_concept = true,
				use_repository_knowledge = true, argus_merges = true, pull_request_mode = 'ready',
				branch_done = 'owner', fork = ''
			WHERE repository.removed_at IS NOT NULL
		RETURNING id`,
		s.workspaceID, name).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		// The conflicting repository is active, so the update did not touch it.
		err = ErrExists
	}
	if isUnique(err) {
		err = ErrExists
	}
	if err != nil {
		return "", fmt.Errorf("create repository %s: %w", name, err)
	}
	return id, nil
}

// RemoveRepository hides a repository. The row stays, so work items, runs and decisions keep
// their history. It fails with ErrRepositoryBusy while a work item is neither done nor cancelled.
func (s *Store) RemoveRepository(ctx context.Context, id string) error {
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		// The lock keeps a concurrent insert of a work item from slipping in after the check.
		var locked string
		err := tx.QueryRow(ctx, `SELECT id FROM repository
			WHERE id = $1 AND workspace_id = $2 AND removed_at IS NULL FOR UPDATE`,
			id, s.workspaceID).Scan(&locked)
		if err != nil {
			return notFound(err)
		}
		var open bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM work_item
			WHERE repository_id = $1 AND workspace_id = $2 AND phase NOT IN ('done', 'cancelled'))`,
			id, s.workspaceID).Scan(&open); err != nil {
			return err
		}
		if open {
			return ErrRepositoryBusy
		}
		// The configuration repository stays until the user names another one or clears it.
		var isConfig bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM config_repo
			WHERE workspace_id = $1 AND repository_id = $2)`, s.workspaceID, id).Scan(&isConfig); err != nil {
			return err
		}
		if isConfig {
			return ErrRepositoryIsConfig
		}
		// The hook of a removed repository is gone at GitHub or was tried to. The row goes with it.
		if _, err := tx.Exec(ctx, `DELETE FROM repository_webhook WHERE repository_id = $1 AND workspace_id = $2`,
			id, s.workspaceID); err != nil {
			return err
		}
		// The index of its files is a cache. A repository that is added again is read again.
		for _, q := range []string{`DELETE FROM repo_skill WHERE repository_id = $1 AND workspace_id = $2`,
			`DELETE FROM decision_record WHERE repository_id = $1 AND workspace_id = $2`,
			`DELETE FROM repo_knowledge WHERE repository_id = $1 AND workspace_id = $2`} {
			if _, err := tx.Exec(ctx, q, id, s.workspaceID); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `UPDATE repository SET removed_at = $2 WHERE id = $1 AND workspace_id = $3`,
			id, s.now(), s.workspaceID)
		return err
	})
	if err != nil {
		return fmt.Errorf("remove repository %s: %w", id, err)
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

// OwnerLocale returns the language of the texts sessions write to the owner, or "" when the
// owner never chose one.
func (s *Store) OwnerLocale(ctx context.Context) (string, error) {
	var tag string
	err := s.pool.QueryRow(ctx, `SELECT owner_locale FROM settings WHERE workspace_id = $1`, s.workspaceID).Scan(&tag)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("read owner locale: %w", err)
	}
	return tag, nil
}

// SetOwnerLocale stores the language of the texts sessions write to the owner. The caller
// checks the tag. The database refuses anything that is not a language and a region.
func (s *Store) SetOwnerLocale(ctx context.Context, tag string) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO settings (workspace_id, owner_locale) VALUES ($1, $2)
		ON CONFLICT (workspace_id) DO UPDATE SET owner_locale = EXCLUDED.owner_locale, updated_at = now()`,
		s.workspaceID, tag)
	if err != nil {
		return fmt.Errorf("set owner locale: %w", err)
	}
	return nil
}

// SetOwnerLocaleIfUnset stores the language only when none is stored yet, in one statement.
// It reports whether it wrote. A stored value is never overwritten.
func (s *Store) SetOwnerLocaleIfUnset(ctx context.Context, tag string) (bool, error) {
	res, err := s.pool.Exec(ctx, `INSERT INTO settings (workspace_id, owner_locale) VALUES ($1, $2)
		ON CONFLICT (workspace_id) DO UPDATE SET owner_locale = EXCLUDED.owner_locale, updated_at = now()
		WHERE settings.owner_locale = ''`, s.workspaceID, tag)
	if err != nil {
		return false, fmt.Errorf("set owner locale if unset: %w", err)
	}
	return res.RowsAffected() > 0, nil
}

// ProposeLearnings returns the switch "Propose learnings after a merge". It is on while the
// workspace never set it.
func (s *Store) ProposeLearnings(ctx context.Context) (bool, error) {
	on := true
	err := s.pool.QueryRow(ctx, `SELECT propose_learnings FROM settings WHERE workspace_id = $1`, s.workspaceID).Scan(&on)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, fmt.Errorf("read the learnings switch: %w", err)
	}
	return on, nil
}

// SetProposeLearnings stores the switch "Propose learnings after a merge".
func (s *Store) SetProposeLearnings(ctx context.Context, on bool) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO settings (workspace_id, propose_learnings) VALUES ($1, $2)
		ON CONFLICT (workspace_id) DO UPDATE SET propose_learnings = EXCLUDED.propose_learnings, updated_at = now()`,
		s.workspaceID, on)
	if err != nil {
		return fmt.Errorf("set the learnings switch: %w", err)
	}
	return nil
}

// PlanReadsEarlierWork returns the switch "Let the plan read repositories of earlier work". It
// is on while the workspace never set it.
func (s *Store) PlanReadsEarlierWork(ctx context.Context) (bool, error) {
	on := true
	err := s.pool.QueryRow(ctx, `SELECT plan_reads_earlier_work FROM settings WHERE workspace_id = $1`, s.workspaceID).Scan(&on)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, fmt.Errorf("read the plan references switch: %w", err)
	}
	return on, nil
}

// SetPlanReadsEarlierWork stores the switch "Let the plan read repositories of earlier work".
func (s *Store) SetPlanReadsEarlierWork(ctx context.Context, on bool) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO settings (workspace_id, plan_reads_earlier_work) VALUES ($1, $2)
		ON CONFLICT (workspace_id) DO UPDATE SET plan_reads_earlier_work = EXCLUDED.plan_reads_earlier_work, updated_at = now()`,
		s.workspaceID, on)
	if err != nil {
		return fmt.Errorf("set the plan references switch: %w", err)
	}
	return nil
}

// SetRepositoryPause switches the pause of one repository.
func (s *Store) SetRepositoryPause(ctx context.Context, repositoryID string, paused bool) error {
	tag, err := s.pool.Exec(ctx, `UPDATE repository SET paused = $3
		WHERE id = $1 AND workspace_id = $2 AND removed_at IS NULL`,
		repositoryID, s.workspaceID, paused)
	if err != nil {
		return fmt.Errorf("set repository pause: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("set repository pause %s: %w", repositoryID, ErrNotFound)
	}
	return nil
}

// SetWorkItemPause switches the pause of one work item. Pausing a parent pauses its open
// slices that run, and marks them. Resuming the parent resumes only the marked ones, so a
// slice the owner paused on its own stays paused. A pause or resume of a slice itself
// removes its mark.
func (s *Store) SetWorkItemPause(ctx context.Context, workItemID string, paused bool) error {
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE work_item SET paused = $3, paused_by_parent = false
			WHERE id = $1 AND workspace_id = $2`, workItemID, s.workspaceID, paused)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		if paused {
			_, err = tx.Exec(ctx, `UPDATE work_item SET paused = true, paused_by_parent = true
				WHERE parent_id = $1 AND workspace_id = $2 AND NOT paused AND phase NOT IN ('done', 'cancelled')`,
				workItemID, s.workspaceID)
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE work_item SET paused = false, paused_by_parent = false
			WHERE parent_id = $1 AND workspace_id = $2 AND paused_by_parent AND phase NOT IN ('done', 'cancelled')`,
			workItemID, s.workspaceID)
		return err
	})
	if err != nil {
		return fmt.Errorf("set work item pause %s: %w", workItemID, err)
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
	rows, err := s.pool.Query(ctx, `SELECT id FROM repository WHERE workspace_id = $1 AND paused AND removed_at IS NULL`, s.workspaceID)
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

// AnswerCard records the owner's answer and applies scheduler.EventOwnerAnswered to the
// work item of the card in one transaction. It locks the work item row first and the card
// second, the order every path uses. A card that is answered gets ErrAlreadyAnswered, a
// withdrawn card ErrCardWithdrawn and a card of an item that is not waiting_owner
// ErrNotWaitingOwner. The answer is stored through the same path as Decide.
func (s *Store) AnswerCard(ctx context.Context, cardID, answer string) (scheduler.Decision, error) {
	e := scheduler.Event{Kind: scheduler.EventOwnerAnswered, Reason: answer}
	var d scheduler.Decision
	var itemID string
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		// The item id never changes, so reading it before the locks is safe.
		if err := tx.QueryRow(ctx, `SELECT work_item_id FROM card WHERE id = $1 AND workspace_id = $2`,
			cardID, s.workspaceID).Scan(&itemID); err != nil {
			return notFound(err)
		}
		var phase string
		if err := tx.QueryRow(ctx, `SELECT phase FROM work_item WHERE id = $1 AND workspace_id = $2 FOR UPDATE`,
			itemID, s.workspaceID).Scan(&phase); err != nil {
			return notFound(err)
		}
		var answeredAt, withdrawnAt *time.Time
		if err := tx.QueryRow(ctx, `SELECT answered_at, withdrawn_at FROM card WHERE id = $1 AND workspace_id = $2 FOR UPDATE`,
			cardID, s.workspaceID).Scan(&answeredAt, &withdrawnAt); err != nil {
			return notFound(err)
		}
		switch {
		case answeredAt != nil:
			return ErrAlreadyAnswered
		case withdrawnAt != nil:
			return ErrCardWithdrawn
		case core.Phase(phase) != core.PhaseWaitingOwner:
			return ErrNotWaitingOwner
		}
		var err error
		d, err = s.applyInTx(ctx, tx, itemID, e)
		return err
	})
	var af *applyFailure
	switch {
	case errors.As(err, &af):
		return scheduler.Decision{}, af.err
	case err != nil:
		return scheduler.Decision{}, fmt.Errorf("answer card %s: %w", cardID, err)
	}
	return d, nil
}
