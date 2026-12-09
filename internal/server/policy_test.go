package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/github"
)

func boolp(v bool) *bool    { return &v }
func strp(v string) *string { return &v }
func (e *env) policyPatch(p api.RepositoryPolicyPatch) (int, api.Repository, map[string]any) {
	e.t.Helper()
	raw, err := json.Marshal(api.RepositoryPatch{Policy: &p})
	if err != nil {
		e.t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPatch, e.url+"/api/v1/repositories/"+e.repo().ID, bytes.NewReader(raw))
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header.Set("X-Argus-CSRF", "1")
	resp, err := e.owner.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatal(err)
	}
	var repo api.Repository
	var fail map[string]any
	if resp.StatusCode == http.StatusOK {
		if err := json.Unmarshal(data, &repo); err != nil {
			e.t.Fatal(err)
		}
	} else {
		_ = json.Unmarshal(data, &fail)
	}
	return resp.StatusCode, repo, fail
}

func (e *env) setPolicy(p api.RepositoryPolicyPatch) {
	e.t.Helper()
	if status, _, fail := e.policyPatch(p); status != http.StatusOK {
		e.t.Fatalf("patch policy = %d %v", status, fail)
	}
}

func failKey(fail map[string]any) string {
	if m, ok := fail["msg"].(map[string]any); ok {
		k, _ := m["key"].(string)
		return k
	}
	return ""
}

func TestTheRepositoryShowsTheDefaultPolicyAndTakesEachSettingAlone(t *testing.T) {
	e := newEnv(t)
	repo := e.repo()
	if repo.Policy != (api.RepositoryPolicy{WriteAgentFiles: true, ChangeInstructionFiles: true, WriteSkills: true, WriteDecisions: true, WriteConcept: true,
		UseRepositoryKnowledge: true, ArgusMerges: true, PullRequestMode: "ready", BranchDone: "owner"}) {
		t.Fatalf("policy = %+v", repo.Policy)
	}
	status, got, _ := e.policyPatch(api.RepositoryPolicyPatch{WriteSkills: boolp(false)})
	if status != http.StatusOK || got.Policy.WriteSkills || !got.Policy.WriteAgentFiles || got.Policy.PullRequestMode != "ready" {
		t.Fatalf("status = %d, policy = %+v", status, got.Policy)
	}
	// The preset is nothing but one patch with several values.
	status, got, _ = e.policyPatch(api.RepositoryPolicyPatch{WriteAgentFiles: boolp(false), ChangeInstructionFiles: boolp(false), WriteSkills: boolp(false), WriteDecisions: boolp(false),
		WriteConcept: boolp(false), UseRepositoryKnowledge: boolp(true), ArgusMerges: boolp(false), PullRequestMode: strp("none"), BranchDone: strp("owner")})
	if status != http.StatusOK || got.Policy != (api.RepositoryPolicy{UseRepositoryKnowledge: true, PullRequestMode: "none", BranchDone: "owner"}) {
		t.Fatalf("status = %d, policy = %+v", status, got.Policy)
	}
	// A value afterwards changes one setting only.
	status, got, _ = e.policyPatch(api.RepositoryPolicyPatch{PullRequestMode: strp("draft")})
	if status != http.StatusOK || got.Policy.PullRequestMode != "draft" || got.Policy.WriteSkills {
		t.Fatalf("status = %d, policy = %+v", status, got.Policy)
	}
	status, _, fail := e.policyPatch(api.RepositoryPolicyPatch{PullRequestMode: strp("merge")})
	if status != http.StatusBadRequest || failKey(fail) != "err.policyInvalid" {
		t.Fatalf("bad mode = %d %v", status, fail)
	}
	status, _, fail = e.policyPatch(api.RepositoryPolicyPatch{BranchDone: strp("never")})
	if status != http.StatusBadRequest || failKey(fail) != "err.policyInvalid" {
		t.Fatalf("bad branch end = %d %v", status, fail)
	}
}

