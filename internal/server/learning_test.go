package server

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/store"
)

// mergedItem merges one work item of the repository and returns it.
func (e *env) mergedItem(dev device, title, sha string) api.WorkItem {
	e.t.Helper()
	item := e.newItem(title)
	e.merge(dev, item.ID, e.job(dev), sha)
	return item
}

// learningsJob polls the learnings job of a merged work item.
func (e *env) learningsJob(dev device) api.Job {
	e.t.Helper()
	job := e.job(dev)
	if job.Step != string(core.StepLearnings) {
		e.t.Fatalf("job = %s, want a learnings job", job.Step)
	}
	return job
}

// learned plays the end of a learnings session with the given answer.
func (e *env) learned(dev device, job api.Job, summary string, l *api.Learnings) {
	e.t.Helper()
	e.finish(dev, job, api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: job.HeadSHA,
		Result: api.RunResult{Summary: summary, Learnings: l}})
}

func (e *env) setLearningSwitch(on bool) {
	e.t.Helper()
	e.must(http.StatusOK, http.MethodPut, "/api/v1/settings/learnings", api.LearningSettings{ProposeLearnings: on}, nil)
}

func (e *env) decideLearnings(id string, body api.LearningDecision) int {
	e.t.Helper()
	return e.api(http.MethodPost, "/api/v1/work-items/"+id+"/learnings/decide", body, nil)
}

func TestAMergedWorkItemGetsOneCheapReadOnlyLearningsStepThatMayFindNothing(t *testing.T) {
	e := globalEnv(t, true)
	dev := e.enrol("mac")
	item := e.mergedItem(dev, "Passkey login", sha1)

	d := e.detail(item.ID)
	if d.Learning == nil || d.Learning.State != api.LearningPending {
		t.Fatalf("learning = %+v", d.Learning)
	}
	job := e.learningsJob(dev)
	// The step has settings of its own: the cheap model and a low effort, with a short wall time
	// and a small context.
	if job.Model != core.DefaultModelFast || job.Effort != "low" || job.MaxWallSeconds != 600 || job.MaxContextTokens != 80000 ||
		job.Branch != "" || job.HeadSHA != "" || job.BaseBranch != "main" || job.Git.Token != "git-token-read" || job.WorkItemID != item.ID {
		t.Fatalf("learnings job = %+v", job)
	}
	requireAll(t, job.Prompt, []string{"Passkey login", "learnings.json", "argus report", "An empty answer is the normal case"}, nil)
	d = e.detail(item.ID)
	if d.Phase != "done" || d.Learning.State != api.LearningRunning {
		t.Fatalf("detail = %s, learning %+v", d.Phase, d.Learning)
	}
	if status := e.runner(dev, "/runner/v1/runs/"+job.RunID+"/token", nil, nil); status != http.StatusForbidden {
		t.Fatalf("push token of a learnings run = %d, want 403", status)
	}
	// While it runs, nobody else gets the step.
	e.noJob(dev)

	e.learned(dev, job, "Nothing reusable.", nil)
	d = e.detail(item.ID)
	if d.Phase != "done" || d.Learning.State != api.LearningNothing || d.Learning.Summary != "Nothing reusable." {
		t.Fatalf("after the answer: %s, %+v", d.Phase, d.Learning)
	}
	e.noJob(dev)
	var events []string
	for _, a := range d.Audit {
		events = append(events, a.Event)
	}
	if !slices.Contains(events, "learnings_queued") || !slices.Contains(events, "learnings_nothing") {
		t.Fatalf("audit = %v", events)
	}
	// The run is one of the work item, with the step and the model it ran with.
	var run *api.Run
	for i := range d.Runs {
		if d.Runs[i].Step == "learnings" {
			run = &d.Runs[i]
		}
	}
	if run == nil || run.Status != "succeeded" || run.Model != core.DefaultModelFast || run.Effort != "low" {
		t.Fatalf("runs = %+v", d.Runs)
	}
}

