package store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/db"
	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/precheck"
	"github.com/ostendorf-cloud/argus/internal/scheduler"
)

func slice(key string, deps ...string) api.Slice {
	return api.Slice{
		Key: key, Title: "Slice " + key, Description: "Do " + key, Acceptance: []string{"works"},
		DependsOn: deps, EstimatedLines: 100, PlannedPaths: []string{"pkg/" + key}, GeneratedPaths: []string{"gen/" + key},
	}
}

func planOf(slices ...api.Slice) api.Plan {
	return api.Plan{Text: "The plan.", Slices: slices}
}

func bodiesOf(p api.Plan) []string {
	out := make([]string, len(p.Slices))
	for i, s := range p.Slices {
		out[i] = "body of " + s.Key
	}
	return out
}

// planFixture creates a repository whose index holds a concept file and a work item whose plan
// run just ended: the item is running its plan step.
type planFix struct {
	s       *Store
	repo    string
	device  string
	item    core.WorkItem
	run     Run
	concept string
}

// setConcept stores a read of the repository whose docs/concept.md has the text. An empty
// text means the file does not exist.
func (f *planFix) setConcept(t *testing.T, text string) {
	t.Helper()
	w := RepoKnowledgeWrite{HeadSHA: "head", At: time.Now().UTC()}
	if text != "" {
		w.ConceptBlob, w.ConceptText = precheck.GitBlobSHA(text), text
	}
	if err := f.s.ReplaceRepoKnowledge(context.Background(), f.repo, w, nil, nil); err != nil {
		t.Fatal(err)
	}
	f.concept = text
}

// blob is the blob of the concept file the index holds now.
func (f *planFix) blob() string {
	if f.concept == "" {
		return ""
	}
	return precheck.GitBlobSHA(f.concept)
}

func newPlanFix(t *testing.T) *planFix {
	t.Helper()
	s := newTestStore(t)
	ctx := context.Background()
	repo, err := s.CreateRepository(ctx, "ostendorf-cloud/argus")
	if err != nil {
		t.Fatal(err)
	}
	device, err := s.CreateDevice(ctx, NewDevice{Name: "mac", PublicKey: []byte("key"), Slots: 4, Repositories: []string{repo}})
	if err != nil {
		t.Fatal(err)
	}
	f := &planFix{s: s, repo: repo, device: device}
	f.setConcept(t, "# Concept\n\nOld text.\n")
	f.item = f.newItem(t, "idea")
	f.run = f.startRun(t, f.item.ID)
	return f
}

