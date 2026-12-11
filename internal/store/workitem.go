package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/knowledge"
	"github.com/ostendorf-cloud/argus/internal/scheduler"
)

const workItemColumns = `id, workspace_id, repository_id, title, priority, phase, next_step,
	planned_paths, rework_rounds, attempts, ci_reruns, ci_unavailable, ready, head_sha, approved_sha,
	card_reason, paused, created_at, started_at,
	max_changed_lines, max_context_tokens, max_rework_rounds, max_attempts, max_ci_reruns,
	COALESCE(parent_id, ''), plan_rounds, max_plan_rounds, stage_id, pipeline, refinement, refining,
	(SELECT COALESCE(array_agg(d.depends_on_id ORDER BY d.depends_on_id), '{}') FROM work_item_dependency d
		JOIN work_item x ON x.id = d.depends_on_id
		WHERE d.work_item_id = work_item.id AND d.workspace_id = work_item.workspace_id AND x.phase <> 'done')`

// workItemScan holds the scan targets of workItemColumns that need a conversion.
type workItemScan struct {
	w                       core.WorkItem
	priority                int
	phase, next, cardReason string
	pipeline                []byte
	refinement              []byte
}

// dest returns the scan targets in the order of workItemColumns.
func (x *workItemScan) dest() []any {
	w := &x.w
	return []any{&w.ID, &w.WorkspaceID, &w.RepositoryID, &w.Title, &x.priority, &x.phase, &x.next,
		&w.PlannedPaths, &w.ReworkRounds, &w.Attempts, &w.CIReruns, &w.CIUnavailable, &w.Ready,
		&w.HeadSHA, &w.ApprovedSHA, &x.cardReason, &w.Paused, &w.CreatedAt, &w.StartedAt,
		&w.Limits.MaxChangedLines, &w.Limits.MaxContextTokens, &w.Limits.MaxReworkRounds,
		&w.Limits.MaxAttempts, &w.Limits.MaxCIReruns,
		&w.ParentID, &w.PlanRounds, &w.Limits.MaxPlanRounds, &w.StageID, &x.pipeline, &x.refinement, &w.Refining, &w.WaitsFor}
}

// item returns the scanned work item.
func (x *workItemScan) item() core.WorkItem {
	w := x.w
	w.Priority = core.Priority(x.priority)
	w.Phase = core.Phase(x.phase)
	w.Next = core.StepType(x.next)
	w.CardReason = core.CardReason(x.cardReason)
	w.CreatedAt = w.CreatedAt.UTC()
	w.StartedAt = utcPtr(w.StartedAt)
	// The own steps come from the stored definition, checked again. A definition that does not
	// pass stops the item with a problem and never runs with fewer steps than it names.
	// The steps of the refinement pipeline come first, they run before the plan gate.
	for _, raw := range [][]byte{x.refinement, x.pipeline} {
		if len(raw) == 0 {
			continue
		}
		if p, err := knowledge.DecodePipeline(raw); err != nil {
			w.PipelineProblem = err.Error()
		} else {
			w.Own = append(w.Own, knowledge.OwnStages(p)...)
		}
	}
	return w
}

func scanWorkItem(row pgx.Row) (core.WorkItem, error) {
	var x workItemScan
	err := row.Scan(x.dest()...)
	return x.item(), err
}

// utcPtr returns a copy of t in UTC, or nil.
func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

// querier is the part of a pool and of a transaction that reads one row.
type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// CreateWorkItem inserts w and returns it with the id and creation time the database set.
// The workspace is always the one of the Store. A zero Limits value gets core.DefaultLimits.
func (s *Store) CreateWorkItem(ctx context.Context, w core.WorkItem) (core.WorkItem, error) {
	return s.createWorkItem(ctx, s.pool, w)
}

