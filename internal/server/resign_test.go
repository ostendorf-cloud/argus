package server

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/github"
)

func optionKeysOf(c api.Card) []string {
	var keys []string
	for _, o := range c.Options {
		keys = append(keys, o.Key)
	}
	return keys
}

func answer(e *env, status int, c api.Card, label string) {
	e.t.Helper()
	e.must(status, http.MethodPost, "/api/v1/cards/"+c.ID+"/answer", api.Answer{Answer: label}, nil)
}

// A signature card of a branch that qualifies offers the option, the owner chooses it, a
// device re-signs, and the new head goes through the pre-checks and the review again.
func TestResignFromTheSignatureCardToTheReview(t *testing.T) {
	e, dev, item := unverifiedLoop(t, "unknown_key")
	e.ticks(2)
	e.state(item.ID, "waiting_owner", "precheck")
	c := openCards(e)[0]
	if got := optionKeysOf(c); len(got) != 3 || got[0] != "recheck" || got[1] != "resign" || got[2] != "cancel" {
		t.Fatalf("options = %v", got)
	}
	if c.Options[1].Label != "Sign the commits again" || !strings.Contains(c.Question, "Sign the commits again") {
		t.Fatalf("card = %+v", c)
	}

	answer(e, http.StatusOK, c, core.ResignLabel)
	d := e.state(item.ID, "ready", "resign")
	if audited(d, "resign_requested", "asked to sign the commits") != 1 {
		t.Fatalf("audit = %+v", d.Audit)
	}
	// Nothing re-signs by itself: a second answer finds the card closed.
	answer(e, http.StatusConflict, c, core.ResignLabel)

	job := e.job(dev)
	if job.Step != "resign" || job.Branch == "" || job.HeadSHA != sha1 || job.PushRepository != "" || job.Knowledge != nil ||
		job.Identity.Email != testIdentity.Email || job.Git.Token == "" {
		t.Fatalf("job = %+v", job)
	}
	// The run gets a token that may write, like a push.
	var token api.GitToken
	if status := e.runner(dev, "/runner/v1/runs/"+job.RunID+"/token", nil, &token); status != http.StatusOK || token.Token == "" {
		t.Fatalf("token = %d, %+v", status, token)
	}
	e.state(item.ID, "running", "resign")

	e.gh.pushed(job.Branch, sha2)
	e.gh.setCI(sha2, github.CIResult{State: github.CIGreen})
	e.gh.set(func(f *fakeGitHub) { f.commits = []github.Commit{goodCommit(sha2)} })
	e.finish(dev, job, api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: sha2,
		Result: api.RunResult{Summary: "Signed 1 commits again."}})
	d = e.state(item.ID, "waiting_ci", "precheck")
	if d.HeadSHA != sha2 {
		t.Fatalf("work item = %+v", d.WorkItem)
	}
	if audited(d, "step_succeeded", "commits signed again, head "+sha1+" is now "+sha2) != 1 {
		t.Fatalf("audit = %+v", d.Audit)
	}
	e.ticks(2)
	e.state(item.ID, "ready", "review")
}

// When GitHub still does not verify the commits after the re-sign, the card comes back without
// the option and says why.
func TestResignIsOfferedOncePerBranch(t *testing.T) {
	e, dev, item := unverifiedLoop(t, "unknown_key")
	e.ticks(2)
	answer(e, http.StatusOK, openCards(e)[0], core.ResignLabel)
	job := e.job(dev)
	bad := goodCommit(sha2)
	bad.Verified, bad.Reason = false, "unknown_key"
	e.gh.pushed(job.Branch, sha2)
	e.gh.setCI(sha2, github.CIResult{State: github.CIGreen})
	e.gh.set(func(f *fakeGitHub) { f.commits = []github.Commit{bad} })
	e.finish(dev, job, api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: sha2})
	e.ticks(2)
	e.state(item.ID, "waiting_owner", "precheck")
	c := openCards(e)[0]
	if got := optionKeysOf(c); len(got) != 2 || got[0] != "recheck" || got[1] != "cancel" {
		t.Fatalf("options = %v", got)
	}
	if !strings.Contains(c.Question, "signed again and GitHub still does not verify them") {
		t.Fatalf("card text:\n%s", c.Question)
	}
	// The answer of a card that did not offer it is refused.
	answer(e, http.StatusBadRequest, c, core.ResignLabel)
}

