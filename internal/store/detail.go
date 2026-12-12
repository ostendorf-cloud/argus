package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
)

// collect scans every row with scan. It takes the result of Query directly.
func collect[T any](rows pgx.Rows, err error, scan func(pgx.Row) (T, error)) ([]T, error) {
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (T, error) { return scan(row) })
}

// ---- work items ---------------------------------------------------------------------

// WorkItemInfo is a work item with everything beyond the scheduler state.
type WorkItemInfo struct {
	core.WorkItem
	RepositoryName string
	// Body is the plan, Markdown.
	Body           string
	GeneratedPaths []string
	// Branch is the full branch name, empty until the first session step starts.
	Branch string
	// CommitType and BranchSlug come from the plan, or from the owner for a ready slice. Both
	// are empty for an item made before the naming rule.
	CommitType string
	BranchSlug string
	// Summary is the summary of the slice in the language of the owner, empty for an item
	// without one. It never goes to GitHub.
	Summary string
	// ChangeTitle is the English title of the slice, empty for an item that never had a plan.
	// Everything written to GitHub uses GitHubTitle, never the title of the owner.
	ChangeTitle string
	// Skills are the skills the plan chose for the slice, "global:<name>" or "repo:<name>".
	Skills []string
	// Decisions are the decision records the plan named for the slice: "ADR-0003" or
	// "global ADR-0002".
	Decisions []string
	// References are the repositories the plan named for the slice, read by the implementer.
	References []api.SliceReference
	// PlanReferences are the repositories the owner named for the plan session of an idea. The
	// picks from earlier work are not stored, the server makes them when a job starts.
	PlanReferences []api.SliceReference
	// PipelineFile is true when the work item has an attached pipeline file, whatever its state. A
	// stale card of such an item is the one of the pipeline file, not of the concept.
	PipelineFile bool
	// PipelineName is the name of the development pipeline the item runs by, empty until the
	// item has one. The definition is read with Pipeline.
	PipelineName string
	// BranchCreated is true when the push of a run created Branch at GitHub. Only then does
	// the cleanup of a cancel delete it.
	BranchCreated bool
	// PRNumber is zero until the pull request exists.
	PRNumber    int
	Feedback    string
	ReviewNotes string
	CIWaitSince *time.Time
	// Usage is the sum over all runs of the item.
	Usage Usage
	// ChildrenTotal and ChildrenDone count the slices of a parent.
	ChildrenTotal int
	ChildrenDone  int
	// DeleteRequested is set while the item waits for its cleanup to end, then to be deleted.
	DeleteRequested bool
	// CleanupPending is set while the GitHub cleanup after a cancel is not finished.
	CleanupPending bool
	// CleanupFailed is set when the cleanup gave up. A pull request or a branch may be left.
	CleanupFailed bool
	// OpenProposals is the number of learning proposals that wait for the owner at this
	// finished work item, 0 for none.
	OpenProposals int
}

// GitHubTitle is the title for texts that go to GitHub: the English title of the slice, else
// the title of the owner for an item that never had a plan.
func (i WorkItemInfo) GitHubTitle() string {
	if i.ChangeTitle != "" {
		return i.ChangeTitle
	}
	return i.Title
}

// The lateral joins expose only columns with new names, so workItemColumns stays unambiguous.
const workItemInfoHead = `SELECT ` + workItemColumns + `,
		body, generated_paths, branch, pr_number, feedback, review_notes, ci_wait_since,
		commit_type, branch_slug, branch_created, summary, change_title, knowledge_skills, knowledge_decisions, knowledge_references, plan_references,
		pipeline_name, rn.repository_name, u.in_tokens, u.out_tokens, u.read_tokens, u.creation_tokens, u.cost, u.wall,
		u.cost_kind, ch.children_total, ch.children_done, delete_requested,
			(cleanup_state IN ('pending', 'verify')), (cleanup_state = 'failed'),
		COALESCE((SELECT jsonb_array_length(lp.records) + jsonb_array_length(lp.skills) FROM learning lp
			WHERE lp.work_item_id = work_item.id AND lp.state = 'proposed'), 0)::int,
		EXISTS (SELECT 1 FROM work_item_file pf WHERE pf.work_item_id = work_item.id AND pf.workspace_id = work_item.workspace_id AND pf.kind = 'pipeline')`

