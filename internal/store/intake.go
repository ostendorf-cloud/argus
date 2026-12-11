package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/intake"
)

var (
	// ErrIntakeDecided means the item is not new any more: the owner decided it, or it was
	// superseded.
	ErrIntakeDecided = errors.New("the intake item is not new")
	// ErrIntakeChanged means the text of the item changed after the owner saw it.
	ErrIntakeChanged = errors.New("the intake item changed since it was shown")
	// ErrIntakeRepository means the repository of the item or the source is not registered
	// any more.
	ErrIntakeRepository = errors.New("the repository of the intake is not registered")
	// ErrIntakeAutoOtherAuthors means a github_issues source would take issues of other
	// authors in the mode auto. Only the mode inbox may take them.
	ErrIntakeAutoOtherAuthors = errors.New("the mode auto cannot take issues of other authors")
)

// otherAuthorsOf reads the switch for other authors from the settings of a source. Settings
// that do not parse count as off, as the poll reads them.
func otherAuthorsOf(settings json.RawMessage) bool {
	var g struct {
		OtherAuthors bool `json:"other_authors"`
	}
	return json.Unmarshal(settings, &g) == nil && g.OtherAuthors
}

// IntakeOrigin is the origin a work item made from the intake item carries. It is unique per
// item, so the guard of the open origin of a repository never refuses a second item.
func IntakeOrigin(itemID string) string { return "intake:" + itemID }

// IntakeSource is a source of incoming work. It never holds the key, only its hint.
type IntakeSource struct {
	ID           string
	Kind         string
	Name         string
	RepositoryID string
	Mode         string
	State        string
	Settings     json.RawMessage
	HasKey       bool
	KeyHint      string
	KeyCreatedAt *time.Time
	CreatedAt    time.Time
	// NewItems is the number of items that wait for the owner.
	NewItems int
	// Skipped is what the polls of the source left out, over all its repositories.
	Skipped IntakeSkips
}

// IntakeSkips is the running count of issues a source left out, with the last reason, its time
// and the link of the last issue. The reason holds no text of an issue.
type IntakeSkips struct {
	Count  int
	Reason string
	At     *time.Time
	Link   string
}

const intakeSourceColumns = `s.id, s.kind, s.name, s.repository_id, s.mode, s.state, s.settings,
	s.key_hash IS NOT NULL, s.key_hint, s.key_created_at, s.created_at,
	(SELECT count(*)::int FROM intake_item i WHERE i.source_id = s.id AND i.state = 'new'),
	COALESCE((SELECT sum(p.skipped_count) FROM intake_poll p WHERE p.source_id = s.id), 0)::int,
	COALESCE((SELECT p.skipped_reason FROM intake_poll p WHERE p.source_id = s.id AND p.skipped_at IS NOT NULL ORDER BY p.skipped_at DESC LIMIT 1), ''),
	(SELECT max(p.skipped_at) FROM intake_poll p WHERE p.source_id = s.id),
	COALESCE((SELECT p.skipped_link FROM intake_poll p WHERE p.source_id = s.id AND p.skipped_at IS NOT NULL ORDER BY p.skipped_at DESC LIMIT 1), '')`

func scanIntakeSource(row pgx.Row) (IntakeSource, error) {
	var x IntakeSource
	err := row.Scan(&x.ID, &x.Kind, &x.Name, &x.RepositoryID, &x.Mode, &x.State, &x.Settings,
		&x.HasKey, &x.KeyHint, &x.KeyCreatedAt, &x.CreatedAt, &x.NewItems,
		&x.Skipped.Count, &x.Skipped.Reason, &x.Skipped.At, &x.Skipped.Link)
	x.CreatedAt = x.CreatedAt.UTC()
	x.KeyCreatedAt = utcPtr(x.KeyCreatedAt)
	x.Skipped.At = utcPtr(x.Skipped.At)
	return x, err
}