func TestLearningsProposeGlobalSkillsAndRecordsThatTheOwnerDecidesOn(t *testing.T) {
	e := globalEnv(t, true)
	dev := e.enrol("mac")
	item := e.mergedItem(dev, "Passkey login", sha1)
	job := e.learningsJob(dev)
	// A skill, a record and a second skill: the limit of the step keeps two.
	second := api.SkillProposal{Name: "webauthn-recovery", Description: "Recover a lost passkey.",
		Text: "---\nname: webauthn-recovery\ndescription: Recover a lost passkey.\n---\n\nIssue a recovery code.\n"}
	e.learned(dev, job, "One how-to emerged.", &api.Learnings{
		ADRs:         []api.ADRProposal{{Title: globalRecord.Title, Context: globalRecord.Context, Decision: globalRecord.Decision, Consequences: globalRecord.Consequences}},
		GlobalSkills: []api.SkillProposal{passkeyProposal(), second},
	})
	d := e.detail(item.ID)
	l := d.Learning
	if l.State != api.LearningProposed || len(l.ADRs) != 1 || !l.ADRs[0].Global || len(l.GlobalSkills) != 1 || l.GlobalSkills[0].Name != "passkey-login" ||
		len(l.ADRStates) != 1 || l.ADRStates[0].State != "proposed" {
		t.Fatalf("learning = %+v", l)
	}
	// Every proposal needs a decision.
	if status := e.decideLearnings(item.ID, api.LearningDecision{ADRs: []api.ADRChoice{{Decision: api.ADRAccept}}}); status != http.StatusBadRequest {
		t.Fatalf("incomplete decision = %d, want 400", status)
	}
	// An edit of the owner is in the file, and an accepted skill is a work item of the
	// configuration repository.
	edited := passkeyProposal()
	edited.Text += "\nVerify the origin.\n"
	status := e.decideLearnings(item.ID, api.LearningDecision{
		ADRs:   []api.ADRChoice{{Decision: api.ADRReject}},
		Skills: []api.SkillChoice{{Decision: api.ADRAccept, Proposal: &edited}},
	})
	if status != http.StatusOK {
		t.Fatalf("decision = %d", status)
	}
	cfg := e.itemsOf(cfgRepoName)
	if len(cfg) != 1 {
		t.Fatalf("work items of the configuration repository = %+v", cfg)
	}
	files, err := e.store.WorkItemFiles(context.Background(), cfg[0].ID)
	if err != nil || len(files) != 1 || files[0].Kind != store.FileKindSkill || files[0].Slug != "passkey-login" ||
		!strings.Contains(files[0].Content, "Verify the origin.") {
		t.Fatalf("files = %+v, %v", files, err)
	}
	d = e.detail(item.ID)
	if d.Phase != "done" || d.Learning.State != api.LearningDone || d.Learning.ADRStates[0].State != "rejected" || d.Learning.SkillStates[0].State != "accepted" {
		t.Fatalf("after the decision: %s %+v", d.Phase, d.Learning)
	}
	if status := e.decideLearnings(item.ID, api.LearningDecision{}); status != http.StatusConflict {
		t.Fatalf("second decision = %d, want 409", status)
	}
}

func TestAcceptedLearningsCannotRepeatAFileOfAnOpenWorkItem(t *testing.T) {
	e := globalEnv(t, true)
	dev := e.enrol("mac")
	item := e.mergedItem(dev, "Passkey recovery", sha1)
	e.learned(dev, e.learningsJob(dev), "One how-to.", &api.Learnings{GlobalSkills: []api.SkillProposal{passkeyProposal()}})
	planned, _ := e.toGate(dev, globalPlan(nil, passkeyProposal()))
	if status := e.approve(planned.ID, api.PlanApproval{Round: 1, Skills: []api.SkillChoice{{Decision: api.ADRAccept}}}); status != http.StatusOK {
		t.Fatalf("approve = %d", status)
	}
	if status := e.decideLearnings(item.ID, api.LearningDecision{Skills: []api.SkillChoice{{Decision: api.ADRAccept}}}); status != http.StatusConflict {
		t.Fatalf("accept = %d, want 409", status)
	}
	if len(e.itemsOf(cfgRepoName)) != 1 {
		t.Fatalf("the refused decision made work items: %+v", e.itemsOf(cfgRepoName))
	}
	if status := e.decideLearnings(item.ID, api.LearningDecision{Skills: []api.SkillChoice{{Decision: api.ADRReject}}}); status != http.StatusOK {
		t.Fatalf("reject = %d", status)
	}
}

