//go:build unix

package e2e

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
)

const sumSkill = "---\nname: sum-style\ndescription: How to name the sum functions\nmetadata:\n  argus-tags: go\n---\n\nName a sum function Sum or Total.\n"

// TestGlobalSkillOfAPlan accepts a global skill that a plan proposes. It becomes a work item of
// the configuration repository, merges, shows as a new state, and after the owner activated it
// the plan brief of another repository lists it.
func TestGlobalSkillOfAPlan(t *testing.T) {
	s := newStack(t)
	dev := s.enrol("laptop")
	pub, err := signingKeyOf(dev)
	if err != nil {
		t.Fatal(err)
	}
	s.gh.registerKey(pub)
	s.gh.addLib(map[string]string{"README.md": "the lib\n", "internal/foo/foo.go": "package foo\n"})
	repo := s.repo()
	s.useConfigRepository(configFiles(nil))
	setBehaviour(t, s.fakeDir, behaviour{Plan: sumPlan(t, map[string]any{"global_skills": []map[string]any{
		{"name": "sum-style", "description": "How to name the sum functions", "text": sumSkill}}})})

	item := s.newIdea(repo.ID, "Name the sum", "Add a function that sums two numbers")
	s.start(dev)
	gate := s.awaitState(item.ID, "waiting_owner", "plan")
	if gate.Plan == nil || len(gate.Plan.GlobalSkills) != 1 || len(gate.Plan.SkillStates) != 1 || gate.Plan.SkillStates[0].State != "proposed" {
		t.Fatalf("plan = %+v", gate.Plan)
	}
	// The skill is not known yet, so the first plan brief does not list it.
	if prompt := readFake(t, s, "plan-prompt.txt"); strings.Contains(prompt, "global:sum-style") {
		t.Fatalf("the brief lists a skill that does not exist yet:\n%s", prompt)
	}
	configBefore, err := headIn(s.gh.configBare, "main")
	if err != nil {
		t.Fatal(err)
	}
	s.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+item.ID+"/plan/approve",
		api.PlanApproval{Round: gate.Plan.Round, Skills: []api.SkillChoice{{Decision: api.ADRAccept}}}, nil)

	skill := s.awaitItemsTitled("Add skill: sum-style", 1)[0]
	if skill.RepositoryName != configRepo {
		t.Fatalf("the skill work item belongs to %s", skill.RepositoryName)
	}
	s.awaitDone(skill.ID)
	s.awaitDone(item.ID)
	body, ok := show(t, s.gh.configBare, "main", "skills/sum-style/SKILL.md")
	if !ok || body != strings.TrimRight(sumSkill, "\n") {
		t.Fatalf("the skill on main of the configuration repository: %v\n%q", ok, body)
	}

	// The merge made a new state of the configuration repository. It is a candidate, not active.
	head, err := headIn(s.gh.configBare, "main")
	if err != nil || head == configBefore {
		t.Fatalf("head of the configuration repository = %s, before %s, %v", head, configBefore, err)
	}
	var state api.ConfigState
	s.waitFor("the new state to show as a candidate", func() bool {
		var found bool
		state, found = s.stateOf(head)
		return found
	})
	if !state.Valid || state.SkillCount != 2 {
		t.Fatalf("state = %+v", state)
	}
	var ov api.ConfigOverview
	s.must(http.StatusOK, http.MethodGet, cfgBase, nil, &ov)
	if ov.Active == nil || ov.Active.CommitSHA == head {
		t.Fatalf("the new state is active before the owner decided: %+v", ov.Active)
	}
	s.must(http.StatusOK, http.MethodPost, cfgBase+"/states/"+state.ID+"/activate", api.ConfigConfirm{}, nil)

	// A plan of another repository now lists the skill.
	var lib api.Repository
	s.must(http.StatusOK, http.MethodPost, "/api/v1/repositories", api.NewRepository{Name: libRepoName}, &lib)
	other := s.newIdea(lib.ID, "Name the sum", "Add a function that sums two numbers")
	s.awaitState(other.ID, "waiting_owner", "plan")
	if prompt := readFake(t, s, "plan-prompt.txt"); !strings.Contains(prompt, "global:sum-style") {
		t.Fatalf("the plan brief of the other repository does not list the skill:\n%s", prompt)
	}
	s.noAgentErrors()
}