// A job that ends without a new head changes nothing. The card comes back without the option.
func TestResignFailureCallsTheOwnerAgain(t *testing.T) {
	e, dev, item := unverifiedLoop(t, "unknown_key")
	e.ticks(2)
	answer(e, http.StatusOK, openCards(e)[0], core.ResignLabel)
	job := e.job(dev)
	e.finish(dev, job, api.FinishRequest{Outcome: api.OutcomeFailed, Error: "the branch moved: the remote has 3333333"})
	d := e.state(item.ID, "waiting_owner", "precheck")
	if d.CardReason != "commit_signature" || d.HeadSHA != sha1 {
		t.Fatalf("work item = %+v", d.WorkItem)
	}
	c := openCards(e)[0]
	if got := optionKeysOf(c); len(got) != 2 || got[0] != "recheck" {
		t.Fatalf("options = %v", got)
	}
	if !strings.Contains(c.Question, "the branch moved") || !strings.Contains(c.Question, "The branch is as it was") {
		t.Fatalf("card text:\n%s", c.Question)
	}
	// Nothing is retried by itself.
	e.ticks(3)
	e.noJob(dev)
}

// Only a branch whose commits all belong to the identity of the profile qualifies.
func TestResignIsNotOfferedForForeignCommitsOrMerges(t *testing.T) {
	cases := map[string]struct {
		change func(*github.Commit)
		want   string
	}{
		"another author": {func(c *github.Commit) { c.AuthorName, c.AuthorEmail = "Someone Else", "else@example.com" }, "not by the identity of the profile"},
		"a merge commit": {func(c *github.Commit) { c.Parents = 2 }, "merge commit"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			e, _, item := unverifiedLoop(t, "unknown_key")
			bad := goodCommit(sha1)
			bad.Verified, bad.Reason = false, "unknown_key"
			c.change(&bad)
			// Merge commits carry a subject nobody of ours wrote, the author check stays.
			e.gh.set(func(f *fakeGitHub) { f.commits = []github.Commit{bad} })
			e.ticks(2)
			e.state(item.ID, "waiting_owner", "precheck")
			card := openCards(e)[0]
			if got := optionKeysOf(card); len(got) != 2 || got[0] != "recheck" {
				t.Fatalf("options = %v", got)
			}
			if !strings.Contains(card.Question, c.want) {
				t.Fatalf("card text lacks %q:\n%s", c.want, card.Question)
			}
			answer(e, http.StatusBadRequest, card, core.ResignLabel)
		})
	}
}

// A card that did not list every commit offers nothing, because the server cannot judge it.
func TestResignIsNotOfferedWhenTheCommitsAreIncomplete(t *testing.T) {
	e, _, item := unverifiedLoop(t, "unknown_key")
	e.gh.set(func(f *fakeGitHub) { f.commitsErr = github.ErrTooManyCommits })
	e.ticks(2)
	d := e.detail(item.ID)
	// The pre-checks cannot judge the signatures of a list that is cut, so no signature card.
	for _, c := range openCards(e) {
		if c.Reason == "commit_signature" && len(optionKeysOf(c)) != 2 {
			t.Fatalf("card = %+v, work item = %+v", c, d.WorkItem)
		}
	}
}

// No device offers the key of the profile: the card says so and offers no option.
func TestResignNeedsADeviceWithTheKey(t *testing.T) {
	e, dev, _ := unverifiedLoop(t, "unknown_key")
	ws, err := e.srv.wsOf(context.Background(), e.store.WorkspaceID())
	if err != nil {
		t.Fatal(err)
	}
	// The device reports one key. A profile with another key finds no device.
	e.pollWith(dev, keyOther)
	for key, want := range map[string]bool{"": true, keyOther: true, keyWork: false} {
		got, err := ws.deviceOffersKey(context.Background(), key)
		if err != nil || got != want {
			t.Errorf("deviceOffersKey(%q) = %v, %v, want %v", key, got, err, want)
		}
	}
}