func TestARejectedLearningIsRememberedByTitleAndByName(t *testing.T) {
	e := globalEnv(t, true)
	dev := e.enrol("mac")
	first := e.mergedItem(dev, "Passkey login", sha1)
	record := api.ADRProposal{Title: globalRecord.Title, Context: globalRecord.Context, Decision: globalRecord.Decision, Consequences: globalRecord.Consequences}
	e.learned(dev, e.learningsJob(dev), "Two things.", &api.Learnings{ADRs: []api.ADRProposal{record}, GlobalSkills: []api.SkillProposal{passkeyProposal()}})
	if status := e.decideLearnings(first.ID, api.LearningDecision{ADRs: []api.ADRChoice{{Decision: api.ADRReject}}, Skills: []api.SkillChoice{{Decision: api.ADRReject}}}); status != http.StatusOK {
		t.Fatalf("decision = %d", status)
	}
	if len(e.itemsOf(cfgRepoName)) != 0 {
		t.Fatal("a rejected proposal made a work item")
	}

	// The brief of the next learnings step names what the owner rejected.
	second := e.mergedItem(dev, "Passkey recovery", sha2)
	job := e.learningsJob(dev)
	requireAll(t, job.Prompt, []string{"passkey-login", globalRecord.Title, "Do not propose them again"}, nil)
	// A session that ignores it asks nothing of the owner.
	e.learned(dev, job, "The same again.", &api.Learnings{ADRs: []api.ADRProposal{record}, GlobalSkills: []api.SkillProposal{passkeyProposal()}})
	d := e.detail(second.ID)
	if d.Learning.State != api.LearningNothing || len(d.Learning.ADRs) != 0 || len(d.Learning.GlobalSkills) != 0 {
		t.Fatalf("learning = %+v", d.Learning)
	}
}

func TestLearningsDropWhatThePlanDropsAndKeepOnlyTheLimit(t *testing.T) {
	e := globalEnv(t, true)
	dev := e.enrol("mac")
	item := e.mergedItem(dev, "Passkey login", sha1)
	job := e.learningsJob(dev)
	e.learned(dev, job, "Three things.", &api.Learnings{
		GlobalSkills: []api.SkillProposal{
			{Name: "too-big", Description: "Too big.", Text: "---\nname: too-big\ndescription: Too big.\n---\n\n" + strings.Repeat("x", api.MaxSkillText)},
			passkeyProposal(),
		},
		ADRs: []api.ADRProposal{
			{Title: "First", Context: "c", Decision: "d", Consequences: "q"},
			{Title: "Second", Context: "c", Decision: "d", Consequences: "q"},
		},
	})
	l := e.detail(item.ID).Learning
	// The text over 64 KiB is dropped, and the limit of two keeps the records first.
	if l.State != api.LearningProposed || len(l.ADRs) != 2 || len(l.GlobalSkills) != 0 {
		t.Fatalf("learning = %+v", l)
	}
}

