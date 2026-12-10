//go:build unix

package runner

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
)

// seedBranch builds a branch in a bare repository from commits made in a scratch clone. A
// commit is {name, email, date, message}, each on top of the one before and touching its own
// file. The commits are unsigned. It returns the commits of the branch, oldest first.
type seedCommit struct{ name, email, date, message string }

func seedBranch(t *testing.T, bare, branch string, commits []seedCommit) []string {
	t.Helper()
	work := t.TempDir()
	gitCmd(t, work, "clone", "--quiet", bare, "work")
	dir := filepath.Join(work, "work")
	gitCmd(t, dir, "checkout", "--quiet", "-b", branch, "origin/main")
	var shas []string
	for i, c := range commits {
		file := filepath.Join(dir, "f"+strings.ReplaceAll(branch, "/", "-")+string(rune('a'+i))+".txt")
		if err := os.WriteFile(file, []byte(c.message), 0o644); err != nil {
			t.Fatal(err)
		}
		gitCmd(t, dir, "add", ".")
		cmd := exec.Command("git", "commit", "--quiet", "-m", c.message)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME="+c.name, "GIT_AUTHOR_EMAIL="+c.email, "GIT_AUTHOR_DATE="+c.date,
			"GIT_COMMITTER_NAME=Old Committer", "GIT_COMMITTER_EMAIL=old@example.com", "GIT_COMMITTER_DATE="+c.date)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git commit: %v\n%s", err, out)
		}
		shas = append(shas, gitCmd(t, dir, "rev-parse", "HEAD"))
	}
	gitCmd(t, dir, "push", "--quiet", "origin", branch)
	return shas
}

func (e *env) resignJob(headSHA string) api.Job {
	j := e.job(stepResign)
	j.HeadSHA = headSHA
	j.Prompt = "Sign the commits of the branch again."
	return j
}

const signOffLine = "Signed-off-by: Owner Name <owner@example.com>"

var ownerCommits = []seedCommit{
	{"Owner Name", "owner@example.com", "1000000000 +0700", "feat: first change\n\nBody text.\n\n" + signOffLine},
	{"Owner Name", "owner@example.com", "1100000000 -0300", "fix: second change"},
}

func TestResignSignsTheBranchAgain(t *testing.T) {
	e := newEnv(t, "")
	base := e.remoteHead("main")
	old := seedBranch(t, e.remote, "argus/wi-1", ownerCommits)
	fin := e.runJob(e.resignJob(old[1]))
	if fin.Outcome != api.OutcomeSucceeded || fin.HeadSHA == "" || fin.HeadSHA == old[1] {
		t.Fatalf("finish = %+v", fin)
	}
	if got := e.remoteHead("argus/wi-1"); got != fin.HeadSHA {
		t.Fatalf("the remote head is %s, the job reported %s", got, fin.HeadSHA)
	}
	if !strings.Contains(fin.Result.Summary, "Signed 2 commits") {
		t.Fatalf("summary = %q", fin.Result.Summary)
	}
	now := strings.Fields(gitCmd(t, e.remote, "rev-list", "--reverse", base+".."+fin.HeadSHA))
	if len(now) != 2 {
		t.Fatalf("commits after = %v, want 2", now)
	}
	if parent := gitCmd(t, e.remote, "rev-parse", now[0]+"^"); parent != base {
		t.Fatalf("the first commit has the parent %s, want the merge base", parent)
	}
	wantMessages := []string{
		"feat: first change\n\nBody text.\n\n" + signOffLine + "\n",
		"fix: second change\n\n" + signOffLine + "\n",
	}
	for i, sha := range now {
		if a, b := gitCmd(t, e.remote, "rev-parse", sha+"^{tree}"), gitCmd(t, e.remote, "rev-parse", old[i]+"^{tree}"); a != b {
			t.Errorf("commit %d: tree %s, was %s", i, a, b)
		}
		author := func(rev string) string {
			return gitCmd(t, e.remote, "show", "-s", "--format=%an <%ae> %ad", "--date=raw", rev)
		}
		if author(sha) != author(old[i]) {
			t.Errorf("commit %d: author %q, was %q", i, author(sha), author(old[i]))
		}
		if c := gitCmd(t, e.remote, "show", "-s", "--format=%cn <%ce>", sha); c != "Owner Name <owner@example.com>" {
			t.Errorf("commit %d: committer %q", i, c)
		}
		if message := gitCmd(t, e.remote, "show", "-s", "--format=%B", sha) + "\n"; message != wantMessages[i] {
			t.Errorf("commit %d: message %q, want %q", i, message, wantMessages[i])
		}
		e.verifyCommit(sha)
	}
	e.checkClean()
}