func (s *Store) createWorkItem(ctx context.Context, q querier, w core.WorkItem) (core.WorkItem, error) {
	if w.Limits == (core.Limits{}) {
		w.Limits = core.DefaultLimits()
	}
	var parent any
	if w.ParentID != "" {
		parent = w.ParentID
	}
	if w.Phase == "" {
		w.Phase = core.PhaseReady
	}
	if w.Next == "" {
		w.Next = core.StepImplement
	}
	paths := w.PlannedPaths
	if paths == nil {
		paths = []string{}
	}
	// An empty id and a zero creation time let the database choose them.
	var id, created any
	if w.ID != "" {
		id = w.ID
	}
	if !w.CreatedAt.IsZero() {
		created = w.CreatedAt
	}
	row := q.QueryRow(ctx, `
		INSERT INTO work_item (id, workspace_id, repository_id, title, priority, phase, next_step,
			planned_paths, rework_rounds, attempts, ci_reruns, ci_unavailable, ready, head_sha, approved_sha,
			card_reason, paused, created_at, started_at,
			max_changed_lines, max_context_tokens, max_rework_rounds, max_attempts, max_ci_reruns,
			parent_id, plan_rounds, max_plan_rounds)
		VALUES (COALESCE($1, gen_random_uuid()::text), $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12,
			$13, $14, $15, $16, $17, COALESCE($18, now()), $19, $20, $21, $22, $23, $24, $25, $26, $27)
		RETURNING `+workItemColumns,
		id, s.workspaceID, w.RepositoryID, w.Title, int(w.Priority), string(w.Phase), string(w.Next),
		paths, w.ReworkRounds, w.Attempts, w.CIReruns, w.CIUnavailable, w.Ready, w.HeadSHA, w.ApprovedSHA,
		string(w.CardReason), w.Paused, created, w.StartedAt,
		w.Limits.MaxChangedLines, w.Limits.MaxContextTokens, w.Limits.MaxReworkRounds,
		w.Limits.MaxAttempts, w.Limits.MaxCIReruns, parent, w.PlanRounds, w.Limits.MaxPlanRounds)
	out, err := scanWorkItem(row)
	if err != nil {
		return core.WorkItem{}, fmt.Errorf("create work item: %w", err)
	}
	return out, nil
}

// GetWorkItem loads one work item.
func (s *Store) GetWorkItem(ctx context.Context, id string) (core.WorkItem, error) {
	w, err := scanWorkItem(s.pool.QueryRow(ctx,
		`SELECT `+workItemColumns+` FROM work_item WHERE id = $1 AND workspace_id = $2 AND deleted_at IS NULL`, id, s.workspaceID))
	if err != nil {
		return core.WorkItem{}, fmt.Errorf("get work item %s: %w", id, notFound(err))
	}
	return w, nil
}

// ListOpenWorkItems returns every work item that is not done or cancelled, oldest first.
func (s *Store) ListOpenWorkItems(ctx context.Context) ([]core.WorkItem, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+workItemColumns+` FROM work_item
		WHERE workspace_id = $1 AND phase NOT IN ('done', 'cancelled')
		ORDER BY created_at, id`, s.workspaceID)
	if err != nil {
		return nil, fmt.Errorf("list open work items: %w", err)
	}
	defer rows.Close()
	var out []core.WorkItem
	for rows.Next() {
		w, err := scanWorkItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// Decide feeds event e to the scheduler for one work item in a single transaction.
// It locks the row, loads the current state, runs scheduler.Apply on it, writes the item,
// appends to the audit log and opens a card for every ActionOpenCard. Every change made
// while the row was locked elsewhere, such as a pause, is therefore part of the input.
// An error from Apply rolls everything back and is returned unchanged.
// The audit rows carry the SHA of the event and of each action. The event time is the
// audit time, a zero time means now. The other actions are logged and left to the caller.
//
// When the new phase is not waiting_owner, every open card of the item is closed in the
// same transaction. EventOwnerAnswered stores e.Reason as the answer and writes the decision.
// Any other event, such as a cancel, withdraws the card.
func (s *Store) Decide(ctx context.Context, id string, e scheduler.Event) (scheduler.Decision, error) {
	var d scheduler.Decision
	err := s.inTx(ctx, func(tx pgx.Tx) (err error) {
		d, err = s.applyInTx(ctx, tx, id, e)
		return err
	})
	return s.decideResult(d, err, e, id)
}

// decideResult unwraps an Apply failure and wraps every other error with context.
func (s *Store) decideResult(d scheduler.Decision, err error, e scheduler.Event, id string) (scheduler.Decision, error) {
	var af *applyFailure
	if errors.As(err, &af) {
		return scheduler.Decision{}, af.err
	}
	if err != nil {
		return scheduler.Decision{}, fmt.Errorf("decide %s for %s: %w", e.Kind, id, err)
	}
	return d, nil
}

// applyFailure marks an error of scheduler.Apply, which Decide returns unchanged.
type applyFailure struct{ err error }

func (a *applyFailure) Error() string { return a.err.Error() }
func (a *applyFailure) Unwrap() error { return a.err }

// applyInTx locks the work item row, runs Apply on the locked state and saves the result.
// Every code path locks the work item before any card.
func (s *Store) applyInTx(ctx context.Context, tx pgx.Tx, id string, e scheduler.Event) (scheduler.Decision, error) {
	w, err := scanWorkItem(tx.QueryRow(ctx, `SELECT `+workItemColumns+`
		FROM work_item WHERE id = $1 AND workspace_id = $2 FOR UPDATE`, id, s.workspaceID))
	if err != nil {
		return scheduler.Decision{}, notFound(err)
	}
	// The scheduler reads the policy of the repository as it is now.
	policy, err := s.policyOf(ctx, tx, w.RepositoryID)
	if err != nil {
		return scheduler.Decision{}, err
	}
	w.Handoff = policy.Handoff()
	// A check of the plan ends with the plan gate, which shows the plan of the round: the
	// scheduler needs its summary and its size, and no caller of an event knows them.
	stage, checking := w.PlanStage()
	if checking && e.Slices == 0 {
		err := tx.QueryRow(ctx, `SELECT summary, jsonb_array_length(slices) FROM plan
			WHERE work_item_id = $1 AND workspace_id = $2 AND round = $3`, id, s.workspaceID, w.PlanRounds).Scan(&e.PlanSummary, &e.Slices)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return scheduler.Decision{}, err
		}
	}
	d, err := scheduler.Apply(w, e)
	if err != nil {
		return scheduler.Decision{}, &applyFailure{err}
	}
	d.Item.Handoff = core.Handoff{}
	if err := s.saveDecision(ctx, tx, e, d); err != nil {
		return d, err
	}
	// The findings of a check sent the plan back: the round is closed as sent back, so the next
	// plan session reads the plan and the findings like it reads a comment of the owner.
	if checking && d.Item.Next == core.StepPlan && d.Item.Phase == core.PhaseReady {
		if err := s.sendPlanBack(ctx, tx, id, w.PlanRounds, stage.ID, e.Reason); err != nil {
			return d, err
		}
	}
	return d, nil
}