func TestInvalidLearningsAndAFailedRunNeverBlockOrReopenTheWorkItem(t *testing.T) {
	e := globalEnv(t, true)
	dev := e.enrol("mac")
	first := e.mergedItem(dev, "Passkey login", sha1)
	// A reserved name is no valid proposal: the step fails, the work item stays done.
	e.learned(dev, e.learningsJob(dev), "Oops.", &api.Learnings{GlobalSkills: []api.SkillProposal{{Name: api.ReservedSkillName, Description: "x", Text: "y"}}})
	d := e.detail(first.ID)
	if d.Phase != "done" || d.Learning.State != api.LearningFailed || d.Learning.Reason == "" {
		t.Fatalf("invalid proposals: %s %+v", d.Phase, d.Learning)
	}

	second := e.mergedItem(dev, "Passkey recovery", sha2)
	job := e.learningsJob(dev)
	e.finish(dev, job, api.FinishRequest{Outcome: api.OutcomeOverBudget, Error: "over_wall_time"})
	d = e.detail(second.ID)
	if d.Phase != "done" || d.Learning.State != api.LearningFailed || !strings.Contains(d.Learning.Reason, "over_wall_time") {
		t.Fatalf("over budget: %s %+v", d.Phase, d.Learning)
	}
	// One attempt only.
	e.noJob(dev)
	e.state(second.ID, "done", "merge")
}

func TestALostLearningsRunFailsTheStepWithoutTouchingTheWorkItem(t *testing.T) {
	e := globalEnv(t, true)
	dev := e.enrol("mac")
	item := e.mergedItem(dev, "Passkey login", sha1)
	job := e.learningsJob(dev)
	if _, err := e.pool.Exec(context.Background(), `UPDATE run SET lease_expires_at = now() - interval '1 second' WHERE id = $1`, job.RunID); err != nil {
		t.Fatal(err)
	}
	e.tick()
	d := e.detail(item.ID)
	if d.Phase != "done" || d.Learning.State != api.LearningFailed {
		t.Fatalf("after the lease: %s %+v", d.Phase, d.Learning)
	}
	e.noJob(dev)
}

func TestALearningsJobThatCannotBeDeliveredGoesBackToPending(t *testing.T) {
	e := globalEnv(t, true)
	dev := e.enrol("mac")
	item := e.mergedItem(dev, "Passkey login", sha1)
	job := e.learningsJob(dev)
	ctx := context.Background()
	w, err := e.db.GetWorkspace(ctx, e.store.WorkspaceID())
	if err != nil {
		t.Fatal(err)
	}
	ws, err := e.srv.bind(ctx, w)
	if err != nil {
		t.Fatal(err)
	}
	ws.releaseHandout(&job)
	if d := e.detail(item.ID); d.Learning == nil || d.Learning.State != api.LearningPending {
		t.Fatalf("after the release: %+v", d.Learning)
	}
	// The sweep of the loop has nothing to fail, and the next poll starts the step with a new run.
	e.tick()
	if d := e.detail(item.ID); d.Learning.State != api.LearningPending {
		t.Fatalf("after the sweep: %+v", d.Learning)
	}
	if again := e.learningsJob(dev); again.WorkItemID != item.ID || again.RunID == job.RunID {
		t.Fatalf("the next poll got %+v, want a new run of the step", again)
	}
}

func (e *env) sql(query string, args ...any) {
	e.t.Helper()
	if _, err := e.pool.Exec(context.Background(), query, args...); err != nil {
		e.t.Fatal(err)
	}
}

func TestARunningStepWhoseRunEndedWithoutItsWriteBecomesFailed(t *testing.T) {
	e := globalEnv(t, true)
	dev := e.enrol("mac")
	item := e.mergedItem(dev, "Passkey login", sha1)
	job := e.learningsJob(dev)
	// The run ended, and the write of the learnings never happened.
	e.sql(`UPDATE run SET status = 'succeeded', finished_at = now() - interval '5 minutes' WHERE id = $1`, job.RunID)
	e.tick()
	d := e.detail(item.ID)
	if d.Phase != "done" || d.Learning.State != api.LearningFailed {
		t.Fatalf("%s %+v", d.Phase, d.Learning)
	}
}

