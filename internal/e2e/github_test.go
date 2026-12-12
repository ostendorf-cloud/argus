//go:build unix

package e2e

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/github"
)

const (
	targetRepo = "acme/app"
	configRepo = "acme/config"
	libRepo    = "acme/lib"
)

// gitEnv keeps every git call of the test away from the configuration of the machine.
func gitEnv() []string {
	return append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=Github", "GIT_AUTHOR_EMAIL=noreply@example.com",
		"GIT_COMMITTER_NAME=Github", "GIT_COMMITTER_EMAIL=noreply@example.com")
}

// runGit runs git in dir and returns its trimmed output.
func runGit(dir string, args ...string) (string, error) {
	return runGitWith(dir, nil, args...)
}

// runGitWith is runGit with more variables, which win over the ones of gitEnv.
func runGitWith(dir string, env []string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(gitEnv(), env...)
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		return text, fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, text)
	}
	return text, nil
}

// fakeGitHub plays GitHub. The pull requests, the heads and the commits come from the bare
// repository of the target, so the fake and the runner always agree about the branches. The
// configuration repository lives in memory, because no runner clones it.
type fakeGitHub struct {
	t    *testing.T
	root string
	// bare is the bare repository that plays acme/app, libBare the one of acme/lib.
	bare    string
	libBare string

	mu   sync.Mutex
	prs  map[int]*github.PR
	body map[int]string
	// opened and merged record what the server did, in order.
	opened []openedPR
	merged []mergedPR
	// signers are the public keys the account registered as signing keys.
	signers []string
	// ci overrides the CI result of a commit.
	ci map[string]github.CIResult
	// configFiles are the files of the configuration repository by commit, configHead its head.
	configFiles map[string]map[string]string
	configHead  string
	// signersFile is rewritten when a key is registered.
	signersFile string
	// forks are the bare repositories of the forks, by "owner/name". Each is a clone of the target.
	forks map[string]string
	// configBare is the bare repository of the configuration repository, empty while the
	// configuration repository lives in memory. configWork is the work tree its commits are made in.
	configBare string
	configWork string
	// prRepo is the repository of each pull request.
	prRepo map[int]string
	// ciCalls and readyCalls count what the server asked for.
	ciCalls, readyCalls int
	// repoMu guards forks, configBare, configWork and libBare, which the test sets while the
	// server reads them.
	repoMu sync.RWMutex
}

// fakeSHA is a commit id for a number, for the configuration repository.
func fakeSHA(n int) string { return fmt.Sprintf("%040x", n) }

type openedPR struct {
	Number      int
	Head, Base  string
	Title, Body string
}

type mergedPR struct {
	Number         int
	SHA            string
	Title, Message string
	Result         string
}

func newFakeGitHub(t *testing.T, root string) *fakeGitHub {
	t.Helper()
	f := &fakeGitHub{t: t, root: root, prs: map[int]*github.PR{}, body: map[int]string{}, ci: map[string]github.CIResult{},
		configFiles: map[string]map[string]string{}, signersFile: filepath.Join(root, "allowed_signers"),
		forks: map[string]string{}, prRepo: map[int]string{}}
	f.bare = filepath.Join(root, "github", "acme", "app.git")
	if err := os.MkdirAll(filepath.Dir(f.bare), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(root, "init", "--quiet", "--bare", "--initial-branch=main", f.bare); err != nil {
		t.Fatal(err)
	}
	f.writeSigners()
	return f
}

// seed pushes one commit with the files to main of the target.
func (f *fakeGitHub) seed(files map[string]string) {
	f.t.Helper()
	dir := filepath.Join(f.root, "seed")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		f.t.Fatal(err)
	}
	must := func(_ string, err error) {
		f.t.Helper()
		if err != nil {
			f.t.Fatal(err)
		}
	}
	must(runGit(dir, "init", "--quiet", "--initial-branch=main"))
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			f.t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			f.t.Fatal(err)
		}
	}
	must(runGit(dir, "add", "-A"))
	must(runGit(dir, "-c", "user.name=Seed", "-c", "user.email=seed@example.com", "commit", "--quiet", "-m", "chore: seed"))
	must(runGit(dir, "push", "--quiet", f.bare, "main"))
}

func (f *fakeGitHub) head(branch string) (string, error) { return headIn(f.bare, branch) }

