package runner

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
)

const (
	gitTimeout = 15 * time.Minute
	// fetchSpec keeps the remote branches under origin/, so a fetch never moves a branch
	// that a worktree has checked out and `origin/<base>` resolves in every worktree.
	fetchSpec   = "+refs/heads/*:refs/remotes/origin/*"
	excludeLine = "/" + outDirName + "/"
	// gitHost is the only host a job may name and the only host that gets the credential.
	gitHost   = "https://github.com/"
	headerKey = "http." + gitHost + ".extraheader"
)

// A session can write into its worktree and, through the sandbox rule for linked
// worktrees, into the repository cache. Both are untrusted once a session ran. So the
// runner never lets git discover a repository: every call names the cache as git
// directory and as common directory, and switches off what would run a program from there.
var gitHardening = []string{
	"--no-pager",
	"-c", "core.hooksPath=" + os.DevNull,
	"-c", "core.fsmonitor=false",
	"-c", "core.sshCommand=false",
	"-c", "credential.helper=",
	"-c", "protocol.ext.allow=never",
}

// gitCall says which repository a git command works on.
type gitCall struct {
	// cache is the git directory. Empty only for `git init`.
	cache string
	// workTree and index are set for the checks of a worktree after its session.
	workTree string
	index    string
	// token is passed through the environment only: never in argv, never in a config file.
	token string
}

// git runs one git command and returns its trimmed standard output.
func (r *Runner) git(ctx context.Context, c gitCall, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, r.opts.GitPath, append(append([]string{}, gitHardening...), args...)...)
	cmd.Dir = r.opts.Dir
	protocols := "https"
	if r.opts.CloneBase != "" {
		protocols = "file"
	}
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "GIT_ALLOW_PROTOCOL="+protocols)
	if c.cache != "" {
		cmd.Dir = c.cache
		// GIT_COMMON_DIR overrules a `commondir` file planted in the cache.
		cmd.Env = append(cmd.Env, "GIT_DIR="+c.cache, "GIT_COMMON_DIR="+c.cache)
	}
	if c.workTree != "" {
		cmd.Env = append(cmd.Env, "GIT_WORK_TREE="+c.workTree)
	}
	if c.index != "" {
		cmd.Env = append(cmd.Env, "GIT_INDEX_FILE="+c.index)
	}
	if c.token != "" {
		cmd.Env = append(cmd.Env,
			"GIT_CONFIG_COUNT=1",
			"GIT_CONFIG_KEY_0="+headerKey,
			"GIT_CONFIG_VALUE_0=AUTHORIZATION: basic "+basicAuth(c.token),
		)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Run(); err != nil {
		msg := scrub(strings.TrimSpace(stderr.String()), c.token)
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, shorten(msg, 1000))
	}
	return strings.TrimSpace(stdout.String()), nil
}

func basicAuth(token string) string {
	return base64.StdEncoding.EncodeToString([]byte("x-access-token:" + token))
}

// scrub removes credentials from text that may reach a log or the server.
func scrub(s string, tokens ...string) string {
	for _, t := range tokens {
		if t == "" {
			continue
		}
		s = strings.ReplaceAll(s, t, "[redacted]")
		s = strings.ReplaceAll(s, basicAuth(t), "[redacted]")
	}
	return s
}

// remote is the URL to fetch from and push to. A job may only name its own repository on
// GitHub. Tests point CloneBase at a directory instead.
func (r *Runner) remote(job api.Job) (string, error) {
	if r.opts.CloneBase != "" {
		return r.opts.CloneBase + "/" + job.Repository + ".git", nil
	}
	if want := gitHost + job.Repository + ".git"; job.CloneURL != want {
		return "", fmt.Errorf("job has the clone URL %q, want %q", job.CloneURL, want)
	}
	return job.CloneURL, nil
}

func (r *Runner) cachePath(repository string) string {
	return filepath.Join(r.opts.Dir, "repos", filepath.FromSlash(repository)+".git")
}

func (r *Runner) workPath(runID string) string {
	return filepath.Join(r.opts.Dir, "work", runID)
}

// indexPath is a scratch index outside of everything a session can write.
func (r *Runner) indexPath(runID string) string {
	return filepath.Join(r.opts.Dir, "tmp", runID+".index")
}

