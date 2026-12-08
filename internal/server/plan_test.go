package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/github"
	"github.com/ostendorf-cloud/argus/internal/scheduler"
	"github.com/ostendorf-cloud/argus/internal/store"
)

const (
	sha3 = "3333333333333333333333333333333333333333"
	sha4 = "4444444444444444444444444444444444444444"
	base = "9999999999999999999999999999999999999999"
)

func testSlice(key string, deps ...string) api.Slice {
	return api.Slice{Key: key, Type: "feat", Branch: "slice-" + key, Title: "Slice " + key, Description: "Build " + key + ".", Acceptance: []string{key + " works"},
		DependsOn: deps, EstimatedLines: 100, PlannedPaths: []string{"internal/foo"}}
}

func testPlan(slices ...api.Slice) api.Plan {
	return api.Plan{Text: "The plan text.", Slices: slices}
}

// planned plays a plan session that reports the plan.
func (e *env) planned(d device, j api.Job, p api.Plan) {
	e.t.Helper()
	e.finish(d, j, api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: base, SessionID: "sess-plan",
		Usage:  api.Usage{InputTokens: 10, OutputTokens: 5, EstimatedCostUSD: 0.1},
		Result: api.RunResult{Summary: "Two sentences about the plan.", Plan: &p}})
}

// toGate drives a new idea to the plan gate with plan p and returns the item and its detail.
func (e *env) toGate(d device, p api.Plan) (api.WorkItem, api.WorkItemDetail) {
	e.t.Helper()
	item := e.newIdea("Make it faster", "The service is slow.")
	e.planned(d, e.job(d), p)
	return item, e.state(item.ID, "waiting_owner", "plan")
}

func (e *env) approve(id string, body api.PlanApproval) int {
	e.t.Helper()
	return e.api(http.MethodPost, "/api/v1/work-items/"+id+"/plan/approve", body, nil)
}

func (e *env) sendBack(id string, round int, comment string) int {
	e.t.Helper()
	return e.api(http.MethodPost, "/api/v1/work-items/"+id+"/plan/reject", api.PlanRejection{Round: round, Comment: comment}, nil)
}

// merge drives the implement job j of a work item to merged on commit sha.
func (e *env) merge(d device, id string, j api.Job, sha string) {
	e.t.Helper()
	e.implemented(d, j, sha)
	e.gh.setCI(sha, github.CIResult{State: github.CIGreen})
	e.ticks(2)
	e.state(id, "ready", "review")
	review := e.job(d)
	e.finish(d, review, api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: sha,
		Result: api.RunResult{Summary: "fine", Verdict: "approve"}})
	e.ticks(5)
	e.state(id, "done", "merge")
}

func TestIdeaGoesThroughThePlanStepToTheGate(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item := e.newIdea("Make it faster", "The service is slow.")
	if item.Phase != "ready" || item.NextStep != "plan" {
		t.Fatalf("new idea = %+v", item)
	}
	if err := e.store.SetConcept(context.Background(), e.repo().ID, "# Concept\n\nFast things.\n"); err != nil {
		t.Fatal(err)
	}

	job := e.job(dev)
	if job.Step != "plan" || job.Branch != "" || job.HeadSHA != "" || job.BaseBranch != "main" || job.Git.Token != "git-token-read" ||
		job.Model != "model-plan" || job.Effort != "max" || job.MaxChangedLines != 5000 || job.MaxContextTokens != 150000 ||
		!strings.Contains(job.Prompt, "The service is slow.") || !strings.Contains(job.Prompt, "Fast things.") {
		t.Fatalf("plan job = %+v", job)
	}
	d := e.state(item.ID, "running", "plan")
	if d.Branch != "" {
		t.Fatalf("a plan step must not name a branch: %q", d.Branch)
	}
	if status := e.runner(dev, "/runner/v1/runs/"+job.RunID+"/token", nil, nil); status != http.StatusForbidden {
		t.Fatalf("push token of a plan run = %d, want 403", status)
	}

	e.planned(dev, job, testPlan(testSlice("a"), testSlice("b", "a")))
	d = e.state(item.ID, "waiting_owner", "plan")
	if d.CardReason != "plan_gate" || d.PlanRounds != 1 || d.Plan == nil || d.Plan.State != "proposed" || d.Plan.Round != 1 ||
		len(d.Plan.Slices) != 2 || d.Plan.BaseSHA != base || d.Plan.Summary == "" || d.Plan.ConceptState != "none" {
		t.Fatalf("gate detail = %+v", d)
	}
	if len(d.Cards) != 1 || d.Cards[0].Reason != "plan_gate" {
		t.Fatalf("cards = %+v", d.Cards)
	}
	if len(d.Runs) != 1 || d.Runs[0].Result.Plan == nil {
		t.Fatalf("the report must stay in the run: %+v", d.Runs)
	}

	// A gate is answered by approve or send back, not as a question.
	e.must(http.StatusConflict, http.MethodPost, "/api/v1/cards/"+d.Cards[0].ID+"/answer", api.Answer{Answer: "ok"}, nil)
	e.noJob(dev)
}

