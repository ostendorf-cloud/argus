package server

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
)

// newPathItem makes a ready slice of acme/app that plans the given paths.
func (e *env) newPathItem(title string, paths ...string) api.WorkItem {
	e.t.Helper()
	var item api.WorkItem
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items", api.NewWorkItem{RepositoryID: e.repo().ID, Title: title,
		Body: "Change the files.", ReadySlice: true, CommitType: "docs", PlannedPaths: paths}, &item)
	return item
}

func TestAnExistingInstructionFileIsRefusedAtJobBuildWhenChangingThemIsOff(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	e.agentRepo(agentFiles())
	e.newPathItem("Edit the rules", "AGENTS.md")
	e.setPolicy(api.RepositoryPolicyPatch{ChangeInstructionFiles: boolp(false)})
	e.noJob(dev)
	runs := e.runs()
	if len(runs) != 1 || !strings.Contains(runs[0].Error, "do not allow Argus to change instruction files") {
		t.Fatalf("runs = %+v", runs)
	}
	// Creating files is another setting: with it off and changing on, an existing file may change.
	e.setPolicy(api.RepositoryPolicyPatch{ChangeInstructionFiles: boolp(true), WriteAgentFiles: boolp(false)})
	if job := e.job(dev); job.Branch == "" {
		t.Fatalf("job = %+v", job)
	}
}

func TestAMissingInstructionFileIsRefusedAtJobBuildWhenCreatingThemIsOff(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	files := agentFiles()
	delete(files, "CLAUDE.md")
	e.agentRepo(files)
	e.newPathItem("Add the file", "CLAUDE.md")
	e.setPolicy(api.RepositoryPolicyPatch{WriteAgentFiles: boolp(false)})
	e.noJob(dev)
	runs := e.runs()
	if len(runs) != 1 || !strings.Contains(runs[0].Error, "do not allow Argus to write instruction files") {
		t.Fatalf("runs = %+v", runs)
	}
	// Changing is allowed, and the file does not exist: the setting for creating decides.
	e.setPolicy(api.RepositoryPolicyPatch{WriteAgentFiles: boolp(true), ChangeInstructionFiles: boolp(false)})
	if job := e.job(dev); job.Branch == "" {
		t.Fatalf("job = %+v", job)
	}
}

func upstreamCalls(e *env) (compare, merged int) {
	e.srv.Wait()
	e.gh.mu.Lock()
	defer e.gh.mu.Unlock()
	return len(e.gh.compareCalls), len(e.gh.mergedCalls)
}

func TestASquashMergedBranchEndsTheWorkThroughItsMergedPullRequest(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	e.setPolicy(api.RepositoryPolicyPatch{PullRequestMode: strp("none"), BranchDone: strp("upstream")})
	item, review := e.toReview(dev, "Squashed", sha1)
	e.finish(dev, review, api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: sha1, Result: api.RunResult{Verdict: "approve"}})
	e.gh.set(func(f *fakeGitHub) { f.compareStatus = "ahead" })

	c0, m0 := upstreamCalls(e)
	e.tick()
	c1, m1 := upstreamCalls(e)
	// The compare shows nothing, so the merged pull requests are asked once. No more that day.
	if c1 != c0+1 || m1 != m0+1 {
		t.Fatalf("calls: compare %d to %d, merged %d to %d", c0, c1, m0, m1)
	}
	e.state(item.ID, "waiting_owner", "merge")
	e.ticks(3)
	if c2, m2 := upstreamCalls(e); c2 != c1 || m2 != m1 {
		t.Fatalf("a second check inside the day: compare %d, merged %d", c2, m2)
	}
	// A day later a pull request from the branch was merged by squash.
	e.gh.set(func(f *fakeGitHub) { f.mergedFrom = map[string]bool{"acme/app:feat/squashed": true} })
	e.clock.Add(25 * time.Hour)
	e.tick()
	e.srv.Wait()
	d := e.state(item.ID, "done", "merge")
	if audited(d, "landed", "landed") != 1 {
		t.Fatalf("audit = %+v", d.Audit)
	}
	e.gh.mu.Lock()
	last := e.gh.mergedCalls[len(e.gh.mergedCalls)-1]
	e.gh.mu.Unlock()
	if last != "acme/app acme/app:feat/squashed" {
		t.Fatalf("merged pull request lookup = %q", last)
	}
}