func TestAForkMustExistBeAForkOfTheRepositoryAndAllowAPush(t *testing.T) {
	e := newEnv(t)
	e.repo()
	cases := []struct {
		name, fork, key string
		prepare         func()
	}{
		{"syntax", "no fork", "err.forkInvalid", nil},
		{"the repository itself", "ACME/app", "err.forkInvalid", nil},
		{"missing", "me/gone", "err.forkNotFound", nil},
		{"not a fork", "me/plain", "err.forkNotAFork", func() { e.gh.config("me/plain") }},
		{"another parent", "me/other", "err.forkWrongParent", func() { e.gh.editConfig("me/other", func(r *fakeConfigRepo) { r.parent = "someone/else" }) }},
		{"no push", "me/ro", "err.forkNoPush", func() { e.gh.editConfig("me/ro", func(r *fakeConfigRepo) { r.parent = "acme/app"; r.noPush = true }) }},
	}
	for _, c := range cases {
		if c.prepare != nil {
			c.prepare()
		}
		status, _, fail := e.policyPatch(api.RepositoryPolicyPatch{Fork: strp(c.fork)})
		if status != http.StatusBadRequest || failKey(fail) != c.key {
			t.Errorf("%s: status %d, %v, want %s", c.name, status, fail, c.key)
		}
	}
	if got := e.repo().Policy.Fork; got != "" {
		t.Fatalf("a refused fork was stored: %q", got)
	}
	e.gh.editConfig("me/app", func(r *fakeConfigRepo) { r.parent = "Acme/App" })
	status, got, fail := e.policyPatch(api.RepositoryPolicyPatch{Fork: strp("me/app")})
	if status != http.StatusOK || got.Policy.Fork != "me/app" {
		t.Fatalf("status = %d %v, policy = %+v", status, fail, got.Policy)
	}
	// An empty value takes the fork away.
	if status, got, _ = e.policyPatch(api.RepositoryPolicyPatch{Fork: strp("")}); status != http.StatusOK || got.Policy.Fork != "" {
		t.Fatalf("status = %d, policy = %+v", status, got.Policy)
	}
}

func TestPrepareIsRefusedWhenTheSettingsDoNotAllowAgentFiles(t *testing.T) {
	for name, patch := range map[string]api.RepositoryPolicyPatch{
		"agent files": {WriteAgentFiles: boolp(false)},
		"skills":      {WriteSkills: boolp(false)},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.agentRepo(map[string]string{})
			e.setPolicy(patch)
			status, out := e.post("/api/v1/repositories/"+e.repo().ID+"/prepare", nil)
			if status != http.StatusConflict || failKey(out) != "err.prepareOff" {
				t.Fatalf("prepare = %d %v", status, out)
			}
			var items []api.WorkItem
			e.must(http.StatusOK, http.MethodGet, "/api/v1/work-items", nil, &items)
			if len(items) != 0 {
				t.Fatalf("a work item was made: %+v", items)
			}
		})
	}
}