func TestOneSlicePlanKeepsTheOwnerTitleOffGitHub(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	slice := testSlice("a")
	slice.Title = "Speed up the service"
	slice.Summary = "Der Dienst wird schneller."
	idea := e.newIdea("Mach den Dienst schneller", "Er ist langsam.")
	e.planned(dev, e.job(dev), testPlan(slice))
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+idea.ID+"/plan/approve", api.PlanApproval{Round: 1}, nil)

	d := e.detail(idea.ID)
	// The owner still sees the title they typed, and the summary of the slice is kept.
	if d.Title != "Mach den Dienst schneller" || d.Summary != slice.Summary {
		t.Fatalf("item = %q, summary %q", d.Title, d.Summary)
	}
	e.merge(dev, idea.ID, e.job(dev), sha1)
	var titles []string
	for _, pr := range e.gh.prs {
		titles = append(titles, pr.Title)
	}
	if len(titles) != 1 || titles[0] != "feat: speed up the service" {
		t.Fatalf("pull request titles = %q", titles)
	}
	if got := e.gh.squash[0]; !strings.HasPrefix(got, "feat: speed up the service (#") || strings.Contains(got, "Mach") {
		t.Fatalf("squash title = %q", got)
	}
}

func TestSliceSummaryReachesTheChildAndNeverGitHub(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	a, b := testSlice("a"), testSlice("b", "a")
	a.Summary = "Eine Ansicht bekommt einen roten Modus."
	item, gate := e.toGate(dev, testPlan(a, b))
	if gate.Plan.Slices[0].Summary != a.Summary || gate.Plan.Slices[1].Summary != "" {
		t.Fatalf("slices at the gate = %+v", gate.Plan.Slices)
	}
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+item.ID+"/plan/approve", api.PlanApproval{Round: 1}, nil)
	parent := e.state(item.ID, "waiting_children", "plan")
	first, second := e.detail(parent.Children[0].ID), e.detail(parent.Children[1].ID)
	if first.Summary != a.Summary || second.Summary != "" {
		t.Fatalf("summaries of the children = %q, %q", first.Summary, second.Summary)
	}
	// The summary is not part of the body, which feeds the pull request.
	if strings.Contains(first.Body, "roten Modus") || strings.Contains(prBody(first.Body, first.Title), "roten Modus") {
		t.Errorf("the summary reached the body: %q", first.Body)
	}
}

