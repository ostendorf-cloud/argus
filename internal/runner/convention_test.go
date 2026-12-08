package runner

import (
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
)

// A commit whose subject is no Conventional Commit stops the run before anything is pushed:
// the history of a pushed branch cannot be rewritten, so the runner never pushes it.
func TestSubjectThatIsNoConventionalCommitIsNotPushed(t *testing.T) {
	e := newEnv(t, "bad-subject")
	job := e.job(stepImplement)
	job.Branch, job.CreateBranch = "feat/subject-check", true
	fin := e.runJob(job)
	if fin.Outcome != api.OutcomeFailed || !strings.Contains(fin.Error, "no Conventional Commit") ||
		!strings.Contains(fin.Error, "Nothing is pushed") || fin.BranchCreated || fin.HeadSHA != "" {
		t.Fatalf("finish = %+v", fin)
	}
	if e.remoteHas("feat/subject-check") {
		t.Fatal("the branch was pushed")
	}
	if s := e.server.snapshot(); s.tokenRequests != 0 {
		t.Fatal("a push token was requested")
	}
	e.checkClean()
}

// A push that creates the branch is reported as such, a push to a branch of an earlier run is not.
func TestPushThatCreatesTheBranchIsReported(t *testing.T) {
	e := newEnv(t, "commit")
	job := e.job(stepImplement)
	job.Branch, job.CreateBranch, job.CommitType = "feat/new-branch", true, "feat"
	fin := e.runJob(job)
	if fin.Outcome != api.OutcomeSucceeded || !fin.BranchCreated || fin.HeadSHA != e.remoteHead("feat/new-branch") {
		t.Fatalf("finish = %+v", fin)
	}

	// The same branch again, as a rework does: the branch exists and was created by a run.
	again := e.job(stepRework)
	again.RunID, again.Branch, again.CreateBranch = "run-again", "feat/new-branch", false
	fin = e.runJob(again)
	if fin.Outcome != api.OutcomeSucceeded || fin.BranchCreated {
		t.Fatalf("second finish = %+v", fin)
	}
}

// A branch that exists at the remote is never adopted when the server expects to create it.
func TestExistingBranchIsNeverAdopted(t *testing.T) {
	e := newEnv(t, "commit")
	gitCmd(t, e.remote, "branch", "feat/taken", "main")
	taken := e.remoteHead("feat/taken")
	job := e.job(stepImplement)
	job.Branch, job.CreateBranch = "feat/taken", true
	fin := e.runJob(job)
	if fin.Outcome != api.OutcomeFailed || !strings.Contains(fin.Error, `branch "feat/taken" exists on the remote`) || fin.BranchCreated {
		t.Fatalf("finish = %+v", fin)
	}
	if head := e.remoteHead("feat/taken"); head != taken {
		t.Fatalf("the branch of someone else moved from %s to %s", taken, head)
	}
	if s := e.server.snapshot(); s.tokenRequests != 0 {
		t.Fatal("a push token was requested")
	}
	e.checkClean()
}