func headIn(bare, branch string) (string, error) {
	out, err := runGit(bare, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	if err != nil {
		return "", github.ErrNotFound
	}
	return out, nil
}

// bareFor returns the bare repository of a repository of the fake: the target, the reference
// repository, the configuration repository once it is a real one, and the forks.
func (f *fakeGitHub) bareFor(repo string) (string, bool) {
	f.repoMu.RLock()
	defer f.repoMu.RUnlock()
	if bare, ok := f.forks[repo]; ok {
		return bare, true
	}
	switch repo {
	case targetRepo:
		return f.bare, true
	case libRepo:
		return f.libBare, f.libBare != ""
	case configRepo:
		return f.configBare, f.configBare != ""
	}
	return "", false
}

// bareOfPR is the bare repository a pull request lives in.
func (f *fakeGitHub) bareOfPR(number int) string {
	if bare, ok := f.bareFor(f.prRepo[number]); ok {
		return bare
	}
	return f.bare
}

// side resolves one side of a comparison, "branch" or "owner:branch", to the bare repository
// that holds it and the branch. A fork is found by its owner.
func (f *fakeGitHub) side(repo, spec string) (bare, branch string) {
	owner, name, ok := strings.Cut(spec, ":")
	if !ok {
		bare, _ = f.bareFor(repo)
		return bare, spec
	}
	f.repoMu.RLock()
	defer f.repoMu.RUnlock()
	for fork, b := range f.forks {
		if strings.EqualFold(strings.SplitN(fork, "/", 2)[0], owner) {
			return b, name
		}
	}
	// The owner of the repository itself.
	b, _ := f.bareForLocked(repo)
	return b, name
}

func (f *fakeGitHub) bareForLocked(repo string) (string, bool) {
	switch repo {
	case targetRepo:
		return f.bare, true
	case libRepo:
		return f.libBare, f.libBare != ""
	case configRepo:
		return f.configBare, f.configBare != ""
	}
	return "", false
}

// addFork makes the fork "owner/name" of the target: a bare clone at the place the runner
// reaches it through its clone base.
func (f *fakeGitHub) addFork(name string) {
	f.t.Helper()
	bare := filepath.Join(f.root, "github", filepath.FromSlash(name)+".git")
	if err := os.MkdirAll(filepath.Dir(bare), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if out, err := runGit(f.root, "clone", "--quiet", "--bare", f.bare, bare); err != nil {
		f.t.Fatalf("%v: %s", err, out)
	}
	f.repoMu.Lock()
	f.forks[name] = bare
	f.repoMu.Unlock()
}

// refs lists the refs of a bare repository with their commits, one line each.
func refs(t *testing.T, bare string) string {
	t.Helper()
	out, err := runGit(bare, "for-each-ref", "--format=%(refname) %(objectname)")
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// addConfig makes acme/config a real repository with the files on main, so that work items of
// the configuration repository run through a runner like any other. It returns the commit.
func (f *fakeGitHub) addConfig(files map[string]string) string {
	f.t.Helper()
	bare := filepath.Join(f.root, "github", "acme", "config.git")
	if err := os.MkdirAll(filepath.Dir(bare), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if _, err := runGit(f.root, "init", "--quiet", "--bare", "--initial-branch=main", bare); err != nil {
		f.t.Fatal(err)
	}
	work := filepath.Join(f.root, "seed-config")
	if err := os.MkdirAll(work, 0o755); err != nil {
		f.t.Fatal(err)
	}
	if _, err := runGit(work, "init", "--quiet", "--initial-branch=main"); err != nil {
		f.t.Fatal(err)
	}
	f.repoMu.Lock()
	f.configBare, f.configWork = bare, work
	f.repoMu.Unlock()
	return f.commitConfig(files)
}

// commitConfig makes a commit on main of the configuration repository that holds exactly these
// files, as an owner would push a change by hand.
func (f *fakeGitHub) commitConfig(files map[string]string) string {
	f.t.Helper()
	f.repoMu.RLock()
	bare, work := f.configBare, f.configWork
	f.repoMu.RUnlock()
	if _, err := runGit(work, "fetch", "--quiet", bare, "main"); err == nil {
		if _, err := runGit(work, "reset", "--quiet", "--hard", "FETCH_HEAD"); err != nil {
			f.t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(work)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != ".git" {
			if err := os.RemoveAll(filepath.Join(work, e.Name())); err != nil {
				f.t.Fatal(err)
			}
		}
	}
	for name, content := range files {
		path := filepath.Join(work, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			f.t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			f.t.Fatal(err)
		}
	}
	for _, a := range [][]string{{"add", "-A"}, {"-c", "user.name=Seed", "-c", "user.email=seed@example.com", "commit", "--quiet", "--allow-empty", "-m", "chore: config"}, {"push", "--quiet", bare, "main"}} {
		if _, err := runGit(work, a...); err != nil {
			f.t.Fatal(err)
		}
	}
	out, err := runGit(work, "rev-parse", "HEAD")
	if err != nil {
		f.t.Fatal(err)
	}
	return out
}

// setPRMerged marks a pull request as merged by somebody else. The branch stays as it is.
func (f *fakeGitHub) setPRMerged(number int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prs[number].Merged, f.prs[number].State = true, "closed"
}

// registerKey adds a public key to the signing keys of the account.
func (f *fakeGitHub) registerKey(pub string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.signers = append(f.signers, strings.Join(strings.Fields(pub)[:2], " "))
	f.writeSigners()
}

func (f *fakeGitHub) writeSigners() {
	var b strings.Builder
	for _, k := range f.signers {
		b.WriteString("* namespaces=\"git\" " + k + "\n")
	}
	if err := os.WriteFile(f.signersFile, []byte(b.String()), 0o644); err != nil {
		f.t.Error(err)
	}
}

func (f *fakeGitHub) setConfig(head string, files map[string]string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.configHead = head
	f.configFiles[head] = files
}

// openedList and mergedList copy what the server did, in order.
func (f *fakeGitHub) openedList() []openedPR {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]openedPR(nil), f.opened...)
}

func (f *fakeGitHub) mergedList() []mergedPR {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]mergedPR(nil), f.merged...)
}

func (f *fakeGitHub) pr(number int) github.PR {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.refresh(number)
}

// refresh returns the pull request with the head the bare repository has now. The caller
// holds the lock.
func (f *fakeGitHub) refresh(number int) github.PR {
	pr := f.prs[number]
	if pr == nil {
		return github.PR{}
	}
	if head, err := headIn(f.bareOfPR(number), pr.Head); err == nil {
		pr.HeadSHA = head
	}
	return *pr
}

func (f *fakeGitHub) RepoToken(_ context.Context, _ string, write bool) (github.Token, error) {
	value := "git-token-read"
	if write {
		value = "git-token-write"
	}
	return github.Token{Value: value, ExpiresAt: time.Now().Add(time.Hour)}, nil
}

func (f *fakeGitHub) FindPR(_ context.Context, repo, branch string) (github.PR, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for n, pr := range f.prs {
		if f.prRepo[n] == repo && pr.Head == branch && pr.State == "open" {
			return f.refresh(n), true, nil
		}
	}
	return github.PR{}, false, nil
}

func (f *fakeGitHub) FindForkPR(context.Context, string, string, string) (github.PR, bool, error) {
	return github.PR{}, false, nil
}

func (f *fakeGitHub) CreateDraftPR(_ context.Context, repo, head, base, title, body string) (github.PR, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	bare, _ := f.bareFor(repo)
	sha, err := headIn(bare, head)
	if err != nil {
		return github.PR{}, fmt.Errorf("the head branch %s does not exist: %w", head, err)
	}
	n := len(f.prs) + 1
	f.prRepo[n] = repo
	f.prs[n] = &github.PR{Number: n, Title: title, Head: head, HeadRepo: repo, Base: base, HeadSHA: sha, Draft: true, State: "open"}
	f.body[n] = body
	f.opened = append(f.opened, openedPR{Number: n, Head: head, Base: base, Title: title, Body: body})
	return f.refresh(n), nil
}

// compare resolves the two sides of a comparison to one bare repository. A comparison across a
// fork reads the fork, which holds the default branch of the target as well as its own branches.
func (f *fakeGitHub) compare(repo, base, head string) (bare, b, h string) {
	hb, hbranch := f.side(repo, head)
	_, bbranch := f.side(repo, base)
	return hb, bbranch, hbranch
}

func (f *fakeGitHub) CompareDiff(_ context.Context, repo, base, head string) (string, error) {
	bare, b, h := f.compare(repo, base, head)
	return f.diffIn(bare, b, h)
}

func (f *fakeGitHub) CompareCommits(_ context.Context, repo, base, head string) ([]github.Commit, error) {
	bare, b, h := f.compare(repo, base, head)
	return f.commitsIn(bare, b, h)
}

func (f *fakeGitHub) CompareStatus(context.Context, string, string, string) (string, error) {
	return "ahead", nil
}

func (f *fakeGitHub) HasMergedPR(_ context.Context, repo, _, branch string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for n, pr := range f.prs {
		if f.prRepo[n] == repo && pr.Head == branch && pr.Merged {
			return true, nil
		}
	}
	return false, nil
}

func (f *fakeGitHub) GetPR(_ context.Context, _ string, number int) (github.PR, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.prs[number] == nil {
		return github.PR{}, github.ErrNotFound
	}
	return f.refresh(number), nil
}

func (f *fakeGitHub) diffIn(bare, base, head string) (string, error) {
	return runGit(bare, "diff", "--no-color", "--no-ext-diff", base+"..."+head)
}

func (f *fakeGitHub) Diff(_ context.Context, _ string, number int) (string, error) {
	pr := f.pr(number)
	return f.diffIn(f.bareOfPR(number), pr.Base, pr.Head)
}

func (f *fakeGitHub) CI(_ context.Context, repo, sha string) (github.CIResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ciCalls++
	if r, ok := f.ci[sha]; ok {
		return r, nil
	}
	bare, ok := f.bareFor(repo)
	if !ok {
		bare = f.bare
	}
	if _, err := runGit(bare, "cat-file", "-e", sha+"^{commit}"); err != nil {
		return github.CIResult{State: github.CINone}, nil
	}
	return github.CIResult{State: github.CIGreen}, nil
}

func (f *fakeGitHub) RerunFailed(context.Context, string, string) error { return nil }

func (f *fakeGitHub) MarkReady(_ context.Context, _ string, number int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prs[number].Draft = false
	f.readyCalls++
	return nil
}

// counts returns how often the server asked for CI and marked a pull request ready.
func (f *fakeGitHub) counts() (ci, ready int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ciCalls, f.readyCalls
}

// commits lists the commits of base..head in order, with the verdict git gives for the signature.
func (f *fakeGitHub) commits(base, head string) ([]github.Commit, error) {
	return f.commitsIn(f.bare, base, head)
}

func (f *fakeGitHub) commitsIn(bare, base, head string) ([]github.Commit, error) {
	list, err := runGit(bare, "rev-list", "--reverse", base+".."+head)
	if err != nil {
		return nil, err
	}
	var out []github.Commit
	for _, sha := range strings.Fields(list) {
		format := "%an%x1f%ae%x1f%cn%x1f%ce%x1f%P%x1f%B"
		raw, err := runGit(bare, "show", "-s", "--format="+format, sha)
		if err != nil {
			return nil, err
		}
		parts := strings.SplitN(raw, "\x1f", 6)
		if len(parts) != 6 {
			return nil, fmt.Errorf("unexpected commit format for %s", sha)
		}
		c := github.Commit{SHA: sha, AuthorName: parts[0], AuthorEmail: parts[1], CommitterName: parts[2], CommitterEmail: parts[3],
			Parents: len(strings.Fields(parts[4])), Message: strings.TrimSpace(parts[5])}
		c.Verified, c.Reason = f.verify(bare, sha)
		out = append(out, c)
	}
	return out, nil
}

// verify says what GitHub would say about the signature of a commit: valid for a signature by a
// registered key, unsigned without one, unknown_key for a signature by another key.
func (f *fakeGitHub) verify(bare, sha string) (bool, string) {
	if raw, err := runGit(bare, "cat-file", "commit", sha); err != nil || !strings.Contains(raw, "\ngpgsig ") {
		return false, "unsigned"
	}
	f.mu.Lock()
	file := f.signersFile
	f.mu.Unlock()
	if _, err := runGit(bare, "-c", "gpg.format=ssh", "-c", "gpg.ssh.allowedSignersFile="+file, "verify-commit", sha); err != nil {
		return false, "unknown_key"
	}
	return true, "valid"
}

func (f *fakeGitHub) Commits(_ context.Context, _ string, number int) ([]github.Commit, error) {
	pr := f.pr(number)
	return f.commitsIn(f.bareOfPR(number), pr.Base, pr.Head)
}

// Merge squashes the head into the base branch, like the merge button: the change of the branch
// since its merge base is applied to the base branch as it is now, so an earlier merge stays.
func (f *fakeGitHub) Merge(_ context.Context, _ string, number int, sha, title, message string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	pr := f.refresh(number)
	if pr.HeadSHA != sha || pr.Draft || pr.State != "open" {
		return fmt.Errorf("%w: head moved, draft or closed", github.ErrMergeBlocked)
	}
	bare := f.bareOfPR(number)
	base, err := headIn(bare, pr.Base)
	if err != nil {
		return err
	}
	// merge-tree finds the merge base itself and exits with 1 when the changes conflict.
	merged, err := runGit(bare, "merge-tree", "--write-tree", base, sha)
	if err != nil {
		return fmt.Errorf("%w: %v", github.ErrMergeBlocked, err)
	}
	tree, _, _ := strings.Cut(merged, "\n")
	squash, err := runGit(bare, "commit-tree", tree, "-p", base, "-m", title+"\n\n"+message)
	if err != nil {
		return err
	}
	if _, err := runGit(bare, "update-ref", "refs/heads/"+pr.Base, squash, base); err != nil {
		return err
	}
	f.prs[number].Merged, f.prs[number].State = true, "closed"
	f.merged = append(f.merged, mergedPR{Number: number, SHA: sha, Title: title, Message: message, Result: squash})
	return nil
}

func (f *fakeGitHub) ListRepositories(context.Context) (github.RepoList, error) {
	return github.RepoList{Repositories: []github.RepoInfo{{FullName: targetRepo, DefaultBranch: "main"}, {FullName: configRepo, DefaultBranch: "main"}}}, nil
}

func (f *fakeGitHub) ClosePR(_ context.Context, _ string, number int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prs[number].State = "closed"
	return nil
}

func (f *fakeGitHub) CommentPR(context.Context, string, int, string) error { return nil }

func (f *fakeGitHub) DeleteBranch(_ context.Context, repo, branch string) error {
	bare, ok := f.bareFor(repo)
	if !ok {
		return github.ErrNotFound
	}
	_, err := runGit(bare, "update-ref", "-d", "refs/heads/"+branch)
	return err
}

func (f *fakeGitHub) BranchExists(_ context.Context, repo, branch string) (bool, error) {
	bare, ok := f.bareFor(repo)
	if !ok {
		return false, nil
	}
	_, err := headIn(bare, branch)
	return err == nil, nil
}

func (f *fakeGitHub) Repo(_ context.Context, repo string) (github.RepoInfo, error) {
	f.repoMu.RLock()
	_, isFork := f.forks[repo]
	f.repoMu.RUnlock()
	if isFork {
		return github.RepoInfo{FullName: repo, DefaultBranch: "main", Fork: true, Parent: targetRepo, CanPush: true}, nil
	}
	if repo != targetRepo && repo != configRepo && repo != libRepo {
		return github.RepoInfo{}, github.ErrNotFound
	}
	return github.RepoInfo{FullName: repo, DefaultBranch: "main", CanPush: true}, nil
}

// bareOf returns the bare repository of a repository of the fake.
func (f *fakeGitHub) bareOf(repo string) (string, bool) { return f.bareFor(repo) }

func (f *fakeGitHub) ListIssues(context.Context, string, string, time.Time, int, int) ([]github.Issue, error) {
	return nil, nil
}

func (f *fakeGitHub) GetIssue(context.Context, string, int) (github.Issue, error) {
	return github.Issue{}, github.ErrNotFound
}

// addLib makes the second repository acme/lib with one commit on main, for a reference.
func (f *fakeGitHub) addLib(files map[string]string) {
	f.t.Helper()
	f.libBare = filepath.Join(f.root, "github", "acme", "lib.git")
	if _, err := runGit(f.root, "init", "--quiet", "--bare", "--initial-branch=main", f.libBare); err != nil {
		f.t.Fatal(err)
	}
	dir := filepath.Join(f.root, "seed-lib")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		f.t.Fatal(err)
	}
	steps := [][]string{{"init", "--quiet", "--initial-branch=main"}}
	for _, a := range steps {
		if _, err := runGit(dir, a...); err != nil {
			f.t.Fatal(err)
		}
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
	for _, a := range [][]string{{"add", "-A"}, {"-c", "user.name=Seed", "-c", "user.email=seed@example.com", "commit", "--quiet", "-m", "chore: seed"}, {"push", "--quiet", f.libBare, "main"}} {
		if _, err := runGit(dir, a...); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *fakeGitHub) Tags(_ context.Context, repo, _ string) (github.TagList, error) {
	if repo != configRepo {
		return github.TagList{}, github.ErrNotFound
	}
	return github.TagList{}, nil
}

func (f *fakeGitHub) BranchHead(_ context.Context, repo, branch string) (string, error) {
	if bare, ok := f.bareFor(repo); ok {
		return headIn(bare, branch)
	}
	if repo == configRepo {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.configHead == "" {
			return "", github.ErrNotFound
		}
		return f.configHead, nil
	}
	return "", github.ErrNotFound
}

func (f *fakeGitHub) Tarball(_ context.Context, repo, sha string, _ int64) (io.ReadCloser, error) {
	if bare, ok := f.bareFor(repo); ok && repo == configRepo {
		// The archive of a real commit, with the one wrapping directory GitHub puts around it.
		cmd := exec.Command("git", "archive", "--format=tar.gz", "--prefix=acme-config-"+sha[:7]+"/", sha)
		cmd.Dir, cmd.Env = bare, gitEnv()
		out, err := cmd.Output()
		if err != nil {
			return nil, github.ErrNotFound
		}
		return io.NopCloser(bytes.NewReader(out)), nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	files, ok := f.configFiles[sha]
	if repo != configRepo || !ok {
		return nil, github.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(buildTarball(sha, files))), nil
}

// buildTarball makes the archive GitHub serves: a gzip compressed tar with one wrapping directory.
func buildTarball(sha string, files map[string]string) []byte {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	wrap := "acme-config-" + sha[:7]
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	_ = tw.WriteHeader(&tar.Header{Name: wrap + "/", Typeflag: tar.TypeDir, Mode: 0o755})
	made := map[string]bool{}
	for _, n := range names {
		parts := strings.Split(n, "/")
		for i := 1; i < len(parts); i++ {
			dir := strings.Join(parts[:i], "/")
			if !made[dir] {
				made[dir] = true
				_ = tw.WriteHeader(&tar.Header{Name: wrap + "/" + dir + "/", Typeflag: tar.TypeDir, Mode: 0o755})
			}
		}
		_ = tw.WriteHeader(&tar.Header{Name: wrap + "/" + n, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(files[n]))})
		_, _ = tw.Write([]byte(files[n]))
	}
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}

// Tree lists the default branch of the target.
func (f *fakeGitHub) Tree(_ context.Context, repo, ref, etag string) (github.TreeResult, error) {
	bare, ok := f.bareOf(repo)
	if !ok {
		return github.TreeResult{}, github.ErrNotFound
	}
	// A commit id names the tree of that commit, anything else the default branch.
	spec := "refs/heads/main"
	if len(ref) == 40 && strings.Trim(ref, "0123456789abcdef") == "" {
		spec = ref + "^{commit}"
	}
	head, err := runGit(bare, "rev-parse", "--verify", "--quiet", spec)
	if err != nil {
		// A repository without a commit has an empty tree.
		return github.TreeResult{SHA: strings.Repeat("0", 40), ETag: `"empty"`}, nil
	}
	tag := `"` + head + `"`
	if etag == tag {
		return github.TreeResult{ETag: tag, NotModified: true}, nil
	}
	list, err := runGit(bare, "ls-tree", "-r", "-l", head)
	if err != nil {
		return github.TreeResult{}, err
	}
	out := github.TreeResult{SHA: head, ETag: tag}
	dirs := map[string]bool{}
	for line := range strings.SplitSeq(list, "\n") {
		meta, path, ok := strings.Cut(line, "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 4 {
			continue
		}
		parts := strings.Split(path, "/")
		for i := 1; i < len(parts); i++ {
			dir := strings.Join(parts[:i], "/")
			if !dirs[dir] {
				dirs[dir] = true
				out.Entries = append(out.Entries, github.TreeEntry{Path: dir, Mode: github.ModeTree, Type: "tree", SHA: strings.Repeat("1", 40)})
			}
		}
		size, _ := strconv.ParseInt(fields[3], 10, 64)
		out.Entries = append(out.Entries, github.TreeEntry{Path: path, Mode: fields[0], Type: "blob", SHA: fields[2], Size: size})
	}
	return out, nil
}

func (f *fakeGitHub) Blob(_ context.Context, repo, sha string, _ int64) ([]byte, error) {
	bare, ok := f.bareOf(repo)
	if !ok {
		return nil, github.ErrNotFound
	}
	out, err := runGit(bare, "cat-file", "blob", sha)
	if err != nil {
		return nil, errors.Join(github.ErrNotFound, err)
	}
	return []byte(out), nil
}

func (f *fakeGitHub) CreateHook(context.Context, string, string, string) (int64, error) {
	return 1, nil
}

func (f *fakeGitHub) DeleteHook(context.Context, string, int64) error { return nil }
