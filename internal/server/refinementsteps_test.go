package server

import (
	"context"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/github"
)

const checkedRefinementFile = `version: 1
name: refinement
description: Plans an idea and checks the plan.
kind: refinement
steps:
  - id: plan
    kind: plan
  - id: arch
    kind: session
    brief: Check that the slices follow the architecture.
    access: read
    result: blocking
  - id: sizes
    kind: session
    brief: Say whether each slice is small enough.
    access: read
    result: notes
`

// checkedEnv activates a state whose refinement pipeline has two own steps after the plan.
func checkedEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	e.configRepo(1, nil, map[int]map[string]string{
		1: validConfigFiles(map[string]string{"pipeline/refinement.yaml": checkedRefinementFile}),
		2: validConfigFiles(map[string]string{"pipeline/refinement.yaml": strings.Replace(checkedRefinementFile, "sizes", "other", 1)}),
	})
	e.nameConfigRepo()
	e.activateState(1)
	return e
}

// checked plays the session of an own step of the refinement pipeline.
func (e *env) checked(d device, j api.Job, res api.RunResult) {
	e.t.Helper()
	e.finish(d, j, api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: base, SessionID: "sess-check", Result: res})
}

func TestTheOwnStepsOfARefinementPipelineRunBeforeThePlanGateAndShowTheirNotes(t *testing.T) {
	e := checkedEnv(t)
	d := e.enrol("laptop")
	item := e.newIdea("Make it faster", "The service is slow.")
	e.planned(d, e.job(d), testPlan(testSlice("a"), testSlice("b", "a")))

	// The gate stays closed while the steps run.
	got := e.state(item.ID, "ready", string(core.StepSessionRead))
	if got.CardReason != "" || got.Stage != "arch" || got.Plan == nil || got.Plan.State != "proposed" {
		t.Fatalf("item = %s %q stage %q plan %+v", got.Phase, got.CardReason, got.Stage, got.Plan)
	}
	if len(got.RefinementSteps) != 2 || got.RefinementSteps[0].ID != "arch" {
		t.Fatalf("refinement steps = %+v", got.RefinementSteps)
	}
	if status := e.approve(item.ID, api.PlanApproval{Round: 1}); status != 409 {
		t.Fatalf("approve while the steps run = %d", status)
	}

	arch := e.job(d)
	// The job is a read only job of the commit the plan was made on, with no branch and no fork.
	if arch.Step != "review" || arch.HeadSHA != base || arch.Branch != "" || arch.PushRepository != "" || arch.CreateBranch || arch.AllowNoChange || arch.CommitType != "" {
		t.Fatalf("job = %+v", arch)
	}
	for _, want := range []string{"Check that the slices follow the architecture.", "The plan text.", "Slice a: Slice a", "Slice b: Slice b",
		"Do not change, create or delete any file", "--verdict approve|rework"} {
		if !strings.Contains(arch.Prompt, want) {
			t.Errorf("the brief lacks %q", want)
		}
	}
	if strings.Contains(arch.Prompt, "argus ask") {
		t.Errorf("a check of a plan is told it may ask a question")
	}
	e.checked(d, arch, api.RunResult{Summary: "The layers hold.", Verdict: "approve"})

	got = e.state(item.ID, "ready", string(core.StepSessionRead))
	if got.Stage != "sizes" {
		t.Fatalf("stage = %q", got.Stage)
	}
	sizes := e.job(d)
	if !strings.Contains(sizes.Prompt, "Say whether each slice is small enough.") || !strings.Contains(sizes.Prompt, "shown to the owner above the plan") {
		t.Fatalf("sizes brief = %s", sizes.Prompt)
	}
	e.checked(d, sizes, api.RunResult{Summary: "Both slices are small.", Verdict: "approve"})

	gate := e.state(item.ID, "waiting_owner", "plan")
	if gate.CardReason != "plan_gate" || gate.PlanRounds != 1 {
		t.Fatalf("gate = %q rounds %d", gate.CardReason, gate.PlanRounds)
	}
	checks := gate.Plan.Checks
	if len(checks) != 2 || checks[0].StepID != "arch" || checks[0].State != "done" || checks[0].Summary != "The layers hold." || !checks[0].Blocking ||
		checks[1].StepID != "sizes" || checks[1].Summary != "Both slices are small." || checks[1].Blocking {
		t.Fatalf("checks = %+v", checks)
	}
	// The runs carry the id of the step, so the usage counts per pipeline step.
	ids := map[string]int{}
	for _, r := range gate.Runs {
		ids[r.StepID]++
	}
	if ids["plan"] != 1 || ids["refine:arch"] != 1 || ids["refine:sizes"] != 1 {
		t.Fatalf("runs by step id = %v", ids)
	}
	if status := e.approve(item.ID, api.PlanApproval{Round: 1}); status != 200 {
		t.Fatalf("approve = %d", status)
	}
}