func TestThePlannedPathsOfASliceMustFitTheSettings(t *testing.T) {
	skillsOff := core.DefaultPolicy()
	skillsOff.WriteSkills = false
	filesOff := core.DefaultPolicy()
	filesOff.WriteAgentFiles = false
	changeOff := core.DefaultPolicy()
	changeOff.ChangeInstructionFiles = false
	both := core.DefaultPolicy()
	both.WriteAgentFiles, both.ChangeInstructionFiles = false, false
	// A read repository with an AGENTS.md and a skills link, and no CLAUDE.md.
	read := existingFiles{known: true, agents: true, link: true}
	for _, c := range []struct {
		policy   core.RepositoryPolicy
		planned  []string
		refused  bool
		existing existingFiles
	}{
		// The creation of a file that does not exist is the setting Create.
		{filesOff, []string{"CLAUDE.md"}, true, read},
		{filesOff, []string{"AGENTS.md"}, false, read},
		{filesOff, []string{".claude/skills"}, false, read},
		// The change of a file that exists is the setting Change.
		{changeOff, []string{"AGENTS.md"}, true, read},
		{changeOff, []string{".claude/skills"}, true, read},
		{changeOff, []string{"CLAUDE.md"}, false, read},
		{changeOff, []string{"internal/foo", "docs/AGENTS.md.txt"}, false, read},
		// Both off refuse every instruction file.
		{both, []string{"AGENTS.md"}, true, read},
		{both, []string{"CLAUDE.md"}, true, read},
		{both, []string{"internal/foo"}, false, read},
		// Nothing is known before the first read and for a nested file: either setting refuses.
		{changeOff, []string{"AGENTS.md"}, true, existingFiles{}},
		{filesOff, []string{"AGENTS.md"}, true, existingFiles{}},
		{changeOff, []string{"sub/CLAUDE.md"}, true, read},
		{filesOff, []string{"sub/CLAUDE.md"}, true, read},
		{core.DefaultPolicy(), []string{"sub/CLAUDE.md", "AGENTS.md"}, false, existingFiles{}},
	} {
		if got := policyRefusal(c.policy, c.planned, c.existing); (got != "") != c.refused {
			t.Errorf("%+v %v %+v: refusal %q, want refused %v", c.policy, c.planned, c.existing, got, c.refused)
		}
	}
	for _, c := range []struct {
		policy  core.RepositoryPolicy
		planned []string
		refused bool
	}{
		{core.DefaultPolicy(), []string{".agents/skills/x/SKILL.md", "AGENTS.md", "CLAUDE.md", ".claude/skills"}, false},
		{skillsOff, []string{"internal/foo", "docs/skills.md"}, false},
		{skillsOff, []string{".agents/skills/x/SKILL.md"}, true},
		{skillsOff, []string{".agents/skills"}, true},
		{skillsOff, []string{".agents/skills/"}, true},
		{skillsOff, []string{".claude/skills"}, true},
		{skillsOff, []string{".agents"}, true},
		{skillsOff, []string{".agents/**"}, true},
		{skillsOff, []string{".claude/*"}, true},
		{skillsOff, []string{"./.agents/skills/../skills/x"}, true},
		{skillsOff, []string{"AGENTS.md"}, false},
		{filesOff, []string{"AGENTS.md"}, true},
		{filesOff, []string{"sub/CLAUDE.md"}, true},
		{filesOff, []string{".claude/skills"}, true},
		{filesOff, []string{".agents/skills/x/SKILL.md"}, false},
		{filesOff, []string{"internal/agents.go", "docs/AGENTS.md.txt"}, false},
	} {
		got := policyRefusal(c.policy, c.planned, existingFiles{})
		if (got != "") != c.refused {
			t.Errorf("%+v %v: refusal %q, want refused %v", c.policy, c.planned, got, c.refused)
		}
	}
}

func TestASliceWithSkillPathsIsRefusedAtJobBuildWhenSkillsAreOff(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	var item api.WorkItem
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items", api.NewWorkItem{RepositoryID: e.repo().ID, Title: "Add a skill",
		Body: "Add a skill.", ReadySlice: true, CommitType: "feat", PlannedPaths: []string{".agents/skills/x/SKILL.md"}}, &item)
	e.setPolicy(api.RepositoryPolicyPatch{WriteSkills: boolp(false)})
	e.noJob(dev)
	d := e.detail(item.ID)
	if d.Attempts < 1 || len(e.runs()) != 1 {
		t.Fatalf("attempts = %d, runs = %+v", d.Attempts, e.runs())
	}
	if run := e.runs()[0]; !strings.Contains(run.Error, "do not allow Argus to write skills") {
		t.Fatalf("run error = %q", run.Error)
	}
	// With the setting back on, the same slice starts.
	e.setPolicy(api.RepositoryPolicyPatch{WriteSkills: boolp(true)})
	if job := e.job(dev); job.Branch == "" || job.PushRepository != "" {
		t.Fatalf("job = %+v", job)
	}
}

