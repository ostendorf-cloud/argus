//go:build unix

package e2e

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
)

// optionKeys lists the keys of the options of a card.
func optionKeys(c api.Card) string {
	var keys []string
	for _, o := range c.Options {
		keys = append(keys, o.Key)
	}
	return strings.Join(keys, ",")
}

// awaitCard waits for the open card of a work item with a reason.
func (s *stack) awaitCard(itemID, reason string) api.Card {
	s.t.Helper()
	var card api.Card
	s.waitFor("a card "+reason+" of "+itemID, func() bool {
		c, ok := s.cardOf(itemID)
		card = c
		return ok && c.Reason == reason
	})
	return card
}

// TestSessionQuestion lets a session ask the owner a question. The card shows it with its
// options, the owner answers, and the next brief of the session holds the answer.
func TestSessionQuestion(t *testing.T) {
	s := newStack(t)
	dev := s.enrol("laptop")
	pub, err := signingKeyOf(dev)
	if err != nil {
		t.Fatal(err)
	}
	s.gh.registerKey(pub)
	repo := s.repo()
	setBehaviour(t, s.fakeDir, behaviour{Ask: "Which name should the function get?", Options: []string{"Sum", "Total"}, ExpectAnswer: "Answer: Total"})

	item := s.newSlice(repo.ID, "Name the sum")
	s.start(dev)
	card := s.awaitCard(item.ID, "question")
	if !strings.Contains(card.Question, "Which name should the function get?") || len(card.Options) != 2 || card.Options[0].Label != "Sum" || card.Options[1].Label != "Total" {
		t.Fatalf("card = %+v", card)
	}
	if d := s.detail(item.ID); d.Phase != "waiting_owner" {
		t.Fatalf("item = %s/%s", d.Phase, d.NextStep)
	}
	s.answer(card.ID, "Total")
	s.awaitDone(item.ID)
	// The session ran twice: the question and the work. The second brief held the answer.
	kinds := []string{}
	for _, ses := range s.sessions() {
		kinds = append(kinds, ses.Kind)
	}
	if got := strings.Join(kinds, ","); got != "implement,implement,review" {
		t.Fatalf("sessions = %s", got)
	}
	s.noAgentErrors()
}

// TestFailedStep lets every session of a step fail until the attempts run out. The card offers
// to continue or cancel, and continuing runs the step again.
func TestFailedStep(t *testing.T) {
	s := newStack(t)
	dev := s.enrol("laptop")
	pub, err := signingKeyOf(dev)
	if err != nil {
		t.Fatal(err)
	}
	s.gh.registerKey(pub)
	repo := s.repo()
	item := s.newSlice(repo.ID, "Name the sum")
	limits := s.detail(item.ID).Limits
	setBehaviour(t, s.fakeDir, behaviour{FailImplement: limits.MaxAttempts})
	s.start(dev)
	card := s.awaitCard(item.ID, "attempts")
	if keys := optionKeys(card); keys != core.OptionContinue+","+core.OptionCancel {
		t.Fatalf("options = %s", keys)
	}
	failed := 0
	for _, r := range s.detail(item.ID).Runs {
		if r.Status == "failed" {
			failed++
		}
	}
	if failed != limits.MaxAttempts {
		t.Fatalf("%d failed runs, want %d", failed, limits.MaxAttempts)
	}
	// Continue runs the step again, and now the session works.
	s.answer(card.ID, "Continue")
	s.awaitDone(item.ID)
	runs := 0
	for _, ses := range s.sessions() {
		if ses.Kind == kindImplement {
			runs++
		}
	}
	if runs != limits.MaxAttempts+1 {
		t.Fatalf("%d implement sessions, want %d", runs, limits.MaxAttempts+1)
	}
	s.noAgentErrors()
}

// pushToMain commits files to the default branch of the target, as somebody else would.
func (f *fakeGitHub) pushToMain(files map[string]string, message string) {
	f.t.Helper()
	f.pushToBare(f.bare, "clone-main", files, message)
}

