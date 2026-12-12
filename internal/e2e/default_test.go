//go:build unix

package e2e

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
)

// signedOff reports whether a commit message ends with the sign-off of the owner.
func signedOff(message string) bool {
	return strings.Contains(message, "Signed-off-by: "+identity.Name+" <"+identity.Email+">")
}

// TestDefaultPath drives an idea through the built-in pipeline: plan, the gate, one slice,
// implement, the pre-checks, the review, the merge and the learnings step.
func TestDefaultPath(t *testing.T) {
	s := newStack(t)
	dev := s.enrol("laptop")
	// The account of the owner lists the key of the device as a signing key.
	pub, err := signingKeyOf(dev)
	if err != nil {
		t.Fatal(err)
	}
	s.gh.registerKey(pub)
	repo := s.repo()
	baseHead, err := s.gh.head("main")
	if err != nil {
		t.Fatal(err)
	}
	// The configuration repository of the owner is active, and the learnings step is on.
	s.activateConfig(fakeSHA(1), configFiles(nil))
	s.must(http.StatusOK, http.MethodPut, "/api/v1/settings/learnings", api.LearningSettings{ProposeLearnings: true}, nil)

	item := s.newIdea(repo.ID, "Name the sum", "Add a function that sums two numbers")
	s.start(dev)

	// The plan session ends at the gate of the owner.
	gate := s.awaitState(item.ID, "waiting_owner", "plan")
	if gate.CardReason != "plan_gate" || gate.Plan == nil || len(gate.Plan.Slices) != 1 || gate.Plan.BaseSHA != baseHead {
		t.Fatalf("gate = %q, plan = %+v, base commit %s", gate.CardReason, gate.Plan, baseHead)
	}
	if got := gate.Plan.Slices[0]; got.Title != "add a named sum" || got.Type != "feat" {
		t.Fatalf("slice = %+v", got)
	}
	s.approvePlan(item.ID, gate.Plan.Round)
	approvedAt := time.Now()

	// A plan with one slice makes the item the slice. It goes through implement, the pre-checks
	// and the review.
	slice := s.awaitDone(item.ID)
	if len(slice.Children) != 0 || slice.Branch != "feat/named-sum" || slice.PRNumber != 1 {
		t.Fatalf("slice = %s %q pr %d, children %+v", slice.Phase, slice.Branch, slice.PRNumber, slice.Children)
	}

	// The pull request data GitHub got.
	opened, merged := s.gh.openedList(), s.gh.mergedList()
	if len(opened) != 1 || opened[0].Head != "feat/named-sum" || opened[0].Base != "main" || opened[0].Title != "feat: add a named sum" ||
		!strings.Contains(opened[0].Body, "Add the function Sum to internal/foo and test it.") {
		t.Fatalf("opened pull requests = %+v", opened)
	}
	if len(merged) != 1 || merged[0].Number != 1 || merged[0].Title != "feat: add a named sum (#1)" ||
		!signedOff(merged[0].Message) || strings.Contains(strings.ToLower(merged[0].Message), "co-authored-by") {
		t.Fatalf("merged pull requests = %+v", merged)
	}

	// Every pushed commit is the owner's, carries a sign-off, and is signed with the key of the
	// device, which GitHub verifies.
	commits, err := s.gh.commits("main", "feat/named-sum")
	if err != nil {
		t.Fatal(err)
	}
	if len(commits) != 2 {
		t.Fatalf("commits = %+v", commits)
	}
	for _, c := range commits {
		if c.AuthorName != identity.Name || c.AuthorEmail != identity.Email || c.CommitterEmail != identity.Email || !signedOff(c.Message) {
			t.Errorf("commit %s: %+v", c.SHA, c)
		}
		if !c.Verified {
			t.Errorf("commit %s is not signed by a registered key: %s", c.SHA, c.Reason)
		}
		if strings.Contains(strings.ToLower(c.Message), "co-authored-by") {
			t.Errorf("commit %s has a co-author line", c.SHA)
		}
	}
	// The head of the branch is the head the work item holds, and the merge put its tree on main.
	if head, err := s.gh.head("feat/named-sum"); err != nil || head != slice.HeadSHA {
		t.Fatalf("branch head %s, %v, the work item holds %s", head, err, slice.HeadSHA)
	}
	if tree, err := runGit(s.gh.bare, "rev-parse", "main^{tree}"); err != nil || tree == "" {
		t.Fatal(err)
	} else if want, err := runGit(s.gh.bare, "rev-parse", merged[0].Result+"^{tree}"); err != nil || want != tree {
		t.Fatalf("main tree %s, merge result tree %s, %v", tree, want, err)
	}
	if body, err := runGit(s.gh.bare, "show", "main:internal/foo/foo.go"); err != nil || !strings.Contains(body, "func Sum") {
		t.Fatalf("main does not hold the change: %q, %v", body, err)
	}

	// The sessions, in order: plan, implement, review, and the learnings step after the merge.
	if l := s.awaitLearnings(item.ID); l.State != api.LearningNothing {
		t.Fatalf("learnings = %+v", l)
	}
	kinds := []string{}
	for _, ses := range s.sessions() {
		t.Logf("%s: session %s", ses.At.Sub(s.began).Round(time.Millisecond), ses.Kind)
		kinds = append(kinds, ses.Kind)
		if ses.Kind == kindImplement {
			// The gap the owner feels: from the approval to the start of the next session.
			t.Logf("gap from the plan approval to the implement session: %s", ses.At.Sub(approvedAt).Round(time.Millisecond))
		}
	}
	for _, run := range s.detail(item.ID).Runs {
		if run.Step == "implement" {
			// The server hands the job out at this moment. The session starts later, after the
			// runner has cloned and prepared.
			t.Logf("gap from the plan approval to the hand-out of the implement job: %s", run.StartedAt.Sub(approvedAt).Round(time.Millisecond))
		}
	}
	if got := strings.Join(kinds, ","); got != "plan,implement,review,learnings" {
		t.Fatalf("sessions = %s", got)
	}
	s.noAgentErrors()
}