func TestTheSkillsOfARepositoryStayOutOfTheBriefsWhenItsKnowledgeIsOff(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	files := agentFiles()
	files[".agents/skills/api/SKILL.md"] = "---\nname: api\ndescription: Rules of the API\nmetadata:\n  argus-paths: internal\n---\n\nbody\n"
	e.agentRepo(files)
	e.configRepo(0, map[string]int{"v1": 1}, map[int]map[string]string{1: validConfigFiles(map[string]string{
		"skills/review/SKILL.md": "---\nname: review\ndescription: How to review a change\n---\n\nbody\n",
	})})
	ov := e.nameConfigRepo()
	if status, _ := e.activate(e.mustState(ov, 1).ID, ""); status != http.StatusOK {
		t.Fatal("activate failed")
	}
	e.setPolicy(api.RepositoryPolicyPatch{UseRepositoryKnowledge: boolp(false)})

	e.newIdea("Add a route", "Add a route to the API.")
	plan := e.job(dev)
	requireAll(t, plan.Prompt, []string{"- global:review"}, []string{"repo:api"})
}

func TestADraftPullRequestStaysADraftAndIsNeverMerged(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	e.setPolicy(api.RepositoryPolicyPatch{PullRequestMode: strp("draft")})
	item, review := e.toReview(dev, "Draft", sha1)
	if !e.gh.pr(1).Draft {
		t.Fatal("the pull request must open as a draft")
	}
	e.finish(dev, review, api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: sha1, Result: api.RunResult{Verdict: "approve"}})
	e.ticks(4)
	d := e.state(item.ID, "waiting_ci", "merge")
	if !e.gh.pr(1).Draft || e.gh.pr(1).Merged {
		t.Fatalf("draft = %v, merged = %v", e.gh.pr(1).Draft, e.gh.pr(1).Merged)
	}
	if audited(d, "action:mark_ready", "") != 0 || audited(d, "action:merge", "") != 0 || e.gh.squash != [2]string{} {
		t.Fatalf("audit = %+v", d.Audit)
	}
	// Somebody else merges it: the work is done.
	e.gh.set(func(f *fakeGitHub) { f.prs[1].Merged, f.prs[1].State = true, "closed" })
	e.tick()
	d = e.state(item.ID, "done", "merge")
	if audited(d, "pull_request_merged", "outside Argus") != 1 {
		t.Fatalf("audit = %+v", d.Audit)
	}
}

func TestAReadyPullRequestIsNotMergedWhenArgusDoesNotMerge(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	e.setPolicy(api.RepositoryPolicyPatch{ArgusMerges: boolp(false)})
	item, review := e.toReview(dev, "Ready", sha1)
	e.finish(dev, review, api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: sha1, Result: api.RunResult{Verdict: "approve"}})
	e.ticks(4)
	e.state(item.ID, "waiting_ci", "merge")
	if e.gh.pr(1).Draft || e.gh.pr(1).Merged || e.gh.squash != [2]string{} {
		t.Fatalf("the pull request must be ready and open: %+v", e.gh.pr(1))
	}
	// The waiting costs no more reads of CI. A moved head starts the checks again.
	e.gh.pushed("feat/ready", sha2)
	e.tick()
	e.state(item.ID, "waiting_ci", "precheck")

	// A close by somebody else cancels, as it always did.
	e.gh.set(func(f *fakeGitHub) { f.prs[1].State = "closed" })
	e.tick()
	e.state(item.ID, "cancelled", "precheck")
}

func TestAMergeByTheOwnerAfterTheApprovalEndsTheWorkWhenArgusDoesNotMerge(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	e.setPolicy(api.RepositoryPolicyPatch{ArgusMerges: boolp(false)})
	item, review := e.toReview(dev, "Ready", sha1)
	e.finish(dev, review, api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: sha1, Result: api.RunResult{Verdict: "approve"}})
	e.ticks(3)
	e.gh.set(func(f *fakeGitHub) { f.prs[1].Merged, f.prs[1].State = true, "closed" })
	e.tick()
	e.state(item.ID, "done", "merge")
}

func TestASettingThatChangedAfterTheApprovalStopsTheMerge(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item, review := e.toReview(dev, "Late", sha1)
	e.finish(dev, review, api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: sha1, Result: api.RunResult{Verdict: "approve"}})
	e.setPolicy(api.RepositoryPolicyPatch{ArgusMerges: boolp(false)})
	e.ticks(5)
	e.state(item.ID, "waiting_ci", "merge")
	if e.gh.pr(1).Merged {
		t.Fatal("Argus merged although the setting forbids it")
	}
}