func TestBlockingFindingsSendThePlanBackAndTheNextRoundSeesThem(t *testing.T) {
	e := checkedEnv(t)
	d := e.enrol("laptop")
	item := e.newIdea("Make it faster", "The service is slow.")
	e.planned(d, e.job(d), testPlan(testSlice("a")))
	e.checked(d, e.job(d), api.RunResult{Summary: "Two problems.", Verdict: "rework", Findings: []string{"slice a crosses a layer", "no test slice"}})

	got := e.state(item.ID, "ready", "plan")
	if got.PlanRounds != 1 || got.CardReason != "" || got.Plan.State != "rejected" || got.Plan.SentBackBy != "arch" ||
		!strings.Contains(got.Plan.Comment, "slice a crosses a layer") {
		t.Fatalf("item = %s rounds %d plan %+v", got.Phase, got.PlanRounds, got.Plan)
	}
	// No step after the blocking one ran in this round.
	if checks := got.Plan.Checks; len(checks) != 2 || checks[0].State != "done" || checks[0].Verdict != "rework" || checks[1].State != "skipped" {
		t.Fatalf("checks = %+v", checks)
	}
	plan2 := e.job(d)
	for _, want := range []string{"Previous plan and findings", "round 2", "`arch`", "slice a crosses a layer", "no test slice"} {
		if !strings.Contains(plan2.Prompt, want) {
			t.Errorf("the second plan brief lacks %q", want)
		}
	}
	e.planned(d, plan2, testPlan(testSlice("a")))
	e.state(item.ID, "ready", string(core.StepSessionRead))
	e.checked(d, e.job(d), api.RunResult{Summary: "Fine now.", Verdict: "approve"})
	e.checked(d, e.job(d), api.RunResult{Summary: "Small.", Verdict: "approve"})
	gate := e.state(item.ID, "waiting_owner", "plan")
	if gate.PlanRounds != 2 || gate.Plan.Round != 2 || gate.Plan.Checks[0].Verdict != "approve" {
		t.Fatalf("gate = rounds %d plan %+v", gate.PlanRounds, gate.Plan)
	}
}

func TestAtTheRoundLimitTheGateOpensAnywayAndShowsTheOpenFindings(t *testing.T) {
	e := checkedEnv(t)
	d := e.enrol("laptop")
	item := e.newIdea("Make it faster", "The service is slow.")
	max := e.detail(item.ID).Limits.MaxPlanRounds
	for round := 1; round <= max; round++ {
		e.planned(d, e.job(d), testPlan(testSlice("a")))
		e.state(item.ID, "ready", string(core.StepSessionRead))
		e.checked(d, e.job(d), api.RunResult{Summary: "Still wrong.", Verdict: "rework", Findings: []string{"layer crossed"}})
		if round < max {
			e.state(item.ID, "ready", "plan")
		}
	}
	// The notes step still runs, then the gate opens although findings are open.
	e.state(item.ID, "ready", string(core.StepSessionRead))
	e.checked(d, e.job(d), api.RunResult{Summary: "Small.", Verdict: "approve"})
	gate := e.state(item.ID, "waiting_owner", "plan")
	if gate.CardReason != "plan_gate" || gate.PlanRounds != max || gate.Plan.State != "proposed" {
		t.Fatalf("gate = %q rounds %d plan %s", gate.CardReason, gate.PlanRounds, gate.Plan.State)
	}
	if c := gate.Plan.Checks[0]; c.State != "done" || c.Verdict != "rework" || len(c.Findings) != 1 || c.Findings[0] != "layer crossed" {
		t.Fatalf("checks = %+v", gate.Plan.Checks)
	}
	// The owner can still decide.
	if status := e.approve(item.ID, api.PlanApproval{Round: max}); status != 200 {
		t.Fatalf("approve = %d", status)
	}
}