func (s *Store) saveDecision(ctx context.Context, tx pgx.Tx, e scheduler.Event, d scheduler.Decision) error {
	w := d.Item
	paths := w.PlannedPaths
	if paths == nil {
		paths = []string{}
	}
	if _, err := tx.Exec(ctx, `UPDATE work_item SET
				title = $2, priority = $3, phase = $4, next_step = $5, planned_paths = $6,
				rework_rounds = $7, attempts = $8, ci_reruns = $9, paused = $10,
				started_at = COALESCE($11, started_at),
				max_changed_lines = $12, max_context_tokens = $13, max_rework_rounds = $14,
				max_attempts = $15, max_ci_reruns = $16,
				ci_unavailable = $17, ready = $18, head_sha = $19, approved_sha = $20, card_reason = $21,
				plan_rounds = $22, max_plan_rounds = $23, stage_id = $25, refining = $26
			WHERE id = $1 AND workspace_id = $24`,
		w.ID, w.Title, int(w.Priority), string(w.Phase), string(w.Next), paths,
		w.ReworkRounds, w.Attempts, w.CIReruns, w.Paused, w.StartedAt,
		w.Limits.MaxChangedLines, w.Limits.MaxContextTokens, w.Limits.MaxReworkRounds,
		w.Limits.MaxAttempts, w.Limits.MaxCIReruns,
		w.CIUnavailable, w.Ready, w.HeadSHA, w.ApprovedSHA, string(w.CardReason),
		w.PlanRounds, w.Limits.MaxPlanRounds, s.workspaceID, w.StageID, w.Refining); err != nil {
		return err
	}
	var at any
	if !e.Time.IsZero() {
		at = e.Time
	}
	if err := appendAudit(ctx, tx, s.workspaceID, w.ID, string(e.Kind), e.SHA, d.Reason, d.Msg, at); err != nil {
		return err
	}
	if w.Phase != core.PhaseWaitingOwner {
		if err := closeCards(ctx, tx, s.workspaceID, w, e, at); err != nil {
			return err
		}
	}
	// A cancelled work item never adds its files.
	if w.Phase == core.PhaseCancelled {
		if err := s.dropFiles(ctx, tx, w.ID); err != nil {
			return err
		}
	}
	for _, a := range d.Actions {
		if a.Kind != scheduler.ActionOpenCard {
			if err := appendAudit(ctx, tx, s.workspaceID, w.ID, "action:"+string(a.Kind), a.SHA, a.Reason, a.Msg, at); err != nil {
				return err
			}
			continue
		}
		options, err := json.Marshal(cardOptions(a.Options))
		if err != nil {
			return err
		}
		enc, err := encodeMsg(a.Msg)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO card (workspace_id, work_item_id, reason, question, options, recommend, msg)
				VALUES ($1, $2, $3, $4, $5::jsonb, $6, $7::jsonb)`,
			s.workspaceID, w.ID, string(w.CardReason), a.Reason, string(options), a.Recommend, enc); err != nil {
			if isConstraint(err, "card_one_open_per_work_item") {
				return ErrCardOpen
			}
			return err
		}
	}
	return nil
}

// cardOptions is the stored form of the options of a card. A card without options stores [].
func cardOptions(in []core.CardOption) []CardOption {
	out := make([]CardOption, 0, len(in))
	for _, o := range in {
		out = append(out, CardOption{Key: o.Key, Label: o.Label})
	}
	return out
}

// answersCard reports whether an event is a decision of the owner on the open card. A plan
// gate is answered by approving or sending the plan back.
func answersCard(k scheduler.EventKind) bool {
	return k == scheduler.EventOwnerAnswered || k == scheduler.EventPlanApproved || k == scheduler.EventPlanRejected
}

// closeCards closes every open card of a work item that left waiting_owner. The caller holds
// the work item lock. An owner answer, an approved plan or a plan sent back stores e.Reason
// as the answer and writes the decision, every other event withdraws the card. A nil at
// means the database time.
func closeCards(ctx context.Context, tx pgx.Tx, workspaceID string, w core.WorkItem, e scheduler.Event, at any) error {
	rows, err := tx.Query(ctx, `SELECT id, question, options FROM card
		WHERE work_item_id = $1 AND workspace_id = $2 AND answered_at IS NULL AND withdrawn_at IS NULL
		ORDER BY opened_at, id FOR UPDATE`, w.ID, workspaceID)
	if err != nil {
		return err
	}
	type openCard struct {
		id, question string
		options      []CardOption
	}
	var open []openCard
	for rows.Next() {
		var c openCard
		if err := rows.Scan(&c.id, &c.question, &c.options); err != nil {
			rows.Close()
			return err
		}
		open = append(open, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, c := range open {
		if !answersCard(e.Kind) {
			if _, err := tx.Exec(ctx, `UPDATE card SET withdrawn_at = COALESCE($2, now())
				WHERE id = $1 AND workspace_id = $3`, c.id, at, workspaceID); err != nil {
				return err
			}
			continue
		}
		if _, err := tx.Exec(ctx, `UPDATE card SET answer = $2, answered_at = COALESCE($3, now())
				WHERE id = $1 AND workspace_id = $4`,
			c.id, e.Reason, at, workspaceID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO decision (workspace_id, repository_id, work_item_id, card_id,
				question, answer, kind, decided_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, COALESCE($8, now()))`,
			workspaceID, w.RepositoryID, w.ID, c.id, c.question, e.Reason, decisionKind(e, c.options), at); err != nil {
			return err
		}
	}
	return nil
}

// appendAudit writes one audit row. A nil at lets the database set the time.
// m is the reason as a message for the web app, empty for raw text.
func appendAudit(ctx context.Context, tx pgx.Tx, workspaceID, workItemID, event, sha, reason string, m core.Msg, at any) error {
	enc, err := encodeMsg(m)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO audit_log (workspace_id, work_item_id, event, sha, reason, msg, at)
		VALUES ($1, $2, $3, $4, $5, $6::jsonb, COALESCE($7, now()))`, workspaceID, workItemID, event, sha, reason, enc, at)
	return err
}

// encodeMsg returns the JSON of a message for a jsonb column, or nil for no message.
func encodeMsg(m core.Msg) (any, error) {
	if m.IsZero() {
		return nil, nil
	}
	b, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("encode message %q: %w", m.Key, err)
	}
	return string(b), nil
}

// decodeMsg returns the message stored in a jsonb column, nil when the column is empty or
// holds no key.
func decodeMsg(raw []byte) *core.Msg {
	if len(raw) == 0 {
		return nil
	}
	var m core.Msg
	if json.Unmarshal(raw, &m) != nil || m.IsZero() {
		return nil
	}
	return &m
}