// repoLock returns the lock that guards fetch and worktree changes of one repository.
func (r *Runner) repoLock(repository string) *sync.Mutex {
	r.mu.Lock()
	defer r.mu.Unlock()
	l, ok := r.locks[repository]
	if !ok {
		l = &sync.Mutex{}
		r.locks[repository] = l
	}
	return l
}

// checkout is the worktree of a job as the runner created it.
type checkout struct {
	// start is the commit the session starts from.
	start string
	// gitDir is the administrative directory of the worktree inside the cache.
	gitDir string
}

// prepare updates the repository cache and creates the worktree of the job.
func (r *Runner) prepare(ctx context.Context, job api.Job) (checkout, error) {
	var co checkout
	remote, err := r.remote(job)
	if err != nil {
		return co, err
	}
	cache, wt := r.cachePath(job.Repository), r.workPath(job.RunID)
	lock := r.repoLock(job.Repository)
	lock.Lock()
	defer lock.Unlock()

	if _, err := os.Stat(filepath.Join(cache, "HEAD")); err != nil {
		if err := os.MkdirAll(filepath.Dir(cache), 0o755); err != nil {
			return co, err
		}
		if _, err := r.git(ctx, gitCall{}, "init", "--quiet", "--bare", cache); err != nil {
			return co, err
		}
	}
	if changed, err := guardConfig(cache); err != nil {
		return co, err
	} else if changed {
		r.log.Warn("the git configuration of the cache was changed, restored", "repository", job.Repository)
	}
	// The runner uses neither hooks nor attributes of the cache. What an earlier session
	// planted there must not reach the git calls of the next session.
	if err := os.RemoveAll(filepath.Join(cache, "hooks")); err != nil {
		return co, err
	}
	if err := os.Remove(filepath.Join(cache, "info", "attributes")); err != nil && !os.IsNotExist(err) {
		return co, err
	}
	if err := ensureExclude(cache); err != nil {
		return co, err
	}
	c := gitCall{cache: cache}
	if _, err := r.git(ctx, gitCall{cache: cache, token: job.Git.Token}, "fetch", "--quiet", "--prune", "--no-tags", "--", remote, fetchSpec); err != nil {
		return co, err
	}
	if _, err := r.git(ctx, c, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+job.BaseBranch); err != nil {
		return co, fmt.Errorf("base branch %q does not exist on the remote", job.BaseBranch)
	}
	if err := os.MkdirAll(filepath.Dir(wt), 0o755); err != nil {
		return co, err
	}
	start := job.HeadSHA
	if job.Step == stepReview {
		if _, err := r.git(ctx, c, "worktree", "add", "--quiet", "--detach", wt, start); err != nil {
			return co, err
		}
	} else {
		start = "refs/remotes/origin/" + job.Branch
		if _, err := r.git(ctx, c, "show-ref", "--verify", "--quiet", start); err != nil {
			start = "refs/remotes/origin/" + job.BaseBranch
		}
		// -B resets a local branch an earlier run left behind.
		if _, err := r.git(ctx, c, "worktree", "add", "--quiet", "--no-track", "-B", job.Branch, wt, start); err != nil {
			return co, err
		}
	}
	if co.gitDir, err = worktreeGitDir(cache, wt); err != nil {
		return co, err
	}
	co.start, err = r.git(ctx, c, "rev-parse", "--verify", start+"^{commit}")
	return co, err
}

// worktreeGitDir reads where git registered a fresh worktree. It is read before the
// session, while the `.git` file is still the one git wrote.
func worktreeGitDir(cache, wt string) (string, error) {
	b, err := os.ReadFile(filepath.Join(wt, ".git"))
	if err != nil {
		return "", err
	}
	dir, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir: ")
	if !ok {
		return "", errors.New("the worktree has no gitdir file")
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(dir))
	if err != nil {
		return "", err
	}
	want, err := filepath.EvalSymlinks(filepath.Join(cache, "worktrees"))
	if err != nil {
		return "", err
	}
	if parent != want {
		return "", fmt.Errorf("the worktree is registered in %q, outside the cache", dir)
	}
	return filepath.Join(cache, "worktrees", filepath.Base(dir)), nil
}