// readFake reads a file the fake agent CLI left.
func readFake(t *testing.T, s *stack, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(s.fakeDir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// learningsOf is the answer of a learnings session with one global record.
func learningsOf(t *testing.T, titles ...string) json.RawMessage {
	t.Helper()
	var adrs []map[string]any
	for _, title := range titles {
		adrs = append(adrs, recordProposal(map[string]any{"title": title}))
	}
	raw, err := json.Marshal(map[string]any{"adrs": adrs})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// TestLearningsProposalDecided lets the learnings step after a merge propose a global record. The
// inbox shows it, the owner rejects it, and a later learnings step of the same repository cannot
// propose the title again. The owner accepts what is new, and that becomes a work item of the
// configuration repository.
func TestLearningsProposalDecided(t *testing.T) {
	s := newStack(t)
	dev := s.enrol("laptop")
	pub, err := signingKeyOf(dev)
	if err != nil {
		t.Fatal(err)
	}
	s.gh.registerKey(pub)
	repo := s.repo()
	s.useConfigRepository(configFiles(nil))
	s.must(http.StatusOK, http.MethodPut, "/api/v1/settings/learnings", api.LearningSettings{ProposeLearnings: true}, nil)
	setBehaviour(t, s.fakeDir, behaviour{Learnings: learningsOf(t, "Keep helpers small")})
	s.start(dev)

	first := s.newSlice(repo.ID, "Name the sum")
	s.awaitDone(first.ID)
	info := s.awaitLearnings(first.ID)
	if info.State != api.LearningProposed || len(info.ADRs) != 1 || info.ADRs[0].Title != "Keep helpers small" || !info.ADRs[0].Global {
		t.Fatalf("learnings = %+v", info)
	}
	// The inbox has an entry for the proposals of the finished item, and it has no answer route.
	var inbox *api.Card
	for _, c := range s.openCards() {
		if c.ID == api.CardLearningPrefix+first.ID {
			inbox = &c
		}
	}
	if inbox == nil || inbox.Reason != api.CardLearningProposals {
		t.Fatalf("inbox = %+v", s.openCards())
	}

	// The owner rejects the record. Nothing becomes a work item.
	s.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+first.ID+"/learnings/decide",
		api.LearningDecision{ADRs: []api.ADRChoice{{Decision: api.ADRReject}}}, nil)
	if after := s.detail(first.ID).Learning; after == nil || after.State != api.LearningDone || after.ADRStates[0].State != "rejected" {
		t.Fatalf("learnings after the rejection = %+v", after)
	}
	if items := s.itemsTitled("Record decision:"); len(items) != 0 {
		t.Fatalf("a rejected record made work items: %+v", items)
	}

	// The next change of the repository: its learnings step proposes the rejected title again and
	// a new one. The server keeps only the new one.
	setBehaviour(t, s.fakeDir, behaviour{Variant: "total", Learnings: learningsOf(t, "Keep helpers small", "Test every helper")})
	second := s.newSlice(repo.ID, "Name the sum again")
	s.awaitDone(second.ID)
	info = s.awaitLearnings(second.ID)
	if info.State != api.LearningProposed || len(info.ADRs) != 1 || info.ADRs[0].Title != "Test every helper" {
		t.Fatalf("learnings of the second item = %+v", info)
	}
	s.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+second.ID+"/learnings/decide",
		api.LearningDecision{ADRs: []api.ADRChoice{{Decision: api.ADRAccept}}}, nil)

	rec := s.awaitItemsTitled("Record decision: Test every helper", 1)[0]
	if rec.RepositoryName != configRepo {
		t.Fatalf("the record work item belongs to %s", rec.RepositoryName)
	}
	s.awaitDone(rec.ID)
	body, ok := show(t, s.gh.configBare, "main", "decisions/0001-test-every-helper.md")
	if !ok || !strings.Contains(body, "Keep Sum a plain function.") {
		t.Fatalf("the global record: %v\n%s", ok, body)
	}
	if _, rejected := show(t, s.gh.configBare, "main", "decisions/0001-keep-helpers-small.md"); rejected {
		t.Fatal("the rejected record landed in the configuration repository")
	}
	s.noAgentErrors()
}