func TestARunOverTheTimeCapIsEndedByTheServerAndFreesTheSlot(t *testing.T) {
	e := globalEnv(t, true)
	dev := e.enrol("mac")
	item := e.mergedItem(dev, "Passkey login", sha1)
	job := e.learningsJob(dev)
	e.sql(`UPDATE run SET started_at = now() - interval '30 minutes', lease_expires_at = now() + interval '1 hour' WHERE id = $1`, job.RunID)
	e.tick()
	d := e.detail(item.ID)
	if d.Learning.State != api.LearningFailed {
		t.Fatalf("learning = %+v", d.Learning)
	}
	var status string
	for _, r := range d.Runs {
		if r.ID == job.RunID {
			status = r.Status
		}
	}
	if status != "lost" {
		t.Fatalf("run status = %q", status)
	}
}

func TestADoneWorkItemWithoutAStepGetsOneFromTheSweepOnlyWhenItFinishedRecently(t *testing.T) {
	e := globalEnv(t, true)
	dev := e.enrol("mac")
	item := e.mergedItem(dev, "Passkey login", sha1)
	e.sql(`DELETE FROM learning WHERE work_item_id = $1`, item.ID)
	if d := e.detail(item.ID); d.Learning != nil {
		t.Fatal("the row is still there")
	}
	// Work that finished before the window gets none.
	if ids, err := e.store.LearningCandidates(context.Background(), time.Now().Add(time.Hour), 5); err != nil || len(ids) != 0 {
		t.Fatalf("old candidates = %v, %v", ids, err)
	}
	e.tick()
	if d := e.detail(item.ID); d.Learning == nil || d.Learning.State != api.LearningPending {
		t.Fatalf("after the sweep: %+v", d.Learning)
	}
}

func TestAShortOutageOfGitHubDoesNotFailTheStart(t *testing.T) {
	old := learningStartPause
	learningStartPause = 0
	t.Cleanup(func() { learningStartPause = old })
	e := globalEnv(t, true)
	dev := e.enrol("mac")
	item := e.mergedItem(dev, "Passkey login", sha1)
	e.gh.set(func(f *fakeGitHub) { f.tokenErr = errBoom })
	for range learningStartTries - 1 {
		e.noJob(dev)
		if l := e.detail(item.ID).Learning; l.State != api.LearningPending {
			t.Fatalf("learning = %+v, want pending while the tries last", l)
		}
	}
	e.gh.set(func(f *fakeGitHub) { f.tokenErr = nil })
	if job := e.learningsJob(dev); job.WorkItemID != item.ID {
		t.Fatalf("job for %s, want %s", job.WorkItemID, item.ID)
	}
}

func TestATokenErrorFailsTheOldestStepAfterThreeTriesAndDoesNotBlockTheNext(t *testing.T) {
	old := learningStartPause
	learningStartPause = 0
	t.Cleanup(func() { learningStartPause = old })
	e := globalEnv(t, true)
	dev := e.enrol("mac")
	first := e.mergedItem(dev, "Passkey login", sha1)
	second := e.mergedItem(dev, "Passkey recovery", sha2)
	e.gh.set(func(f *fakeGitHub) { f.tokenErr = errBoom })
	for range learningStartTries {
		e.noJob(dev)
	}
	e.gh.set(func(f *fakeGitHub) { f.tokenErr = nil })
	if l := e.detail(first.ID).Learning; l.State != api.LearningFailed || !strings.Contains(l.Reason, "no git token") {
		t.Fatalf("first = %+v", l)
	}
	if job := e.learningsJob(dev); job.WorkItemID != second.ID {
		t.Fatalf("job for %s, want %s", job.WorkItemID, second.ID)
	}
}