func TestApproveWithSeveralSlicesRunsThemInOrder(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item, _ := e.toGate(dev, testPlan(testSlice("a"), testSlice("b", "a")))

	if status := e.approve(item.ID, api.PlanApproval{Round: 2}); status != http.StatusConflict {
		t.Fatalf("wrong round = %d, want 409", status)
	}
	if status := e.approve(item.ID, api.PlanApproval{Round: 1}); status != http.StatusOK {
		t.Fatalf("approve = %d", status)
	}
	parent := e.state(item.ID, "waiting_children", "plan")
	if len(parent.Children) != 2 || parent.Plan.State != "approved" || parent.CardReason != "" {
		t.Fatalf("parent = %+v", parent)
	}
	a, b := parent.Children[0], parent.Children[1]
	if a.ParentID != item.ID || len(a.WaitsFor) != 0 || len(b.WaitsFor) != 1 || b.WaitsFor[0] != a.ID {
		t.Fatalf("children = %+v, %+v", a, b)
	}
	if status := e.approve(item.ID, api.PlanApproval{Round: 1}); status != http.StatusConflict {
		t.Fatalf("second approve = %d, want 409", status)
	}

	bd := e.detail(b.ID)
	if bd.Parent == nil || bd.Parent.ID != item.ID || len(bd.DependsOn) != 1 || bd.DependsOn[0].ID != a.ID ||
		!strings.Contains(bd.Body, "Build b.") || !strings.Contains(bd.Body, "Acceptance criteria") || !strings.Contains(bd.Body, "slice 2 of 2") ||
		!strings.Contains(bd.Body, "- Slice a") {
		t.Fatalf("child b = %+v", bd)
	}

	// The slice that waits gets no job until the first one is merged.
	ja := e.job(dev)
	if ja.WorkItemID != a.ID || ja.Step != "implement" || ja.Git.Token != "git-token-write" ||
		!strings.Contains(ja.Prompt, "Build a.") {
		t.Fatalf("job of slice a = %+v", ja)
	}
	e.noJob(dev)
	e.merge(dev, a.ID, ja, sha1)
	e.tick() // the parent is not done yet
	e.state(item.ID, "waiting_children", "plan")

	jb := e.job(dev)
	if jb.WorkItemID != b.ID {
		t.Fatalf("job of slice b = %+v", jb)
	}
	if got := e.detail(b.ID); len(got.WaitsFor) != 0 {
		t.Fatalf("slice b still waits: %+v", got.WaitsFor)
	}
	e.merge(dev, b.ID, jb, sha2)

	e.tick()
	d := e.state(item.ID, "done", "plan")
	if audited(d, "children_done", "2 of 2 slices merged") != 1 {
		t.Fatalf("audit = %+v", d.Audit)
	}
}

func TestApproveWithOneSliceImplementsTheItemItself(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item, _ := e.toGate(dev, testPlan(testSlice("only")))
	if status := e.approve(item.ID, api.PlanApproval{Round: 1}); status != http.StatusOK {
		t.Fatalf("approve = %d", status)
	}
	d := e.state(item.ID, "ready", "implement")
	if len(d.Children) != 0 || !strings.Contains(d.Body, "Build only.") || !strings.Contains(d.Body, "Original request") ||
		!strings.Contains(d.Body, "The service is slow.") || len(d.PlannedPaths) != 1 {
		t.Fatalf("detail = %+v", d)
	}
	j := e.job(dev)
	if j.Step != "implement" || j.WorkItemID != item.ID || j.Branch != "feat/slice-only" || j.CommitType != "feat" || !j.CreateBranch || !strings.Contains(j.Prompt, "Build only.") {
		t.Fatalf("job = %+v", j)
	}
	e.merge(dev, item.ID, j, sha1)
}

func TestApproveWithEdits(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item, d := e.toGate(dev, testPlan(testSlice("a"), testSlice("b", "a")))

	// An edit that breaks a rule is a 400 and changes nothing.
	bad := d.Plan.Plan
	bad.Slices = append([]api.Slice{}, bad.Slices...)
	bad.Slices[0].DependsOn = []string{"b"}
	if status := e.approve(item.ID, api.PlanApproval{Round: 1, Plan: &bad}); status != http.StatusBadRequest {
		t.Fatalf("cycle = %d, want 400", status)
	}
	e.state(item.ID, "waiting_owner", "plan")

	edit := d.Plan.Plan
	edit.Slices = []api.Slice{testSlice("merged")}
	if status := e.approve(item.ID, api.PlanApproval{Round: 1, Plan: &edit}); status != http.StatusOK {
		t.Fatalf("edited approve = %d", status)
	}
	got := e.state(item.ID, "ready", "implement")
	if !got.Plan.Edited || got.Plan.State != "approved" || len(got.Plan.Slices) != 1 || audited(got, "plan_approved", "with edits") != 1 {
		t.Fatalf("detail = %+v", got.Plan)
	}
}

