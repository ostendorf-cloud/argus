//go:build unix

package e2e

import (
	"net/http"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
)

// TestResignJob takes a branch whose commits are unsigned through the signature card. The owner
// chooses to sign the commits again, the runner replays them, and the pre-checks pass.
func TestResignJob(t *testing.T) {
	s := newStack(t)
	dev := s.enrol("laptop")
	// The account of the owner lists the key of the device, so a commit the device signs verifies.
	pub, err := signingKeyOf(dev)
	if err != nil {
		t.Fatal(err)
	}
	s.gh.registerKey(pub)
	repo := s.repo()
	item := s.newSlice(repo.ID, "Name the sum")

	// A session left unsigned commits on the branch. The device reports the head without a runner.
	_, job := s.pollJob(dev)
	if job.Step != "implement" {
		t.Fatalf("job = %+v", job)
	}
	oldHead := s.pushCommits(job.Branch, "")
	if status := s.finish(dev, job, api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: oldHead, BranchCreated: true, SessionID: "s1",
		Result: api.RunResult{Summary: "done"}}); status != http.StatusNoContent {
		t.Fatalf("finish = %d: %s", status, s.lastBody)
	}

	// The pre-checks find the unsigned commits and call the owner, who may sign them again.
	d := s.awaitState(item.ID, "waiting_owner", "precheck")
	if d.CardReason != "commit_signature" {
		t.Fatalf("card reason = %q", d.CardReason)
	}
	var cards []api.Card
	s.must(http.StatusOK, http.MethodGet, "/api/v1/cards", nil, &cards)
	if len(cards) != 1 || !strings.Contains(cards[0].Question, "unsigned") && !strings.Contains(cards[0].Question, "signature") {
		t.Fatalf("cards = %+v", cards)
	}
	var keys []string
	for _, o := range cards[0].Options {
		keys = append(keys, o.Key)
	}
	if strings.Join(keys, ",") != "recheck,resign,cancel" {
		t.Fatalf("options = %v", keys)
	}
	oldCommits, err := s.gh.commits("main", job.Branch)
	if err != nil || len(oldCommits) != 2 {
		t.Fatalf("old commits = %+v, %v", oldCommits, err)
	}
	for _, c := range oldCommits {
		if c.Verified || c.Reason != "unsigned" {
			t.Fatalf("commit %s is %v %q, want unsigned", c.SHA, c.Verified, c.Reason)
		}
	}
	oldTree, err := runGit(s.gh.bare, "rev-parse", oldHead+"^{tree}")
	if err != nil {
		t.Fatal(err)
	}

	// The owner chooses to sign again, and the runner of the device does it.
	s.must(http.StatusOK, http.MethodPost, "/api/v1/cards/"+cards[0].ID+"/answer", api.Answer{Answer: core.ResignLabel}, nil)
	s.awaitState(item.ID, "ready", "resign")
	s.start(dev)
	s.awaitDone(item.ID)

	// The head changed, the tree is the same, and every commit is signed by the key of the device.
	newHead, err := s.gh.head(job.Branch)
	if err != nil {
		t.Fatal(err)
	}
	if newHead == oldHead {
		t.Fatal("the head did not change")
	}
	newTree, err := runGit(s.gh.bare, "rev-parse", newHead+"^{tree}")
	if err != nil || newTree != oldTree {
		t.Fatalf("tree %s, was %s, %v", newTree, oldTree, err)
	}
	newCommits, err := s.gh.commits("main", job.Branch)
	if err != nil || len(newCommits) != len(oldCommits) {
		t.Fatalf("new commits = %+v, %v", newCommits, err)
	}
	for i, c := range newCommits {
		if !c.Verified || c.AuthorEmail != identity.Email || !signedOff(c.Message) || c.Message != oldCommits[i].Message {
			t.Errorf("commit %d: %+v, was %+v", i, c, oldCommits[i])
		}
		if c.SHA == oldCommits[i].SHA {
			t.Errorf("commit %d kept its id", i)
		}
	}
	// The pre-checks passed on the new head, the review ran, and the merge took the new head.
	if merges := s.gh.mergedList(); len(merges) != 1 || merges[0].SHA != newHead {
		t.Fatalf("merges = %+v, want one of %s", merges, newHead)
	}
	// The re-sign job starts no session: only the review of the new head did.
	var kinds []string
	for _, ses := range s.sessions() {
		kinds = append(kinds, ses.Kind)
	}
	if strings.Join(kinds, ",") != kindReview {
		t.Fatalf("sessions = %v", kinds)
	}
	resigned := false
	for _, r := range s.detail(item.ID).Runs {
		resigned = resigned || (r.Step == "resign" && r.Status == "succeeded")
	}
	if !resigned {
		t.Fatalf("no successful re-sign run: %+v", s.detail(item.ID).Runs)
	}
	s.noAgentErrors()
}