// CreateIntakeSource stores a source. An api source gets the key hash and the hint of its first
// key. A name that exists in the workspace gives ErrExists.
func (s *Store) CreateIntakeSource(ctx context.Context, x IntakeSource, keyHash []byte, keyHint string) (IntakeSource, error) {
	if len(x.Settings) == 0 {
		x.Settings = json.RawMessage(`{}`)
	}
	if x.Kind == intake.KindGitHubIssues && x.Mode != intake.ModeInbox && otherAuthorsOf(x.Settings) {
		return IntakeSource{}, ErrIntakeAutoOtherAuthors
	}
	var keyAt any
	if keyHash != nil {
		keyAt = s.now()
	}
	var id string
	err := s.pool.QueryRow(ctx, `INSERT INTO intake_source (workspace_id, kind, name, repository_id, mode, state, settings, key_hash, key_hint, key_created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING id`,
		s.workspaceID, x.Kind, x.Name, x.RepositoryID, x.Mode, x.State, x.Settings, keyHash, keyHint, keyAt).Scan(&id)
	if isConstraint(err, "intake_source_name_idx") {
		return IntakeSource{}, ErrExists
	}
	if err != nil {
		return IntakeSource{}, fmt.Errorf("create intake source: %w", err)
	}
	return s.GetIntakeSource(ctx, id)
}

// GetIntakeSource returns one source of the workspace.
func (s *Store) GetIntakeSource(ctx context.Context, id string) (IntakeSource, error) {
	x, err := scanIntakeSource(s.pool.QueryRow(ctx, `SELECT `+intakeSourceColumns+` FROM intake_source s
		WHERE s.id = $1 AND s.workspace_id = $2`, id, s.workspaceID))
	if err != nil {
		return IntakeSource{}, fmt.Errorf("get intake source %s: %w", id, notFound(err))
	}
	return x, nil
}

// ListIntakeSources returns the sources of the workspace, oldest first.
func (s *Store) ListIntakeSources(ctx context.Context) ([]IntakeSource, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+intakeSourceColumns+` FROM intake_source s
		WHERE s.workspace_id = $1 ORDER BY s.created_at, s.id`, s.workspaceID)
	out, err := collect(rows, err, scanIntakeSource)
	if err != nil {
		return nil, fmt.Errorf("list intake sources: %w", err)
	}
	return out, nil
}

// IntakeSourcePatch holds the fields of a source the owner may change. A nil field stays.
type IntakeSourcePatch struct {
	Name         *string
	RepositoryID *string
	Mode         *string
	State        *string
	Settings     json.RawMessage
}