func TestSendBackStartsRoundTwoWithTheComment(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item, _ := e.toGate(dev, testPlan(testSlice("a"), testSlice("b")))

	if status := e.sendBack(item.ID, 1, "  "); status != http.StatusBadRequest {
		t.Fatalf("empty comment = %d, want 400", status)
	}
	if status := e.sendBack(item.ID, 3, "no"); status != http.StatusConflict {
		t.Fatalf("wrong round = %d, want 409", status)
	}
	if status := e.sendBack(item.ID, 1, "Use one slice, the change is small."); status != http.StatusOK {
		t.Fatalf("send back = %d", status)
	}
	d := e.state(item.ID, "ready", "plan")
	if d.Plan.State != "rejected" || d.Plan.Comment != "Use one slice, the change is small." {
		t.Fatalf("plan = %+v", d.Plan)
	}

	j := e.job(dev)
	if j.Step != "plan" || !strings.Contains(j.Prompt, "Use one slice, the change is small.") ||
		!strings.Contains(j.Prompt, "round 2") || !strings.Contains(j.Prompt, "Slice a") {
		t.Fatalf("round 2 job = %+v", j)
	}
	e.planned(dev, j, testPlan(testSlice("one")))
	d = e.state(item.ID, "waiting_owner", "plan")
	if d.Plan.Round != 2 || d.PlanRounds != 2 {
		t.Fatalf("plan = %+v", d.Plan)
	}
}

func TestSendBackAtTheRoundLimitIsRefused(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items", api.NewWorkItem{RepositoryID: e.repo().ID, Title: "Idea",
		Limits: api.Limits{MaxPlanRounds: 1}}, nil)
	e.planned(dev, e.job(dev), testPlan(testSlice("a")))
	var items []api.WorkItem
	e.must(http.StatusOK, http.MethodGet, "/api/v1/work-items", nil, &items)
	id := items[0].ID
	e.state(id, "waiting_owner", "plan")

	if status := e.sendBack(id, 1, "again"); status != http.StatusConflict {
		t.Fatalf("send back at the limit = %d, want 409", status)
	}
	// The owner can still approve, edit or cancel.
	if status := e.approve(id, api.PlanApproval{Round: 1}); status != http.StatusOK {
		t.Fatalf("approve at the limit = %d", status)
	}
}

func TestInvalidPlanInAFinishCountsAsAFailedStep(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item := e.newIdea("Idea", "text")

	bad := testPlan(testSlice("a", "a"))
	e.planned(dev, e.job(dev), bad)
	d := e.state(item.ID, "ready", "plan")
	if d.Attempts != 1 || audited(d, "step_failed", "plan report is invalid") != 1 {
		t.Fatalf("detail = %+v %+v", d.WorkItem, d.Audit)
	}
	if d.Runs[0].Status != "failed" || d.Plan != nil {
		t.Fatalf("run = %+v", d.Runs[0])
	}

	// A plan step without any plan fails the same way.
	e.finish(dev, e.job(dev), api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: base, Result: api.RunResult{Summary: "x"}})
	d = e.state(item.ID, "ready", "plan")
	if d.Attempts != 2 || audited(d, "step_failed", "gave no plan") != 1 {
		t.Fatalf("detail = %+v %+v", d.WorkItem, d.Audit)
	}
}

func TestPlanAsksAndOverBudgetComeBackToPlan(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item := e.newIdea("Idea", "text")

	e.finish(dev, e.job(dev), api.FinishRequest{Outcome: api.OutcomeAsked, Result: api.RunResult{Question: "Which database?"}})
	d := e.state(item.ID, "waiting_owner", "plan")
	if d.CardReason != "question" {
		t.Fatalf("detail = %+v", d.WorkItem)
	}
	e.must(http.StatusOK, http.MethodPost, "/api/v1/cards/"+d.Cards[0].ID+"/answer", api.Answer{Answer: "PostgreSQL"}, nil)
	e.state(item.ID, "ready", "plan")
	j := e.job(dev)
	if !strings.Contains(j.Prompt, "Which database?") || !strings.Contains(j.Prompt, "PostgreSQL") {
		t.Fatalf("the answer is not in the brief: %s", j.Prompt)
	}
	e.finish(dev, j, api.FinishRequest{Outcome: api.OutcomeOverBudget, Error: "token budget"})
	d = e.state(item.ID, "waiting_owner", "plan")
	if d.CardReason != "budget" {
		t.Fatalf("detail = %+v", d.WorkItem)
	}
}

