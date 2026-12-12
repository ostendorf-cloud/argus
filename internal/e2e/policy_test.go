//go:build unix

package e2e

import (
	"net/http"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
)

// flag returns a pointer to a value, for a patch.
func flag[T any](v T) *T { return &v }

// patchPolicy changes the advanced settings of a repository.
func (s *stack) patchPolicy(repoID string, p api.RepositoryPolicyPatch) api.Repository {
	s.t.Helper()
	var out api.Repository
	s.must(http.StatusOK, http.MethodPatch, "/api/v1/repositories/"+repoID, api.RepositoryPatch{Policy: &p}, &out)
	return out
}

// careful is the preset Foreign repository: nothing of Argus in the repository, no merge and no
// pull request.
func careful() api.RepositoryPolicyPatch {
	return api.RepositoryPolicyPatch{WriteAgentFiles: flag(false), ChangeInstructionFiles: flag(false), WriteSkills: flag(false),
		WriteDecisions: flag(false), WriteConcept: flag(false), UseRepositoryKnowledge: flag(true), ArgusMerges: flag(false),
		PullRequestMode: flag("none"), BranchDone: flag("owner")}
}

// openCards lists the open cards of the owner.
func (s *stack) openCards() []api.Card {
	s.t.Helper()
	var cards []api.Card
	s.must(http.StatusOK, http.MethodGet, "/api/v1/cards", nil, &cards)
	return cards
}

// cardOf returns the open card of a work item.
func (s *stack) cardOf(itemID string) (api.Card, bool) {
	s.t.Helper()
	for _, c := range s.openCards() {
		if c.WorkItemID == itemID && c.AnsweredAt == nil && c.WithdrawnAt == nil {
			return c, true
		}
	}
	return api.Card{}, false
}

// answer answers the open card of a work item.
func (s *stack) answer(cardID, text string) {
	s.t.Helper()
	s.must(http.StatusOK, http.MethodPost, "/api/v1/cards/"+cardID+"/answer", api.Answer{Answer: text}, nil)
}

// TestForeignRepositoryThroughAFork works in a repository of somebody else with the careful
// values and a fork: the branch goes to the fork and nowhere else, no pull request is opened, no
// CI is waited for, and the owner ends the work with the card of the branch.
func TestForeignRepositoryThroughAFork(t *testing.T) {
	s := newStack(t)
	dev := s.enrol("laptop")
	pub, err := signingKeyOf(dev)
	if err != nil {
		t.Fatal(err)
	}
	s.gh.registerKey(pub)
	const fork = "octocat/app"
	s.gh.addFork(fork)
	repo := s.repo()
	upstreamBefore := refs(t, s.gh.bare)

	patch := careful()
	patch.Fork = flag(fork)
	got := s.patchPolicy(repo.ID, patch)
	if p := got.Policy; p.PullRequestMode != "none" || p.Fork != fork || p.ArgusMerges || p.WriteDecisions || p.WriteConcept {
		t.Fatalf("policy = %+v", p)
	}

	item := s.newSlice(repo.ID, "Name the sum")
	s.start(dev)
	d := s.awaitState(item.ID, "waiting_owner", "merge")
	if d.CardReason != "branch_ready" || d.PRNumber != 0 || d.Branch == "" {
		t.Fatalf("item = %s/%s card %q pr %d branch %q", d.Phase, d.NextStep, d.CardReason, d.PRNumber, d.Branch)
	}

	// The branch is in the fork with the head of the work item, and in no other place.
	forkHead, err := headIn(s.gh.forks[fork], d.Branch)
	if err != nil || forkHead != d.HeadSHA {
		t.Fatalf("head of %s in the fork = %q, %v, the work item holds %s", d.Branch, forkHead, err, d.HeadSHA)
	}
	if after := refs(t, s.gh.bare); after != upstreamBefore {
		t.Fatalf("the upstream repository changed:\nbefore\n%s\nafter\n%s", upstreamBefore, after)
	}
	// No pull request, no merge, no wait for CI.
	if opened, merged := s.gh.openedList(), s.gh.mergedList(); len(opened) != 0 || len(merged) != 0 {
		t.Fatalf("opened %+v, merged %+v", opened, merged)
	}
	if ci, ready := s.gh.counts(); ci != 0 || ready != 0 {
		t.Fatalf("CI was read %d times and a pull request marked ready %d times", ci, ready)
	}
	// The pre-checks and the review ran on the comparison and approved it.
	kinds := []string{}
	for _, ses := range s.sessions() {
		kinds = append(kinds, ses.Kind)
	}
	if strings.Join(kinds, ",") != "implement,review" {
		t.Fatalf("sessions = %v", kinds)
	}
	if audited(d, "precheck", "pre-checks green") != 1 || audited(d, "review", "the branch is pushed, checked and reviewed") != 1 {
		t.Fatalf("audit = %+v", d.Audit)
	}
	// The card names the comparison of the branch of the fork with the default branch.
	card, ok := s.cardOf(item.ID)
	want := "https://github.com/" + targetRepo + "/compare/main...octocat:" + d.Branch
	if !ok || card.Reason != "branch_ready" || card.CompareURL != want {
		t.Fatalf("card = %+v, want the compare link %s", card, want)
	}
	var done bool
	for _, o := range card.Options {
		done = done || o.Label == "The work is done"
	}
	if !done {
		t.Fatalf("options = %+v", card.Options)
	}
	s.answer(card.ID, "The work is done")
	s.awaitDone(item.ID)
	if after := refs(t, s.gh.bare); after != upstreamBefore {
		t.Fatalf("the upstream repository changed at the end:\n%s", after)
	}
	s.noAgentErrors()
}

// TestDraftPullRequestWithoutMerge keeps a pull request a draft: Argus never marks it ready and
// never merges it, and the work ends when somebody else merges it.
func TestDraftPullRequestWithoutMerge(t *testing.T) {
	s := newStack(t)
	dev := s.enrol("laptop")
	pub, err := signingKeyOf(dev)
	if err != nil {
		t.Fatal(err)
	}
	s.gh.registerKey(pub)
	repo := s.repo()
	s.patchPolicy(repo.ID, api.RepositoryPolicyPatch{PullRequestMode: flag("draft"), ArgusMerges: flag(false)})

	item := s.newSlice(repo.ID, "Name the sum")
	s.start(dev)
	d := s.awaitState(item.ID, "waiting_ci", "merge")
	if d.PRNumber != 1 {
		t.Fatalf("pull request = %d", d.PRNumber)
	}
	// The review approved the head, and the pull request still is a draft.
	if got := s.sessions(); len(got) != 2 || got[1].Kind != kindReview {
		t.Fatalf("sessions = %+v\n%s", got, s.dump())
	}
	pr := s.gh.pr(1)
	if !pr.Draft || pr.Merged || len(s.gh.openedList()) != 1 {
		t.Fatalf("pull request = %+v", pr)
	}
	// Somebody else merges it. The work ends.
	s.gh.setPRMerged(1)
	s.awaitDone(item.ID)
	if _, ready := s.gh.counts(); ready != 0 {
		t.Fatalf("a draft was marked ready %d times", ready)
	}
	if merged := s.gh.mergedList(); len(merged) != 0 {
		t.Fatalf("Argus merged %+v", merged)
	}
	s.noAgentErrors()
}