// UpdateIntakeSource changes the fields of the patch.
func (s *Store) UpdateIntakeSource(ctx context.Context, id string, p IntakeSourcePatch) (IntakeSource, error) {
	var settings any
	if len(p.Settings) > 0 {
		settings = []byte(p.Settings)
	}
	// The mode and the settings that would stand after the change must not take other authors
	// in any mode but inbox. The route checks this too.
	if p.Mode != nil || len(p.Settings) > 0 {
		cur, err := s.GetIntakeSource(ctx, id)
		if err != nil {
			return IntakeSource{}, err
		}
		mode, raw := cur.Mode, cur.Settings
		if p.Mode != nil {
			mode = *p.Mode
		}
		if len(p.Settings) > 0 {
			raw = p.Settings
		}
		if cur.Kind == intake.KindGitHubIssues && mode != intake.ModeInbox && otherAuthorsOf(raw) {
			return IntakeSource{}, ErrIntakeAutoOtherAuthors
		}
	}
	tag, err := s.pool.Exec(ctx, `UPDATE intake_source SET name = COALESCE($3, name), repository_id = COALESCE($4, repository_id),
		mode = COALESCE($5, mode), state = COALESCE($6, state), settings = COALESCE($7::jsonb, settings)
		WHERE id = $1 AND workspace_id = $2`, id, s.workspaceID, p.Name, p.RepositoryID, p.Mode, p.State, settings)
	if isConstraint(err, "intake_source_name_idx") {
		return IntakeSource{}, ErrExists
	}
	if err != nil {
		return IntakeSource{}, fmt.Errorf("update intake source %s: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return IntakeSource{}, fmt.Errorf("update intake source %s: %w", id, ErrNotFound)
	}
	// New settings, such as another label, change what the poll takes. It reads again from the start.
	if settings != nil {
		// The count of skipped issues stays: the owner has not seen them away yet.
		if _, err := s.pool.Exec(ctx, `UPDATE intake_poll SET cursor = NULL, polled_at = NULL, retry_issue = 0, retry_count = 0
			WHERE source_id = $1`, id); err != nil {
			return IntakeSource{}, fmt.Errorf("reset the poll of intake source %s: %w", id, err)
		}
	}
	return s.GetIntakeSource(ctx, id)
}

// DeleteIntakeSource removes a source with its items and its poll state. Work items made from
// its items stay.
func (s *Store) DeleteIntakeSource(ctx context.Context, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM intake_source WHERE id = $1 AND workspace_id = $2`, id, s.workspaceID)
	if err != nil {
		return fmt.Errorf("delete intake source %s: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("delete intake source %s: %w", id, ErrNotFound)
	}
	return nil
}

// SetIntakeKey replaces the key of an api source. A nil hash revokes the key.
func (s *Store) SetIntakeKey(ctx context.Context, id string, hash []byte, hint string) (IntakeSource, error) {
	var at any
	if hash != nil {
		at = s.now()
	}
	tag, err := s.pool.Exec(ctx, `UPDATE intake_source SET key_hash = $3, key_hint = $4, key_created_at = $5
		WHERE id = $1 AND workspace_id = $2 AND kind = 'api'`, id, s.workspaceID, hash, hint, at)
	if err != nil {
		return IntakeSource{}, fmt.Errorf("set key of intake source %s: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return IntakeSource{}, fmt.Errorf("set key of intake source %s: %w", id, ErrNotFound)
	}
	return s.GetIntakeSource(ctx, id)
}

// IntakeRoute is what the route of an api source needs before it knows the workspace.
type IntakeRoute struct {
	WorkspaceID string
	Kind        string
	// KeyHash is nil for a source without a key.
	KeyHash []byte
}

// IntakeRouteByID finds a source by its id across the workspaces: the URL carries nothing else.
// The caller checks the key before it reads anything of the workspace.
func (d *DB) IntakeRouteByID(ctx context.Context, id string) (IntakeRoute, error) {
	var r IntakeRoute
	err := d.pool.QueryRow(ctx, `SELECT workspace_id, kind, key_hash FROM intake_source WHERE id = $1`, id).
		Scan(&r.WorkspaceID, &r.Kind, &r.KeyHash)
	if err != nil {
		return IntakeRoute{}, fmt.Errorf("find intake source %s: %w", id, notFound(err))
	}
	return r, nil
}

// IntakeItem is one piece of incoming work.
type IntakeItem struct {
	ID             string
	SourceID       string
	SourceName     string
	SourceKind     string
	RepositoryID   string
	RepositoryName string
	ExternalID     string
	Title          string
	Body           string
	Link           string
	State          string
	WorkItemID     string
	ReceivedAt     time.Time
	DecidedAt      *time.Time
	IgnoredCount   int
	// Version counts the changes of the text. An accept names the version the owner saw.
	Version int
}

const intakeItemColumns = `i.id, i.source_id, s.name, s.kind, i.repository_id, COALESCE(r.name, ''), i.external_id, i.title, i.body, i.link,
	i.state, i.work_item_id, i.received_at, i.decided_at, i.ignored_count, i.version`

const intakeItemFrom = ` FROM intake_item i
	JOIN intake_source s ON s.id = i.source_id
	LEFT JOIN repository r ON r.id = i.repository_id AND r.workspace_id = i.workspace_id`

func scanIntakeItem(row pgx.Row) (IntakeItem, error) {
	var x IntakeItem
	err := row.Scan(&x.ID, &x.SourceID, &x.SourceName, &x.SourceKind, &x.RepositoryID, &x.RepositoryName, &x.ExternalID,
		&x.Title, &x.Body, &x.Link, &x.State, &x.WorkItemID, &x.ReceivedAt, &x.DecidedAt, &x.IgnoredCount, &x.Version)
	x.ReceivedAt = x.ReceivedAt.UTC()
	x.DecidedAt = utcPtr(x.DecidedAt)
	return x, err
}

// GetIntakeItem returns one item of the workspace.
func (s *Store) GetIntakeItem(ctx context.Context, id string) (IntakeItem, error) {
	x, err := scanIntakeItem(s.pool.QueryRow(ctx, `SELECT `+intakeItemColumns+intakeItemFrom+`
		WHERE i.id = $1 AND i.workspace_id = $2`, id, s.workspaceID))
	if err != nil {
		return IntakeItem{}, fmt.Errorf("get intake item %s: %w", id, notFound(err))
	}
	return x, nil
}

// ListIntakeItems returns the items that wait for the owner, oldest first, or with all the
// newest 200 of every state.
func (s *Store) ListIntakeItems(ctx context.Context, all bool) ([]IntakeItem, error) {
	q := `SELECT ` + intakeItemColumns + intakeItemFrom + ` WHERE i.workspace_id = $1 AND i.state = 'new' ORDER BY i.received_at, i.id`
	if all {
		q = `SELECT ` + intakeItemColumns + intakeItemFrom + ` WHERE i.workspace_id = $1 ORDER BY i.received_at DESC, i.id LIMIT 200`
	}
	rows, err := s.pool.Query(ctx, q, s.workspaceID)
	out, err := collect(rows, err, scanIntakeItem)
	if err != nil {
		return nil, fmt.Errorf("list intake items: %w", err)
	}
	return out, nil
}

// CountNewIntakeItems returns how many items wait for the owner, over all sources.
func (s *Store) CountNewIntakeItems(ctx context.Context) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(*)::int FROM intake_item WHERE workspace_id = $1 AND state = 'new'`, s.workspaceID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count intake items: %w", err)
	}
	return n, nil
}

