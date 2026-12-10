package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/github"
)

func openCards(e *env) []api.Card {
	e.t.Helper()
	var cards []api.Card
	e.must(http.StatusOK, http.MethodGet, "/api/v1/cards", nil, &cards)
	return cards
}

func TestQuestionOptionsReachTheCardAndTheAnswerIsTheLabel(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item := e.newItem("Ask with options")
	job := e.job(dev)
	e.finish(dev, job, api.FinishRequest{Outcome: api.OutcomeAsked, Result: api.RunResult{
		Question: "Which database?", Options: []string{"  PostgreSQL ", "SQ\x00Lite\n"}, Recommend: 1}})
	e.state(item.ID, "waiting_owner", "implement")

	cards := openCards(e)
	if len(cards) != 1 {
		t.Fatalf("cards = %+v", cards)
	}
	c := cards[0]
	if c.Reason != "question" || c.Recommend != 1 || len(c.Options) != 2 ||
		c.Options[0] != (api.CardOption{Label: "PostgreSQL"}) || c.Options[1] != (api.CardOption{Label: "SQLite"}) {
		t.Fatalf("card = %+v", c)
	}
	var answered api.Card
	e.must(http.StatusOK, http.MethodPost, "/api/v1/cards/"+c.ID+"/answer", api.Answer{Answer: c.Options[1].Label}, &answered)
	if answered.Answer == nil || *answered.Answer != "SQLite" || len(answered.Options) != 2 {
		t.Fatalf("answered card = %+v", answered)
	}
	e.state(item.ID, "ready", "implement")
}

func TestQuestionWithInvalidOptionsFailsTheStep(t *testing.T) {
	for name, res := range map[string]api.RunResult{
		"one option":        {Question: "q", Options: []string{"only"}},
		"seven options":     {Question: "q", Options: []string{"a", "b", "c", "d", "e", "f", "g"}},
		"long option":       {Question: "q", Options: []string{"a", strings.Repeat("x", 201)}},
		"bad recommend":     {Question: "q", Options: []string{"a", "b"}, Recommend: 3},
		"recommend without": {Question: "q", Recommend: 1},
		"duplicate":         {Question: "q", Options: []string{"a", "A"}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			dev := e.enrol("mac")
			item := e.newItem("Bad options")
			e.finish(dev, e.job(dev), api.FinishRequest{Outcome: api.OutcomeAsked, Result: res})
			d := e.detail(item.ID)
			if d.Phase == "waiting_owner" || len(openCards(e)) != 0 {
				t.Fatalf("the question must not open a card: %s, %+v", d.Phase, openCards(e))
			}
		})
	}
}

func TestFixedCardsCarryOptions(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item := e.newItem("Over budget")
	e.finish(dev, e.job(dev), api.FinishRequest{Outcome: api.OutcomeOverBudget, Error: "token budget"})
	e.state(item.ID, "waiting_owner", "implement")
	cards := openCards(e)
	if len(cards) != 1 || cards[0].Reason != "budget" || len(cards[0].Options) != 2 ||
		cards[0].Options[0] != (api.CardOption{Key: "continue", Label: "Continue"}) ||
		cards[0].Options[1] != (api.CardOption{Key: "cancel", Label: "Cancel the work item"}) {
		t.Fatalf("cards = %+v", cards)
	}
	// Continue is an answer: the step goes on.
	e.must(http.StatusOK, http.MethodPost, "/api/v1/cards/"+cards[0].ID+"/answer", api.Answer{Answer: "Continue"}, nil)
	e.state(item.ID, "ready", "implement")
}

// unverifiedLoop brings a work item to the pre-check with one commit that GitHub cannot verify.
func unverifiedLoop(t *testing.T, reason string) (*env, device, api.WorkItem) {
	t.Helper()
	e := newEnv(t)
	dev := e.enrol("mac")
	item := e.newItem("Unknown key")
	job := e.job(dev)
	e.implemented(dev, job, sha1)
	key := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIBmockmockmockmockmockmockmockmockmockmockmock argus@mac"
	if status := e.runner(dev, "/runner/v1/poll", api.PollRequest{Inventory: api.Inventory{Protocol: api.ProtocolVersion, OS: "darwin", SigningKey: key}}, nil); status != http.StatusOK {
		t.Fatalf("poll = %d", status)
	}
	bad := goodCommit(sha1)
	bad.Verified, bad.Reason = false, reason
	e.gh.commits = []github.Commit{bad}
	e.gh.setCI(sha1, github.CIResult{State: github.CIGreen})
	return e, dev, item
}