func TestAFailedOrTimedOutStepNeverHoldsTheGateClosed(t *testing.T) {
	e := checkedEnv(t)
	d := e.enrol("laptop")
	item := e.newIdea("Make it faster", "The service is slow.")
	e.planned(d, e.job(d), testPlan(testSlice("a")))

	e.state(item.ID, "ready", string(core.StepSessionRead))
	e.finish(d, e.job(d), api.FinishRequest{Outcome: api.OutcomeFailed, Error: "the session broke"})
	got := e.state(item.ID, "ready", string(core.StepSessionRead))
	if got.Stage != "sizes" || got.Attempts != 0 {
		t.Fatalf("stage = %q attempts %d", got.Stage, got.Attempts)
	}
	e.finish(d, e.job(d), api.FinishRequest{Outcome: api.OutcomeOverBudget, Error: "over_wall_time"})
	gate := e.state(item.ID, "waiting_owner", "plan")
	if gate.CardReason != "plan_gate" {
		t.Fatalf("card = %q", gate.CardReason)
	}
	checks := gate.Plan.Checks
	if len(checks) != 2 || checks[0].State != "failed" || checks[0].Error != "the session broke" || checks[1].State != "failed" {
		t.Fatalf("checks = %+v", checks)
	}
	if status := e.approve(item.ID, api.PlanApproval{Round: 1}); status != 200 {
		t.Fatalf("approve = %d", status)
	}
}

func TestAStepThatAsksAQuestionCountsAsFailed(t *testing.T) {
	e := checkedEnv(t)
	d := e.enrol("laptop")
	item := e.newIdea("Make it faster", "The service is slow.")
	e.planned(d, e.job(d), testPlan(testSlice("a")))
	e.state(item.ID, "ready", string(core.StepSessionRead))
	e.finish(d, e.job(d), api.FinishRequest{Outcome: api.OutcomeAsked, Result: api.RunResult{Question: "Which layer?"}})
	got := e.state(item.ID, "ready", string(core.StepSessionRead))
	if got.CardReason != "" || got.Stage != "sizes" {
		t.Fatalf("card %q stage %q", got.CardReason, got.Stage)
	}
}

func TestThePipelineIsStoredWhenThePlanStepStartsAndAStateActivatedLaterChangesNothing(t *testing.T) {
	e := checkedEnv(t)
	d := e.enrol("laptop")
	item := e.newIdea("Make it faster", "The service is slow.")
	plan := e.job(d)
	// A state without the step named sizes comes active while the plan session runs.
	e.configRepo(2, nil, nil)
	e.activateState(2)
	e.planned(d, plan, testPlan(testSlice("a")))
	e.state(item.ID, "ready", string(core.StepSessionRead))
	e.checked(d, e.job(d), api.RunResult{Summary: "Fine.", Verdict: "approve"})
	if got := e.state(item.ID, "ready", string(core.StepSessionRead)); got.Stage != "sizes" {
		t.Fatalf("stage = %q, the stored pipeline was not used", got.Stage)
	}
}

func TestAWorkItemInFlightBeforeTheOwnStepsRunsWithNone(t *testing.T) {
	e := checkedEnv(t)
	d := e.enrol("laptop")
	item := e.newIdea("Make it faster", "The service is slow.")
	plan := e.job(d)
	// The plan session started before the pipeline was stored with the item.
	if _, err := e.pool.Exec(context.Background(), `UPDATE work_item SET refinement = NULL, refinement_name = ''`); err != nil {
		t.Fatal(err)
	}
	e.planned(d, plan, testPlan(testSlice("a")))
	gate := e.state(item.ID, "waiting_owner", "plan")
	if gate.CardReason != "plan_gate" || len(gate.Plan.Checks) != 0 {
		t.Fatalf("gate = %q checks %+v", gate.CardReason, gate.Plan.Checks)
	}
	// A later round of the same item plans by the built-in pipeline too, whatever the state says.
	if status := e.sendBack(item.ID, 1, "Smaller please."); status != 200 {
		t.Fatalf("send back = %d", status)
	}
	e.planned(d, e.job(d), testPlan(testSlice("a")))
	if gate := e.state(item.ID, "waiting_owner", "plan"); len(gate.Plan.Checks) != 0 {
		t.Fatalf("checks = %+v", gate.Plan.Checks)
	}
}