// IntakeItemOfWorkItem returns the item a work item was made from. A work item of another
// origin gets ErrNotFound.
func (s *Store) IntakeItemOfWorkItem(ctx context.Context, workItemID string) (IntakeItem, error) {
	x, err := scanIntakeItem(s.pool.QueryRow(ctx, `SELECT `+intakeItemColumns+intakeItemFrom+`
		WHERE i.work_item_id = $1 AND i.workspace_id = $2`, workItemID, s.workspaceID))
	if err != nil {
		return IntakeItem{}, fmt.Errorf("get intake item of work item %s: %w", workItemID, notFound(err))
	}
	return x, nil
}

// ReceiveIntake stores one incoming item of a source and says what it did. The same external id
// never makes a second item. A new item takes the new title and body. A decided item changes
// nothing and counts the update as ignored. With revive, a superseded item that qualifies again
// is new again: the GitHub issue got its label back. A source that holds the maximum of new
// items refuses an unknown item. The source row is locked, so two calls of a source never
// both pass the cap.
func (s *Store) ReceiveIntake(ctx context.Context, sourceID, repositoryID string, in intake.Incoming, revive bool) (intake.Outcome, IntakeItem, error) {
	var outcome intake.Outcome
	var itemID string
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var locked string
		if err := tx.QueryRow(ctx, `SELECT id FROM intake_source WHERE id = $1 AND workspace_id = $2 FOR UPDATE`,
			sourceID, s.workspaceID).Scan(&locked); err != nil {
			return notFound(err)
		}
		var state, title, body, link string
		err := tx.QueryRow(ctx, `SELECT id, state, title, body, link FROM intake_item
			WHERE source_id = $1 AND external_id = $2 FOR UPDATE`, sourceID, in.ExternalID).Scan(&itemID, &state, &title, &body, &link)
		switch {
		case err == nil:
			return s.updateKnownIntake(ctx, tx, itemID, state, title, body, link, in, revive, &outcome)
		case !errors.Is(err, pgx.ErrNoRows):
			return err
		}
		var waiting int
		if err := tx.QueryRow(ctx, `SELECT count(*)::int FROM intake_item WHERE source_id = $1 AND state = 'new'`, sourceID).Scan(&waiting); err != nil {
			return err
		}
		if waiting >= intake.MaxNewItems {
			outcome = intake.Refused
			return nil
		}
		outcome = intake.Created
		return tx.QueryRow(ctx, `INSERT INTO intake_item (workspace_id, source_id, repository_id, external_id, title, body, link, received_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING id`,
			s.workspaceID, sourceID, repositoryID, in.ExternalID, in.Title, in.Body, in.Link, s.now()).Scan(&itemID)
	})
	if err != nil {
		return "", IntakeItem{}, fmt.Errorf("receive intake item: %w", err)
	}
	if outcome == intake.Refused {
		return outcome, IntakeItem{}, nil
	}
	item, err := s.GetIntakeItem(ctx, itemID)
	return outcome, item, err
}

// updateKnownIntake applies an update to the item that exists.
func (s *Store) updateKnownIntake(ctx context.Context, tx pgx.Tx, id, state, title, body, link string, in intake.Incoming, revive bool, outcome *intake.Outcome) error {
	switch {
	case state == intake.ItemNew || (state == intake.ItemSuperseded && revive):
		if state == intake.ItemNew && title == in.Title && body == in.Body && link == in.Link {
			*outcome = intake.Unchanged
			return nil
		}
		*outcome = intake.Updated
		if state == intake.ItemSuperseded {
			*outcome = intake.Revived
		}
		_, err := tx.Exec(ctx, `UPDATE intake_item SET title = $2, body = $3, link = $4, state = 'new', decided_at = NULL,
			version = version + 1 WHERE id = $1`, id, in.Title, in.Body, in.Link)
		return err
	default:
		*outcome = intake.Ignored
		_, err := tx.Exec(ctx, `UPDATE intake_item SET ignored_at = $2, ignored_count = ignored_count + 1 WHERE id = $1`, id, s.now())
		return err
	}
}