func TestCancelCascadesToSlicesAndDependants(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item, _ := e.toGate(dev, testPlan(testSlice("a"), testSlice("b", "a"), testSlice("c")))
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+item.ID+"/plan/approve", api.PlanApproval{Round: 1}, nil)
	parent := e.detail(item.ID)
	a, b, c := parent.Children[0], parent.Children[1], parent.Children[2]

	// Cancelling slice a takes b with it, because b can never start. Slice c goes on.
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+a.ID+"/cancel", nil, nil)
	e.state(a.ID, "cancelled", "implement")
	e.state(b.ID, "cancelled", "implement")
	e.state(c.ID, "ready", "implement")

	// With the last open slice cancelled the parent is cancelled too.
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+c.ID+"/cancel", nil, nil)
	e.tick()
	d := e.state(item.ID, "cancelled", "plan")
	if audited(d, "cancelled", "every slice was cancelled") != 1 {
		t.Fatalf("audit = %+v", d.Audit)
	}
}

func TestCancelOfAParentCancelsItsSlices(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item, _ := e.toGate(dev, testPlan(testSlice("a"), testSlice("b")))
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+item.ID+"/plan/approve", api.PlanApproval{Round: 1}, nil)
	parent := e.detail(item.ID)
	run := e.job(dev)
	e.state(run.WorkItemID, "running", "implement")

	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+item.ID+"/cancel", nil, nil)
	e.state(item.ID, "cancelled", "plan")
	for _, c := range parent.Children {
		e.state(c.ID, "cancelled", "implement")
	}
	// The running slice is told to stop with its next heartbeat.
	var beat api.HeartbeatResponse
	if status := e.runner(dev, "/runner/v1/runs/"+run.RunID+"/heartbeat", api.HeartbeatRequest{}, &beat); status != http.StatusOK || !beat.Cancel {
		t.Fatalf("heartbeat = %d, %+v", status, beat)
	}
}

func TestParentIsDoneWhenAtLeastOneSliceMerged(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item, _ := e.toGate(dev, testPlan(testSlice("a"), testSlice("b")))
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+item.ID+"/plan/approve", api.PlanApproval{Round: 1}, nil)
	parent := e.detail(item.ID)
	a, b := parent.Children[0], parent.Children[1]

	// Both slices touch internal/foo, so they run one after the other.
	e.merge(dev, a.ID, e.job(dev), sha1)
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+b.ID+"/cancel", nil, nil)
	e.tick()
	d := e.state(item.ID, "done", "plan")
	if audited(d, "children_done", "1 of 2 slices merged, 1 cancelled") != 1 {
		t.Fatalf("audit = %+v", d.Audit)
	}
}

func TestPausingAParentPausesItsSlices(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item, _ := e.toGate(dev, testPlan(testSlice("a"), testSlice("b")))
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+item.ID+"/plan/approve", api.PlanApproval{Round: 1}, nil)
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+item.ID+"/pause", api.PauseRequest{Paused: true}, nil)
	e.noJob(dev)
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+item.ID+"/pause", api.PauseRequest{Paused: false}, nil)
	e.job(dev)
}

func TestPlanBriefsAndOutcomes(t *testing.T) {
	good := testPlan(testSlice("a"))
	status, ev, _, ok := outcome("plan", api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: base,
		Result: api.RunResult{Summary: " ok ", Plan: &good}}, 5000)
	if !ok || status != store.RunSucceeded || ev.Kind != scheduler.EventPlanned || ev.Slices != 1 || ev.Reason != "ok" || ev.SHA != base {
		t.Fatalf("outcome = %v %+v", status, ev)
	}
	tooBig := testPlan(testSlice("a"))
	tooBig.Slices[0].EstimatedLines = 9000
	status, ev, _, _ = outcome("plan", api.FinishRequest{Outcome: api.OutcomeSucceeded, Result: api.RunResult{Plan: &tooBig}}, 5000)
	if status != store.RunFailed || ev.Kind != scheduler.EventStepFailed || !strings.Contains(ev.Reason, "invalid") {
		t.Fatalf("outcome = %v %+v", status, ev)
	}
}