func TestResignKeepsAMessageThatHasItsSignOff(t *testing.T) {
	e := newEnv(t, "")
	old := seedBranch(t, e.remote, "argus/wi-1", ownerCommits[:1])
	fin := e.runJob(e.resignJob(old[0]))
	if fin.Outcome != api.OutcomeSucceeded {
		t.Fatalf("finish = %+v", fin)
	}
	if got, want := gitCmd(t, e.remote, "show", "-s", "--format=%B", fin.HeadSHA), gitCmd(t, e.remote, "show", "-s", "--format=%B", old[0]); got != want {
		t.Fatalf("message = %q, was %q", got, want)
	}
}

// A branch that moved after the server read it is left as it is.
func TestResignLeavesAMovedBranchAlone(t *testing.T) {
	e := newEnv(t, "")
	old := seedBranch(t, e.remote, "argus/wi-1", ownerCommits)
	fin := e.runJob(e.resignJob(old[0]))
	if fin.Outcome != api.OutcomeFailed || !strings.Contains(fin.Error, "the branch moved") || !strings.Contains(fin.Error, "Nothing was changed") {
		t.Fatalf("finish = %+v", fin)
	}
	if got := e.remoteHead("argus/wi-1"); got != old[1] {
		t.Fatalf("the branch is at %s, want %s", got, old[1])
	}
	e.checkClean()
}

// The lease holds even when the branch moves after the runner read it: git refuses the push.
func TestResignPushIsGuardedByTheLease(t *testing.T) {
	e := newEnv(t, "")
	old := seedBranch(t, e.remote, "argus/wi-1", ownerCommits)
	cache := e.runner.cachePath("acme/widget")
	job := e.resignJob(old[1])
	if _, _, err := e.runner.fetchForResign(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	// Someone pushes after the fetch.
	moved := seedBranch(t, e.remote, "other", []seedCommit{{"Owner Name", "owner@example.com", "1200000000 +0000", "feat: elsewhere"}})[0]
	gitCmd(t, e.remote, "update-ref", "refs/heads/argus/wi-1", moved)
	_, err := e.runner.git(t.Context(), gitCall{dir: cache}, "push", "--porcelain",
		"--force-with-lease=refs/heads/argus/wi-1:"+old[1], "--", e.remote, old[0]+":refs/heads/argus/wi-1")
	if err == nil {
		t.Fatal("the push went through although the branch moved")
	}
	if got := e.remoteHead("argus/wi-1"); got != moved {
		t.Fatalf("the branch is at %s, want %s", got, moved)
	}
}

func TestResignRefusesWhatItCannotKeep(t *testing.T) {
	foreign := []seedCommit{ownerCommits[0], {"Someone Else", "else@example.com", "1100000000 +0000", "fix: other\n\n" + signOffLine}}
	cases := []struct {
		name    string
		commits []seedCommit
		merge   bool
		want    string
	}{
		{"another author", foreign, false, "not by the identity of the profile"},
		{"a merge commit", ownerCommits, true, "merge commits"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, "")
			old := seedBranch(t, e.remote, "argus/wi-1", c.commits)
			head := old[len(old)-1]
			if c.merge {
				// Another branch from main merged into the work branch.
				seedBranch(t, e.remote, "side", []seedCommit{{"Owner Name", "owner@example.com", "1200000000 +0000", "feat: side"}})
				work := filepath.Join(t.TempDir(), "w")
				gitCmd(t, filepath.Dir(work), "clone", "--quiet", e.remote, "w")
				gitCmd(t, work, "checkout", "--quiet", "argus/wi-1")
				gitCmd(t, work, "merge", "--quiet", "--no-ff", "-m", "chore: merge", "origin/side")
				gitCmd(t, work, "push", "--quiet", "origin", "argus/wi-1")
				head = e.remoteHead("argus/wi-1")
			}
			fin := e.runJob(e.resignJob(head))
			if fin.Outcome != api.OutcomeFailed || !strings.Contains(fin.Error, c.want) {
				t.Fatalf("finish = %+v", fin)
			}
			if got := e.remoteHead("argus/wi-1"); got != head {
				t.Fatalf("the branch moved to %s", got)
			}
			e.checkClean()
		})
	}
}

