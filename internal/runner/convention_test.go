package runner

import (
	"context"
	"path/filepath"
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

// A branch that someone else makes while the session runs is never pushed onto, whatever its
// commit: an ancestor of the commit of the session would take a plain fast forward push.
func TestBranchMadeDuringTheSessionIsNotPushedOnto(t *testing.T) {
	for _, race := range []string{"ancestor", "unrelated"} {
		t.Run(race, func(t *testing.T) {
			e := newEnv(t, "race")
			t.Setenv("FAKE_REMOTE", e.remote)
			t.Setenv("FAKE_RACE", race)
			t.Setenv("FAKE_RACE_BRANCH", "feat/raced")
			job := e.job(stepImplement)
			job.Branch, job.CreateBranch = "feat/raced", true
			fin := e.runJob(job)
			if fin.Outcome != api.OutcomeFailed || !strings.Contains(fin.Error, api.BranchExistsMarker) || fin.BranchCreated || fin.HeadSHA != "" {
				t.Fatalf("finish = %+v", fin)
			}
			theirs := e.remoteHead("feat/raced")
			if race == "ancestor" && theirs != e.remoteHead("main") {
				t.Fatalf("the branch of someone else moved to %s", theirs)
			}
			if parent := gitCmd(t, e.remote, "log", "-1", "--format=%s", theirs); race == "unrelated" && parent != "feat: other" {
				t.Fatalf("the branch of someone else is now %q", parent)
			}
			e.checkClean()
		})
	}
}

// Without create_branch the push expects the head the server stored. A push of someone else
// onto the branch in between fails it.
func TestPushOntoABranchMovedByAnotherFails(t *testing.T) {
	e := newEnv(t, "race")
	t.Setenv("FAKE_REMOTE", e.remote)
	t.Setenv("FAKE_RACE", "unrelated")
	t.Setenv("FAKE_RACE_BRANCH", "feat/moved")
	// The branch exists at the head the server stored.
	gitCmd(t, e.remote, "branch", "feat/moved", "main")
	job := e.job(stepRework)
	job.Branch, job.HeadSHA = "feat/moved", e.remoteHead("main")
	fin := e.runJob(job)
	if fin.Outcome != api.OutcomeFailed || !strings.Contains(fin.Error, "push failed") || fin.BranchCreated {
		t.Fatalf("finish = %+v", fin)
	}
	if got := gitCmd(t, e.remote, "log", "-1", "--format=%s", "refs/heads/feat/moved"); got != "feat: other" {
		t.Fatalf("the branch of someone else is now %q", got)
	}
}

// The push itself, against a real bare remote: create only when the ref is absent, update only
// from the expected head.
func TestPushLease(t *testing.T) {
	e := newEnv(t, "commit")
	first := e.job(stepImplement)
	first.Branch, first.CreateBranch = "feat/first", true
	fin := e.runJob(first)
	if fin.Outcome != api.OutcomeSucceeded || !fin.BranchCreated {
		t.Fatalf("finish = %+v", fin)
	}
	head := fin.HeadSHA
	base := e.remoteHead("main")
	cache := e.runner.cachePath("acme/widget")
	remote, err := e.runner.remote(first)
	if err != nil {
		t.Fatal(err)
	}
	// An unrelated commit, made in the cache.
	unrelated := gitCmd(t, cache, "commit-tree", "-m", "feat: other", gitCmd(t, cache, "hash-object", "-t", "tree", "/dev/null"))
	push := func(branch, sha string, create bool, expect string) (bool, error) {
		job := first
		job.Branch, job.CreateBranch, job.HeadSHA = branch, create, expect
		return e.runner.push(context.Background(), job, cache, remote, "token", sha)
	}
	reset := func(branch, sha string) {
		if sha == "" {
			gitCmd(t, e.remote, "update-ref", "-d", "refs/heads/"+branch)
			return
		}
		gitCmd(t, e.remote, "fetch", "-q", cache, sha)
		gitCmd(t, e.remote, "update-ref", "refs/heads/"+branch, sha)
	}

	for _, tc := range []struct {
		name     string
		existing string // the commit of the branch at the remote, empty when absent
		want     bool
	}{
		{"absent", "", true},
		{"at the same commit", head, false},
		{"at an ancestor", base, false},
		{"at an unrelated commit", unrelated, false},
	} {
		reset("feat/probe", tc.existing)
		created, err := push("feat/probe", head, true, "")
		if (err == nil) != tc.want || created != tc.want {
			t.Errorf("create, branch %s: created = %v, err = %v", tc.name, created, err)
		}
		if err != nil && !strings.Contains(err.Error(), api.BranchExistsMarker) {
			t.Errorf("create, branch %s: error %q lacks the marker", tc.name, err)
		}
		if !tc.want && tc.existing != "" {
			if got := e.remoteHead("feat/probe"); got != tc.existing {
				t.Errorf("create, branch %s: the branch moved to %s", tc.name, got)
			}
		}
	}

	// An update from the stored head goes through. From a head that is not the one at the
	// remote, or onto a branch that is gone, it is refused.
	reset("feat/update", base)
	if created, err := push("feat/update", head, false, base); err != nil || created {
		t.Errorf("update from the stored head: created = %v, err = %v", created, err)
	}
	reset("feat/update", unrelated)
	if _, err := push("feat/update", head, false, base); err == nil {
		t.Error("update onto a branch that someone else moved was accepted")
	}
	reset("feat/update", "")
	if _, err := push("feat/update", head, false, base); err == nil {
		t.Error("update onto a branch that is gone was accepted")
	}
}

// A branch that appears between the check of the tip and the push is refused by the remote, also
// when it sits at an ancestor of the commit to push. A plain push would fast forward it.
func TestPushRefusesABranchThatAppearsAfterTheCheck(t *testing.T) {
	e := newEnv(t, "commit")
	first := e.job(stepImplement)
	first.Branch, first.CreateBranch = "feat/first", true
	fin := e.runJob(first)
	if fin.Outcome != api.OutcomeSucceeded || !fin.BranchCreated {
		t.Fatalf("finish = %+v", fin)
	}
	head := fin.HeadSHA
	base := e.remoteHead("main")
	cache := e.runner.cachePath("acme/widget")
	remote, err := e.runner.remote(first)
	if err != nil {
		t.Fatal(err)
	}
	// A git that makes the branch at the base commit right after the runner listed the remote.
	wrap := filepath.Join(t.TempDir(), "racegit")
	writeScript(t, wrap, "#!/bin/sh\n"+
		"case \" $* \" in *\" ls-remote \"*)\n"+
		"  out=$(git \"$@\"); rc=$?\n"+
		"  git --git-dir='"+e.remote+"' update-ref refs/heads/feat/late '"+base+"'\n"+
		"  printf '%s\\n' \"$out\"; exit $rc ;;\n"+
		"esac\n"+
		"exec git \"$@\"\n")
	e.runner.opts.GitPath = wrap
	job := first
	job.Branch, job.CreateBranch, job.HeadSHA = "feat/late", true, ""
	created, err := e.runner.push(context.Background(), job, cache, remote, "token", head)
	if err == nil || created || !strings.Contains(err.Error(), api.BranchExistsMarker) {
		t.Fatalf("push: created = %v, err = %v", created, err)
	}
	if got := e.remoteHead("feat/late"); got != base {
		t.Fatalf("the branch that appeared moved from %s to %s", base, got)
	}
}

// A normal push never rewrites the history of a branch, whatever the checks before it decided.
// The remote holds the head the server expects, and the commit to push does not descend from it.
func TestPushNeverRewritesTheHistoryOfABranch(t *testing.T) {
	e := newEnv(t, "commit")
	first := e.job(stepImplement)
	first.Branch, first.CreateBranch = "feat/history", true
	fin := e.runJob(first)
	if fin.Outcome != api.OutcomeSucceeded {
		t.Fatalf("finish = %+v", fin)
	}
	head := fin.HeadSHA
	cache := e.runner.cachePath("acme/widget")
	remote, err := e.runner.remote(first)
	if err != nil {
		t.Fatal(err)
	}
	unrelated := gitCmd(t, cache, "commit-tree", "-m", "feat: other", gitCmd(t, cache, "hash-object", "-t", "tree", "/dev/null"))
	job := first
	job.CreateBranch, job.HeadSHA = false, head
	if _, err := e.runner.push(context.Background(), job, cache, remote, "token", unrelated); err == nil || !strings.Contains(err.Error(), "push failed") {
		t.Fatalf("a push that rewrites the branch: err = %v", err)
	}
	if got := e.remoteHead("feat/history"); got != head {
		t.Fatalf("the branch was rewritten to %s", got)
	}
	// Without a stored head the push is plain as well.
	job.HeadSHA = ""
	if _, err := e.runner.push(context.Background(), job, cache, remote, "token", unrelated); err == nil {
		t.Fatal("a push without a stored head rewrote the branch")
	}
	if got := e.remoteHead("feat/history"); got != head {
		t.Fatalf("the branch was rewritten to %s", got)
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