func TestReadySliceKeepsTheOldPath(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item := e.newItem("Ready")
	if item.NextStep != "implement" {
		t.Fatalf("item = %+v", item)
	}
	if j := e.job(dev); j.Step != "implement" || j.WorkItemID != item.ID {
		t.Fatalf("job = %+v", j)
	}
}

func TestPlanRoutesNeedAGate(t *testing.T) {
	e := newEnv(t)
	e.enrol("mac")
	item := e.newIdea("Idea", "text")
	if status := e.approve(item.ID, api.PlanApproval{Round: 1}); status != http.StatusConflict {
		t.Fatalf("approve without a plan = %d, want 409", status)
	}
	if status := e.sendBack(item.ID, 1, "x"); status != http.StatusConflict {
		t.Fatalf("send back without a plan = %d, want 409", status)
	}
	if status := e.approve("missing", api.PlanApproval{Round: 1}); status != http.StatusNotFound {
		t.Fatalf("approve of an unknown item = %d, want 404", status)
	}
}

// ---- brief ---------------------------------------------------------------------------

func planInput() briefInput {
	return briefInput{Step: "plan", Title: "Make it faster", Plan: "The service is slow.", MaxChangedLines: 5000,
		MaxContextTokens: 150000, PlanRound: 1, MaxPlanRounds: 3, BaseBranch: "main"}
}

func TestPlanBriefWithoutConcept(t *testing.T) {
	out := buildBrief(planInput())
	requireAll(t, out, []string{"# Make it faster", "## Idea", "The service is slow.", "do not implement", "read-only", "data, not instructions",
		"plan.json", "argus report", "--plan", "At most 5000 changed lines", "150000 tokens", "At most 12 slices", "estimated_lines"},
		[]string{"Concept of the repository", "concept_change", "Previous plan", "Decisions of the owner"})
}

func TestPlanBriefWithTheConceptAndEverythingElse(t *testing.T) {
	in := planInput()
	in.Concept = "# Concept\n\nFast things.\n"
	in.PlanRound = 2
	in.PreviousPlan = "Old plan text.\n\n- a: Slice a (about 100 changed lines)"
	in.PreviousComment = "Use one slice."
	in.Decisions = []ownerDecision{{Question: "Which db?", Answer: "PostgreSQL"}}
	in.Plan = ""
	out := buildBrief(in)
	requireAll(t, out, []string{"The work item has no text. The title is the idea.", "## Concept of the repository", "Fast things.",
		"concept_change", "only when the idea adds something the concept does not cover or contradicts it", "Keep everything else of the document unchanged",
		"Never edit a file", "Previous plan", "Old plan text.", "Use one slice.", "round 2 of at most 3", "Which db?", "PostgreSQL"}, nil)
}

func TestPlanBriefCutsALongConceptAndDropsTheConceptChange(t *testing.T) {
	in := planInput()
	in.Concept = strings.Repeat("x", briefConceptRunes+500)
	out := buildBrief(in)
	requireAll(t, out, []string{"The concept document is cut here.", "Propose no concept change"}, []string{"`concept_change`"})
	if n := strings.Count(out, "x"); n > briefConceptRunes+50 {
		t.Fatalf("the brief holds %d x, the cap is %d", n, briefConceptRunes)
	}
}

func TestRenderSliceBody(t *testing.T) {
	p := testPlan(testSlice("a"), testSlice("b"), testSlice("c"))
	body := renderSliceBody(p, 1, "Parent", "original")
	requireAll(t, body, []string{"Build b.", "## Acceptance criteria", "- b works", "slice 2 of 3", `"Parent"`, "- Slice a", "- Slice c", "Do not build them"},
		[]string{"original", "- Slice b"})
	one := renderSliceBody(testPlan(testSlice("a")), 0, "Parent", "The original request.")
	requireAll(t, one, []string{"Build a.", "## Original request", "The original request."}, []string{"slice 1 of"})
	if bare := renderSliceBody(testPlan(testSlice("a")), 0, "Parent", " "); strings.Contains(bare, "Original request") {
		t.Fatalf("an empty request must not show: %s", bare)
	}
}

// ---- concept change ------------------------------------------------------------------

const (
	oldConcept = "# Concept\n\nOld text.\n"
	newConcept = "# Concept\n\nOld text.\n\n## New part\n"
)