func TestTheMergedPullRequestIsLookedUpFromTheForkOfTheBranch(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	e.repo()
	e.gh.editConfig("me/app", func(r *fakeConfigRepo) { r.parent = "acme/app" })
	e.setPolicy(api.RepositoryPolicyPatch{Fork: strp("me/app"), PullRequestMode: strp("none"), BranchDone: strp("upstream")})
	item, review := e.toReview(dev, "Fork squash", sha1)
	e.finish(dev, review, api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: sha1, Result: api.RunResult{Verdict: "approve"}})
	e.gh.set(func(f *fakeGitHub) {
		f.compareStatus = "diverged"
		f.mergedFrom = map[string]bool{"me/app:feat/fork-squash": true}
	})
	e.tick()
	e.srv.Wait()
	e.state(item.ID, "done", "merge")
}

func TestAnUnmergedPullRequestFromTheBranchEndsNothing(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	e.setPolicy(api.RepositoryPolicyPatch{PullRequestMode: strp("none"), BranchDone: strp("upstream")})
	item, review := e.toReview(dev, "Open", sha1)
	e.finish(dev, review, api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: sha1, Result: api.RunResult{Verdict: "approve"}})
	e.gh.set(func(f *fakeGitHub) { f.compareStatus = "ahead" })
	e.tick()
	e.srv.Wait()
	e.state(item.ID, "waiting_owner", "merge")
}

func TestARepositoryWithoutKnowledgeLeavesItsOwnRecordsOutOfThePlanBrief(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	files := agentFiles()
	files["docs/decisions/0001-use-go.md"] = recordText("Use Go", "accepted", "Write the server in Go.")
	e.agentRepo(files)
	e.newIdea("Plan it", "Do something.")
	on := e.job(dev)
	if !strings.Contains(on.Prompt, "- ADR-0001: Use Go") {
		t.Fatalf("the brief lacks the record:\n%s", on.Prompt)
	}
	// Back to ready for the next job: the plan step of the same item starts again.
	e.finish(dev, on, api.FinishRequest{Outcome: api.OutcomeFailed, Error: "again"})
	e.setPolicy(api.RepositoryPolicyPatch{UseRepositoryKnowledge: boolp(false)})
	off := e.job(dev)
	if strings.Contains(off.Prompt, "Use Go") || strings.Contains(off.Prompt, "ADR-0001") {
		t.Fatalf("the brief names a record of the repository:\n%s", off.Prompt)
	}
}

func TestAPlanBriefForbidsAConceptChangeAndARecordWhenTheSettingsDo(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	e.agentRepo(agentFiles())
	e.newIdea("Plan it", "Do something.")
	open := e.job(dev)
	requireAll(t, open.Prompt, []string{"Propose a change of `docs/concept.md`", "Propose a decision record only when"},
		[]string{"Propose no change of", "keep records out of it"})
	e.finish(dev, open, api.FinishRequest{Outcome: api.OutcomeFailed, Error: "again"})
	e.setPolicy(api.RepositoryPolicyPatch{WriteConcept: boolp(false), WriteDecisions: boolp(false)})
	closed := e.job(dev)
	requireAll(t, closed.Prompt, []string{"Propose no change of `docs/concept.md`", "Propose a decision record only when", "keep records out of it"},
		[]string{"Propose a change of `docs/concept.md` only", "Propose no decision record"})
}

func TestAConceptChangeThatArrivesAnywayIsDroppedWithANoteAndRecordsAreKept(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	e.agentRepo(map[string]string{"docs/concept.md": oldConcept})
	e.setConceptFile(oldConcept)
	e.setPolicy(api.RepositoryPolicyPatch{WriteConcept: boolp(false), WriteDecisions: boolp(false)})
	item := e.newIdea("Add a part", "text")
	p := conceptPlan(newConcept)
	p.ADRs = []api.ADRProposal{{Title: "Use a queue", Context: "Bursty.", Decision: "Queue in front.", Consequences: "One more part."}}
	e.planned(dev, e.job(dev), p)
	d := e.state(item.ID, "waiting_owner", "plan")
	// The record proposal stays: with the records off it goes to the configuration repository.
	if d.Plan.ConceptChange != nil || d.Plan.ConceptState != "none" || len(d.Plan.ADRs) != 1 || !d.Plan.RecordsInConfig {
		t.Fatalf("plan = %+v", d.Plan)
	}
	if !strings.Contains(d.Plan.Summary, "concept change was dropped") || strings.Contains(d.Plan.Summary, "Decision record") {
		t.Fatalf("summary = %q", d.Plan.Summary)
	}
	// Nothing of the concept can be approved or attached.
	if status := e.approve(item.ID, api.PlanApproval{Round: 1, Concept: api.ConceptAccept}); status != http.StatusBadRequest {
		t.Fatalf("approve with a concept decision = %d, want 400", status)
	}
	if status := e.approve(item.ID, api.PlanApproval{Round: 1, ADRs: []api.ADRChoice{{Decision: api.ADRReject}}}); status != http.StatusOK {
		t.Fatalf("approve = %d", status)
	}
	d = e.state(item.ID, "waiting_children", "plan")
	for _, c := range d.Children {
		if e.conceptFileOf(c.ID) != nil {
			t.Fatalf("slice %s carries a concept file", c.ID)
		}
	}
}