// newItem creates an item that sits in the running plan step.
func (f *planFix) newItem(t *testing.T, title string) core.WorkItem {
	t.Helper()
	started := time.Now().UTC()
	w, err := f.s.CreateWorkItem(context.Background(), core.WorkItem{
		RepositoryID: f.repo, Title: title, Phase: core.PhaseRunning, Next: core.StepPlan,
		StartedAt: &started, Limits: core.DefaultLimits(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func (f *planFix) startRun(t *testing.T, itemID string) Run {
	t.Helper()
	ctx := context.Background()
	run, err := f.s.CreateRun(ctx, itemID, core.StepPlan, f.device, "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func (f *planFix) planned(t *testing.T, p api.Plan) scheduler.Decision {
	t.Helper()
	e := scheduler.Event{Kind: scheduler.EventPlanned, Slices: len(p.Slices), Reason: "summary", SHA: "base"}
	d, err := f.s.DecidePlanned(context.Background(), f.item.ID, f.run.ID, "base", f.blob(), e, p)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func (f *planFix) approve(t *testing.T, p api.Plan, round int) error {
	t.Helper()
	_, err := f.s.ApprovePlan(context.Background(), f.item.ID, PlanDecision{Round: round, Plan: p, Bodies: bodiesOf(p)})
	return err
}

// conceptFile returns the concept file attached to the item, or nil.
func (f *planFix) conceptFile(t *testing.T, itemID string) *WorkItemFile {
	t.Helper()
	files, err := f.s.WorkItemFiles(context.Background(), itemID)
	if err != nil {
		t.Fatal(err)
	}
	for i := range files {
		if files[i].Kind == FileKindConcept {
			return &files[i]
		}
	}
	return nil
}

func TestMigrationAppliesOnAStage1Database(t *testing.T) {
	d := newTestDB(t)
	s := d.Workspace(DefaultWorkspaceID)
	ctx := context.Background()
	if _, err := s.pool.Exec(ctx, `DROP SCHEMA public CASCADE; CREATE SCHEMA public`); err != nil {
		t.Fatal(err)
	}
	migs, err := loadMigrations(db.Migrations, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.applyMigrations(ctx, migs[:3]); err != nil {
		t.Fatalf("stage 1 migrations: %v", err)
	}
	// Not CreateRepository: it names columns of later migrations.
	var repo string
	if err := s.pool.QueryRow(ctx, `INSERT INTO repository (workspace_id, name) VALUES ($1, 'ostendorf-cloud/argus') RETURNING id`,
		DefaultWorkspaceID).Scan(&repo); err != nil {
		t.Fatal(err)
	}
	// A row of stage 1 exists before the plan migration.
	if _, err := s.pool.Exec(ctx, `INSERT INTO work_item (id, workspace_id, repository_id, title, phase, next_step,
			max_changed_lines, max_context_tokens, max_rework_rounds, max_attempts, max_ci_reruns)
		VALUES ('old', 'default', $1, 'old item', 'ready', 'implement', 5000, 150000, 5, 3, 1)`, repo); err != nil {
		t.Fatal(err)
	}
	if err := d.applyMigrations(ctx, beforeUsers(t, migs)); err != nil {
		t.Fatalf("plan migration: %v", err)
	}
	// The query of a work item names columns of a later migration. They are added alone.
	for _, stmt := range []string{
		`ALTER TABLE work_item ADD COLUMN stage_id text NOT NULL DEFAULT ''`,
		`ALTER TABLE work_item ADD COLUMN pipeline jsonb`,
		`ALTER TABLE work_item ADD COLUMN refinement jsonb`,
		`ALTER TABLE work_item ADD COLUMN refining boolean NOT NULL DEFAULT false`,
	} {
		if _, err := s.pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.GetWorkItem(ctx, "old")
	if err != nil {
		t.Fatal(err)
	}
	if got.Next != core.StepImplement || got.PlanRounds != 0 || got.Limits.MaxPlanRounds != 3 || got.ParentID != "" || len(got.WaitsFor) != 0 {
		t.Fatalf("old item changed: %+v", got)
	}
}

func TestDecidePlannedWritesTheRowAndTheCard(t *testing.T) {
	f := newPlanFix(t)
	ctx := context.Background()
	p := planOf(slice("a"), slice("b", "a"))
	d := f.planned(t, p)
	if d.Item.Phase != core.PhaseWaitingOwner || d.Item.CardReason != core.CardPlanGate || d.Item.PlanRounds != 1 {
		t.Fatalf("decision: %+v", d.Item)
	}
	row, err := f.s.LatestPlan(ctx, f.item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if row.Round != 1 || row.State != "proposed" || row.RunID != f.run.ID || row.BaseSHA != "base" ||
		row.Summary != "summary" || row.Plan.Text != "The plan." || len(row.Plan.Slices) != 2 ||
		row.ConceptState != api.ConceptNone || row.Plan.ConceptChange != nil {
		t.Fatalf("plan row: %+v", row)
	}
	cards, err := f.s.ListCardsOf(ctx, f.item.ID)
	if err != nil || len(cards) != 1 || cards[0].Reason != string(core.CardPlanGate) || cards[0].AnsweredAt != nil {
		t.Fatalf("cards: %+v, %v", cards, err)
	}
}

func TestDecidePlannedIsAtomic(t *testing.T) {
	f := newPlanFix(t)
	ctx := context.Background()
	// A second plan with the same round violates the unique key and must roll the event back.
	f.planned(t, planOf(slice("a")))
	if _, err := f.s.Decide(ctx, f.item.ID, scheduler.Event{Kind: scheduler.EventPlanRejected, Reason: "again"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.pool.Exec(ctx, `UPDATE work_item SET phase = 'running', plan_rounds = 0 WHERE id = $1`, f.item.ID); err != nil {
		t.Fatal(err)
	}
	e := scheduler.Event{Kind: scheduler.EventPlanned, Slices: 1, Reason: "x"}
	if _, err := f.s.DecidePlanned(ctx, f.item.ID, f.run.ID, "base", f.blob(), e, planOf(slice("a"))); err == nil {
		t.Fatal("a second round 1 must fail")
	}
	got, err := f.s.GetWorkItem(ctx, f.item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Phase != core.PhaseRunning || got.PlanRounds != 0 || got.CardReason != "" {
		t.Fatalf("the failed insert left a decision behind: %+v", got)
	}
}

func TestApprovePlanWithOneSliceImplementsTheItem(t *testing.T) {
	f := newPlanFix(t)
	ctx := context.Background()
	p := planOf(slice("only"))
	f.planned(t, p)
	if err := f.approve(t, p, 1); err != nil {
		t.Fatal(err)
	}
	info, err := f.s.GetWorkItemInfo(ctx, f.item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if info.Phase != core.PhaseReady || info.Next != core.StepImplement || info.Body != "body of only" ||
		!slices.Equal(info.PlannedPaths, []string{"pkg/only"}) || !slices.Equal(info.GeneratedPaths, []string{"gen/only"}) ||
		info.CardReason != "" || info.ChildrenTotal != 0 {
		t.Fatalf("item: %+v", info)
	}
	row, _ := f.s.LatestPlan(ctx, f.item.ID)
	if row.State != "approved" || row.Edited || row.DecidedAt == nil {
		t.Fatalf("plan row: %+v", row)
	}
	cards, _ := f.s.ListCardsOf(ctx, f.item.ID)
	if len(cards) != 1 || cards[0].Answer == nil || *cards[0].Answer != "Approved" {
		t.Fatalf("the gate card must be answered: %+v", cards)
	}
	decisions, err := f.s.ListDecisions(ctx, DecisionFilter{})
	if err != nil || len(decisions) != 1 {
		t.Fatalf("decisions: %+v, %v", decisions, err)
	}
	// A plan approved without edits is a routine approval.
	if decisions[0].Kind != api.DecisionRoutine || decisions[0].CardReason != string(core.CardPlanGate) {
		t.Fatalf("decision: %+v", decisions[0])
	}
}

func TestApprovePlanWithThreeSlicesCreatesChildren(t *testing.T) {
	f := newPlanFix(t)
	ctx := context.Background()
	p := planOf(slice("a"), slice("b", "a"), slice("c", "a", "b"))
	f.planned(t, p)
	if _, err := f.s.ApprovePlan(ctx, f.item.ID, PlanDecision{Round: 1, Plan: p, Edited: true, Bodies: bodiesOf(p)}); err != nil {
		t.Fatal(err)
	}
	parent, err := f.s.GetWorkItemInfo(ctx, f.item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if parent.Phase != core.PhaseWaitingChildren || parent.ChildrenTotal != 3 || parent.ChildrenDone != 0 {
		t.Fatalf("parent: %+v", parent)
	}
	children, err := f.s.ListChildren(ctx, f.item.ID)
	if err != nil || len(children) != 3 {
		t.Fatalf("children: %+v, %v", children, err)
	}
	for i, key := range []string{"a", "b", "c"} {
		c := children[i]
		if c.Title != "Slice "+key || c.Body != "body of "+key || c.ParentID != f.item.ID || c.Next != core.StepImplement ||
			c.Phase != core.PhaseReady || !slices.Equal(c.PlannedPaths, []string{"pkg/" + key}) ||
			!slices.Equal(c.GeneratedPaths, []string{"gen/" + key}) || c.Limits != parent.Limits {
			t.Fatalf("child %s: %+v", key, c)
		}
	}
	if len(children[0].WaitsFor) != 0 || !slices.Equal(children[1].WaitsFor, []string{children[0].ID}) ||
		len(children[2].WaitsFor) != 2 {
		t.Fatalf("waits for: %v, %v, %v", children[0].WaitsFor, children[1].WaitsFor, children[2].WaitsFor)
	}
	audit, _ := f.s.ListAudit(ctx, children[1].ID)
	if len(audit) == 0 || audit[0].Event != "sliced" || !strings.Contains(audit[0].Reason, "slice 2 of 3") {
		t.Fatalf("audit of a child: %+v", audit)
	}
	row, _ := f.s.LatestPlan(ctx, f.item.ID)
	if !row.Edited {
		t.Fatalf("the edit flag is lost: %+v", row)
	}
	refs, err := f.s.ListDependencies(ctx, children[2].ID)
	if err != nil || len(refs) != 2 {
		t.Fatalf("dependencies: %+v, %v", refs, err)
	}
	dependants, err := f.s.ListDependants(ctx, children[0].ID)
	if err != nil || !slices.Equal(dependants, []string{children[1].ID, children[2].ID}) {
		t.Fatalf("dependants: %v, %v", dependants, err)
	}
}

func TestApprovePlanStaleAndTwice(t *testing.T) {
	f := newPlanFix(t)
	p := planOf(slice("a"), slice("b"))
	f.planned(t, p)
	if err := f.approve(t, p, 2); !errors.Is(err, ErrPlanStale) {
		t.Fatalf("wrong round: got %v", err)
	}
	if err := f.approve(t, p, 1); err != nil {
		t.Fatal(err)
	}
	if err := f.approve(t, p, 1); err == nil {
		t.Fatal("a second approve must fail")
	}
	children, _ := f.s.ListChildren(context.Background(), f.item.ID)
	if len(children) != 2 {
		t.Fatalf("the second approve created children: %d", len(children))
	}
}

func TestApproveNeedsABodyPerSlice(t *testing.T) {
	f := newPlanFix(t)
	p := planOf(slice("a"))
	f.planned(t, p)
	if _, err := f.s.ApprovePlan(context.Background(), f.item.ID, PlanDecision{Round: 1, Plan: p}); err == nil {
		t.Fatal("no bodies must fail")
	}
}

func TestRejectPlanWritesTheDecision(t *testing.T) {
	f := newPlanFix(t)
	ctx := context.Background()
	f.planned(t, planOf(slice("a")))
	if _, err := f.s.RejectPlan(ctx, f.item.ID, 2, "split it"); !errors.Is(err, ErrPlanStale) {
		t.Fatalf("wrong round: got %v", err)
	}
	d, err := f.s.RejectPlan(ctx, f.item.ID, 1, "split it")
	if err != nil {
		t.Fatal(err)
	}
	if d.Item.Phase != core.PhaseReady || d.Item.Next != core.StepPlan {
		t.Fatalf("decision: %+v", d.Item)
	}
	row, _ := f.s.LatestPlan(ctx, f.item.ID)
	if row.State != "rejected" || row.Comment != "split it" {
		t.Fatalf("plan row: %+v", row)
	}
	decisions, _ := f.s.ListDecisions(ctx, DecisionFilter{})
	if len(decisions) != 1 || decisions[0].Answer != "split it" || decisions[0].Kind != api.DecisionDecision {
		t.Fatalf("decisions: %+v", decisions)
	}
	if _, err := f.s.RejectPlan(ctx, f.item.ID, 1, "again"); err == nil {
		t.Fatal("a second reject must fail")
	}
}

func TestRejectPlanAtTheLimitKeepsTheGate(t *testing.T) {
	f := newPlanFix(t)
	ctx := context.Background()
	if _, err := f.s.pool.Exec(ctx, `UPDATE work_item SET max_plan_rounds = 1 WHERE id = $1`, f.item.ID); err != nil {
		t.Fatal(err)
	}
	f.planned(t, planOf(slice("a")))
	if _, err := f.s.RejectPlan(ctx, f.item.ID, 1, "no"); err == nil || !strings.Contains(err.Error(), "round limit") {
		t.Fatalf("got %v", err)
	}
	row, _ := f.s.LatestPlan(ctx, f.item.ID)
	got, _ := f.s.GetWorkItem(ctx, f.item.ID)
	if row.State != "proposed" || got.CardReason != core.CardPlanGate {
		t.Fatalf("the rejected reject changed state: %+v %+v", row, got)
	}
}

func TestSecondRoundAfterReject(t *testing.T) {
	f := newPlanFix(t)
	ctx := context.Background()
	f.planned(t, planOf(slice("a")))
	if _, err := f.s.RejectPlan(ctx, f.item.ID, 1, "split it"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Decide(ctx, f.item.ID, scheduler.Event{Kind: scheduler.EventStepStarted, Time: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := f.s.FinishRun(ctx, f.run.ID, RunSucceeded, Usage{}); err != nil {
		t.Fatal(err)
	}
	f.run = f.startRun(t, f.item.ID)
	f.planned(t, planOf(slice("a"), slice("b")))
	row, _ := f.s.LatestPlan(ctx, f.item.ID)
	if row.Round != 2 || len(row.Plan.Slices) != 2 {
		t.Fatalf("second round: %+v", row)
	}
}

func TestWaitsForEmptiesWhenTheDependencyIsDoneNotWhenCancelled(t *testing.T) {
	f := newPlanFix(t)
	ctx := context.Background()
	p := planOf(slice("a"), slice("b", "a"))
	f.planned(t, p)
	if err := f.approve(t, p, 1); err != nil {
		t.Fatal(err)
	}
	children, _ := f.s.ListChildren(ctx, f.item.ID)
	a, b := children[0], children[1]

	if _, err := f.s.Decide(ctx, a.ID, scheduler.Event{Kind: scheduler.EventCancelled}); err != nil {
		t.Fatal(err)
	}
	got, _ := f.s.GetWorkItem(ctx, b.ID)
	if !slices.Equal(got.WaitsFor, []string{a.ID}) {
		t.Fatalf("a cancelled dependency must keep the slice waiting: %v", got.WaitsFor)
	}

	if _, err := f.s.pool.Exec(ctx, `UPDATE work_item SET phase = 'done' WHERE id = $1`, a.ID); err != nil {
		t.Fatal(err)
	}
	got, _ = f.s.GetWorkItem(ctx, b.ID)
	if len(got.WaitsFor) != 0 {
		t.Fatalf("a merged dependency must free the slice: %v", got.WaitsFor)
	}
	open, _ := f.s.ListOpenWorkItems(ctx)
	for _, w := range open {
		if w.ID == b.ID && len(w.WaitsFor) != 0 {
			t.Fatalf("the open list is stale: %v", w.WaitsFor)
		}
	}
}

func TestPauseReachesTheOpenChildren(t *testing.T) {
	f := newPlanFix(t)
	ctx := context.Background()
	p := planOf(slice("a"), slice("b"))
	f.planned(t, p)
	if err := f.approve(t, p, 1); err != nil {
		t.Fatal(err)
	}
	children, _ := f.s.ListChildren(ctx, f.item.ID)
	if _, err := f.s.Decide(ctx, children[0].ID, scheduler.Event{Kind: scheduler.EventCancelled}); err != nil {
		t.Fatal(err)
	}
	if err := f.s.SetWorkItemPause(ctx, f.item.ID, true); err != nil {
		t.Fatal(err)
	}
	children, _ = f.s.ListChildren(ctx, f.item.ID)
	if children[0].Paused || !children[1].Paused {
		t.Fatalf("only the open child pauses: %v %v", children[0].Paused, children[1].Paused)
	}
	if err := f.s.SetWorkItemPause(ctx, f.item.ID, false); err != nil {
		t.Fatal(err)
	}
	children, _ = f.s.ListChildren(ctx, f.item.ID)
	if children[1].Paused {
		t.Fatal("resume must reach the child")
	}
	if err := f.s.SetWorkItemPause(ctx, "missing", true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}

func TestResumingAParentKeepsASliceThatWasPausedAlone(t *testing.T) {
	f := newPlanFix(t)
	ctx := context.Background()
	p := planOf(slice("a"), slice("b"), slice("c"))
	f.planned(t, p)
	if err := f.approve(t, p, 1); err != nil {
		t.Fatal(err)
	}
	children, _ := f.s.ListChildren(ctx, f.item.ID)
	// The owner paused slice a on its own before the parent was paused.
	if err := f.s.SetWorkItemPause(ctx, children[0].ID, true); err != nil {
		t.Fatal(err)
	}
	if err := f.s.SetWorkItemPause(ctx, f.item.ID, true); err != nil {
		t.Fatal(err)
	}
	paused := func() []bool {
		list, _ := f.s.ListChildren(ctx, f.item.ID)
		return []bool{list[0].Paused, list[1].Paused, list[2].Paused}
	}
	if got := paused(); !slices.Equal(got, []bool{true, true, true}) {
		t.Fatalf("after pausing the parent: %v", got)
	}
	if err := f.s.SetWorkItemPause(ctx, f.item.ID, false); err != nil {
		t.Fatal(err)
	}
	if got := paused(); !slices.Equal(got, []bool{true, false, false}) {
		t.Fatalf("after resuming the parent only the slices it paused resume: %v", got)
	}

	// A slice the parent paused and the owner resumed alone stays resumed, and a later
	// pause of the slice is its own.
	if err := f.s.SetWorkItemPause(ctx, f.item.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := f.s.SetWorkItemPause(ctx, children[1].ID, false); err != nil {
		t.Fatal(err)
	}
	if err := f.s.SetWorkItemPause(ctx, children[2].ID, true); err != nil {
		t.Fatal(err)
	}
	if err := f.s.SetWorkItemPause(ctx, f.item.ID, false); err != nil {
		t.Fatal(err)
	}
	if got := paused(); !slices.Equal(got, []bool{true, false, true}) {
		t.Fatalf("a slice paused by the owner after the parent stays paused: %v", got)
	}
}

func TestSlicesOfAPausedParentStartPaused(t *testing.T) {
	f := newPlanFix(t)
	ctx := context.Background()
	p := planOf(slice("a"), slice("b"))
	f.planned(t, p)
	if err := f.s.SetWorkItemPause(ctx, f.item.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := f.approve(t, p, 1); err != nil {
		t.Fatal(err)
	}
	children, _ := f.s.ListChildren(ctx, f.item.ID)
	if !children[0].Paused || !children[1].Paused {
		t.Fatalf("children of a paused parent run: %v %v", children[0].Paused, children[1].Paused)
	}
	if err := f.s.SetWorkItemPause(ctx, f.item.ID, false); err != nil {
		t.Fatal(err)
	}
	children, _ = f.s.ListChildren(ctx, f.item.ID)
	if children[0].Paused || children[1].Paused {
		t.Fatalf("resuming the parent must resume them: %v %v", children[0].Paused, children[1].Paused)
	}
}

func TestStrandedFindsAPlanStepWithoutARun(t *testing.T) {
	f := newPlanFix(t)
	ctx := context.Background()
	if err := f.s.FinishRun(ctx, f.run.ID, RunFailed, Usage{}); err != nil {
		t.Fatal(err)
	}
	ids, err := f.s.StrandedWorkItems(ctx, 0)
	if err != nil || !slices.Equal(ids, []string{f.item.ID}) {
		t.Fatalf("got %v, %v", ids, err)
	}
}

// ---- concept change -----------------------------------------------------------------

func conceptPlan(text string) api.Plan {
	p := planOf(slice("a"), slice("b"))
	p.ConceptChange = &api.ConceptChange{Reason: "The idea adds a part.", Text: text}
	return p
}

func TestConceptChangeIsStoredWithThePlan(t *testing.T) {
	f := newPlanFix(t)
	f.planned(t, conceptPlan("# Concept\n\nNew text.\n"))
	row, err := f.s.LatestPlan(context.Background(), f.item.ID)
	if err != nil {
		t.Fatal(err)
	}
	c := row.Plan.ConceptChange
	if row.ConceptState != api.ConceptProposed || c == nil || c.Reason != "The idea adds a part." ||
		c.Text != "# Concept\n\nNew text.\n" || row.ConceptBaseBlob != f.blob() || row.ConceptBaseBlob == "" {
		t.Fatalf("plan row: %+v", row)
	}
}

func TestAcceptingTheConceptChangeAttachesTheFileToTheFirstSliceWithAnAuditEntry(t *testing.T) {
	f := newPlanFix(t)
	ctx := context.Background()
	p := conceptPlan("# Concept\n\nNew text.\n")
	f.planned(t, p)
	_, err := f.s.ApprovePlan(ctx, f.item.ID, PlanDecision{Round: 1, Plan: p, Bodies: bodiesOf(p), Concept: api.ConceptAccept})
	if err != nil {
		t.Fatal(err)
	}
	children, err := f.s.ListChildren(ctx, f.item.ID)
	if err != nil || len(children) != 2 {
		t.Fatalf("children = %+v, %v", children, err)
	}
	first, second := children[0], children[1]
	file := f.conceptFile(t, first.ID)
	if file == nil || file.Content != "# Concept\n\nNew text.\n" || file.Target != ConceptPath || file.Slug != "concept" ||
		file.State != "pending" || file.BaseBlob != f.blob() || file.BlobSHA != precheck.GitBlobSHA("# Concept\n\nNew text.\n") {
		t.Fatalf("file = %+v", file)
	}
	if !slices.Contains(first.PlannedPaths, ConceptPath) {
		t.Fatalf("planned paths of the first slice: %v", first.PlannedPaths)
	}
	if f.conceptFile(t, second.ID) != nil || slices.Contains(second.PlannedPaths, ConceptPath) {
		t.Fatalf("the second slice carries the concept: %+v", second)
	}
	row, _ := f.s.LatestPlan(ctx, f.item.ID)
	if row.ConceptState != api.ConceptAccepted {
		t.Fatalf("state: %s", row.ConceptState)
	}
	audit, _ := f.s.ListAudit(ctx, f.item.ID)
	var found bool
	for _, a := range audit {
		found = found || (a.Event == "concept_updated" && strings.Contains(a.Reason, "The idea adds a part."))
	}
	if !found {
		t.Fatalf("no concept audit entry: %+v", audit)
	}
}

func TestAConceptChangeOfASingleSliceIsAttachedToTheItemItself(t *testing.T) {
	f := newPlanFix(t)
	ctx := context.Background()
	p := conceptPlan("# Concept\n\nNew text.\n")
	p.Slices = p.Slices[:1]
	f.planned(t, p)
	if _, err := f.s.ApprovePlan(ctx, f.item.ID, PlanDecision{Round: 1, Plan: p, Bodies: bodiesOf(p), Concept: api.ConceptAccept}); err != nil {
		t.Fatal(err)
	}
	if file := f.conceptFile(t, f.item.ID); file == nil || file.Content != "# Concept\n\nNew text.\n" {
		t.Fatalf("file = %+v", file)
	}
	got, _ := f.s.GetWorkItem(ctx, f.item.ID)
	if !slices.Contains(got.PlannedPaths, ConceptPath) {
		t.Fatalf("planned paths: %v", got.PlannedPaths)
	}
}

func TestAConceptFileTakesTheNameConceptBeforeARecordOfThatName(t *testing.T) {
	f := newPlanFix(t)
	ctx := context.Background()
	p := planOf(slice("a"))
	p.ConceptChange = &api.ConceptChange{Reason: "r", Text: "# Concept\n\nNew.\n"}
	p.ADRs = []api.ADRProposal{{Title: "Concept", Context: "c", Decision: "d", Consequences: "e"}}
	f.planned(t, p)
	_, err := f.s.ApprovePlan(ctx, f.item.ID, PlanDecision{Round: 1, Plan: p, Bodies: bodiesOf(p), Concept: api.ConceptAccept,
		Records: []PlanRecord{{Accept: true, Proposal: p.ADRs[0], Slice: "a", Slug: "concept", Content: "record\n"}}})
	if err != nil {
		t.Fatal(err)
	}
	files, err := f.s.WorkItemFiles(ctx, f.item.ID)
	if err != nil || len(files) != 2 || files[0].Kind != FileKindConcept || files[0].Slug != "concept" || files[1].Slug != "concept-2" {
		t.Fatalf("files = %+v, %v", files, err)
	}
}

func TestDroppingTheConceptFileRemovesThePathAndIsRepeatable(t *testing.T) {
	f := newPlanFix(t)
	ctx := context.Background()
	p := conceptPlan("# Concept\n\nNew text.\n")
	f.planned(t, p)
	if _, err := f.s.ApprovePlan(ctx, f.item.ID, PlanDecision{Round: 1, Plan: p, Bodies: bodiesOf(p), Concept: api.ConceptAccept}); err != nil {
		t.Fatal(err)
	}
	children, _ := f.s.ListChildren(ctx, f.item.ID)
	dropped, err := f.s.DropConceptFiles(ctx, children[0].ID)
	if err != nil || !dropped {
		t.Fatalf("dropped = %v, %v", dropped, err)
	}
	if f.conceptFile(t, children[0].ID) != nil {
		t.Fatal("the dropped file is still wanted")
	}
	got, _ := f.s.GetWorkItem(ctx, children[0].ID)
	if slices.Contains(got.PlannedPaths, ConceptPath) {
		t.Fatalf("planned paths: %v", got.PlannedPaths)
	}
	if dropped, err := f.s.DropConceptFiles(ctx, children[0].ID); err != nil || dropped {
		t.Fatalf("second drop = %v, %v", dropped, err)
	}
}

func TestDroppingTheConceptFileKeepsAPathThatThePlanNamed(t *testing.T) {
	f := newPlanFix(t)
	ctx := context.Background()
	p := conceptPlan("# Concept\n\nNew text.\n")
	p.Slices[0].PlannedPaths = append(p.Slices[0].PlannedPaths, ConceptPath)
	f.planned(t, p)
	if _, err := f.s.ApprovePlan(ctx, f.item.ID, PlanDecision{Round: 1, Plan: p, Bodies: bodiesOf(p), Concept: api.ConceptAccept}); err != nil {
		t.Fatal(err)
	}
	children, _ := f.s.ListChildren(ctx, f.item.ID)
	if dropped, err := f.s.DropConceptFiles(ctx, children[0].ID); err != nil || !dropped {
		t.Fatalf("dropped = %v, %v", dropped, err)
	}
	got, _ := f.s.GetWorkItem(ctx, children[0].ID)
	if !slices.Contains(got.PlannedPaths, ConceptPath) {
		t.Fatalf("the path of the plan was removed: %v", got.PlannedPaths)
	}
}

func TestAReadOfTheRepositoryTurnsTheConceptFileWritten(t *testing.T) {
	f := newPlanFix(t)
	ctx := context.Background()
	p := conceptPlan("# Concept\n\nNew text.\n")
	f.planned(t, p)
	if _, err := f.s.ApprovePlan(ctx, f.item.ID, PlanDecision{Round: 1, Plan: p, Bodies: bodiesOf(p), Concept: api.ConceptAccept}); err != nil {
		t.Fatal(err)
	}
	children, _ := f.s.ListChildren(ctx, f.item.ID)
	f.setConcept(t, "# Concept\n\nOther text.\n")
	if pending, _ := f.s.PendingWorkItemFiles(ctx, children[0].ID); len(pending) != 1 {
		t.Fatalf("another text must not turn the file written: %+v", pending)
	}
	f.setConcept(t, "# Concept\n\nNew text.\n")
	if pending, _ := f.s.PendingWorkItemFiles(ctx, children[0].ID); len(pending) != 0 {
		t.Fatalf("pending = %+v", pending)
	}
}

func TestAcceptingAnEditedConceptWritesTheEdit(t *testing.T) {
	f := newPlanFix(t)
	ctx := context.Background()
	p := conceptPlan("# Concept\n\nProposed.\n")
	f.planned(t, p)
	_, err := f.s.ApprovePlan(ctx, f.item.ID, PlanDecision{Round: 1, Plan: p, Bodies: bodiesOf(p),
		Concept: api.ConceptAccept, ConceptText: "# Concept\n\nEdited.\n"})
	if err != nil {
		t.Fatal(err)
	}
	children, _ := f.s.ListChildren(ctx, f.item.ID)
	if file := f.conceptFile(t, children[0].ID); file == nil || file.Content != "# Concept\n\nEdited.\n" {
		t.Fatalf("file = %+v", file)
	}
	row, _ := f.s.LatestPlan(ctx, f.item.ID)
	if row.Plan.ConceptChange.Text != "# Concept\n\nEdited.\n" {
		t.Fatalf("the row must keep the accepted text: %q", row.Plan.ConceptChange.Text)
	}
	audit, _ := f.s.ListAudit(ctx, f.item.ID)
	if last := audit[len(audit)-1]; !strings.Contains(last.Reason, "with edits") {
		t.Fatalf("audit: %+v", audit)
	}
}

func TestRejectingTheConceptChangeKeepsTheConceptAndApprovesThePlan(t *testing.T) {
	f := newPlanFix(t)
	ctx := context.Background()
	p := conceptPlan("# Concept\n\nNew text.\n")
	f.planned(t, p)
	d, err := f.s.ApprovePlan(ctx, f.item.ID, PlanDecision{Round: 1, Plan: p, Bodies: bodiesOf(p), Concept: api.ConceptReject})
	if err != nil {
		t.Fatal(err)
	}
	if d.Item.Phase != core.PhaseWaitingChildren {
		t.Fatalf("phase: %s", d.Item.Phase)
	}
	children, _ := f.s.ListChildren(ctx, f.item.ID)
	if f.conceptFile(t, children[0].ID) != nil {
		t.Fatal("a rejected change attached a file")
	}
	row, _ := f.s.LatestPlan(ctx, f.item.ID)
	if row.ConceptState != api.ConceptRejected || row.State != "approved" {
		t.Fatalf("row: %+v", row)
	}
}

func TestAChangedConceptStopsTheAcceptAndRollsEverythingBack(t *testing.T) {
	f := newPlanFix(t)
	ctx := context.Background()
	p := conceptPlan("# Concept\n\nNew text.\n")
	f.planned(t, p)
	f.setConcept(t, "# Concept\n\nSomeone else wrote this.\n")
	_, err := f.s.ApprovePlan(ctx, f.item.ID, PlanDecision{Round: 1, Plan: p, Bodies: bodiesOf(p), Concept: api.ConceptAccept})
	if !errors.Is(err, ErrConceptStale) {
		t.Fatalf("got %v", err)
	}
	got, _ := f.s.GetWorkItem(ctx, f.item.ID)
	children, _ := f.s.ListChildren(ctx, f.item.ID)
	row, _ := f.s.LatestPlan(ctx, f.item.ID)
	if got.CardReason != core.CardPlanGate || len(children) != 0 || row.State != "proposed" {
		t.Fatalf("the failed accept left state behind: %+v %d %+v", got, len(children), row)
	}
	if files, _ := f.s.WorkItemFiles(ctx, f.item.ID); len(files) != 0 {
		t.Fatalf("the failed accept attached files: %+v", files)
	}

	// The owner can reject the change and approve the plan.
	if _, err := f.s.ApprovePlan(ctx, f.item.ID, PlanDecision{Round: 1, Plan: p, Bodies: bodiesOf(p), Concept: api.ConceptReject}); err != nil {
		t.Fatal(err)
	}
}

func TestAConceptDecisionIsRequiredWhenAChangeIsProposed(t *testing.T) {
	f := newPlanFix(t)
	p := conceptPlan("# Concept\n\nNew text.\n")
	f.planned(t, p)
	ctx := context.Background()
	for _, a := range []PlanDecision{
		{Round: 1, Plan: p, Bodies: bodiesOf(p)},
		{Round: 1, Plan: p, Bodies: bodiesOf(p), Concept: "maybe"},
		{Round: 1, Plan: p, Bodies: bodiesOf(p), Concept: api.ConceptReject, ConceptText: "x"},
	} {
		if _, err := f.s.ApprovePlan(ctx, f.item.ID, a); !errors.Is(err, ErrConceptDecision) {
			t.Fatalf("%+v: got %v", a, err)
		}
	}
	got, _ := f.s.GetWorkItem(ctx, f.item.ID)
	if got.CardReason != core.CardPlanGate {
		t.Fatalf("a refused decision changed the item: %+v", got)
	}
}

func TestAConceptDecisionWithoutAProposalIsRefused(t *testing.T) {
	f := newPlanFix(t)
	p := planOf(slice("a"))
	f.planned(t, p)
	_, err := f.s.ApprovePlan(context.Background(), f.item.ID,
		PlanDecision{Round: 1, Plan: p, Bodies: bodiesOf(p), Concept: api.ConceptAccept})
	if !errors.Is(err, ErrConceptDecision) {
		t.Fatalf("got %v", err)
	}
}

func TestSendingThePlanBackDiscardsTheConceptChange(t *testing.T) {
	f := newPlanFix(t)
	ctx := context.Background()
	f.planned(t, conceptPlan("# Concept\n\nNew text.\n"))
	if _, err := f.s.RejectPlan(ctx, f.item.ID, 1, "rethink"); err != nil {
		t.Fatal(err)
	}
	row, _ := f.s.LatestPlan(ctx, f.item.ID)
	if row.ConceptState != api.ConceptRejected || row.State != "rejected" {
		t.Fatalf("row: %+v", row)
	}
	if files, _ := f.s.WorkItemFiles(ctx, f.item.ID); len(files) != 0 {
		t.Fatalf("files = %+v", files)
	}
}

func TestAConceptThatDidNotExistAcceptsAgainstAnEmptyBlob(t *testing.T) {
	f := newPlanFix(t)
	ctx := context.Background()
	f.setConcept(t, "")
	p := conceptPlan("# Concept\n\nFirst.\n")
	f.planned(t, p)
	// The file appears before the owner decides.
	f.setConcept(t, "# Concept\n\nSomeone was faster.\n")
	_, err := f.s.ApprovePlan(ctx, f.item.ID, PlanDecision{Round: 1, Plan: p, Bodies: bodiesOf(p), Concept: api.ConceptAccept})
	if !errors.Is(err, ErrConceptStale) {
		t.Fatalf("got %v", err)
	}
}