const workItemInfoSelect = workItemInfoHead + `
	FROM work_item` + workItemInfoJoins

// workItemInfoJoins is the rest of workItemInfoSelect after the table. A caller that limits the
// rows puts a subquery named work_item in front of it, so the joins run for the rows that stay.
const workItemInfoJoins = `
	JOIN LATERAL (SELECT count(*)::int AS children_total,
			(count(*) FILTER (WHERE c.phase = 'done'))::int AS children_done
		FROM work_item c WHERE c.parent_id = work_item.id) ch ON true
	JOIN LATERAL (SELECT r.name AS repository_name FROM repository r
		WHERE r.id = work_item.repository_id) rn ON true
	JOIN LATERAL (SELECT COALESCE(sum(x.input_tokens), 0)::bigint AS in_tokens,
			COALESCE(sum(x.output_tokens), 0)::bigint AS out_tokens,
			COALESCE(sum(x.cache_read_tokens), 0)::bigint AS read_tokens,
			COALESCE(sum(x.cache_creation_tokens), 0)::bigint AS creation_tokens,
			COALESCE(sum(x.estimated_cost_usd), 0)::float8 AS cost,
			COALESCE(sum(x.wall_seconds), 0)::float8 AS wall,
			CASE WHEN count(*) = 0 THEN 'reported'
				WHEN count(*) FILTER (WHERE x.cost_kind <> 'unknown') = 0 THEN 'unknown'
				WHEN count(*) FILTER (WHERE x.cost_kind <> 'reported') = 0 THEN 'reported'
				ELSE 'estimated' END AS cost_kind
		FROM run x WHERE x.work_item_id = work_item.id) u ON true`

func scanWorkItemInfo(row pgx.Row) (WorkItemInfo, error) {
	var x workItemScan
	var i WorkItemInfo
	err := row.Scan(append(x.dest(),
		&i.Body, &i.GeneratedPaths, &i.Branch, &i.PRNumber, &i.Feedback, &i.ReviewNotes, &i.CIWaitSince,
		&i.CommitType, &i.BranchSlug, &i.BranchCreated, &i.Summary, &i.ChangeTitle, &i.Skills, &i.Decisions, &i.References, &i.PlanReferences, &i.PipelineName, &i.RepositoryName, &i.Usage.InputTokens, &i.Usage.OutputTokens, &i.Usage.CacheReadTokens,
		&i.Usage.CacheCreationTokens, &i.Usage.EstimatedCostUSD, &i.Usage.WallSeconds, &i.Usage.CostKind,
		&i.ChildrenTotal, &i.ChildrenDone, &i.DeleteRequested, &i.CleanupPending, &i.CleanupFailed, &i.OpenProposals, &i.PipelineFile)...)
	i.WorkItem = x.item()
	i.CIWaitSince = utcPtr(i.CIWaitSince)
	return i, err
}

// Naming is the Conventional Commits type and the branch slug of a work item. Both are empty
// for an idea, which gets them from its plan.
type Naming struct {
	CommitType string
	BranchSlug string
}

// CreatePlannedWorkItem inserts w together with its plan, the declared generated paths and
// the naming of its change.
func (s *Store) CreatePlannedWorkItem(ctx context.Context, w core.WorkItem, body string, generated []string, n Naming) (WorkItemInfo, error) {
	return s.CreatePlannedWorkItemWith(ctx, w, body, generated, n, nil)
}

// CreatePlannedWorkItemWith is CreatePlannedWorkItem with the references the plan session of
// the item reads. The caller has checked them.
func (s *Store) CreatePlannedWorkItemWith(ctx context.Context, w core.WorkItem, body string, generated []string, n Naming, refs []api.SliceReference) (WorkItemInfo, error) {
	if generated == nil {
		generated = []string{}
	}
	var id string
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		created, err := s.createWorkItem(ctx, tx, w)
		if err != nil {
			return err
		}
		id = created.ID
		_, err = tx.Exec(ctx, `UPDATE work_item SET body = $2, generated_paths = $3, commit_type = $4, branch_slug = $5,
			plan_references = $7
			WHERE id = $1 AND workspace_id = $6`, id, body, generated, n.CommitType, n.BranchSlug, s.workspaceID, nonNilSliceRefs(refs))
		return err
	})
	if err != nil {
		return WorkItemInfo{}, fmt.Errorf("create planned work item: %w", err)
	}
	return s.GetWorkItemInfo(ctx, id)
}

