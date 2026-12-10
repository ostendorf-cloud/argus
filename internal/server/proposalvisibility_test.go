package server

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/store"
)

// learningCardsOf returns the inbox entries of the open learning proposals.
func (e *env) learningCardsOf() []api.Card {
	e.t.Helper()
	var cards []api.Card
	e.must(http.StatusOK, http.MethodGet, "/api/v1/cards", nil, &cards)
	var out []api.Card
	for _, c := range cards {
		if c.Reason == api.CardLearningProposals {
			out = append(out, c)
		}
	}
	return out
}

// listedItem finds a work item in the list of the owner.
func (e *env) listedItem(state, id string) (api.WorkItem, bool) {
	e.t.Helper()
	var list []api.WorkItem
	e.must(http.StatusOK, http.MethodGet, "/api/v1/work-items?state="+state, nil, &list)
	for _, i := range list {
		if i.ID == id {
			return i, true
		}
	}
	return api.WorkItem{}, false
}

func TestOpenLearningProposalsStandInTheInboxAndTheWorkListAndNeverChangeThePhase(t *testing.T) {
	e := globalEnv(t, true)
	dev := e.enrol("mac")
	item := e.mergedItem(dev, "Passkey login", sha1)
	// A queued step has nothing for the owner yet.
	if len(e.learningCardsOf()) != 0 {
		t.Fatal("an inbox entry for a step without proposals")
	}
	if _, ok := e.listedItem("open", item.ID); ok {
		t.Fatal("a done item without proposals is in the open list")
	}
	record := api.ADRProposal{Title: globalRecord.Title, Context: globalRecord.Context, Decision: globalRecord.Decision, Consequences: globalRecord.Consequences}
	e.learned(dev, e.learningsJob(dev), "Two things.", &api.Learnings{ADRs: []api.ADRProposal{record}, GlobalSkills: []api.SkillProposal{passkeyProposal()}})

	cards := e.learningCardsOf()
	if len(cards) != 1 || cards[0].ID != api.CardLearningPrefix+item.ID || cards[0].WorkItemID != item.ID ||
		cards[0].WorkItemTitle != "Passkey login" || cards[0].AnsweredAt != nil || cards[0].WithdrawnAt != nil ||
		cards[0].Msg == nil || cards[0].Msg.Key != "card.learningProposals" || cards[0].Msg.Params["count"] != float64(2) ||
		!strings.Contains(cards[0].Question, "2 learning proposals") {
		t.Fatalf("cards = %+v", cards)
	}
	for _, state := range []string{"open", "all"} {
		listed, ok := e.listedItem(state, item.ID)
		if !ok || listed.OpenProposals != 2 || listed.Phase != "done" {
			t.Fatalf("%s list: %+v, %v", state, listed, ok)
		}
	}
	// The entry has no answer, and the work item stays done.
	if status := e.api(http.MethodPost, "/api/v1/cards/"+cards[0].ID+"/answer", api.Answer{Answer: "ok"}, nil); status != http.StatusNotFound {
		t.Fatalf("answer of the entry = %d, want 404", status)
	}
	if d := e.detail(item.ID); d.Phase != "done" || d.CardReason != "" {
		t.Fatalf("phase = %s, card reason = %q", d.Phase, d.CardReason)
	}

	if status := e.decideLearnings(item.ID, api.LearningDecision{ADRs: []api.ADRChoice{{Decision: api.ADRReject}}, Skills: []api.SkillChoice{{Decision: api.ADRReject}}}); status != http.StatusOK {
		t.Fatalf("decision = %d", status)
	}
	if len(e.learningCardsOf()) != 0 {
		t.Fatal("the inbox entry stays after the decision")
	}
	if _, ok := e.listedItem("open", item.ID); ok {
		t.Fatal("a decided item stays in the open list")
	}
	if listed, ok := e.listedItem("all", item.ID); !ok || listed.OpenProposals != 0 || listed.Phase != "done" {
		t.Fatalf("all list: %+v, %v", listed, ok)
	}
}

func TestAnItemWithoutProposalsGetsNoInboxEntryWhenTheStepFoundNothing(t *testing.T) {
	e := globalEnv(t, true)
	dev := e.enrol("mac")
	item := e.mergedItem(dev, "Passkey login", sha1)
	e.learned(dev, e.learningsJob(dev), "Nothing.", nil)
	if len(e.learningCardsOf()) != 0 {
		t.Fatal("an inbox entry for a step that found nothing")
	}
	if _, ok := e.listedItem("open", item.ID); ok {
		t.Fatal("the item is in the open list")
	}
}

