package server

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/knowledge"
	"github.com/ostendorf-cloud/argus/internal/store"
)

const foreignRecordDir = "repositories/acme/app/decisions"

var foreignProposal = api.ADRProposal{Title: "Use a queue", Context: "Bursty.", Decision: "Queue in front.", Consequences: "One more part."}

// foreignEnv is an environment with the repository acme/app, its decision records switched
// off, and acme/config named as the configuration repository.
func foreignEnv(t *testing.T, withConfig bool) *env {
	t.Helper()
	e := newEnv(t)
	e.agentRepo(agentFiles())
	e.setPolicy(api.RepositoryPolicyPatch{WriteDecisions: boolp(false)})
	if withConfig {
		e.configRepo(1, nil, map[int]map[string]string{1: validConfigFiles(nil)})
		e.nameConfigRepo()
	}
	return e
}

// itemsOf lists the work items of the repository with the name.
func (e *env) itemsOf(name string) []api.WorkItem {
	e.t.Helper()
	var all, out []api.WorkItem
	e.must(http.StatusOK, http.MethodGet, "/api/v1/work-items", nil, &all)
	for _, i := range all {
		if i.RepositoryName == name {
			out = append(out, i)
		}
	}
	return out
}

func TestAnAcceptedRecordOfAForeignRepositoryBecomesAWorkItemOfTheConfigurationRepository(t *testing.T) {
	e := foreignEnv(t, true)
	dev := e.enrol("mac")
	item, d := e.toGate(dev, gatePlanWithRecords(foreignProposal))
	// The proposal reaches the gate, and the gate says where an accepted record goes.
	if len(d.Plan.ADRs) != 1 || !d.Plan.RecordsInConfig {
		t.Fatalf("plan = %+v", d.Plan)
	}
	if status := e.approve(item.ID, api.PlanApproval{Round: 1, ADRs: []api.ADRChoice{{Decision: api.ADRAccept}}}); status != http.StatusOK {
		t.Fatalf("approve = %d", status)
	}
	// Nothing of the record is part of the work of the repository.
	d = e.state(item.ID, "ready", "implement")
	for _, p := range d.PlannedPaths {
		if strings.Contains(p, "decisions") {
			t.Fatalf("planned paths = %v", d.PlannedPaths)
		}
	}
	if files, _ := e.store.WorkItemFiles(context.Background(), item.ID); len(files) != 0 {
		t.Fatalf("the work item of the repository carries files: %+v", files)
	}
	if d.Plan.ADRStates[0].State != "accepted" {
		t.Fatalf("adr states = %+v", d.Plan.ADRStates)
	}

	cfg := e.itemsOf(cfgRepoName)
	if len(cfg) != 1 {
		t.Fatalf("work items of the configuration repository = %+v", cfg)
	}
	files, err := e.store.WorkItemFiles(context.Background(), cfg[0].ID)
	if err != nil || len(files) != 1 {
		t.Fatalf("files: %+v, %v", files, err)
	}
	f := files[0]
	if f.Kind != store.FileKindDecision || f.Target != foreignRecordDir || f.Slug != "use-a-queue" || !strings.Contains(f.Content, "status: accepted") {
		t.Fatalf("file = %+v", f)
	}
	if !strings.Contains(cfg[0].Title, "Use a queue") {
		t.Fatalf("title = %q", cfg[0].Title)
	}
	// The numbers of such a file count in the directory of the repository.
	info, err := e.store.GetWorkItemInfo(context.Background(), cfg[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := fileScope(info, f); got != (recordScope{ruleKey: "acme/app"}) {
		t.Fatalf("scope = %+v", got)
	}
	brief := filesSection(core.StepImplement, []briefFile{{Name: "use-a-queue.md", Target: f.Target}})
	if !strings.Contains(brief, "to `"+foreignRecordDir+"/<NNNN>-use-a-queue.md`") {
		t.Fatalf("brief = %s", brief)
	}
}

func TestTheScopeOfAnAttachedFileFollowsItsDirectory(t *testing.T) {
	item := store.WorkItemInfo{}
	item.RepositoryID = "repo-1"
	for target, want := range map[string]recordScope{
		store.DecisionsPath:                      {repositoryID: "repo-1"},
		store.GlobalDecisionsPath:                {},
		"repositories/acme/app/decisions":        {ruleKey: "acme/app"},
		"repositories/Acme/App/decisions":        {ruleKey: "acme/app"},
		"repositories/acme/app/decisions/nested": {repositoryID: "repo-1"},
	} {
		if got := fileScope(item, store.WorkItemFile{Target: target}); got != want {
			t.Errorf("fileScope(%q) = %+v, want %+v", target, got, want)
		}
	}
}

func TestARecordOfAForeignRepositoryCannotBeAcceptedWithoutAConfigurationRepository(t *testing.T) {
	e := foreignEnv(t, false)
	dev := e.enrol("mac")
	item, _ := e.toGate(dev, gatePlanWithRecords(foreignProposal))
	status, body := e.post("/api/v1/work-items/"+item.ID+"/plan/approve", api.PlanApproval{Round: 1, ADRs: []api.ADRChoice{{Decision: api.ADRAccept}}})
	if status != http.StatusConflict || failKey(body) != "err.recordsNoConfigRepo" {
		t.Fatalf("approve = %d %v", status, body)
	}
	// Nothing changed: the plan still waits, and a rejection of the record still works.
	e.state(item.ID, "waiting_owner", "plan")
	if status := e.approve(item.ID, api.PlanApproval{Round: 1, ADRs: []api.ADRChoice{{Decision: api.ADRReject}}}); status != http.StatusOK {
		t.Fatalf("reject = %d", status)
	}
	if got := e.itemsOf("acme/app"); len(got) == 0 {
		t.Fatal("the work item vanished")
	}
}

func TestARecordForAForeignRepositoryCreatedByHandGoesToTheConfigurationRepository(t *testing.T) {
	e := foreignEnv(t, true)
	status, body := e.post("/api/v1/decision-records", api.NewDecisionRecord{ADRProposal: foreignProposal, RepositoryID: e.itemsRepoID("acme/app")})
	if status != http.StatusCreated {
		t.Fatalf("create = %d %v", status, body)
	}
	if len(e.itemsOf("acme/app")) != 0 {
		t.Fatal("a work item of the repository itself was created")
	}
	cfg := e.itemsOf(cfgRepoName)
	if len(cfg) != 1 {
		t.Fatalf("work items of the configuration repository = %+v", cfg)
	}
	files, _ := e.store.WorkItemFiles(context.Background(), cfg[0].ID)
	if len(files) != 1 || files[0].Target != foreignRecordDir {
		t.Fatalf("files = %+v", files)
	}
}

func TestARecordForAForeignRepositoryByHandIsRefusedWithoutAConfigurationRepository(t *testing.T) {
	e := foreignEnv(t, false)
	status, body := e.post("/api/v1/decision-records", api.NewDecisionRecord{ADRProposal: foreignProposal, RepositoryID: e.itemsRepoID("acme/app")})
	if status != http.StatusConflict || failKey(body) != "err.recordsNoConfigRepo" {
		t.Fatalf("create = %d %v", status, body)
	}
	var items []api.WorkItem
	e.must(http.StatusOK, http.MethodGet, "/api/v1/work-items", nil, &items)
	if len(items) != 0 {
		t.Fatalf("work items = %+v", items)
	}
}

func (e *env) itemsRepoID(name string) string {
	e.t.Helper()
	var repos []api.Repository
	e.must(http.StatusOK, http.MethodGet, "/api/v1/repositories", nil, &repos)
	for _, r := range repos {
		if r.Name == name {
			return r.ID
		}
	}
	e.t.Fatalf("no repository %s", name)
	return ""
}

func foreignRecordFile(number int, title, status string) string {
	return knowledge.RenderRecord(knowledge.Record{Number: number, Slug: knowledge.Slug(title), Title: title, Status: status, Date: "2026-12-01",
		Context: "Context of " + title + ".", Decision: "Decision of " + title + ".", Consequences: "Cost of " + title + "."})
}

func TestTheRecordsOfTheConfigurationCountForExactlyTheirRepository(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	e.agentRepo(agentFiles())
	e.configRepo(0, map[string]int{"v1": 1}, map[int]map[string]string{1: validConfigFiles(map[string]string{
		"decisions/0001-global-rule.md":                 foreignRecordFile(1, "Global rule", "accepted"),
		"repositories/Acme/App/decisions/0001-queue.md": foreignRecordFile(1, "Use a queue", "accepted"),
		"repositories/Acme/App/decisions/0002-old.md":   foreignRecordFile(2, "Old way", "rejected"),
		"repositories/other/thing/decisions/0001-x.md":  foreignRecordFile(1, "Other thing", "accepted"),
	})})
	st := e.mustState(e.nameConfigRepo(), 1)
	if !st.Valid {
		t.Fatalf("the state is invalid: %+v", st.Problems)
	}
	if status, _ := e.activate(st.ID, ""); status != http.StatusOK {
		t.Fatal("activate failed")
	}

	// The records are shown with their repository. The record of a repository that is not
	// registered stays out.
	recs := e.decisionRecords("")
	got := map[string]bool{}
	for _, r := range recs {
		got[r.Title+"|"+r.RepositoryName+"|"+r.Scope] = r.FromConfig
	}
	fromConfig, found := got["Use a queue|acme/app|repository"]
	_, foundGlobal := got["Global rule|"+cfgRepoName+"|global"]
	// The fourth is the unreadable record that the test repository has of its own.
	if len(recs) != 4 || !found || !fromConfig || !foundGlobal || got["Global rule|"+cfgRepoName+"|global"] {
		t.Fatalf("records = %+v", recs)
	}
	for _, r := range recs {
		if r.Title == "Use a queue" && (!r.FromConfig || !strings.Contains(r.SourceURL, cfgRepoName) || !strings.Contains(r.SourceURL, "repositories/Acme/App/decisions/0001-queue.md")) {
			t.Fatalf("record = %+v", r)
		}
	}
	if only := e.decisionRecords("?repo=" + e.itemsRepoID("acme/app")); len(only) != 3 {
		t.Fatalf("records of the repository = %+v", only)
	}
	if l := e.knowledgeList("?kind=decision"); !strings.Contains(itemNames(l), "repository:owner ADR-0001") || !strings.Contains(itemNames(l), "global:global ADR-0001") {
		t.Fatalf("knowledge = %s", itemNames(l))
	}

	// The brief of the plan step lists the record beside the global one, and the step briefs
	// send the session to the generated skill of this repository.
	item := e.newIdea("Add a route", "Add a route to the API.")
	planJob := e.job(dev)
	requireAll(t, planJob.Prompt, []string{"- owner ADR-0001: Use a queue", "- global ADR-0001: Global rule"}, []string{"Old way", "Other thing"})
	p := testPlan(testSlice("a"))
	p.Slices[0].Decisions = []string{"owner ADR-0001"}
	e.planned(dev, planJob, p)
	d := e.state(item.ID, "waiting_owner", "plan")
	if len(d.Plan.Slices[0].Decisions) != 1 || d.Plan.Slices[0].Decisions[0] != "owner ADR-0001" {
		t.Fatalf("decisions of the slice = %v", d.Plan.Slices[0].Decisions)
	}
	if status := e.approve(item.ID, api.PlanApproval{Round: d.Plan.Round}); status != http.StatusOK {
		t.Fatalf("approve = %d", status)
	}
	impl := e.job(dev)
	requireAll(t, impl.Prompt, []string{"Load the skill `" + knowledge.RuleRecordSkillName("acme/app") + "` and read record 0001 (owner ADR-0001: Use a queue)."}, nil)
}

func TestARecordOfTheConfigurationDoesNotReachAnotherRepository(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	e.agentRepo(agentFiles())
	e.configRepo(0, map[string]int{"v1": 1}, map[int]map[string]string{1: validConfigFiles(map[string]string{
		"repositories/acme/other/decisions/0001-queue.md": foreignRecordFile(1, "Use a queue", "accepted"),
	})})
	st := e.mustState(e.nameConfigRepo(), 1)
	if status, _ := e.activate(st.ID, ""); status != http.StatusOK {
		t.Fatal("activate failed")
	}
	e.newIdea("Add a route", "Add a route to the API.")
	if job := e.job(dev); strings.Contains(job.Prompt, "Use a queue") || strings.Contains(job.Prompt, "owner ADR") {
		t.Fatalf("the brief names a record of another repository:\n%s", job.Prompt)
	}
}
