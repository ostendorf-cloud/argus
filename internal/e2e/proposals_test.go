//go:build unix

package e2e

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
)

// sumPlan is the plan of the idea of the suite with extra keys, for example proposals.
func sumPlan(t *testing.T, extra map[string]any) json.RawMessage {
	t.Helper()
	plan := map[string]any{
		"plan": "Add Sum to internal/foo and test it.",
		"slices": []map[string]any{{
			"key": "sum", "type": "feat", "branch": "named-sum", "title": "add a named sum", "summary": "Add a named sum.",
			"description": "Add the function Sum to internal/foo and test it.", "acceptance": []string{"Sum adds two numbers"},
			"depends_on": []string{}, "estimated_lines": 30, "planned_paths": []string{"internal/foo"}, "generated_paths": []string{},
		}},
	}
	for k, v := range extra {
		plan[k] = v
	}
	raw, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// recordProposal is the record the plans of these scenarios propose.
func recordProposal(extra map[string]any) map[string]any {
	rec := map[string]any{"title": "Use plain functions", "context": "Sum needs a home.", "decision": "Keep Sum a plain function.",
		"consequences": "No type is needed for it."}
	for k, v := range extra {
		rec[k] = v
	}
	return rec
}

// itemsTitled lists the work items of the workspace, open and finished, with a title prefix.
func (s *stack) itemsTitled(prefix string) []api.WorkItem {
	s.t.Helper()
	var all, out []api.WorkItem
	s.must(http.StatusOK, http.MethodGet, "/api/v1/work-items?state=all", nil, &all)
	for _, it := range all {
		if strings.HasPrefix(it.Title, prefix) {
			out = append(out, it)
		}
	}
	return out
}

// awaitItemsTitled waits until n work items with the title prefix exist.
func (s *stack) awaitItemsTitled(prefix string, n int) []api.WorkItem {
	s.t.Helper()
	var items []api.WorkItem
	s.waitFor("the work item "+prefix, func() bool {
		items = s.itemsTitled(prefix)
		return len(items) >= n
	})
	return items
}

// show reads a file of a branch of a bare repository.
func show(t *testing.T, bare, rev, path string) (string, bool) {
	t.Helper()
	out, err := runGit(bare, "show", rev+":"+path)
	return out, err == nil
}

// TestDecisionRecordOfAPlan accepts a record that a plan proposes. The slice carries the file and
// copies the text the owner saw. A session that writes another text gets a finding and a second
// round.
func TestDecisionRecordOfAPlan(t *testing.T) {
	s := newStack(t)
	dev := s.enrol("laptop")
	pub, err := signingKeyOf(dev)
	if err != nil {
		t.Fatal(err)
	}
	s.gh.registerKey(pub)
	repo := s.repo()
	setBehaviour(t, s.fakeDir, behaviour{Tamper: true, Plan: sumPlan(t, map[string]any{"adrs": []map[string]any{recordProposal(map[string]any{"slice": "sum"})}})})

	item := s.newIdea(repo.ID, "Name the sum", "Add a function that sums two numbers")
	s.start(dev)
	gate := s.awaitState(item.ID, "waiting_owner", "plan")
	if gate.Plan == nil || len(gate.Plan.ADRs) != 1 || len(gate.Plan.ADRStates) != 1 || gate.Plan.ADRStates[0].State != "proposed" || gate.Plan.RecordsInConfig {
		t.Fatalf("plan = %+v", gate.Plan)
	}
	s.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+item.ID+"/plan/approve",
		api.PlanApproval{Round: gate.Plan.Round, ADRs: []api.ADRChoice{{Decision: api.ADRAccept}}}, nil)

	done := s.awaitDone(item.ID)
	// The first copy differed from the text of the owner. The pre-check said so, and the second
	// round fixed it.
	if done.ReworkRounds != 1 || audited(done, "precheck", "docs/decisions") == 0 {
		t.Fatalf("rework rounds = %d, audit = %+v", done.ReworkRounds, done.Audit)
	}
	body, ok := show(t, s.gh.bare, "main", "docs/decisions/0001-use-plain-functions.md")
	if !ok || !strings.Contains(body, "Use plain functions") || !strings.Contains(body, "Keep Sum a plain function.") || strings.HasSuffix(body, "x") {
		t.Fatalf("the record on main: %v\n%s", ok, body)
	}
	s.noAgentErrors()
}

// TestDecisionRecordOfAForeignRepository keeps the record out of the repository: with the
// settings that write no decision records, the record becomes a work item of the configuration
// repository and nothing lands in the target repository.
func TestDecisionRecordOfAForeignRepository(t *testing.T) {
	s := newStack(t)
	dev := s.enrol("laptop")
	pub, err := signingKeyOf(dev)
	if err != nil {
		t.Fatal(err)
	}
	s.gh.registerKey(pub)
	repo := s.repo()
	s.useConfigRepository(configFiles(nil))
	s.patchPolicy(repo.ID, api.RepositoryPolicyPatch{WriteDecisions: flag(false)})
	setBehaviour(t, s.fakeDir, behaviour{Plan: sumPlan(t, map[string]any{"adrs": []map[string]any{recordProposal(nil)}})})

	item := s.newIdea(repo.ID, "Name the sum", "Add a function that sums two numbers")
	s.start(dev)
	gate := s.awaitState(item.ID, "waiting_owner", "plan")
	if gate.Plan == nil || !gate.Plan.RecordsInConfig || len(gate.Plan.ADRs) != 1 {
		t.Fatalf("plan = %+v", gate.Plan)
	}
	s.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+item.ID+"/plan/approve",
		api.PlanApproval{Round: gate.Plan.Round, ADRs: []api.ADRChoice{{Decision: api.ADRAccept}}}, nil)
	s.awaitDone(item.ID)

	// The record is a work item of the configuration repository and lands there.
	rec := s.awaitItemsTitled("Record decision: Use plain functions", 1)[0]
	if rec.RepositoryName != configRepo {
		t.Fatalf("the record work item belongs to %s", rec.RepositoryName)
	}
	s.awaitDone(rec.ID)
	const file = "repositories/acme/app/decisions/0001-use-plain-functions.md"
	body, ok := show(t, s.gh.configBare, "main", file)
	if !ok || !strings.Contains(body, "Keep Sum a plain function.") {
		t.Fatalf("the record in the configuration repository: %v\n%s", ok, body)
	}
	// Nothing of it is in the target repository: no file, no mention in the pull request.
	if tree, err := runGit(s.gh.bare, "ls-tree", "-r", "--name-only", "main"); err != nil || strings.Contains(tree, "decisions") {
		t.Fatalf("the tree of the target: %q, %v", tree, err)
	}
	for _, pr := range s.gh.openedList() {
		if pr.Number == 1 && (strings.Contains(strings.ToLower(pr.Body), "decision") || strings.Contains(pr.Title, "decision")) {
			t.Fatalf("the pull request of the target mentions the record: %+v", pr)
		}
	}
	s.noAgentErrors()
}