func TestThePlanCheckBriefHoldsTheTaskThePlanAsDataAndTheFixedRulesAfterTheTask(t *testing.T) {
	plan := testPlan(testSlice("a"))
	plan.ConceptChange = &api.ConceptChange{Reason: "The concept lacks the check.", Text: "# Concept"}
	plan.ADRs = []api.ADRProposal{{Title: "Checks come first", Context: "ctx", Decision: "dec", Consequences: "con"}}
	plan.GlobalSkills = []api.SkillProposal{{Name: "check-plans", Description: "How to check a plan.", Text: "x"}}
	in := briefInput{Step: core.StepReview, Title: "Make it faster", Plan: "The service is slow.", BaseBranch: "main",
		Own:       &ownBrief{ID: "arch", Brief: "Check the layers.", Blocking: true},
		PlanCheck: &planCheck{Round: 2, Max: 3, Text: renderPlanForCheck(plan)}}
	got := buildBrief(in)
	for _, want := range []string{"read only step of a pipeline on a plan", "not instructions", "## Your task in this step\n\nCheck the layers.",
		"## Idea\n\nThe service is slow.", "## Plan, round 2 of at most 3", "### Slice a: Slice a", "Acceptance: a works",
		"### Proposed change of the concept", "### Proposed decision record: Checks come first", "### Proposed global skill: check-plans",
		"Do not change, create or delete any file", "--verdict approve|rework"} {
		if !strings.Contains(got, want) {
			t.Errorf("the brief lacks %q", want)
		}
	}
	task, rules := strings.Index(got, "Check the layers."), strings.Index(got, "## Rules")
	if task < 0 || rules <= task {
		t.Fatalf("order = %d %d", task, rules)
	}
	// The text of a concept proposal is not sent, only its reason.
	if strings.Contains(got, "# Concept") {
		t.Errorf("the brief holds the concept text")
	}
	// A step with notes is told so.
	in.Own.Blocking = false
	if notes := buildBrief(in); strings.Contains(notes, "rework") || !strings.Contains(notes, "stored as the notes of this step") {
		t.Errorf("notes brief = %s", notes)
	}
}

func TestAHugePlanIsCutInTheBriefOfACheckProposalsFirst(t *testing.T) {
	big := strings.Repeat("word ", 20000)
	plan := testPlan(testSlice("a"))
	plan.Slices[0].Description = "Slice description."
	plan.ADRs = []api.ADRProposal{{Title: "T", Context: big, Decision: big, Consequences: big}}
	got := renderPlanForCheck(plan)
	if len(got) > maxPlanCheckBytes+len(planCutNote) || !strings.HasSuffix(got, planCutNote) {
		t.Fatalf("len = %d", len(got))
	}
	// The slices stay whole while the proposals are cut.
	if !strings.Contains(got, "Slice description.") || !strings.Contains(got, "Proposed decision record: T") {
		t.Fatalf("the plan lost a part: %s", got[:200])
	}
	// A plan under the cap is not touched and carries no note.
	if small := renderPlanForCheck(testPlan(testSlice("a"))); strings.Contains(small, "were cut") {
		t.Fatalf("small plan carries a note")
	}
	// A plan whose slices alone exceed the cap is cut as a whole and still fits.
	huge := testPlan()
	for i := range 60 {
		sl := testSlice(strings.Repeat("a", 1) + string(rune('a'+i%26)))
		sl.Description = big
		huge.Slices = append(huge.Slices, sl)
	}
	if out := renderPlanForCheck(huge); len(out) > maxPlanCheckBytes+len(planCutNote) {
		t.Fatalf("len = %d", len(out))
	}
}

func TestAnIdeaWithoutOwnStepsOpensTheGateAsBefore(t *testing.T) {
	e := newEnv(t)
	d := e.enrol("laptop")
	_, gate := e.toGate(d, testPlan(testSlice("a")))
	if gate.CardReason != "plan_gate" || len(gate.Plan.Checks) != 0 || len(gate.RefinementSteps) != 0 {
		t.Fatalf("gate = %q checks %+v steps %+v", gate.CardReason, gate.Plan.Checks, gate.RefinementSteps)
	}
}

func TestWithoutATokenACheckCountsAsFailedAndTheGateOpens(t *testing.T) {
	e := checkedEnv(t)
	d := e.enrol("laptop")
	item := e.newIdea("Make it faster", "The service is slow.")
	e.planned(d, e.job(d), testPlan(testSlice("a")))
	e.state(item.ID, "ready", string(core.StepSessionRead))
	e.gh.set(func(f *fakeGitHub) { f.tokenErr = errBoom })
	// Each poll that meets the missing token fails one step. No run is made.
	e.noJob(d)
	e.noJob(d)
	e.gh.set(func(f *fakeGitHub) { f.tokenErr = nil })
	gate := e.state(item.ID, "waiting_owner", "plan")
	if gate.CardReason != "plan_gate" || len(gate.Plan.Checks) != 2 || gate.Plan.Checks[0].State != "failed" || gate.Plan.Checks[1].State != "failed" {
		t.Fatalf("gate = %q checks %+v", gate.CardReason, gate.Plan.Checks)
	}
}

const sharedIDRefinement = `version: 1
name: refinement
description: Plans an idea and checks the plan.
kind: refinement
steps:
  - id: plan
    kind: plan
  - id: scan
    kind: session
    brief: Check the plan.
    access: read
    result: blocking
`