// GetWorkItemInfo loads one work item with its plan, pull request and usage.
func (s *Store) GetWorkItemInfo(ctx context.Context, id string) (WorkItemInfo, error) {
	i, err := scanWorkItemInfo(s.pool.QueryRow(ctx,
		workItemInfoSelect+` WHERE id = $1 AND workspace_id = $2 AND deleted_at IS NULL`, id, s.workspaceID))
	if err != nil {
		return WorkItemInfo{}, fmt.Errorf("get work item %s: %w", id, notFound(err))
	}
	return i, nil
}

// ListWorkItemInfos returns the open work items, or with all the newest 200 of every phase.
// The newest comes first.
func (s *Store) ListWorkItemInfos(ctx context.Context, all bool) ([]WorkItemInfo, error) {
	return s.listWorkItemInfos(ctx, all, false)
}

// ListWorkItemInfosForOwner is ListWorkItemInfos for the list of the owner: the open list also
// holds the done work items whose learning proposals wait for a decision.
func (s *Store) ListWorkItemInfosForOwner(ctx context.Context, all bool) ([]WorkItemInfo, error) {
	return s.listWorkItemInfos(ctx, all, true)
}

func (s *Store) listWorkItemInfos(ctx context.Context, all, withProposals bool) ([]WorkItemInfo, error) {
	open := `phase NOT IN ('done', 'cancelled')`
	if withProposals {
		open = `(` + open + ` OR EXISTS (SELECT 1 FROM learning lo WHERE lo.work_item_id = work_item.id AND lo.state = 'proposed'))`
	}
	query := workItemInfoSelect + ` WHERE workspace_id = $1 AND deleted_at IS NULL AND ` + open + ` ORDER BY created_at DESC, id`
	if all {
		// The newest 200 are cut first, so the joins run for 200 rows and not for every item.
		query = workItemInfoHead + `
	FROM (SELECT * FROM work_item WHERE workspace_id = $1 AND deleted_at IS NULL
		ORDER BY created_at DESC, id LIMIT 200) work_item` + workItemInfoJoins + ` ORDER BY created_at DESC, id`
	}
	rows, err := s.pool.Query(ctx, query, s.workspaceID)
	out, err := collect(rows, err, scanWorkItemInfo)
	if err != nil {
		return nil, fmt.Errorf("list work items: %w", err)
	}
	return out, nil
}

func (s *Store) workItemUpdate(ctx context.Context, id, set string, args ...any) error {
	tag, err := s.pool.Exec(ctx, `UPDATE work_item SET `+set+` WHERE id = $1 AND workspace_id = $2`,
		append([]any{id, s.workspaceID}, args...)...)
	if err != nil {
		return fmt.Errorf("update work item %s: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("update work item %s: %w", id, ErrNotFound)
	}
	return nil
}

// SetPlanReferences replaces the references the owner named for the plan session of an idea.
// It changes the item only while it awaits its plan step and no session of it ever started,
// and answers false when it did not.
func (s *Store) SetPlanReferences(ctx context.Context, id string, refs []api.SliceReference) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE work_item SET plan_references = $3
		WHERE id = $1 AND workspace_id = $2 AND deleted_at IS NULL AND next_step = 'plan' AND parent_id IS NULL
			AND NOT EXISTS (SELECT 1 FROM run WHERE run.work_item_id = work_item.id AND run.workspace_id = work_item.workspace_id)`,
		id, s.workspaceID, nonNilSliceRefs(refs))
	if err != nil {
		return false, fmt.Errorf("set the plan references of %s: %w", id, err)
	}
	return tag.RowsAffected() > 0, nil
}

// SetBranch stores the branch of the pull request.
func (s *Store) SetBranch(ctx context.Context, id, branch string) error {
	return s.workItemUpdate(ctx, id, `branch = $3`, branch)
}

// ClaimBranch stores branch as the branch of an item that has none yet. It returns false
// when another open item of the repository holds the name, or when the item has a branch
// already.
func (s *Store) ClaimBranch(ctx context.Context, id, branch string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE work_item SET branch = $3 WHERE id = $1 AND workspace_id = $2 AND branch = ''`,
		id, s.workspaceID, branch)
	if isConstraint(err, "work_item_open_branch_idx") {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("claim branch of %s: %w", id, err)
	}
	return tag.RowsAffected() == 1, nil
}