// guardConfig keeps the configuration of a cache as the runner created it. A copy next to
// the cache, where no session can write, is the reference. It reports whether the
// configuration had been changed.
func guardConfig(cache string) (changed bool, err error) {
	// Git reads neither file in a cache of the runner unless somebody planted it.
	for _, name := range []string{"commondir", "config.worktree"} {
		if os.Remove(filepath.Join(cache, name)) == nil {
			changed = true
		}
	}
	path, reference := filepath.Join(cache, "config"), cache+".config"
	var have []byte
	if fi, err := os.Lstat(path); err == nil && fi.Mode().IsRegular() {
		if have, err = os.ReadFile(path); err != nil {
			return changed, err
		}
	}
	want, err := os.ReadFile(reference)
	if os.IsNotExist(err) {
		if have == nil {
			return changed, fmt.Errorf("%s is not a regular file", path)
		}
		return changed, os.WriteFile(reference, have, 0o600)
	}
	if err != nil {
		return changed, err
	}
	if have != nil && bytes.Equal(have, want) {
		return changed, nil
	}
	if err := os.RemoveAll(path); err != nil {
		return true, err
	}
	return true, os.WriteFile(path, want, 0o644)
}

// ensureExclude keeps the output directory of the agent CLI out of every commit.
func ensureExclude(cache string) error {
	path := filepath.Join(cache, "info", "exclude")
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for line := range strings.SplitSeq(string(b), "\n") {
		if line == excludeLine {
			return nil
		}
	}
	if len(b) > 0 && !bytes.HasSuffix(b, []byte("\n")) {
		b = append(b, '\n')
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, append(b, excludeLine+"\n"...), 0o644)
}

// worktreeDiffers reports whether the files of the worktree differ from the tree of
// commit. With untracked set, a file that is neither committed nor ignored is a difference
// too. It reads the files of the worktree only as data: the index is a scratch file of the
// runner, and the administrative files the session could reach are not used.
func (r *Runner) worktreeDiffers(ctx context.Context, job api.Job, commit string, untracked bool) (bool, error) {
	index := r.indexPath(job.RunID)
	if err := os.MkdirAll(filepath.Dir(index), 0o700); err != nil {
		return false, err
	}
	defer func() {
		_ = os.Remove(index)
		_ = os.Remove(index + ".lock")
	}()
	c := gitCall{cache: r.cachePath(job.Repository), workTree: r.workPath(job.RunID), index: index}
	if _, err := r.git(ctx, c, "read-tree", commit); err != nil {
		return false, err
	}
	if _, err := r.git(ctx, c, "diff", "--quiet", "--no-ext-diff", "--no-textconv", "--ignore-submodules", commit, "--"); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			return true, nil
		}
		return false, err
	}
	if !untracked {
		return false, nil
	}
	others, err := r.git(ctx, c, "ls-files", "--others", "--exclude-standard")
	return others != "", err
}

// removeWorktree deletes the worktree of a run and its registration. It works after a
// cancelled context too, and it does not ask git about the worktree.
func (r *Runner) removeWorktree(job api.Job, gitDir string) {
	cache, wt := r.cachePath(job.Repository), r.workPath(job.RunID)
	lock := r.repoLock(job.Repository)
	lock.Lock()
	defer lock.Unlock()
	if err := os.RemoveAll(wt); err != nil {
		r.log.Warn("remove worktree", "run", job.RunID, "error", err)
	}
	if gitDir != "" {
		if err := os.RemoveAll(gitDir); err != nil {
			r.log.Warn("remove worktree registration", "run", job.RunID, "error", err)
		}
	}
	if _, err := os.Stat(cache); err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	_, _ = r.git(ctx, gitCall{cache: cache}, "worktree", "prune")
}

// cleanStart removes what a crash left behind: every worktree and its registration.
func (r *Runner) cleanStart(ctx context.Context) error {
	for _, dir := range []string{"work", "tmp"} {
		if err := os.RemoveAll(filepath.Join(r.opts.Dir, dir)); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Join(r.opts.Dir, "work"), 0o755); err != nil {
		return err
	}
	caches, err := filepath.Glob(filepath.Join(r.opts.Dir, "repos", "*", "*.git"))
	if err != nil {
		return err
	}
	for _, cache := range caches {
		if err := os.RemoveAll(filepath.Join(cache, "worktrees")); err != nil {
			return err
		}
		if _, err := guardConfig(cache); err != nil {
			r.log.Warn("check the git configuration", "cache", cache, "error", err)
		}
		if _, err := r.git(ctx, gitCall{cache: cache}, "worktree", "prune"); err != nil {
			r.log.Warn("prune worktrees", "cache", cache, "error", err)
		}
	}
	return nil
}