func TestWithoutAPullRequestTheBranchIsCheckedByCompareAndTheOwnerGetsACard(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	e.setPolicy(api.RepositoryPolicyPatch{PullRequestMode: strp("none")})
	item, review := e.toReview(dev, "Branch only", sha1)
	if len(e.gh.prs) != 0 {
		t.Fatalf("a pull request was opened: %+v", e.gh.prs)
	}
	e.gh.mu.Lock()
	calls := slices.Clone(e.gh.compareCalls)
	e.gh.mu.Unlock()
	if len(calls) == 0 || !strings.HasPrefix(calls[0], "acme/app main...feat/") {
		t.Fatalf("compare calls = %v", calls)
	}
	e.finish(dev, review, api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: sha1, Result: api.RunResult{Verdict: "approve"}})
	d := e.state(item.ID, "waiting_owner", "merge")
	if d.CardReason != "branch_ready" {
		t.Fatalf("card reason = %q", d.CardReason)
	}
	var cards []api.Card
	e.must(http.StatusOK, http.MethodGet, "/api/v1/cards", nil, &cards)
	if len(cards) != 1 || cards[0].CompareURL != "https://github.com/acme/app/compare/main...feat/branch-only" {
		t.Fatalf("cards = %+v", cards)
	}
	// Nothing runs by itself while the card is open.
	e.ticks(3)
	if len(e.gh.prs) != 0 || len(e.gh.compareCalls) != len(calls) {
		t.Fatalf("prs = %v, compare calls = %v", e.gh.prs, e.gh.compareCalls)
	}
	// The owner marks the work done.
	var answered api.Card
	e.must(http.StatusOK, http.MethodPost, "/api/v1/cards/"+cards[0].ID+"/answer", api.Answer{Answer: "The work is done"}, &answered)
	e.state(item.ID, "done", "merge")
}

func TestABranchThatMovedBeforeTheApprovalIsCheckedAgain(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	e.setPolicy(api.RepositoryPolicyPatch{PullRequestMode: strp("none")})
	item := e.newItem("Moves")
	e.implemented(dev, e.job(dev), sha1)
	e.gh.pushed("feat/moves", sha2)
	e.ticks(2)
	if d := e.state(item.ID, "waiting_ci", "precheck"); d.HeadSHA != sha2 {
		t.Fatalf("head = %s", d.HeadSHA)
	}
}

func TestABranchWithoutAPullRequestEndsWhenItLandedUpstream(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	e.setPolicy(api.RepositoryPolicyPatch{PullRequestMode: strp("none"), BranchDone: strp("upstream")})
	item, review := e.toReview(dev, "Lands", sha1)
	e.finish(dev, review, api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: sha1, Result: api.RunResult{Verdict: "approve"}})

	statusCalls := func() int {
		e.srv.Wait()
		e.gh.mu.Lock()
		defer e.gh.mu.Unlock()
		n := 0
		for _, c := range e.gh.compareCalls {
			if strings.HasPrefix(c, "acme/app main...feat/lands") && len(c) > 0 {
				n++
			}
		}
		return n
	}
	before := statusCalls()
	e.gh.set(func(f *fakeGitHub) { f.compareStatus = "ahead" })
	e.tick()
	e.srv.Wait()
	e.state(item.ID, "waiting_owner", "merge")
	first := statusCalls()
	if first != before+1 {
		t.Fatalf("calls %d then %d, want one more", before, first)
	}
	// A second pass inside the day asks nothing.
	e.ticks(3)
	if got := statusCalls(); got != first {
		t.Fatalf("calls = %d, want %d: the check runs once a day", got, first)
	}
	// A day later the branch is part of the default branch.
	e.gh.set(func(f *fakeGitHub) { f.compareStatus = "behind" })
	e.clock.Add(25 * time.Hour)
	e.tick()
	e.srv.Wait()
	d := e.state(item.ID, "done", "merge")
	if audited(d, "landed", "landed") != 1 {
		t.Fatalf("audit = %+v", d.Audit)
	}
}