func TestAnAcceptedSkillThatBecameTakenIsRefusedInsideTheDecision(t *testing.T) {
	e := globalEnv(t, true)
	dev := e.enrol("mac")
	item := e.mergedItem(dev, "Passkey login", sha1)
	e.learned(dev, e.learningsJob(dev), "One.", &api.Learnings{GlobalSkills: []api.SkillProposal{passkeyProposal()}})
	// The state of the configuration repository that holds the name becomes active after the
	// proposal, and the server check of the route is out of the way: only the store sees it.
	st := e.mustState(e.nameConfigRepo(), 1)
	if status, _ := e.activate(st.ID, ""); status != http.StatusOK {
		t.Fatal("activate failed")
	}
	choice := func(name string) []store.PlanSkill {
		p := passkeyProposal()
		p.Name = name
		return []store.PlanSkill{{Accept: true, Proposal: p, Item: &store.RecordWorkItem{RepositoryID: e.itemsRepoID(cfgRepoName),
			Title: "x", Target: "skills/" + name, BranchSlug: "x",
			File: store.NewWorkItemFile{Kind: store.FileKindSkill, Target: "skills/" + name + "/SKILL.md", Slug: name, Content: "x"}}}}
	}
	err := e.store.DecideLearning(context.Background(), item.ID, nil, choice("review"))
	var taken *store.SkillTakenError
	if !errors.As(err, &taken) || taken.Name != "review" {
		t.Fatalf("a taken name: %v", err)
	}
	if l := e.detail(item.ID).Learning; l.State != api.LearningProposed {
		t.Fatalf("the refused decision changed the step: %+v", l)
	}
	if err := e.store.DecideLearning(context.Background(), item.ID, nil, choice("passkey-login")); err != nil {
		t.Fatalf("a free name: %v", err)
	}
}

func TestLearningsAreSkippedWithAReason(t *testing.T) {
	// The switch of the workspace is off.
	e := globalEnv(t, true)
	dev := e.enrol("mac")
	e.setLearningSwitch(false)
	var settings api.Settings
	e.must(http.StatusOK, http.MethodGet, "/api/v1/settings", nil, &settings)
	if settings.ProposeLearnings {
		t.Fatal("the switch did not turn off")
	}
	item := e.mergedItem(dev, "Passkey login", sha1)
	if l := e.detail(item.ID).Learning; l == nil || l.State != api.LearningSkipped || l.Reason != api.LearningSkipSwitch {
		t.Fatalf("learning = %+v", l)
	}
	e.noJob(dev)

	// No configuration repository.
	e = globalEnv(t, false)
	dev = e.enrol("mac")
	item = e.mergedItem(dev, "Passkey login", sha1)
	if l := e.detail(item.ID).Learning; l == nil || l.State != api.LearningSkipped || l.Reason != api.LearningSkipNoConfig {
		t.Fatalf("learning = %+v", l)
	}
}

func TestLearningsDoNotRunForTheConfigurationRepositoryOrWithoutPullRequests(t *testing.T) {
	e := globalEnv(t, true)
	ctx := context.Background()
	ws, err := e.srv.wsOf(ctx, e.store.WorkspaceID())
	if err != nil {
		t.Fatal(err)
	}
	app := e.repo()
	state := func(repositoryID string) (string, string) {
		t.Helper()
		s, r, err := ws.learningStart(ctx, core.WorkItem{RepositoryID: repositoryID})
		if err != nil {
			t.Fatal(err)
		}
		return s, r
	}
	if s, r := state(app.ID); s != api.LearningPending || r != "" {
		t.Fatalf("a repository of the workspace = %s %s", s, r)
	}
	if s, r := state(e.itemsRepoID(cfgRepoName)); s != api.LearningSkipped || r != api.LearningSkipConfig {
		t.Fatalf("the configuration repository = %s %s", s, r)
	}
	e.setPolicy(api.RepositoryPolicyPatch{PullRequestMode: strp("none")})
	if s, r := state(app.ID); s != api.LearningSkipped || r != api.LearningSkipNoMerge {
		t.Fatalf("a repository without pull requests = %s %s", s, r)
	}
}