// pushToConfigMain does the same in the configuration repository.
func (f *fakeGitHub) pushToConfigMain(files map[string]string, message string) {
	f.t.Helper()
	f.pushToBare(f.configBare, "clone-config-main", files, message)
}

func (f *fakeGitHub) pushToBare(bare, clone string, files map[string]string, message string) {
	f.t.Helper()
	dir := filepath.Join(f.root, clone)
	if _, err := os.Stat(dir); err != nil {
		if out, err := runGit(f.root, "clone", "--quiet", bare, dir); err != nil {
			f.t.Fatalf("%v: %s", err, out)
		}
	} else if _, err := runGit(dir, "pull", "--quiet", "--ff-only", "origin", "main"); err != nil {
		f.t.Fatal(err)
	}
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			f.t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			f.t.Fatal(err)
		}
	}
	for _, a := range [][]string{{"add", "-A"}, {"-c", "user.name=Other", "-c", "user.email=other@example.com", "commit", "--quiet", "-m", message}, {"push", "--quiet", "origin", "main"}} {
		if out, err := runGit(dir, a...); err != nil {
			f.t.Fatalf("%v: %s", err, out)
		}
	}
}

// TestStaleConcept accepts a concept change, lets somebody else change docs/concept.md on the
// default branch before the job starts, and continues after the owner dropped the change.
func TestStaleConcept(t *testing.T) {
	s := newStack(t)
	dev := s.enrol("laptop")
	pub, err := signingKeyOf(dev)
	if err != nil {
		t.Fatal(err)
	}
	s.gh.registerKey(pub)
	s.gh.pushToMain(map[string]string{"docs/concept.md": "# Concept\n\nThe app adds numbers.\n"}, "docs: add the concept")
	repo := s.repo()
	setBehaviour(t, s.fakeDir, behaviour{Plan: sumPlan(t, map[string]any{"concept_change": map[string]any{
		"reason": "The concept names no sum.", "text": "# Concept\n\nThe app adds numbers and names the sum.\n"}})})

	item := s.newIdea(repo.ID, "Name the sum", "Add a function that sums two numbers")
	rn := s.start(dev)
	gate := s.awaitState(item.ID, "waiting_owner", "plan")
	if gate.Plan == nil || gate.Plan.ConceptState != api.ConceptProposed || gate.Plan.ConceptChange == nil {
		t.Fatalf("plan = %+v", gate.Plan)
	}
	// No runner takes the job while the file changes on the default branch.
	rn.stop()
	s.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+item.ID+"/plan/approve",
		api.PlanApproval{Round: gate.Plan.Round, Concept: api.ConceptAccept}, nil)
	s.gh.pushToMain(map[string]string{"docs/concept.md": "# Concept\n\nThe app adds numbers and subtracts them.\n"}, "docs: change the concept")
	s.start(dev)

	card := s.awaitCard(item.ID, "concept_stale")
	if keys := optionKeys(card); keys != core.OptionDropConcept+","+core.OptionCancel {
		t.Fatalf("options = %s", keys)
	}
	// Any other answer than the two options is refused.
	if got := s.api(http.MethodPost, "/api/v1/cards/"+card.ID+"/answer", api.Answer{Answer: "Continue"}, nil); got != http.StatusBadRequest {
		t.Fatalf("a made up answer = %d, want 400", got)
	}
	s.answer(card.ID, core.DropConceptLabel)
	done := s.awaitDone(item.ID)
	// The concept on main is the one of the other change, and nothing of Argus replaced it.
	body, ok := show(t, s.gh.bare, "main", "docs/concept.md")
	if !ok || !strings.Contains(body, "subtracts") {
		t.Fatalf("the concept on main: %v\n%s", ok, body)
	}
	if done.Plan == nil || done.Plan.ConceptState != api.ConceptAccepted {
		t.Logf("concept state after the drop: %+v", done.Plan)
	}
	s.noAgentErrors()
}