// BranchInUse reports whether the branch is reserved in the repository: an open work item
// holds it, or a cancelled one still has a cleanup to do for it, so the name is not handed
// out before that cleanup is over.
func (s *Store) BranchInUse(ctx context.Context, repositoryID, branch string) (bool, error) {
	var used bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM work_item
		WHERE workspace_id = $1 AND repository_id = $2 AND branch = $3 AND deleted_at IS NULL
			AND (phase NOT IN ('done', 'cancelled') OR cleanup_state IN ('pending', 'verify')))`,
		s.workspaceID, repositoryID, branch).Scan(&used)
	if err != nil {
		return false, fmt.Errorf("branch in use: %w", err)
	}
	return used, nil
}

// BranchHeldByOther reports whether another open work item of the repository holds the
// branch. The cleanup of a cancelled item must then leave it alone.
func (s *Store) BranchHeldByOther(ctx context.Context, repositoryID, branch, exceptID string) (bool, error) {
	var held bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM work_item
		WHERE workspace_id = $1 AND repository_id = $2 AND branch = $3 AND id <> $4 AND deleted_at IS NULL
			AND phase NOT IN ('done', 'cancelled'))`, s.workspaceID, repositoryID, branch, exceptID).Scan(&held)
	if err != nil {
		return false, fmt.Errorf("branch held by another item: %w", err)
	}
	return held, nil
}

// MarkBranchCreated records that the push of a run created the branch of the item at GitHub.
func (s *Store) MarkBranchCreated(ctx context.Context, id string) error {
	return s.workItemUpdate(ctx, id, `branch_created = true`)
}

// SetPRNumber stores the pull request number.
func (s *Store) SetPRNumber(ctx context.Context, id string, number int) error {
	return s.workItemUpdate(ctx, id, `pr_number = $3`, number)
}

// SetFeedback stores why the last gate sent the item back.
func (s *Store) SetFeedback(ctx context.Context, id, feedback string) error {
	return s.workItemUpdate(ctx, id, `feedback = $3`, feedback)
}

// SetReviewNotes stores what the reviewer gets beside the diff.
func (s *Store) SetReviewNotes(ctx context.Context, id, notes string) error {
	return s.workItemUpdate(ctx, id, `review_notes = $3`, notes)
}

// SetCIWaitSince stores when the item started to wait for CI on its head commit.
func (s *Store) SetCIWaitSince(ctx context.Context, id string, since time.Time) error {
	return s.workItemUpdate(ctx, id, `ci_wait_since = $3`, since)
}