// The job never rewrites the default branch.
func TestResignNeverTouchesTheBaseBranch(t *testing.T) {
	e := newEnv(t, "")
	before := e.remoteHead("main")
	job := e.resignJob(before)
	job.Branch = "main"
	fin := e.runJob(job)
	if fin.Outcome != api.OutcomeFailed || !strings.Contains(fin.Error, "never rewritten") {
		t.Fatalf("finish = %+v", fin)
	}
	if e.remoteHead("main") != before {
		t.Fatal("the base branch moved")
	}
}

// The branch lives in the fork of the policy. The upstream repository is not touched.
func TestResignPushesToTheFork(t *testing.T) {
	e, fork := forkEnv(t, "")
	old := seedBranch(t, fork, "argus/wi-1", ownerCommits)
	job := e.resignJob(old[1])
	job.PushRepository = "me/widget"
	fin := e.runJob(job)
	if fin.Outcome != api.OutcomeSucceeded {
		t.Fatalf("finish = %+v", fin)
	}
	if got := gitCmd(t, fork, "rev-parse", "refs/heads/argus/wi-1"); got != fin.HeadSHA {
		t.Fatalf("the fork is at %s, the job reported %s", got, fin.HeadSHA)
	}
	if e.remoteHas("argus/wi-1") {
		t.Fatal("the upstream repository got the branch")
	}
}

func TestResignWithoutADeviceKeyFailsBeforeAnyChange(t *testing.T) {
	e := newEnv(t, "")
	old := seedBranch(t, e.remote, "argus/wi-1", ownerCommits)
	job := e.resignJob(old[1])
	job.SigningKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	fin := e.runJob(job)
	if fin.Outcome != api.OutcomeFailed || !strings.Contains(fin.Error, "does not offer the signing key") {
		t.Fatalf("finish = %+v", fin)
	}
	if e.remoteHead("argus/wi-1") != old[1] {
		t.Fatal("the branch moved")
	}
}

func TestWithSignOff(t *testing.T) {
	id := testIdentity
	cases := map[string]string{
		"feat: x":                   "feat: x\n\n" + signOffLine + "\n",
		"feat: x\n":                 "feat: x\n\n" + signOffLine + "\n",
		"feat: x\n\nBody.":          "feat: x\n\nBody.\n\n" + signOffLine + "\n",
		"feat: x\n\nRefs: #1":       "feat: x\n\nRefs: #1\n" + signOffLine + "\n",
		"feat: x\n\n" + signOffLine: "feat: x\n\n" + signOffLine + "\n",
		"feat: x\n\nCo-authored-by: A <a@b.c>\n\n": "feat: x\n\nCo-authored-by: A <a@b.c>\n" + signOffLine + "\n",
	}
	for in, want := range cases {
		if got := withSignOff(in, id); got != want {
			t.Errorf("withSignOff(%q) = %q, want %q", in, got, want)
		}
	}
}