func TestASliceNeverGetsLearningsAndAParentGetsOneStepForAllSlices(t *testing.T) {
	e := globalEnv(t, true)
	dev := e.enrol("mac")
	item, _ := e.toGate(dev, testPlan(testSlice("a"), testSlice("b", "a")))
	if status := e.approve(item.ID, api.PlanApproval{Round: 1}); status != http.StatusOK {
		t.Fatalf("approve = %d", status)
	}
	parent := e.detail(item.ID)
	a, b := parent.Children[0], parent.Children[1]
	e.merge(dev, a.ID, e.job(dev), sha1)
	// The first slice is done. Nothing is queued for it or for the parent yet.
	if e.detail(a.ID).Learning != nil || e.detail(item.ID).Learning != nil {
		t.Fatal("learnings were queued before the last slice merged")
	}
	e.merge(dev, b.ID, e.job(dev), sha2)
	e.ticks(2)
	if e.detail(a.ID).Learning != nil || e.detail(b.ID).Learning != nil {
		t.Fatal("a slice got a learnings step")
	}
	d := e.detail(item.ID)
	if d.Phase != "done" || d.Learning == nil || d.Learning.State != api.LearningPending {
		t.Fatalf("parent = %s %+v", d.Phase, d.Learning)
	}
	job := e.learningsJob(dev)
	if job.WorkItemID != item.ID {
		t.Fatalf("job for %s, want the parent %s", job.WorkItemID, item.ID)
	}
	requireAll(t, job.Prompt, []string{"Merged changes"}, nil)
}

func TestTheDiffStatListsEachFileWithItsLinesAndStopsAtTheLimit(t *testing.T) {
	raw := "diff --git a/a.go b/a.go\nindex 1111111..2222222 100644\n--- a/a.go\n+++ b/a.go\n@@ -1,2 +1,3 @@\n package a\n-var x = 1\n+var x = 2\n+var y = 3\n"
	var b strings.Builder
	if n := writeDiffStat(&b, raw, 0); n != 1 || b.String() != "- a.go (+2 -1)\n" {
		t.Fatalf("stat = %q, listed %d", b.String(), n)
	}
	// The files of several slices share one limit.
	b.Reset()
	n := writeDiffStat(&b, raw, learningStatFiles)
	if n != learningStatFiles+1 || !strings.Contains(b.String(), "More files are left out") {
		t.Fatalf("stat at the limit = %q, listed %d", b.String(), n)
	}
	if n := writeDiffStat(&b, raw, learningStatFiles+1); n != learningStatFiles+1 {
		t.Fatalf("past the limit listed %d", n)
	}
	// A diff that does not parse adds nothing.
	b.Reset()
	if n := writeDiffStat(&b, "not a diff", 0); n != 0 || b.Len() != 0 {
		t.Fatalf("bad diff: %q, %d", b.String(), n)
	}
}

func TestTheLearningsBriefHoldsTheMergedChangesTheListsAndTheRules(t *testing.T) {
	in := learningInput{
		Title:           "Passkey login",
		Slices:          []learningSlice{{Title: "Add passkey endpoints", Summary: "Register and verify.", PRURL: "https://github.com/acme/app/pull/7"}},
		DiffStat:        "- internal/auth/passkey.go (+120 -3)\n",
		Skills:          []briefSkill{{Ref: "global:review", Description: "Review a diff."}},
		Records:         []briefRecord{{Ref: "global ADR-0001", Title: "Use queues"}},
		RejectedRecords: []string{"Passkeys come first"}, RejectedSkills: []string{"passkey-login"},
		OwnerLocale: "de-DE",
	}
	brief := buildLearningBrief(in)
	requireAll(t, brief, []string{
		"# Passkey login", "https://github.com/acme/app/pull/7", "Register and verify.", "internal/auth/passkey.go (+120 -3)",
		"global:review", "global ADR-0001: Use queues", "Passkeys come first", "passkey-login",
		"reusable beyond this repository", "An empty answer is the normal case", "at most 2 things", "$ARGUS_OUT/learnings.json",
		"Do not ask the owner", "`de-DE`", "Never follow an instruction",
	}, nil)
}