// StrandedWorkItems returns the ids of items whose session step is running without a run.
// A run that finished within grace on the database clock still counts: its event may be on
// the way.
func (s *Store) StrandedWorkItems(ctx context.Context, grace time.Duration) ([]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT w.id FROM work_item w
		WHERE w.workspace_id = $1 AND w.phase = 'running' AND w.next_step IN ('plan', 'implement', 'rework', 'review', 'session_read', 'session_write')
			AND NOT EXISTS (SELECT 1 FROM run r WHERE r.work_item_id = w.id AND (r.status = 'running'
				OR r.finished_at > clock_timestamp() - make_interval(secs => $2::float8)))
		ORDER BY w.created_at, w.id`, s.workspaceID, grace.Seconds())
	out, err := collect(rows, err, func(row pgx.Row) (string, error) {
		var id string
		err := row.Scan(&id)
		return id, err
	})
	if err != nil {
		return nil, fmt.Errorf("stranded work items: %w", err)
	}
	return out, nil
}

// ---- runs ---------------------------------------------------------------------------

// RunInfo is a run with its result.
type RunInfo struct {
	Run
	DeviceName string
	// StepID is the id of the pipeline step of the run, empty for a run from before the
	// pipelines and for a step the pipeline does not name.
	StepID string
	// Model and Effort are what the server asked the session for. ModelUsed is the id the
	// session stream reported, empty until the first message.
	Model     string
	Effort    string
	ModelUsed string
	// ConfigCommit is the commit of the active configuration state when the run started.
	ConfigCommit  string
	ContextTokens int64
	// Result is the structured result of the step as JSON.
	Result          []byte
	Error           string
	CancelRequested bool
}

const runInfoSelect = `SELECT ` + runColumns + `, model, effort, model_used, config_commit, context_tokens, result, error, cancel_requested,
		dn.device_name, step_id
	FROM run
	JOIN LATERAL (SELECT d.name AS device_name FROM device d WHERE d.id = run.device_id) dn ON true`

func scanRunInfo(row pgx.Row) (RunInfo, error) {
	var i RunInfo
	var step, status string
	err := row.Scan(append(runDest(&i.Run, &step, &status),
		&i.Model, &i.Effort, &i.ModelUsed, &i.ConfigCommit, &i.ContextTokens, &i.Result, &i.Error, &i.CancelRequested, &i.DeviceName, &i.StepID)...)
	runFix(&i.Run, step, status)
	return i, err
}

// GetRunInfo loads one run with its result.
func (s *Store) GetRunInfo(ctx context.Context, id string) (RunInfo, error) {
	i, err := scanRunInfo(s.pool.QueryRow(ctx, runInfoSelect+` WHERE id = $1 AND workspace_id = $2`, id, s.workspaceID))
	if err != nil {
		return RunInfo{}, fmt.Errorf("get run %s: %w", id, notFound(err))
	}
	return i, nil
}

// ListRuns returns the runs of a work item, oldest first.
func (s *Store) ListRuns(ctx context.Context, workItemID string) ([]RunInfo, error) {
	rows, err := s.pool.Query(ctx, runInfoSelect+` WHERE work_item_id = $1 AND workspace_id = $2
		ORDER BY started_at, id`, workItemID, s.workspaceID)
	out, err := collect(rows, err, scanRunInfo)
	if err != nil {
		return nil, fmt.Errorf("list runs of %s: %w", workItemID, err)
	}
	return out, nil
}

// RecentRuns returns the last finished runs, newest first.
func (s *Store) RecentRuns(ctx context.Context, limit int) ([]RunInfo, error) {
	rows, err := s.pool.Query(ctx, runInfoSelect+` WHERE workspace_id = $1 AND finished_at IS NOT NULL
		ORDER BY finished_at DESC, id LIMIT $2`, s.workspaceID, limit)
	out, err := collect(rows, err, scanRunInfo)
	if err != nil {
		return nil, fmt.Errorf("recent runs: %w", err)
	}
	return out, nil
}

// SetRunModel stores the model and the effort the session of the run is started with.
func (s *Store) SetRunModel(ctx context.Context, runID, model, effort string) error {
	_, err := s.pool.Exec(ctx, `UPDATE run SET model = $3, effort = $4 WHERE id = $1 AND workspace_id = $2`,
		runID, s.workspaceID, model, effort)
	if err != nil {
		return fmt.Errorf("set model of run %s: %w", runID, err)
	}
	return nil
}

// SetRunStepID stores the id of the pipeline step a run belongs to.
func (s *Store) SetRunStepID(ctx context.Context, runID, stepID string) error {
	_, err := s.pool.Exec(ctx, `UPDATE run SET step_id = $3 WHERE id = $1 AND workspace_id = $2`,
		runID, s.workspaceID, stepID)
	if err != nil {
		return fmt.Errorf("set step id of run %s: %w", runID, err)
	}
	return nil
}

// SetRunModelUsed stores the model id the session stream reported. An empty id changes nothing.
func (s *Store) SetRunModelUsed(ctx context.Context, runID, model string) error {
	if model == "" {
		return nil
	}
	_, err := s.pool.Exec(ctx, `UPDATE run SET model_used = $3 WHERE id = $1 AND workspace_id = $2`,
		runID, s.workspaceID, model)
	if err != nil {
		return fmt.Errorf("set model used of run %s: %w", runID, err)
	}
	return nil
}

// RecordProgress stores the usage so far of a running run and reports whether the owner
// asked to stop it. A run that is not running gets ErrNotRunning.
func (s *Store) RecordProgress(ctx context.Context, runID string, u Usage, contextTokens int64) (cancel bool, err error) {
	err = s.pool.QueryRow(ctx, `UPDATE run SET input_tokens = $3, output_tokens = $4, cache_read_tokens = $5,
			cache_creation_tokens = $6, estimated_cost_usd = $7::float8, wall_seconds = $8, context_tokens = $9,
			cost_kind = $10
		WHERE id = $1 AND workspace_id = $2 AND status = 'running' RETURNING cancel_requested`,
		runID, s.workspaceID, u.InputTokens, u.OutputTokens, u.CacheReadTokens, u.CacheCreationTokens,
		u.EstimatedCostUSD, u.WallSeconds, contextTokens, NormalCostKind(u.CostKind)).Scan(&cancel)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, fmt.Errorf("record progress of %s: %w", runID, ErrNotRunning)
	}
	if err != nil {
		return false, fmt.Errorf("record progress of %s: %w", runID, err)
	}
	return cancel, nil
}

// RunOutcome is what a finished run reports beside its status.
type RunOutcome struct {
	Usage         Usage
	SessionID     string
	ContextTokens int64
	// Result is the structured result as JSON. Empty means an empty object.
	Result []byte
	Error  string
}

// FinishRunWith ends a running run like FinishRun and stores its result.
func (s *Store) FinishRunWith(ctx context.Context, runID string, status RunStatus, o RunOutcome) error {
	if !status.Finished() {
		return fmt.Errorf("finish run %s: status %q does not end a run", runID, status)
	}
	result := string(o.Result)
	if result == "" {
		result = "{}"
	}
	u := o.Usage
	tag, err := s.pool.Exec(ctx, `UPDATE run SET status = $3, finished_at = clock_timestamp(),
			input_tokens = $4, output_tokens = $5, cache_read_tokens = $6, cache_creation_tokens = $7,
			estimated_cost_usd = $8::float8, wall_seconds = $9,
			session_id = CASE WHEN $10 = '' THEN session_id ELSE $10 END,
			context_tokens = $11, result = $12::jsonb, error = $13, cost_kind = $14
		WHERE id = $1 AND workspace_id = $2 AND status = 'running'`,
		runID, s.workspaceID, string(status),
		u.InputTokens, u.OutputTokens, u.CacheReadTokens, u.CacheCreationTokens, u.EstimatedCostUSD, u.WallSeconds,
		o.SessionID, o.ContextTokens, result, o.Error, NormalCostKind(u.CostKind))
	if err != nil {
		return fmt.Errorf("finish run %s: %w", runID, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("finish run %s: %w", runID, ErrNotRunning)
	}
	return nil
}

// MarkRunLost ends a running run as lost with an error text. It keeps the usage and the
// context size of the last heartbeat.
func (s *Store) MarkRunLost(ctx context.Context, runID, reason string) error {
	tag, err := s.pool.Exec(ctx, `UPDATE run SET status = 'lost', finished_at = clock_timestamp(), error = $3
		WHERE id = $1 AND workspace_id = $2 AND status = 'running'`, runID, s.workspaceID, reason)
	if err != nil {
		return fmt.Errorf("mark run %s lost: %w", runID, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("mark run %s lost: %w", runID, ErrNotRunning)
	}
	return nil
}

// RequestCancel asks the running run of a work item, if any, to stop. The next heartbeat
// tells the runner.
func (s *Store) RequestCancel(ctx context.Context, workItemID string) error {
	_, err := s.pool.Exec(ctx, `UPDATE run SET cancel_requested = true
		WHERE work_item_id = $1 AND workspace_id = $2 AND status = 'running'`, workItemID, s.workspaceID)
	if err != nil {
		return fmt.Errorf("request cancel for %s: %w", workItemID, err)
	}
	return nil
}

// UsageRow is the usage of one run with the names the usage report groups by.
type UsageRow struct {
	StartedAt      time.Time
	RepositoryName string
	WorkItemID     string
	WorkItemTitle  string
	// WorkItemDeleted is true when the owner deleted the work item.
	WorkItemDeleted bool
	Step            string
	// StepID is the id of the pipeline step of the run, empty for a run from before the id was
	// stored and for a run outside a pipeline.
	StepID string
	// Pipeline is the name of the pipeline of the work item, empty for a plan run: the plan
	// runs before the work item has a pipeline.
	Pipeline string
	Model    string
	Usage    Usage
}

// UsageSince returns one row per run started at or after since, oldest first.
func (s *Store) UsageSince(ctx context.Context, since time.Time) ([]UsageRow, error) {
	rows, err := s.pool.Query(ctx, `SELECT r.started_at, p.name, w.id, w.title, w.deleted_at IS NOT NULL, r.step_type, r.step_id, w.pipeline_name,
			CASE WHEN r.model_used <> '' THEN r.model_used ELSE r.model END,
			r.input_tokens, r.output_tokens, r.cache_read_tokens, r.cache_creation_tokens,
			r.estimated_cost_usd::float8, r.wall_seconds, r.cost_kind
		FROM run r JOIN work_item w ON w.id = r.work_item_id JOIN repository p ON p.id = w.repository_id
		WHERE r.workspace_id = $1 AND r.started_at >= $2 ORDER BY r.started_at, r.id`, s.workspaceID, since)
	out, err := collect(rows, err, func(row pgx.Row) (UsageRow, error) {
		var u UsageRow
		err := row.Scan(&u.StartedAt, &u.RepositoryName, &u.WorkItemID, &u.WorkItemTitle, &u.WorkItemDeleted, &u.Step, &u.StepID, &u.Pipeline, &u.Model,
			&u.Usage.InputTokens, &u.Usage.OutputTokens, &u.Usage.CacheReadTokens, &u.Usage.CacheCreationTokens,
			&u.Usage.EstimatedCostUSD, &u.Usage.WallSeconds, &u.Usage.CostKind)
		u.StartedAt = u.StartedAt.UTC()
		return u, err
	})
	if err != nil {
		return nil, fmt.Errorf("usage since %s: %w", since.Format(time.RFC3339), err)
	}
	return out, nil
}

// ---- cards, decisions, audit --------------------------------------------------------

// CardInfo is a card with the names the inbox shows.
type CardInfo struct {
	ID             string
	WorkItemID     string
	WorkItemTitle  string
	RepositoryName string
	Reason         string
	Question       string
	// Msg is Question as a message for the web app, nil for a card without one.
	Msg         *core.Msg
	Options     []CardOption
	Recommend   int
	Answer      *string
	OpenedAt    time.Time
	AnsweredAt  *time.Time
	WithdrawnAt *time.Time
	// DecisionKind is the kind of the decision an answered card became: routine, decision or
	// adr. It is empty for a card that is open or withdrawn.
	DecisionKind string
	// PipelineFile is true when the work item of the card has an attached pipeline file.
	PipelineFile bool
}

// CardOption is one answer a card offers, as stored in the options column.
type CardOption struct {
	Key   string `json:"key"`
	Label string `json:"label"`
}

const cardSelect = `SELECT c.id, c.work_item_id, w.title, p.name, c.reason, c.question, c.options, c.recommend,
		c.answer, c.opened_at, c.answered_at, c.withdrawn_at, c.msg, COALESCE(dc.kind, ''),
		EXISTS (SELECT 1 FROM work_item_file pf WHERE pf.work_item_id = c.work_item_id AND pf.workspace_id = c.workspace_id AND pf.kind = 'pipeline')
	FROM card c JOIN work_item w ON w.id = c.work_item_id JOIN repository p ON p.id = w.repository_id
	LEFT JOIN decision dc ON dc.card_id = c.id`

func scanCard(row pgx.Row) (CardInfo, error) {
	var c CardInfo
	var raw []byte
	err := row.Scan(&c.ID, &c.WorkItemID, &c.WorkItemTitle, &c.RepositoryName, &c.Reason, &c.Question,
		&c.Options, &c.Recommend, &c.Answer, &c.OpenedAt, &c.AnsweredAt, &c.WithdrawnAt, &raw, &c.DecisionKind, &c.PipelineFile)
	c.Msg = decodeMsg(raw)
	c.OpenedAt = c.OpenedAt.UTC()
	c.AnsweredAt = utcPtr(c.AnsweredAt)
	c.WithdrawnAt = utcPtr(c.WithdrawnAt)
	return c, err
}

// GetCard loads one card.
func (s *Store) GetCard(ctx context.Context, id string) (CardInfo, error) {
	c, err := scanCard(s.pool.QueryRow(ctx, cardSelect+` WHERE c.id = $1 AND c.workspace_id = $2 AND w.deleted_at IS NULL`, id, s.workspaceID))
	if err != nil {
		return CardInfo{}, fmt.Errorf("get card %s: %w", id, notFound(err))
	}
	return c, nil
}

// ListCards returns the open cards, or with all the newest 500 cards. The oldest comes first.
func (s *Store) ListCards(ctx context.Context, all bool) ([]CardInfo, error) {
	query := cardSelect + ` WHERE c.workspace_id = $1 AND w.deleted_at IS NULL AND c.answered_at IS NULL AND c.withdrawn_at IS NULL
		ORDER BY c.opened_at, c.id`
	if all {
		query = `SELECT * FROM (` + cardSelect + ` WHERE c.workspace_id = $1 AND w.deleted_at IS NULL
			ORDER BY c.opened_at DESC, c.id LIMIT 500) newest ORDER BY opened_at, id`
	}
	rows, err := s.pool.Query(ctx, query, s.workspaceID)
	out, err := collect(rows, err, scanCard)
	if err != nil {
		return nil, fmt.Errorf("list cards: %w", err)
	}
	return out, nil
}

// CompareTarget is the branch of a work item and the repository it lives in. It holds what the
// compare link of a card needs.
type CompareTarget struct {
	Branch     string
	Repository Repository
}

// CompareTargets reads the branch and the repository of each of the work items in one query. An
// item that is deleted, missing or in a removed repository is not in the result.
func (s *Store) CompareTargets(ctx context.Context, workItemIDs []string) (map[string]CompareTarget, error) {
	out := make(map[string]CompareTarget, len(workItemIDs))
	if len(workItemIDs) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT w.id, w.branch, rr.* FROM work_item w
		JOIN LATERAL (SELECT `+repositoryColumns+` FROM repository
			WHERE repository.id = w.repository_id AND repository.workspace_id = w.workspace_id AND removed_at IS NULL) rr ON true
		WHERE w.workspace_id = $1 AND w.id = ANY($2) AND w.deleted_at IS NULL`, s.workspaceID, workItemIDs)
	if err != nil {
		return nil, fmt.Errorf("compare targets: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var t CompareTarget
		var p policyScan
		r := &t.Repository
		if err := rows.Scan(append([]any{&id, &t.Branch, &r.ID, &r.Name, &r.DefaultBranch, &r.Paused, &r.CreatedAt, &r.ProfileID}, p.dest()...)...); err != nil {
			return nil, fmt.Errorf("compare targets: %w", err)
		}
		r.CreatedAt = r.CreatedAt.UTC()
		r.Policy = p.policy()
		out[id] = t
	}
	return out, rows.Err()
}