func TestAGlobalSkillRejectedAtThePlanGateIsNotProposedAgainForThatWorkItem(t *testing.T) {
	e := globalEnv(t, true)
	dev := e.enrol("mac")
	item, _ := e.toGate(dev, globalPlan(nil, passkeyProposal()))
	if status := e.approve(item.ID, api.PlanApproval{Round: 1, Skills: []api.SkillChoice{{Decision: api.ADRReject}}}); status != http.StatusOK {
		t.Fatalf("approve = %d", status)
	}
	ctx := context.Background()
	repoID := e.repo().ID
	names, err := e.store.RejectedSkillNamesOf(ctx, repoID, item.ID, 10)
	if err != nil || len(names) != 1 || names[0] != "passkey-login" {
		t.Fatalf("remembered names = %v, %v", names, err)
	}
	// Another work item of the repository knows nothing of it.
	if other, err := e.store.RejectedSkillNamesOf(ctx, repoID, "other", 10); err != nil || len(other) != 0 {
		t.Fatalf("names of another item = %v, %v", other, err)
	}

	// A plan of one slice runs in the work item itself.
	e.merge(dev, item.ID, e.job(dev), sha1)
	e.ticks(2)
	job := e.learningsJob(dev)
	requireAll(t, job.Prompt, []string{"passkey-login", "Do not propose them again"}, nil)
	// A session that ignores the brief asks nothing of the owner for that skill.
	second := api.SkillProposal{Name: "webauthn-recovery", Description: "Recover a lost passkey.",
		Text: "---\nname: webauthn-recovery\ndescription: Recover a lost passkey.\n---\n\nIssue a recovery code.\n"}
	e.learned(dev, job, "Two skills.", &api.Learnings{GlobalSkills: []api.SkillProposal{passkeyProposal(), second}})
	d := e.detail(item.ID)
	if d.Learning.State != api.LearningProposed || len(d.Learning.GlobalSkills) != 1 || d.Learning.GlobalSkills[0].Name != "webauthn-recovery" {
		t.Fatalf("learning = %+v", d.Learning)
	}
}

func TestAnAcceptedSkillFileTurnsWrittenWhenTheActivatedStateHoldsItUnchanged(t *testing.T) {
	e := newEnv(t)
	e.agentRepo(agentFiles())
	skill := passkeyProposal()
	e.configRepo(1, nil, map[int]map[string]string{
		1: validConfigFiles(nil),
		2: validConfigFiles(map[string]string{"skills/passkey-login/SKILL.md": skill.Text}),
		3: validConfigFiles(map[string]string{"skills/passkey-login/SKILL.md": skill.Text + "\nChanged.\n"}),
	})
	e.nameConfigRepo()
	e.activateState(1)
	dev := e.enrol("mac")
	item, _ := e.toGate(dev, globalPlan(nil, skill))
	if status := e.approve(item.ID, api.PlanApproval{Round: 1, Skills: []api.SkillChoice{{Decision: api.ADRAccept}}}); status != http.StatusOK {
		t.Fatalf("approve = %d", status)
	}
	cfg := e.itemsOf(cfgRepoName)
	if len(cfg) != 1 {
		t.Fatalf("work items of the configuration repository = %+v", cfg)
	}
	fileState := func() string {
		files, err := e.store.WorkItemFiles(context.Background(), cfg[0].ID)
		if err != nil || len(files) != 1 || files[0].Kind != store.FileKindSkill {
			t.Fatalf("files = %+v, %v", files, err)
		}
		return files[0].State
	}
	if got := fileState(); got != "pending" {
		t.Fatalf("state before = %s", got)
	}
	// A state that holds another text of the skill leaves the file pending.
	e.configRepo(3, nil, nil)
	e.activateState(3)
	if got := fileState(); got != "pending" {
		t.Fatalf("state after a changed file = %s", got)
	}
	e.configRepo(2, nil, nil)
	e.activateState(2)
	if got := fileState(); got != "written" {
		t.Fatalf("state after the merge = %s", got)
	}
}

func TestTheUsageReportGroupsByPipelineAndStepIDAndFallsBackToTheStepType(t *testing.T) {
	at := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	cost := func(c float64) store.Usage { return store.Usage{EstimatedCostUSD: c, CostKind: api.CostReported} }
	row := func(step, stepID, pipeline string, c float64) store.UsageRow {
		return store.UsageRow{StartedAt: at, RepositoryName: "acme/app", WorkItemID: "w", WorkItemTitle: "T",
			Step: step, StepID: stepID, Pipeline: pipeline, Usage: cost(c)}
	}
	report := usageReport([]store.UsageRow{
		row("plan", "plan", "", 0.5),
		row("implement", "implement", "code", 1),
		row("session_read", "security", "code", 2),
		row("session_read", "security", "code", 1),
		row("session_read", "security", "docs", 0.25),
		row("review", "review", "code", 0.75),
		row("learnings", "", "", 0.1),
		row("implement", "", "code", 0.2),
	}, at, 1)
	got := map[string]api.UsageBucket{}
	for _, b := range report.ByPipelineStep {
		got[b.Key] = b
	}
	want := []struct {
		key, label, pipeline, stepID string
		runs                         int
		cost                         float64
	}{
		{"id:/plan", "plan", "", "plan", 1, 0.5},
		{"id:code/implement", "implement", "code", "implement", 1, 1},
		{"id:code/security", "security", "code", "security", 2, 3},
		{"id:docs/security", "security", "docs", "security", 1, 0.25},
		{"id:code/review", "review", "code", "review", 1, 0.75},
		{"type:learnings", "learnings", "", "", 1, 0.1},
		{"type:implement", "implement", "", "", 1, 0.2},
	}
	if len(report.ByPipelineStep) != len(want) {
		t.Fatalf("buckets = %+v", report.ByPipelineStep)
	}
	for _, w := range want {
		b, ok := got[w.key]
		if !ok || b.Label != w.label || b.Pipeline != w.pipeline || b.StepID != w.stepID || b.Runs != w.runs || b.Usage.EstimatedCostUSD != w.cost {
			t.Errorf("bucket %s = %+v, want %+v", w.key, b, w)
		}
	}
	// The most expensive comes first, and the grouping by step type is unchanged.
	if report.ByPipelineStep[0].Key != "id:code/security" || len(report.ByStep) != 5 {
		t.Fatalf("order = %+v, by step = %+v", report.ByPipelineStep, report.ByStep)
	}
}