// A pushed commit whose subject is no Conventional Commit cannot be rewritten by a session, so
// the owner gets a card with the commit and the subject, and no rework loop starts. The
// signature of the same commit may be bad too: the card still names the subject.
func TestBadSubjectOfAPushedCommitCallsTheOwner(t *testing.T) {
	for name, unsigned := range map[string]bool{"verified": false, "unverified": true} {
		t.Run(name, func(t *testing.T) {
			e, dev, item := unverifiedLoop(t, "unknown_key")
			bad := goodCommit(sha1)
			bad.Verified, bad.Reason = !unsigned, "unknown_key"
			bad.Message = "add a named sum\n\nSigned-off-by: Ada Owner <ada@example.com>"
			e.gh.commits = []github.Commit{bad}
			e.ticks(2)
			d := e.state(item.ID, "waiting_owner", "precheck")
			if d.CardReason != "commit_subject" || d.ReworkRounds != 0 || len(d.Runs) != 1 {
				t.Fatalf("work item = %+v, runs = %d", d.WorkItem, len(d.Runs))
			}
			e.noJob(dev)
			cards := openCards(e)
			if len(cards) != 1 || !strings.Contains(cards[0].Question, "commit 1111111") ||
				!strings.Contains(cards[0].Question, "add a named sum") || !strings.Contains(cards[0].Question, "Conventional Commit") {
				t.Fatalf("cards = %+v", cards)
			}
			if o := cards[0].Options; len(o) != 2 || o[0].Key != "rewrote" || o[0].Label != "I rewrote the history, check again" || o[1].Key != "cancel" {
				t.Fatalf("options = %+v", o)
			}
			// The answer goes back to the pre-checks, which find the same commit and call again.
			e.must(http.StatusOK, http.MethodPost, "/api/v1/cards/"+cards[0].ID+"/answer", api.Answer{Answer: cards[0].Options[0].Label}, nil)
			e.state(item.ID, "waiting_ci", "precheck")
		})
	}
}

// A merge commit carries a subject nobody of ours wrote. It is not checked for it.
func TestMergeCommitSubjectIsNotChecked(t *testing.T) {
	e, _, item := unverifiedLoop(t, "valid")
	merge := goodCommit(sha1)
	merge.Message = "Merge branch 'main' into feat/x\n\nSigned-off-by: Ada Owner <ada@example.com>"
	merge.Parents = 2
	e.gh.commits = []github.Commit{merge}
	e.ticks(2)
	e.state(item.ID, "ready", "review")
}

func TestUnverifiedCommitCallsTheOwnerAndStartsNoSession(t *testing.T) {
	e, dev, item := unverifiedLoop(t, "unknown_key")
	e.ticks(2)
	d := e.state(item.ID, "waiting_owner", "precheck")
	if d.CardReason != "commit_signature" || d.ReworkRounds != 0 || len(d.Runs) != 1 {
		t.Fatalf("work item = %+v, runs = %d", d.WorkItem, len(d.Runs))
	}
	e.noJob(dev)

	cards := openCards(e)
	if len(cards) != 1 {
		t.Fatalf("cards = %+v", cards)
	}
	c := cards[0]
	for _, want := range []string{"Commit 1111111", "unknown_key", "not know the key", "AAAAC3NzaC1lZDI1NTE5AAAAIBmock", `"mac"`, "ada@example.com"} {
		if !strings.Contains(c.Question, want) {
			t.Errorf("card text lacks %q:\n%s", want, c.Question)
		}
	}
	// The commit is by the identity of the profile and a device runs, so the card offers to sign
	// the commits again too.
	if len(c.Options) != 3 || c.Options[0].Key != "recheck" || c.Options[1].Key != "resign" || c.Options[2].Key != "cancel" {
		t.Fatalf("options = %+v", c.Options)
	}

	// Without a new answer nothing runs against GitHub: the item waits for the owner.
	calls := audited(e.detail(item.ID), "signature_failed", "")
	e.ticks(3)
	if got := audited(e.detail(item.ID), "signature_failed", ""); got != calls || calls != 1 {
		t.Fatalf("signature_failed audited %d times, then %d", calls, got)
	}

	// Check again while GitHub still does not verify: one more card, no session.
	e.must(http.StatusOK, http.MethodPost, "/api/v1/cards/"+c.ID+"/answer", api.Answer{Answer: c.Options[0].Label}, nil)
	e.state(item.ID, "waiting_ci", "precheck")
	e.ticks(2)
	e.state(item.ID, "waiting_owner", "precheck")
	if len(openCards(e)) != 1 {
		t.Fatalf("cards = %+v", openCards(e))
	}

	// The owner registers the key: the next check passes and the review follows.
	again := openCards(e)[0]
	e.gh.set(func(f *fakeGitHub) { f.commits = []github.Commit{goodCommit(sha1)} })
	e.must(http.StatusOK, http.MethodPost, "/api/v1/cards/"+again.ID+"/answer", api.Answer{Answer: again.Options[0].Label}, nil)
	e.ticks(2)
	e.state(item.ID, "ready", "review")
}

func TestEveryUnverifiedReasonGoesToTheOwner(t *testing.T) {
	for _, reason := range []string{"unknown_key", "unverified_email", "no_user", "bad_email", "unsigned", "not_signing_key",
		"expired_key", "unknown_signature_type", "malformed_signature", "invalid", "something_new"} {
		t.Run(reason, func(t *testing.T) {
			e, _, item := unverifiedLoop(t, reason)
			e.ticks(2)
			d := e.state(item.ID, "waiting_owner", "precheck")
			if d.CardReason != "commit_signature" || d.ReworkRounds != 0 {
				t.Fatalf("work item = %+v", d.WorkItem)
			}
			if c := openCards(e)[0]; !strings.Contains(c.Question, reason) {
				t.Fatalf("card text does not name the reason:\n%s", c.Question)
			}
		})
	}
}

func TestCancelWithdrawsASignatureCard(t *testing.T) {
	e, _, item := unverifiedLoop(t, "unknown_key")
	e.ticks(2)
	e.state(item.ID, "waiting_owner", "precheck")
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+item.ID+"/cancel", nil, nil)
	if len(openCards(e)) != 0 {
		t.Fatalf("cards = %+v", openCards(e))
	}
}
