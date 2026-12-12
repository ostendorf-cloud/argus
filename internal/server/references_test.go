package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/store"
)

func (e *env) secondRepo(name string) api.Repository {
	e.t.Helper()
	e.repo()
	e.gh.repoTree(name)
	var r api.Repository
	e.must(http.StatusOK, http.MethodPost, "/api/v1/repositories", api.NewRepository{Name: name}, &r)
	return r
}

func ref(name, why string) api.SliceReference { return api.SliceReference{Repository: name, Why: why} }

func TestCleanReferencesKeepsOnlyOtherRegisteredRepositoriesOnce(t *testing.T) {
	repos := []store.Repository{{Name: "Acme/App", DefaultBranch: "main"}, {Name: "Acme/Auth", DefaultBranch: "trunk"}}
	kept, dropped := cleanReferences([]api.SliceReference{
		ref("acme/auth", "passkeys\nlogin"), ref("ACME/AUTH", "again"), ref("acme/app", "self"), ref("acme/ghost", "none"),
	}, repos, "acme/app")
	if len(kept) != 1 || kept[0].Repository != "Acme/Auth" || kept[0].Why != "passkeys login" {
		t.Fatalf("kept = %+v", kept)
	}
	if strings.Join(dropped, ",") != "ACME/AUTH,acme/app,acme/ghost" {
		t.Fatalf("dropped = %v", dropped)
	}
	jobs := jobReferences(kept, repos, "acme/app")
	if len(jobs) != 1 || jobs[0].DefaultBranch != "trunk" || jobs[0].Repository != "Acme/Auth" {
		t.Fatalf("job references = %+v", jobs)
	}
	// A repository removed since the plan is not handed out.
	if got := jobReferences(kept, repos[:1], "acme/app"); len(got) != 0 {
		t.Fatalf("job references of a removed repository = %+v", got)
	}
}

func TestAPausedRepositoryIsNoReferenceOfAJob(t *testing.T) {
	repos := []store.Repository{
		{Name: "Acme/App", DefaultBranch: "main"},
		{Name: "Acme/Auth", DefaultBranch: "trunk", Paused: true},
		{Name: "Acme/Docs", DefaultBranch: "main"},
	}
	stored := []api.SliceReference{ref("acme/auth", "passkeys"), ref("acme/docs", "wording")}
	jobs := jobReferences(stored, repos, "acme/app")
	if len(jobs) != 1 || jobs[0].Repository != "Acme/Docs" {
		t.Fatalf("job references = %+v", jobs)
	}
	repos[1].Paused = false
	if jobs := jobReferences(stored, repos, "acme/app"); len(jobs) != 2 {
		t.Fatalf("job references after the resume = %+v", jobs)
	}
}

func TestPlanBriefAsksForReferencesOnlyWithAnotherRepository(t *testing.T) {
	in := briefInputFor(core.StepPlan)
	if strings.Contains(buildBrief(in), "`references`") {
		t.Fatal("the brief asks for references without a target")
	}
	in.ReferenceTargets = true
	requireAll(t, buildBrief(in), []string{"the key `references`", "earlier work above"}, nil)
}

func TestReferencesTravelFromThePlanThroughTheGateToTheImplementJob(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	e.secondRepo("acme/auth")
	e.newIdea("Add passkey login", "Same as in auth.")
	planJob := e.job(dev)
	if !strings.Contains(planJob.Prompt, "the key `references`") {
		t.Fatalf("the plan brief does not ask for references:\n%s", planJob.Prompt)
	}
	if len(planJob.References) != 0 {
		t.Fatalf("a plan job carries references: %+v", planJob.References)
	}
	s := testSlice("a")
	s.References = []api.SliceReference{ref("acme/auth", "built passkey login"), ref("acme/ghost", "not registered")}
	e.planned(dev, planJob, testPlan(s))
	var item api.WorkItem
	{
		var list []api.WorkItem
		e.must(http.StatusOK, http.MethodGet, "/api/v1/work-items", nil, &list)
		item = list[0]
	}
	d := e.state(item.ID, "waiting_owner", "plan")
	if got := d.Plan.Slices[0].References; len(got) != 1 || got[0].Repository != "acme/auth" || got[0].Why != "built passkey login" {
		t.Fatalf("plan references = %+v", got)
	}
	if !strings.Contains(d.Plan.Summary, "acme/ghost") || !strings.Contains(d.Plan.Summary, "dropped") {
		t.Fatalf("summary = %q", d.Plan.Summary)
	}
	if status := e.approve(item.ID, api.PlanApproval{Round: d.Plan.Round}); status != http.StatusOK {
		t.Fatalf("approve = %d", status)
	}
	if got := e.detail(item.ID).References; len(got) != 1 || got[0].Repository != "acme/auth" {
		t.Fatalf("stored references = %+v", got)
	}
	impl := e.job(dev)
	if len(impl.References) != 1 || impl.References[0].Repository != "acme/auth" || impl.References[0].DefaultBranch == "" || impl.References[0].Why != "built passkey login" {
		t.Fatalf("job references = %+v", impl.References)
	}
}

func TestTheOwnerRemovesAReferenceAtTheGate(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	e.secondRepo("acme/auth")
	s := testSlice("a")
	s.References = []api.SliceReference{ref("acme/auth", "built passkey login")}
	item, d := e.toGate(dev, testPlan(s))
	if len(d.Plan.Slices[0].References) != 1 {
		t.Fatalf("plan references = %+v", d.Plan.Slices[0].References)
	}
	edited := testPlan(testSlice("a"))
	if status := e.approve(item.ID, api.PlanApproval{Round: d.Plan.Round, Plan: &edited}); status != http.StatusOK {
		t.Fatalf("approve = %d", status)
	}
	if got := e.detail(item.ID).References; len(got) != 0 {
		t.Fatalf("stored references = %+v", got)
	}
	if impl := e.job(dev); len(impl.References) != 0 {
		t.Fatalf("job references = %+v", impl.References)
	}
}

func TestTheGateDropsAnEditedReferenceThatIsNotRegistered(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item, d := e.toGate(dev, testPlan(testSlice("a")))
	// A malformed name or a third reference is a 400.
	bad := testSlice("a")
	bad.References = []api.SliceReference{ref("not a repo", "x")}
	badPlan := testPlan(bad)
	if status := e.approve(item.ID, api.PlanApproval{Round: d.Plan.Round, Plan: &badPlan}); status != http.StatusBadRequest {
		t.Fatalf("approve = %d, want 400", status)
	}
	bad.References = []api.SliceReference{ref("a/b", "x"), ref("a/c", "x"), ref("a/d", "x")}
	badPlan = testPlan(bad)
	if status := e.approve(item.ID, api.PlanApproval{Round: d.Plan.Round, Plan: &badPlan}); status != http.StatusBadRequest {
		t.Fatalf("approve = %d, want 400", status)
	}
	// The target itself and a repository that is not registered are dropped.
	s := testSlice("a")
	s.References = []api.SliceReference{ref("acme/ghost", "x"), ref("acme/app", "the target")}
	edited := testPlan(s)
	if status := e.approve(item.ID, api.PlanApproval{Round: d.Plan.Round, Plan: &edited}); status != http.StatusOK {
		t.Fatalf("approve = %d", status)
	}
	if got := e.detail(item.ID).References; len(got) != 0 {
		t.Fatalf("stored references = %+v", got)
	}
}
