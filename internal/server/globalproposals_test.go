package server

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/store"
)

func passkeyProposal() api.SkillProposal {
	return api.SkillProposal{Name: "passkey-login", Description: "Add passkey login to a web app.",
		Text: "---\nname: passkey-login\ndescription: Add passkey login to a web app.\n---\n\nRegister, then verify the assertion.\n"}
}

var globalRecord = api.ADRProposal{Title: "Passkeys come first", Context: "Two apps researched it.", Decision: "Offer passkeys first.",
	Consequences: "A recovery path is needed.", Global: true}

func globalPlan(adrs []api.ADRProposal, skills ...api.SkillProposal) api.Plan {
	p := testPlan(testSlice("a"))
	p.ADRs, p.GlobalSkills = adrs, skills
	return p
}

// globalEnv has the repository acme/app and acme/config as the configuration repository.
func globalEnv(t *testing.T, withConfig bool) *env {
	t.Helper()
	e := newEnv(t)
	e.agentRepo(agentFiles())
	if withConfig {
		e.configRepo(1, nil, map[int]map[string]string{1: validConfigFiles(nil)})
		e.nameConfigRepo()
	}
	return e
}

func TestAnAcceptedGlobalRecordBecomesAWorkItemOfTheConfigurationRepository(t *testing.T) {
	e := globalEnv(t, true)
	dev := e.enrol("mac")
	local := api.ADRProposal{Title: "Use a queue", Context: "Bursty.", Decision: "Queue in front.", Consequences: "One more part."}
	item, d := e.toGate(dev, globalPlan([]api.ADRProposal{local, globalRecord}))
	if len(d.Plan.ADRs) != 2 || d.Plan.ADRs[0].Global || !d.Plan.ADRs[1].Global {
		t.Fatalf("plan = %+v", d.Plan.ADRs)
	}
	choices := []api.ADRChoice{{Decision: api.ADRReject}, {Decision: api.ADRAccept}}
	if status := e.approve(item.ID, api.PlanApproval{Round: 1, ADRs: choices}); status != http.StatusOK {
		t.Fatalf("approve = %d", status)
	}
	if files, _ := e.store.WorkItemFiles(context.Background(), item.ID); len(files) != 0 {
		t.Fatalf("the work item of the repository carries files: %+v", files)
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
	if f.Kind != store.FileKindDecision || f.Target != store.GlobalDecisionsPath || f.Slug != "passkeys-come-first" {
		t.Fatalf("file = %+v", f)
	}
	info, err := e.store.GetWorkItemInfo(context.Background(), cfg[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := fileScope(info, f); got != (recordScope{}) {
		t.Fatalf("scope = %+v", got)
	}
	// Nothing of it lands in the target repository.
	if len(e.itemsOf("acme/app")) == 0 {
		t.Fatal("the work item of the repository vanished")
	}
	for _, i := range e.itemsOf("acme/app") {
		if i.ID != item.ID && strings.Contains(i.Title, "Passkeys") {
			t.Fatalf("work item in the repository: %+v", i)
		}
	}
}

// Records of one approval that go to one directory in several work items take consecutive
// numbers, whatever the count.
func TestRecordsOfOneApprovalForOneDirectoryGetConsecutiveNumbers(t *testing.T) {
	for _, n := range []int{2, 3} {
		e := globalEnv(t, true)
		dev := e.enrol("mac")
		var adrs []api.ADRProposal
		var choices []api.ADRChoice
		for i := range n {
			r := globalRecord
			r.Title = "Passkeys come first " + string(rune('a'+i))
			adrs = append(adrs, r)
			choices = append(choices, api.ADRChoice{Decision: api.ADRAccept})
		}
		item, _ := e.toGate(dev, globalPlan(adrs))
		if status := e.approve(item.ID, api.PlanApproval{Round: 1, ADRs: choices}); status != http.StatusOK {
			t.Fatalf("approve = %d", status)
		}
		cfg := e.itemsOf(cfgRepoName)
		if len(cfg) != n {
			t.Fatalf("n=%d: work items of the configuration repository = %+v", n, cfg)
		}
		mem, err := e.srv.wsOf(context.Background(), e.store.WorkspaceID())
		if err != nil {
			t.Fatal(err)
		}
		seen := map[int]bool{}
		for _, c := range cfg {
			info, err := e.store.GetWorkItemInfo(context.Background(), c.ID)
			if err != nil {
				t.Fatal(err)
			}
			files, err := e.store.PendingWorkItemFiles(context.Background(), c.ID)
			if err != nil {
				t.Fatal(err)
			}
			bf, _, err := mem.jobFilesOf(context.Background(), info, files)
			if err != nil || len(bf) != 1 {
				t.Fatalf("n=%d: files %+v, %v", n, bf, err)
			}
			if seen[bf[0].Plus] {
				t.Fatalf("n=%d: two records share the offset %d", n, bf[0].Plus)
			}
			seen[bf[0].Plus] = true
		}
		for i := 1; i <= n; i++ {
			if !seen[i] {
				t.Fatalf("n=%d: offsets = %v, want 1 to %d", n, seen, n)
			}
		}
	}
}

// A second plan that proposes the same record title or skill name as an open work item of the
// configuration repository is refused when the owner accepts it, with a text in both locales.
func TestASecondPlanCannotAcceptTheSameRecordOrSkillWhileTheFirstIsOpen(t *testing.T) {
	e := globalEnv(t, true)
	dev := e.enrol("mac")
	first, _ := e.toGate(dev, globalPlan([]api.ADRProposal{globalRecord}, passkeyProposal()))
	second, _ := e.toGate(dev, globalPlan([]api.ADRProposal{globalRecord}, passkeyProposal()))
	both := api.PlanApproval{Round: 1, ADRs: []api.ADRChoice{{Decision: api.ADRAccept}}, Skills: []api.SkillChoice{{Decision: api.ADRAccept}}}
	if status := e.approve(first.ID, both); status != http.StatusOK {
		t.Fatalf("approve first = %d", status)
	}
	body := e.rawAPI(http.MethodPost, "/api/v1/work-items/"+second.ID+"/plan/approve", both)
	if !strings.Contains(body, "err.skillPending") && !strings.Contains(body, "err.recordPending") {
		t.Fatalf("answer = %s", body)
	}
	if len(e.itemsOf(cfgRepoName)) != 2 {
		t.Fatalf("the refused approval made work items: %+v", e.itemsOf(cfgRepoName))
	}
	// Rejecting both proposals is still fine.
	reject := api.PlanApproval{Round: 1, ADRs: []api.ADRChoice{{Decision: api.ADRReject}}, Skills: []api.SkillChoice{{Decision: api.ADRReject}}}
	if status := e.approve(second.ID, reject); status != http.StatusOK {
		t.Fatalf("reject-by-choice = %d", status)
	}
}

func TestAnEditCannotTurnAGlobalRecordIntoALocalOne(t *testing.T) {
	e := globalEnv(t, true)
	dev := e.enrol("mac")
	item, _ := e.toGate(dev, globalPlan([]api.ADRProposal{globalRecord}))
	edit := globalRecord
	edit.Global, edit.Slice, edit.Decision = false, "a", "Offer passkeys first, always."
	status := e.approve(item.ID, api.PlanApproval{Round: 1, ADRs: []api.ADRChoice{{Decision: api.ADRAccept, Proposal: &edit}}})
	if status != http.StatusOK {
		t.Fatalf("approve = %d", status)
	}
	cfg := e.itemsOf(cfgRepoName)
	if len(cfg) != 1 {
		t.Fatalf("work items of the configuration repository = %+v", cfg)
	}
	files, _ := e.store.WorkItemFiles(context.Background(), cfg[0].ID)
	if len(files) != 1 || files[0].Target != store.GlobalDecisionsPath || !strings.Contains(files[0].Content, "Offer passkeys first, always.") {
		t.Fatalf("files = %+v", files)
	}
}

func TestAnAcceptedGlobalSkillBecomesAWorkItemWithTheExactText(t *testing.T) {
	e := globalEnv(t, true)
	dev := e.enrol("mac")
	item, d := e.toGate(dev, globalPlan(nil, passkeyProposal()))
	if len(d.Plan.GlobalSkills) != 1 || len(d.Plan.SkillStates) != 1 || d.Plan.SkillStates[0].State != "proposed" {
		t.Fatalf("plan = %+v", d.Plan)
	}
	// Every skill needs a decision.
	if status := e.approve(item.ID, api.PlanApproval{Round: 1}); status != http.StatusBadRequest {
		t.Fatalf("approve without a decision = %d", status)
	}
	if status := e.approve(item.ID, api.PlanApproval{Round: 1, Skills: []api.SkillChoice{{Decision: api.ADRAccept}}}); status != http.StatusOK {
		t.Fatalf("approve = %d", status)
	}
	d = e.state(item.ID, "ready", "implement")
	if d.Plan.SkillStates[0].State != "accepted" {
		t.Fatalf("skill states = %+v", d.Plan.SkillStates)
	}
	cfg := e.itemsOf(cfgRepoName)
	if len(cfg) != 1 || !strings.Contains(cfg[0].Title, "passkey-login") {
		t.Fatalf("work items of the configuration repository = %+v", cfg)
	}
	files, err := e.store.WorkItemFiles(context.Background(), cfg[0].ID)
	if err != nil || len(files) != 1 {
		t.Fatalf("files: %+v, %v", files, err)
	}
	f := files[0]
	if f.Kind != store.FileKindSkill || f.Target != "skills/passkey-login/SKILL.md" || f.Slug != "passkey-login" || f.Content != passkeyProposal().Text {
		t.Fatalf("file = %+v", f)
	}
	brief := filesSection(core.StepImplement, []briefFile{{Name: "passkey-login.md", Target: f.Target, Skill: true}})
	if !strings.Contains(brief, "`mkdir -p`") || !strings.Contains(brief, "to `skills/passkey-login/SKILL.md`") || strings.Contains(brief, "NNNN") {
		t.Fatalf("brief = %s", brief)
	}
}

func TestAnEditedSkillKeepsItsNameAndTakesTheDescriptionOfItsFrontMatter(t *testing.T) {
	e := globalEnv(t, true)
	dev := e.enrol("mac")
	item, _ := e.toGate(dev, globalPlan(nil, passkeyProposal()))
	edit := api.SkillProposal{Name: "other-name", Text: "---\nname: passkey-login\ndescription: Another line.\n---\n\nMore.\n"}
	status := e.approve(item.ID, api.PlanApproval{Round: 1, Skills: []api.SkillChoice{{Decision: api.ADRAccept, Proposal: &edit}}})
	if status != http.StatusOK {
		t.Fatalf("approve = %d", status)
	}
	cfg := e.itemsOf(cfgRepoName)
	files, _ := e.store.WorkItemFiles(context.Background(), cfg[0].ID)
	if len(files) != 1 || files[0].Slug != "passkey-login" || !strings.Contains(files[0].Content, "More.") {
		t.Fatalf("files = %+v", files)
	}
	// An edit whose front matter names another skill is refused and nothing changes.
	e2 := globalEnv(t, true)
	dev2 := e2.enrol("mac")
	item2, _ := e2.toGate(dev2, globalPlan(nil, passkeyProposal()))
	bad := api.SkillProposal{Text: "---\nname: other\ndescription: x\n---\n\nBody.\n"}
	if status := e2.approve(item2.ID, api.PlanApproval{Round: 1, Skills: []api.SkillChoice{{Decision: api.ADRAccept, Proposal: &bad}}}); status != http.StatusBadRequest {
		t.Fatalf("bad edit = %d", status)
	}
	e2.state(item2.ID, "waiting_owner", "plan")
}

func TestAGlobalProposalCannotBeAcceptedWithoutAConfigurationRepository(t *testing.T) {
	e := globalEnv(t, false)
	dev := e.enrol("mac")
	item, _ := e.toGate(dev, globalPlan([]api.ADRProposal{globalRecord}, passkeyProposal()))
	for name, body := range map[string]api.PlanApproval{
		"record": {Round: 1, ADRs: []api.ADRChoice{{Decision: api.ADRAccept}}, Skills: []api.SkillChoice{{Decision: api.ADRReject}}},
		"skill":  {Round: 1, ADRs: []api.ADRChoice{{Decision: api.ADRReject}}, Skills: []api.SkillChoice{{Decision: api.ADRAccept}}},
	} {
		status, resp := e.post("/api/v1/work-items/"+item.ID+"/plan/approve", body)
		if status != http.StatusConflict || failKey(resp) != "err.globalNoConfigRepo" {
			t.Fatalf("%s: approve = %d %v", name, status, resp)
		}
	}
	e.state(item.ID, "waiting_owner", "plan")
	// Rejecting both still works.
	body := api.PlanApproval{Round: 1, ADRs: []api.ADRChoice{{Decision: api.ADRReject}}, Skills: []api.SkillChoice{{Decision: api.ADRReject}}}
	if status := e.approve(item.ID, body); status != http.StatusOK {
		t.Fatalf("reject = %d", status)
	}
}

func TestGlobalProposalsOverTheLimitOrInvalidAreDroppedWithANote(t *testing.T) {
	e := globalEnv(t, true)
	// A skill of the active state makes its name taken.
	st := e.mustState(e.nameConfigRepo(), 1)
	if status, _ := e.activate(st.ID, ""); status != http.StatusOK {
		t.Fatal("activate failed")
	}
	dev := e.enrol("mac")
	named := func(name string) api.SkillProposal {
		return api.SkillProposal{Name: name, Description: "Skill " + name + ".",
			Text: "---\nname: " + name + "\ndescription: Skill " + name + ".\n---\n\nBody.\n"}
	}
	taken := named("review")
	mismatch := named("mismatch")
	mismatch.Text = strings.Replace(mismatch.Text, "name: mismatch", "name: elsewhere", 1)
	huge := named("huge")
	huge.Text += strings.Repeat("x", api.MaxSkillText)
	adrs := []api.ADRProposal{globalRecord}
	skills := []api.SkillProposal{taken, mismatch, huge, named("one"), named("two"), named("three")}
	item, d := e.toGate(dev, globalPlan(adrs, skills...))
	// The record and two skills stay: three together.
	if len(d.Plan.ADRs) != 1 || len(d.Plan.GlobalSkills) != 2 || d.Plan.GlobalSkills[0].Name != "one" || d.Plan.GlobalSkills[1].Name != "two" {
		t.Fatalf("plan = %+v", d.Plan)
	}
	if !strings.Contains(d.Plan.Summary, "were dropped from the plan: review, mismatch, huge, three") {
		t.Fatalf("summary = %q", d.Plan.Summary)
	}
	_ = item
}

func TestAGlobalSkillCannotTakeTheNameOfASkillKeptForAnotherRepository(t *testing.T) {
	e := newEnv(t)
	e.agentRepo(agentFiles())
	ruleSkill := func(name string) string {
		return "---\nname: " + name + "\ndescription: Owner rule " + name + "\n---\n\nBody.\n"
	}
	e.configRepo(1, nil, map[int]map[string]string{
		1: validConfigFiles(map[string]string{"repositories/other/thing/skills/thing-style/SKILL.md": ruleSkill("thing-style")}),
		2: validConfigFiles(map[string]string{
			"repositories/other/thing/skills/thing-style/SKILL.md":   ruleSkill("thing-style"),
			"repositories/other/thing/skills/passkey-login/SKILL.md": ruleSkill("passkey-login")}),
	})
	st := e.mustState(e.nameConfigRepo(), 1)
	if status, _ := e.activate(st.ID, ""); status != http.StatusOK {
		t.Fatal("activate failed")
	}
	names, err := e.store.ActiveSkillNames(context.Background())
	if err != nil || !slices.Contains(names, "thing-style") || !slices.Contains(names, "review") {
		t.Fatalf("names = %v, %v", names, err)
	}
	// At proposal time the proposal is dropped with a note.
	taken := api.SkillProposal{Name: "thing-style", Description: "Skill thing-style.",
		Text: "---\nname: thing-style\ndescription: Skill thing-style.\n---\n\nBody.\n"}
	dev := e.enrol("mac")
	item, d := e.toGate(dev, globalPlan(nil, taken, passkeyProposal()))
	if len(d.Plan.GlobalSkills) != 1 || d.Plan.GlobalSkills[0].Name != "passkey-login" || !strings.Contains(d.Plan.Summary, "thing-style") {
		t.Fatalf("plan = %+v", d.Plan)
	}
	// A state that activates later takes the name of the kept proposal: accepting is refused.
	e.configRepo(2, nil, nil)
	st2 := e.mustState(e.checkConfig(), 2)
	if status, resp := e.activate(st2.ID, ""); status != http.StatusOK {
		t.Fatalf("activate the second state = %d %v", status, resp)
	}
	status, resp := e.post("/api/v1/work-items/"+item.ID+"/plan/approve",
		api.PlanApproval{Round: 1, Skills: []api.SkillChoice{{Decision: api.ADRAccept}}})
	if status != http.StatusConflict || failKey(resp) != "err.skillTaken" {
		t.Fatalf("approve = %d %v", status, resp)
	}
	if got := e.itemsOf(cfgRepoName); len(got) != 0 {
		t.Fatalf("work items of the configuration repository = %+v", got)
	}
}

// A skill that is merged into the configuration repository and not active yet is taken: the
// newest valid state that was read holds its name.
func TestAGlobalSkillCannotTakeTheNameOfASkillOfANewerStateThatIsNotActive(t *testing.T) {
	e := newEnv(t)
	e.agentRepo(agentFiles())
	merged := "---\nname: passkey-login\ndescription: Owner rule passkey-login\n---\n\nBody.\n"
	e.configRepo(1, nil, map[int]map[string]string{
		1: validConfigFiles(nil),
		2: validConfigFiles(map[string]string{"skills/passkey-login/SKILL.md": merged}),
	})
	st := e.mustState(e.nameConfigRepo(), 1)
	if status, _ := e.activate(st.ID, ""); status != http.StatusOK {
		t.Fatal("activate failed")
	}
	names, err := e.store.ActiveSkillNames(context.Background())
	if err != nil || slices.Contains(names, "passkey-login") {
		t.Fatalf("names before the check = %v, %v", names, err)
	}
	// The head moves on to a state that holds the skill. It is read and stays a candidate.
	e.clock.Add(time.Minute)
	e.configRepo(2, nil, nil)
	e.mustState(e.checkConfig(), 2)
	names, err = e.store.ActiveSkillNames(context.Background())
	if err != nil || !slices.Contains(names, "passkey-login") {
		t.Fatalf("names with a candidate = %v, %v", names, err)
	}
	dev := e.enrol("mac")
	_, d := e.toGate(dev, globalPlan(nil, passkeyProposal()))
	if len(d.Plan.GlobalSkills) != 0 || !strings.Contains(d.Plan.Summary, "passkey-login") {
		t.Fatalf("plan = %+v", d.Plan)
	}
}

func TestThePlanBriefMentionsGlobalProposalsOnlyWithAConfigurationRepository(t *testing.T) {
	with := globalEnv(t, true)
	withDev := with.enrol("mac")
	with.newIdea("Add a route", "Add a route to the API.")
	requireAll(t, with.job(withDev).Prompt, []string{"`global_skills`", "\"global\": true"}, nil)

	without := globalEnv(t, false)
	dev := without.enrol("mac")
	without.newIdea("Add a route", "Add a route to the API.")
	requireAll(t, without.job(dev).Prompt, nil, []string{"global_skills"})
}