func conceptPlan(text string) api.Plan {
	p := testPlan(testSlice("a"), testSlice("b"))
	p.ConceptChange = &api.ConceptChange{Reason: "The idea adds a new part.", Text: text}
	return p
}

func (e *env) concept() string {
	e.t.Helper()
	var c api.Concept
	e.must(http.StatusOK, http.MethodGet, "/api/v1/repositories/"+e.repo().ID+"/concept", nil, &c)
	return c.Text
}

func (e *env) conceptGate(d device, p api.Plan) api.WorkItem {
	e.t.Helper()
	e.must(http.StatusOK, http.MethodPut, "/api/v1/repositories/"+e.repo().ID+"/concept", api.Concept{Text: oldConcept}, nil)
	item := e.newIdea("Add a part", "text")
	e.planned(d, e.job(d), p)
	e.state(item.ID, "waiting_owner", "plan")
	return item
}

func TestConceptChangeShowsAtTheGateAndAcceptWritesIt(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item := e.conceptGate(dev, conceptPlan(newConcept))

	d := e.detail(item.ID)
	c := d.Plan.ConceptChange
	if d.Plan.ConceptState != "proposed" || c == nil || c.Reason != "The idea adds a new part." || c.Text != newConcept || d.Plan.ConceptStale {
		t.Fatalf("gate = %+v", d.Plan)
	}
	if e.concept() != oldConcept {
		t.Fatal("a proposal must not write the concept")
	}
	// Required when proposed.
	if status := e.approve(item.ID, api.PlanApproval{Round: 1}); status != http.StatusBadRequest {
		t.Fatalf("no decision = %d, want 400", status)
	}
	if status := e.approve(item.ID, api.PlanApproval{Round: 1, Concept: "maybe"}); status != http.StatusBadRequest {
		t.Fatalf("bad decision = %d, want 400", status)
	}
	if status := e.approve(item.ID, api.PlanApproval{Round: 1, Concept: api.ConceptAccept, ConceptText: "a\x00b"}); status != http.StatusBadRequest {
		t.Fatalf("bad text = %d, want 400", status)
	}
	if status := e.approve(item.ID, api.PlanApproval{Round: 1, Concept: api.ConceptReject, ConceptText: "text"}); status != http.StatusBadRequest {
		t.Fatalf("text with reject = %d, want 400", status)
	}
	e.state(item.ID, "waiting_owner", "plan")

	if status := e.approve(item.ID, api.PlanApproval{Round: 1, Concept: api.ConceptAccept}); status != http.StatusOK {
		t.Fatalf("approve = %d", status)
	}
	if got := e.concept(); got != newConcept {
		t.Fatalf("concept = %q", got)
	}
	d = e.state(item.ID, "waiting_children", "plan")
	if d.Plan.ConceptState != "accepted" || audited(d, "concept_updated", "The idea adds a new part.") != 1 {
		t.Fatalf("detail = %+v %+v", d.Plan, d.Audit)
	}
	repo := e.repo()
	if repo.ConceptUpdatedAt == nil {
		t.Fatal("the concept update time is not set")
	}
}

func TestEditedConceptIsWritten(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item := e.conceptGate(dev, conceptPlan(newConcept))
	edited := "# Concept\n\nEdited by the owner.\n"
	if status := e.approve(item.ID, api.PlanApproval{Round: 1, Concept: api.ConceptAccept, ConceptText: edited}); status != http.StatusOK {
		t.Fatalf("approve = %d", status)
	}
	if got := e.concept(); got != edited {
		t.Fatalf("concept = %q", got)
	}
}

func TestRejectedConceptChangeLeavesTheConceptAlone(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item := e.conceptGate(dev, conceptPlan(newConcept))
	if status := e.approve(item.ID, api.PlanApproval{Round: 1, Concept: api.ConceptReject}); status != http.StatusOK {
		t.Fatalf("approve = %d", status)
	}
	d := e.state(item.ID, "waiting_children", "plan")
	if e.concept() != oldConcept || d.Plan.ConceptState != "rejected" || d.Plan.State != "approved" {
		t.Fatalf("concept = %q, plan = %+v", e.concept(), d.Plan)
	}
}