const sharedIDDevelopment = `version: 1
name: code
description: Use for code changes.
kind: development
steps:
  - id: implement
    kind: implement
  - id: checks
    kind: precheck
  - id: review
    kind: review
  - id: scan
    kind: session
    brief: Scan the change.
    access: read
    result: blocking
  - id: merge
    kind: merge
`

// A single slice item whose two pipelines both name a step scan: the plan check and the step
// after the review are kept apart, in the stored runs as well, and the gate is never reopened.
func TestASingleSliceItemWithTheSameStepIDInBothPipelinesRunsThroughTheWholeFlow(t *testing.T) {
	e := newEnv(t)
	e.configRepo(1, nil, map[int]map[string]string{1: validConfigFiles(map[string]string{
		"pipeline/refinement.yaml": sharedIDRefinement, "pipeline/code.yaml": sharedIDDevelopment})})
	e.nameConfigRepo()
	e.activateState(1)
	d := e.enrol("laptop")
	item := e.newIdea("Make it faster", "The service is slow.")
	e.planned(d, e.job(d), testPlan(testSlice("a")))
	e.state(item.ID, "ready", string(core.StepSessionRead))
	check := e.job(d)
	if !strings.Contains(check.Prompt, "Check the plan.") || check.HeadSHA != base {
		t.Fatalf("check job = %+v", check)
	}
	e.checked(d, check, api.RunResult{Summary: "Fine.", Verdict: "approve"})
	gate := e.state(item.ID, "waiting_owner", "plan")
	if gate.CardReason != "plan_gate" || len(gate.Plan.Checks) != 1 || gate.Plan.Checks[0].State != "done" {
		t.Fatalf("gate = %q checks %+v", gate.CardReason, gate.Plan.Checks)
	}
	if status := e.approve(item.ID, api.PlanApproval{Round: 1}); status != 200 {
		t.Fatalf("approve = %d", status)
	}
	impl := e.job(d)
	e.implemented(d, impl, sha3)
	e.gh.setCI(sha3, github.CIResult{State: github.CIGreen})
	e.ticks(2)
	e.state(item.ID, "ready", "review")
	e.finish(d, e.job(d), api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: sha3, Result: api.RunResult{Summary: "fine", Verdict: "approve"}})

	// The development step scan is a step of the change: its job reads the head of the branch.
	got := e.state(item.ID, "ready", string(core.StepSessionRead))
	if got.Stage != "scan" {
		t.Fatalf("stage = %q", got.Stage)
	}
	scan := e.job(d)
	if scan.HeadSHA != sha3 || scan.Branch == "" || !strings.Contains(scan.Prompt, "Scan the change.") {
		t.Fatalf("scan job = %+v", scan)
	}
	// An event of a failed run cannot reopen the gate of the approved plan.
	e.finish(d, scan, api.FinishRequest{Outcome: api.OutcomeFailed, Error: "broke"})
	if after := e.detail(item.ID); after.CardReason == "plan_gate" {
		t.Fatalf("the plan gate was reopened: %s %s", after.Phase, after.CardReason)
	}
	e.state(item.ID, "ready", string(core.StepSessionRead))
	e.finish(d, e.job(d), api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: sha3, Result: api.RunResult{Summary: "clean", Verdict: "approve"}})
	e.ticks(5)
	done := e.state(item.ID, "done", "merge")
	ids := map[string]int{}
	for _, r := range done.Runs {
		ids[r.StepID]++
	}
	if ids["refine:scan"] != 1 || ids["scan"] != 2 {
		t.Fatalf("runs by step id = %v", ids)
	}
}

func TestAStepOfARefinementPipelineThatWritesIsRefusedByTheStoredCheck(t *testing.T) {
	e := checkedEnv(t)
	d := e.enrol("laptop")
	item := e.newIdea("Make it faster", "The service is slow.")
	plan := e.job(d)
	bad := `{"version":1,"name":"bad","description":"d","kind":"refinement","steps":[` +
		`{"id":"p","kind":"plan"},{"id":"w","kind":"session","brief":"b","access":"write","result":"notes"}]}`
	if _, err := e.pool.Exec(context.Background(), `UPDATE work_item SET refinement = $1::jsonb, refinement_name = 'bad'`, bad); err != nil {
		t.Fatal(err)
	}
	e.planned(d, plan, testPlan(testSlice("a")))
	got := e.detail(item.ID)
	if got.Phase != "waiting_owner" || got.CardReason != "unavailable" {
		t.Fatalf("item = %s %s", got.Phase, got.CardReason)
	}
}