func TestAPlanThatProposedAConceptBeforeTheSettingChangedCannotAcceptIt(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item := e.conceptGate(dev, conceptPlan(newConcept))
	e.setPolicy(api.RepositoryPolicyPatch{WriteConcept: boolp(false)})
	if status := e.approve(item.ID, api.PlanApproval{Round: 1, Concept: api.ConceptAccept}); status != http.StatusConflict {
		t.Fatalf("accept = %d, want 409", status)
	}
	if status := e.approve(item.ID, api.PlanApproval{Round: 1, Concept: api.ConceptReject}); status != http.StatusOK {
		t.Fatalf("reject = %d, want 200", status)
	}
	d := e.state(item.ID, "waiting_children", "plan")
	for _, c := range d.Children {
		if e.conceptFileOf(c.ID) != nil {
			t.Fatal("a concept file was attached")
		}
	}
}

func TestARecordProposedBeforeTheSettingChangedCannotBeAccepted(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	keep := api.ADRProposal{Title: "Use a queue", Context: "Bursty.", Decision: "Queue in front.", Consequences: "One more part."}
	item, _ := e.toGate(dev, gatePlanWithRecords(keep))
	e.setPolicy(api.RepositoryPolicyPatch{WriteDecisions: boolp(false)})
	if status := e.approve(item.ID, api.PlanApproval{Round: 1, ADRs: []api.ADRChoice{{Decision: api.ADRAccept}}}); status != http.StatusConflict {
		t.Fatalf("accept = %d, want 409", status)
	}
	if status := e.approve(item.ID, api.PlanApproval{Round: 1, ADRs: []api.ADRChoice{{Decision: api.ADRReject}}}); status != http.StatusOK {
		t.Fatalf("reject = %d, want 200", status)
	}
}

func TestGeneratingAConceptIsRefusedWhenTheSettingsDoNotAllowAConcept(t *testing.T) {
	e := newEnv(t)
	e.enrol("mac")
	e.agentRepo(map[string]string{"AGENTS.md": "# Rules\n"})
	e.setPolicy(api.RepositoryPolicyPatch{WriteConcept: boolp(false)})
	status, body := e.post("/api/v1/repositories/"+e.repo().ID+"/concept/generate", nil)
	if status != http.StatusConflict || failKey(body) != "err.conceptOff" {
		t.Fatalf("generate = %d %v", status, body)
	}
	var items []api.WorkItem
	e.must(http.StatusOK, http.MethodGet, "/api/v1/work-items", nil, &items)
	if len(items) != 0 {
		t.Fatalf("work items = %+v", items)
	}
}

func TestADecisionRecordForARepositoryThatAllowsNoneNeedsAConfigurationRepository(t *testing.T) {
	e := newEnv(t)
	e.enrol("mac")
	e.agentRepo(agentFiles())
	proposal := api.ADRProposal{Title: "Use a queue", Context: "Bursty.", Decision: "Queue in front.", Consequences: "One more part."}
	e.setPolicy(api.RepositoryPolicyPatch{WriteDecisions: boolp(false)})
	status, body := e.post("/api/v1/decision-records", api.NewDecisionRecord{ADRProposal: proposal, RepositoryID: e.repo().ID})
	if status != http.StatusConflict || failKey(body) != "err.recordsNoConfigRepo" {
		t.Fatalf("create = %d %v", status, body)
	}
	var items []api.WorkItem
	e.must(http.StatusOK, http.MethodGet, "/api/v1/work-items", nil, &items)
	if len(items) != 0 {
		t.Fatalf("work items = %+v", items)
	}
	// The setting back on, the same request works.
	e.setPolicy(api.RepositoryPolicyPatch{WriteDecisions: boolp(true)})
	if status, body = e.post("/api/v1/decision-records", api.NewDecisionRecord{ADRProposal: proposal, RepositoryID: e.repo().ID}); status != http.StatusCreated {
		t.Fatalf("create = %d %v", status, body)
	}
}
