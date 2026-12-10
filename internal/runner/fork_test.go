package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
)

// forkEnv is an environment where the repository acme/widget has a fork me/widget. The fork
// starts as a copy of the repository.
func forkEnv(t *testing.T, mode string) (*env, string) {
	t.Helper()
	e := newEnv(t, mode)
	fork := filepath.Join(filepath.Dir(filepath.Dir(e.remote)), "me", "widget.git")
	if err := os.MkdirAll(filepath.Dir(fork), 0o755); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, filepath.Dir(fork), "init", "--quiet", "--bare", "--initial-branch=main", fork)
	gitCmd(t, e.remote, "push", "--quiet", fork, "main")
	return e, fork
}

func (e *env) forkJob(step string) api.Job {
	j := e.job(step)
	j.PushRepository = "me/widget"
	return j
}

func TestTheBranchGoesToTheForkAndNeverToTheRepository(t *testing.T) {
	e, fork := forkEnv(t, "commit")
	upstream := gitCmd(t, e.remote, "for-each-ref", "--format=%(refname) %(objectname)")
	job := e.forkJob(stepImplement)
	job.CreateBranch = true
	fin := e.runJob(job)
	if fin.Outcome != api.OutcomeSucceeded || fin.Error != "" || !fin.BranchCreated {
		t.Fatalf("finish = %+v", fin)
	}
	if head := gitCmd(t, fork, "rev-parse", "refs/heads/argus/wi-1"); head != fin.HeadSHA {
		t.Fatalf("fork head = %q, want %q", head, fin.HeadSHA)
	}
	if got := gitCmd(t, e.remote, "for-each-ref", "--format=%(refname) %(objectname)"); got != upstream || e.remoteHas("argus/wi-1") {
		t.Fatalf("the repository changed:\n%s\nwas:\n%s", got, upstream)
	}
	e.checkClean()
}

func TestReworkContinuesTheBranchOfTheFork(t *testing.T) {
	e, fork := forkEnv(t, "commit")
	first := e.forkJob(stepImplement)
	first.CreateBranch = true
	one := e.runJob(first)
	second := e.forkJob(stepRework)
	second.RunID = "run-rework"
	second.HeadSHA = one.HeadSHA
	two := e.runJob(second)
	if two.Outcome != api.OutcomeSucceeded {
		t.Fatalf("finish = %+v", two)
	}
	if parent := gitCmd(t, fork, "rev-parse", two.HeadSHA+"^"); parent != one.HeadSHA {
		t.Fatalf("rework did not continue the branch of the fork: parent %s, want %s", parent, one.HeadSHA)
	}
	if e.remoteHas("argus/wi-1") {
		t.Fatal("the branch reached the repository")
	}
}

func TestAReviewFindsTheCommitThatLivesOnlyInTheFork(t *testing.T) {
	e, _ := forkEnv(t, "approve")
	// The commit of the branch is in the fork and not in the repository.
	seed := filepath.Join(filepath.Dir(e.state), "seed")
	gitCmd(t, seed, "-c", "user.name=Seed", "-c", "user.email=seed@example.com", "commit", "--quiet", "--allow-empty", "-m", "feat: only in the fork")
	forkRepo := filepath.Join(filepath.Dir(filepath.Dir(e.remote)), "me", "widget.git")
	gitCmd(t, seed, "push", "--quiet", forkRepo, "main:refs/heads/feat/x")
	job := e.forkJob(stepReview)
	job.HeadSHA = gitCmd(t, seed, "rev-parse", "HEAD")
	fin := e.runJob(job)
	if fin.Outcome != api.OutcomeSucceeded || fin.HeadSHA != job.HeadSHA {
		t.Fatalf("finish = %+v", fin)
	}
	if e.remoteHas("feat/x") {
		t.Fatal("the branch reached the repository")
	}
}

func TestACreatePushIsRefusedWhenTheBranchExistsInTheFork(t *testing.T) {
	e, _ := forkEnv(t, "commit")
	first := e.forkJob(stepImplement)
	first.CreateBranch = true
	e.runJob(first)
	again := e.forkJob(stepImplement)
	again.RunID = "run-again"
	again.CreateBranch = true
	fin := e.runJob(again)
	if fin.Outcome != api.OutcomeFailed || !strings.Contains(fin.Error, api.BranchExistsMarker) {
		t.Fatalf("finish = %+v", fin)
	}
}

func TestTheRunnerRefusesAPushTargetThatIsNotAStrictForkName(t *testing.T) {
	e := newEnv(t, "commit")
	for name, mutate := range map[string]func(*api.Job){
		"one part":          func(j *api.Job) { j.PushRepository = "widget" },
		"three parts":       func(j *api.Job) { j.PushRepository = "me/widget/x" },
		"dot segment":       func(j *api.Job) { j.PushRepository = "me/.." },
		"traversal":         func(j *api.Job) { j.PushRepository = "../evil/widget" },
		"option":            func(j *api.Job) { j.PushRepository = "--upload-pack=x/widget" },
		"space":             func(j *api.Job) { j.PushRepository = "me/wid get" },
		"url":               func(j *api.Job) { j.PushRepository = "https://evil.example/me/widget" },
		"the repository":    func(j *api.Job) { j.PushRepository = "acme/widget" },
		"the repository up": func(j *api.Job) { j.PushRepository = "ACME/Widget" },
		"a plan":            func(j *api.Job) { j.Step = stepPlan; j.Branch = ""; j.PushRepository = "me/widget" },
	} {
		t.Run(name, func(t *testing.T) {
			job := e.job(stepImplement)
			job.RunID = "run-invalid"
			mutate(&job)
			if err := validateJob(job); err == nil {
				t.Fatal("job accepted")
			}
			if _, err := e.runner.pushRemote(job); err == nil && job.PushRepository != "" && job.Step != stepPlan {
				// pushRemote needs the same strict name, whatever validateJob did.
				if strings.EqualFold(job.PushRepository, job.Repository) || !validRepoShape(job.PushRepository) {
					t.Fatalf("pushRemote accepted %q", job.PushRepository)
				}
			}
		})
	}
	// An invalid job is reported and touches nothing.
	job := e.job(stepImplement)
	job.PushRepository = "https://evil.example/me/widget"
	if fin := e.runJob(job); fin.Outcome != api.OutcomeFailed || !strings.Contains(fin.Error, "invalid push repository") {
		t.Fatalf("finish = %+v", fin)
	}
}

// validRepoShape is the shape a fork name must have: two parts of the strict name pattern.
func validRepoShape(name string) bool {
	owner, repo, ok := strings.Cut(name, "/")
	return ok && nameRE.MatchString(owner) && nameRE.MatchString(repo) && !strings.Contains(repo, "..")
}

func TestTheForkUrlNamesGitHubAndNothingElse(t *testing.T) {
	e := newEnv(t, "commit")
	e.runner.opts.CloneBase = ""
	job := e.forkJob(stepImplement)
	got, err := e.runner.pushRemote(job)
	if err != nil || got != "https://github.com/me/widget.git" {
		t.Fatalf("push remote = %q, %v", got, err)
	}
	// Without a fork the push goes to the repository, which must be the one of the clone URL.
	plain := e.job(stepImplement)
	got, err = e.runner.pushRemote(plain)
	if err != nil || got != "https://github.com/acme/widget.git" {
		t.Fatalf("push remote = %q, %v", got, err)
	}
	plain.CloneURL = "https://evil.example/acme/widget.git"
	if _, err := e.runner.pushRemote(plain); err == nil {
		t.Fatal("a clone URL on another host was accepted")
	}
}