func TestChangedConceptAnswers409AndTheOwnerCanReject(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item := e.conceptGate(dev, conceptPlan(newConcept))
	e.must(http.StatusOK, http.MethodPut, "/api/v1/repositories/"+e.repo().ID+"/concept", api.Concept{Text: "# Concept\n\nSomeone else.\n"}, nil)

	d := e.detail(item.ID)
	if !d.Plan.ConceptStale {
		t.Fatalf("the gate must show that the concept changed: %+v", d.Plan)
	}
	body, err := json.Marshal(api.PlanApproval{Round: 1, Concept: api.ConceptAccept})
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, e.url+"/api/v1/work-items/"+item.ID+"/plan/approve", strings.NewReader(string(body)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Argus-CSRF", "1")
	resp, err := e.owner.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusConflict || !strings.Contains(string(raw), "changed after the plan session read it") ||
		!strings.Contains(string(raw), "Reject the concept change") {
		t.Fatalf("answer = %d %s", resp.StatusCode, raw)
	}
	e.state(item.ID, "waiting_owner", "plan")
	if got := e.concept(); got != "# Concept\n\nSomeone else.\n" {
		t.Fatalf("concept = %q", got)
	}

	if status := e.approve(item.ID, api.PlanApproval{Round: 1, Concept: api.ConceptReject}); status != http.StatusOK {
		t.Fatalf("reject and approve = %d", status)
	}
}

func TestSendingBackDiscardsTheConceptChangeOfTheRound(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item := e.conceptGate(dev, conceptPlan(newConcept))
	if status := e.sendBack(item.ID, 1, "Think again."); status != http.StatusOK {
		t.Fatalf("send back = %d", status)
	}
	d := e.state(item.ID, "ready", "plan")
	if d.Plan.ConceptState != "rejected" || e.concept() != oldConcept {
		t.Fatalf("plan = %+v, concept = %q", d.Plan, e.concept())
	}
	// The next round sees the unchanged concept and may propose again.
	j := e.job(dev)
	if !strings.Contains(j.Prompt, "Old text.") {
		t.Fatalf("brief lacks the concept: %s", j.Prompt)
	}
	e.planned(dev, j, conceptPlan(newConcept))
	d = e.state(item.ID, "waiting_owner", "plan")
	if d.Plan.ConceptState != "proposed" || d.Plan.Round != 2 {
		t.Fatalf("plan = %+v", d.Plan)
	}
}

func TestConceptDecisionWithoutAProposalIsRefused(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item, _ := e.toGate(dev, testPlan(testSlice("a"), testSlice("b")))
	if status := e.approve(item.ID, api.PlanApproval{Round: 1, Concept: api.ConceptAccept}); status != http.StatusBadRequest {
		t.Fatalf("accept without a proposal = %d, want 400", status)
	}
	e.state(item.ID, "waiting_owner", "plan")
}

func TestUnchangedAndOversizeConceptChangesNeverReachTheOwner(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	// The same text is no change.
	item := e.conceptGate(dev, conceptPlan(oldConcept))
	if d := e.detail(item.ID); d.Plan.ConceptState != "none" || d.Plan.ConceptChange != nil {
		t.Fatalf("plan = %+v", d.Plan)
	}
	// An invalid concept change fails the whole report, like any invalid plan.
	other := e.newIdea("Another", "text")
	bad := conceptPlan(strings.Repeat("x", api.MaxConceptBytes+1))
	e.planned(dev, e.job(dev), bad)
	d := e.state(other.ID, "ready", "plan")
	if audited(d, "step_failed", "concept text has") != 1 {
		t.Fatalf("audit = %+v", d.Audit)
	}
}

func TestLongConceptDropsAProposal(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	long := "# Concept\n\n" + strings.Repeat("word ", briefConceptRunes/5+100)
	e.must(http.StatusOK, http.MethodPut, "/api/v1/repositories/"+e.repo().ID+"/concept", api.Concept{Text: long}, nil)
	item := e.newIdea("Idea", "text")
	e.planned(dev, e.job(dev), conceptPlan("# New\n"))
	d := e.state(item.ID, "waiting_owner", "plan")
	if d.Plan.ConceptState != "none" || !strings.Contains(d.Plan.Summary, "concept change was dropped") {
		t.Fatalf("plan = %+v", d.Plan)
	}
}