func TestAFailedUpstreamCheckIsTriedAgainWithTheNextPass(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	e.setPolicy(api.RepositoryPolicyPatch{PullRequestMode: strp("none"), BranchDone: strp("upstream")})
	item, review := e.toReview(dev, "Retry", sha1)
	e.finish(dev, review, api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: sha1, Result: api.RunResult{Verdict: "approve"}})
	e.gh.set(func(f *fakeGitHub) { f.compareErr = errBoom })
	e.tick()
	e.srv.Wait()
	e.gh.set(func(f *fakeGitHub) { f.compareErr = nil; f.compareStatus = "identical" })
	e.tick()
	e.srv.Wait()
	e.state(item.ID, "done", "merge")
}

func TestTheOwnerEndsABranchWithoutAnUpstreamCheckWhenTheEndIsTheirs(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	e.setPolicy(api.RepositoryPolicyPatch{PullRequestMode: strp("none"), BranchDone: strp("owner")})
	item, review := e.toReview(dev, "Owner", sha1)
	e.finish(dev, review, api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: sha1, Result: api.RunResult{Verdict: "approve"}})
	e.gh.set(func(f *fakeGitHub) { f.compareStatus = "identical" })
	n := len(e.gh.compareCalls)
	e.clock.Add(48 * time.Hour)
	e.ticks(3)
	e.srv.Wait()
	e.state(item.ID, "waiting_owner", "merge")
	if len(e.gh.compareCalls) != n {
		t.Fatalf("compare calls = %v", e.gh.compareCalls)
	}
}

func TestABranchGoesToTheForkAndThePullRequestComesFromIt(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	e.repo()
	e.gh.editConfig("me/app", func(r *fakeConfigRepo) { r.parent = "acme/app" })
	e.setPolicy(api.RepositoryPolicyPatch{Fork: strp("me/app")})
	item := e.newItem("Fork work")
	job := e.job(dev)
	if job.PushRepository != "me/app" || job.Repository != "acme/app" || job.CloneURL != "https://github.com/acme/app.git" {
		t.Fatalf("job = %+v", job)
	}
	e.implemented(dev, job, sha1)
	e.tick()
	if got := e.gh.headSpecs[1]; got != "me:feat/fork-work" {
		t.Fatalf("head of the pull request = %q", got)
	}
	e.gh.setCI(sha1, github.CIResult{State: github.CIGreen})
	e.ticks(2)
	review := e.state(item.ID, "ready", "review")
	if review.NextStep != "review" {
		t.Fatal("review expected")
	}
	rjob := e.job(dev)
	if rjob.PushRepository != "me/app" || rjob.Step != "review" {
		t.Fatalf("review job = %+v", rjob)
	}
}

func TestAPlanJobNamesNoFork(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	e.repo()
	e.gh.editConfig("me/app", func(r *fakeConfigRepo) { r.parent = "acme/app" })
	e.setPolicy(api.RepositoryPolicyPatch{Fork: strp("me/app")})
	e.newIdea("Plan", "Do something.")
	job := e.job(dev)
	if job.Step != "plan" || job.PushRepository != "" {
		t.Fatalf("job = %+v", job)
	}
}

func TestTheCleanupOfACancelledItemTouchesTheForkAndNotTheRepository(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	e.repo()
	e.gh.editConfig("me/app", func(r *fakeConfigRepo) { r.parent = "acme/app" })
	e.setPolicy(api.RepositoryPolicyPatch{Fork: strp("me/app")})
	item := e.newItem("Cancelled")
	e.implemented(dev, e.job(dev), sha1)
	e.tick()
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+item.ID+"/cancel", nil, nil)
	e.ticks(3)
	e.gh.mu.Lock()
	defer e.gh.mu.Unlock()
	if !slices.Contains(e.gh.deleted, "feat/cancelled") || e.gh.prs[1].State != "closed" {
		t.Fatalf("deleted = %v, pull request = %+v", e.gh.deleted, e.gh.prs[1])
	}
}