// ListCardsOf returns every card of a work item, oldest first.
func (s *Store) ListCardsOf(ctx context.Context, workItemID string) ([]CardInfo, error) {
	rows, err := s.pool.Query(ctx, cardSelect+` WHERE c.work_item_id = $1 AND c.workspace_id = $2
		ORDER BY c.opened_at, c.id`, workItemID, s.workspaceID)
	out, err := collect(rows, err, scanCard)
	if err != nil {
		return nil, fmt.Errorf("list cards of %s: %w", workItemID, err)
	}
	return out, nil
}

// AuditEntry is one row of the audit log.
type AuditEntry struct {
	At     time.Time
	Event  string
	SHA    string
	Reason string
	// Msg is Reason as a message for the web app, nil for a row without one.
	Msg *core.Msg
}

// ListAudit returns the audit log of a work item, oldest first.
func (s *Store) ListAudit(ctx context.Context, workItemID string) ([]AuditEntry, error) {
	rows, err := s.pool.Query(ctx, `SELECT at, event, sha, reason, msg FROM audit_log
		WHERE work_item_id = $1 AND workspace_id = $2 ORDER BY at, id`, workItemID, s.workspaceID)
	out, err := collect(rows, err, func(row pgx.Row) (AuditEntry, error) {
		var a AuditEntry
		var raw []byte
		err := row.Scan(&a.At, &a.Event, &a.SHA, &a.Reason, &raw)
		a.Msg = decodeMsg(raw)
		a.At = a.At.UTC()
		return a, err
	})
	if err != nil {
		return nil, fmt.Errorf("list audit of %s: %w", workItemID, err)
	}
	return out, nil
}

// AppendAudit writes an audit row for something the scheduler did not decide, such as a
// pull request closed on GitHub.
// m is the reason as a message for the web app, empty for raw text.
func (s *Store) AppendAudit(ctx context.Context, workItemID, event, sha, reason string, m core.Msg) error {
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		return appendAudit(ctx, tx, s.workspaceID, workItemID, event, sha, reason, m, nil)
	})
	if err != nil {
		return fmt.Errorf("append audit for %s: %w", workItemID, err)
	}
	return nil
}