// SupersedeIntake marks the new item of a source with the external id as superseded, because
// the outside item stopped qualifying. It reports whether an item changed. A decided item stays.
func (s *Store) SupersedeIntake(ctx context.Context, sourceID, externalID string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE intake_item SET state = 'superseded', decided_at = $4
		WHERE workspace_id = $1 AND source_id = $2 AND external_id = $3 AND state = 'new'`,
		s.workspaceID, sourceID, externalID, s.now())
	if err != nil {
		return false, fmt.Errorf("supersede intake item: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// RejectIntakeItem marks a new item as rejected.
func (s *Store) RejectIntakeItem(ctx context.Context, id string) (IntakeItem, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE intake_item SET state = 'rejected', decided_at = $3
		WHERE id = $1 AND workspace_id = $2 AND state = 'new'`, id, s.workspaceID, s.now())
	if err != nil {
		return IntakeItem{}, fmt.Errorf("reject intake item %s: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		if _, err := s.GetIntakeItem(ctx, id); err != nil {
			return IntakeItem{}, err
		}
		return IntakeItem{}, ErrIntakeDecided
	}
	return s.GetIntakeItem(ctx, id)
}

// AcceptIntakeItem turns a new item into a work item in one transaction: an idea for the plan
// step, with the text of the item as its body and the origin that links back. A second accept
// of the same item finds it decided and fails with ErrIntakeDecided, so one item never makes
// two work items.
func (s *Store) AcceptIntakeItem(ctx context.Context, id string, priority core.Priority, version int) (WorkItemInfo, IntakeItem, error) {
	var workItemID string
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var state, repoID, title, body string
		var current int
		if err := tx.QueryRow(ctx, `SELECT state, repository_id, title, body, version FROM intake_item
			WHERE id = $1 AND workspace_id = $2 FOR UPDATE`, id, s.workspaceID).Scan(&state, &repoID, &title, &body, &current); err != nil {
			return notFound(err)
		}
		if state != intake.ItemNew {
			return ErrIntakeDecided
		}
		// The owner accepts the text they saw. A newer text needs a new look.
		if version != 0 && version != current {
			return ErrIntakeChanged
		}
		var live string
		if err := tx.QueryRow(ctx, `SELECT id FROM repository WHERE id = $1 AND workspace_id = $2 AND removed_at IS NULL FOR SHARE`,
			repoID, s.workspaceID).Scan(&live); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrIntakeRepository
			}
			return err
		}
		created, err := s.createWorkItem(ctx, tx, core.WorkItem{RepositoryID: repoID, Title: title, Priority: priority,
			Phase: core.PhaseReady, Next: core.StepPlan, PlannedPaths: []string{}})
		if err != nil {
			return err
		}
		workItemID = created.ID
		if _, err := tx.Exec(ctx, `UPDATE work_item SET body = $2, origin = $3 WHERE id = $1 AND workspace_id = $4`,
			workItemID, body, IntakeOrigin(id), s.workspaceID); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE intake_item SET state = 'accepted', work_item_id = $2, decided_at = $3 WHERE id = $1`,
			id, workItemID, s.now())
		return err
	})
	if err != nil {
		if errors.Is(err, ErrIntakeDecided) || errors.Is(err, ErrIntakeChanged) || errors.Is(err, ErrIntakeRepository) || errors.Is(err, ErrNotFound) {
			return WorkItemInfo{}, IntakeItem{}, err
		}
		return WorkItemInfo{}, IntakeItem{}, fmt.Errorf("accept intake item %s: %w", id, err)
	}
	work, err := s.GetWorkItemInfo(ctx, workItemID)
	if err != nil {
		return WorkItemInfo{}, IntakeItem{}, err
	}
	item, err := s.GetIntakeItem(ctx, id)
	return work, item, err
}

// ---- the poll -----------------------------------------------------------------------

// IntakePoll is where the poll of one source stands in one repository.
type IntakePoll struct {
	// Cursor is the time of the last change the poll read. Nil before the first poll.
	Cursor   *time.Time
	PolledAt *time.Time
	// RetryIssue is the number of an issue the store failed on, RetryCount in how many passes in
	// a row. After three passes the issue is skipped.
	RetryIssue int
	RetryCount int
}

// GetIntakePoll returns the poll state, empty for a pair that was never polled.
func (s *Store) GetIntakePoll(ctx context.Context, sourceID, repositoryID string) (IntakePoll, error) {
	var p IntakePoll
	err := s.pool.QueryRow(ctx, `SELECT p.cursor, p.polled_at, p.retry_issue, p.retry_count FROM intake_poll p
		JOIN intake_source s ON s.id = p.source_id
		WHERE p.source_id = $1 AND p.repository_id = $2 AND s.workspace_id = $3`, sourceID, repositoryID, s.workspaceID).
		Scan(&p.Cursor, &p.PolledAt, &p.RetryIssue, &p.RetryCount)
	if errors.Is(err, pgx.ErrNoRows) {
		return IntakePoll{}, nil
	}
	if err != nil {
		return IntakePoll{}, fmt.Errorf("get intake poll: %w", err)
	}
	p.Cursor, p.PolledAt = utcPtr(p.Cursor), utcPtr(p.PolledAt)
	return p, nil
}

// SetIntakePoll stores the poll state of a source in a repository.
func (s *Store) SetIntakePoll(ctx context.Context, sourceID, repositoryID string, p IntakePoll) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO intake_poll (source_id, repository_id, cursor, polled_at, retry_issue, retry_count)
		SELECT id, $2, $3, $4, $6, $7 FROM intake_source WHERE id = $1 AND workspace_id = $5
		ON CONFLICT (source_id, repository_id) DO UPDATE SET cursor = EXCLUDED.cursor, polled_at = EXCLUDED.polled_at,
			retry_issue = EXCLUDED.retry_issue, retry_count = EXCLUDED.retry_count`,
		sourceID, repositoryID, p.Cursor, p.PolledAt, s.workspaceID, p.RetryIssue, p.RetryCount)
	if err != nil {
		return fmt.Errorf("set intake poll: %w", err)
	}
	return nil
}

// AddIntakeSkip adds issues the poll left out to the running count of the source in the
// repository, with the reason, the time and the link of the last one. The reason holds no text
// of an issue.
func (s *Store) AddIntakeSkip(ctx context.Context, sourceID, repositoryID string, n int, reason, link string, at time.Time) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO intake_poll (source_id, repository_id, skipped_count, skipped_reason, skipped_at, skipped_link)
		SELECT id, $2, $3, $4, $5, $6 FROM intake_source WHERE id = $1 AND workspace_id = $7
		ON CONFLICT (source_id, repository_id) DO UPDATE SET skipped_count = intake_poll.skipped_count + EXCLUDED.skipped_count,
			skipped_reason = EXCLUDED.skipped_reason, skipped_at = EXCLUDED.skipped_at, skipped_link = EXCLUDED.skipped_link`,
		sourceID, repositoryID, n, reason, at, link, s.workspaceID)
	if err != nil {
		return fmt.Errorf("add intake skip: %w", err)
	}
	return nil
}

// IntakeToCheck returns up to limit new items of active github_issues sources whose issue was
// not checked since the time before, the least recently checked first.
func (s *Store) IntakeToCheck(ctx context.Context, before time.Time, limit int) ([]IntakeItem, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+intakeItemColumns+intakeItemFrom+`
		WHERE i.workspace_id = $1 AND i.state = 'new' AND s.kind = 'github_issues' AND s.state = 'active'
			AND (i.checked_at IS NULL OR i.checked_at < $2)
		ORDER BY i.checked_at NULLS FIRST, i.received_at, i.id LIMIT $3`, s.workspaceID, before, limit)
	out, err := collect(rows, err, scanIntakeItem)
	if err != nil {
		return nil, fmt.Errorf("list intake items to check: %w", err)
	}
	return out, nil
}

// TouchIntakeChecked notes that the issue of an item was checked.
func (s *Store) TouchIntakeChecked(ctx context.Context, id string, at time.Time) error {
	_, err := s.pool.Exec(ctx, `UPDATE intake_item SET checked_at = $3 WHERE id = $1 AND workspace_id = $2`, id, s.workspaceID, at)
	if err != nil {
		return fmt.Errorf("note intake check: %w", err)
	}
	return nil
}

// WebhookIssuesEvent reports whether the hook of the repository sends issue events.
func (s *Store) WebhookIssuesEvent(ctx context.Context, repositoryID string) (bool, error) {
	var on bool
	err := s.pool.QueryRow(ctx, `SELECT issues_event FROM repository_webhook WHERE repository_id = $1 AND workspace_id = $2
		AND github_hook_id IS NOT NULL AND state = 'verified'`, repositoryID, s.workspaceID).Scan(&on)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read issues event of webhook: %w", err)
	}
	return on, nil
}
