package runner

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"net/url"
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
)

// git runs one git command in dir and returns its trimmed standard output. token is passed
// through the environment only: never in argv, never in a config file.
func (r *Runner) git(ctx context.Context, dir, remote, token string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, r.opts.GitPath, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if token != "" {
		cmd.Env = append(cmd.Env,
			"GIT_CONFIG_COUNT=1",
			"GIT_CONFIG_KEY_0="+headerKey(remote),
			"GIT_CONFIG_VALUE_0=AUTHORIZATION: basic "+basicAuth(token),
		)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Run(); err != nil {
		msg := scrub(strings.TrimSpace(stderr.String()), token)
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, shorten(msg, 1000))
	}
	return strings.TrimSpace(stdout.String()), nil
}

func basicAuth(token string) string {
	return base64.StdEncoding.EncodeToString([]byte("x-access-token:" + token))
}

// headerKey limits the credential to the host of the clone URL.
func headerKey(remote string) string {
	host := "https://github.com/"
	if u, err := url.Parse(remote); err == nil && u.Host != "" && (u.Scheme == "https" || u.Scheme == "http") {
		host = u.Scheme + "://" + u.Host + "/"
	}
	return "http." + host + ".extraheader"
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

// cloneURL is Job.CloneURL in production. Tests point CloneBase at a directory.
func (r *Runner) cloneURL(job api.Job) string {
	if r.opts.CloneBase != "" {
		return r.opts.CloneBase + "/" + job.Repository + ".git"
	}
	return job.CloneURL
}

func (r *Runner) cachePath(repository string) string {
	return filepath.Join(r.opts.Dir, "repos", filepath.FromSlash(repository)+".git")
}

func (r *Runner) workPath(runID string) string {
	return filepath.Join(r.opts.Dir, "work", runID)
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

// prepare updates the repository cache and creates the worktree of the job. It returns
// the commit the session starts from.
func (r *Runner) prepare(ctx context.Context, job api.Job) (string, error) {
	cache, wt := r.cachePath(job.Repository), r.workPath(job.RunID)
	lock := r.repoLock(job.Repository)
	lock.Lock()
	defer lock.Unlock()

	if _, err := os.Stat(filepath.Join(cache, "HEAD")); err != nil {
		if err := os.MkdirAll(filepath.Dir(cache), 0o755); err != nil {
			return "", err
		}
		if _, err := r.git(ctx, "", "", "", "init", "--quiet", "--bare", cache); err != nil {
			return "", err
		}
	}
	if err := ensureExclude(cache); err != nil {
		return "", err
	}
	remote := r.cloneURL(job)
	if _, err := r.git(ctx, cache, remote, job.Git.Token, "fetch", "--quiet", "--prune", "--no-tags", remote, fetchSpec); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(wt), 0o755); err != nil {
		return "", err
	}
	if job.Step == stepReview {
		if _, err := r.git(ctx, cache, "", "", "worktree", "add", "--quiet", "--detach", wt, job.HeadSHA); err != nil {
			return "", err
		}
	} else {
		start := "refs/remotes/origin/" + job.Branch
		if _, err := r.git(ctx, cache, "", "", "show-ref", "--verify", "--quiet", start); err != nil {
			start = "refs/remotes/origin/" + job.BaseBranch
		}
		// -B resets a local branch an earlier run left behind.
		if _, err := r.git(ctx, cache, "", "", "worktree", "add", "--quiet", "--no-track", "-B", job.Branch, wt, start); err != nil {
			return "", err
		}
	}
	if _, err := r.git(ctx, wt, "", "", "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+job.BaseBranch); err != nil {
		return "", fmt.Errorf("base branch %q does not exist on the remote", job.BaseBranch)
	}
	return r.git(ctx, wt, "", "", "rev-parse", "HEAD")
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

// removeWorktree deletes the worktree of a run. It works after a cancelled context too.
func (r *Runner) removeWorktree(job api.Job) {
	cache, wt := r.cachePath(job.Repository), r.workPath(job.RunID)
	lock := r.repoLock(job.Repository)
	lock.Lock()
	defer lock.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	// The directory may be missing or broken. RemoveAll and prune cover both.
	_, _ = r.git(ctx, cache, "", "", "worktree", "remove", "--force", wt)
	if err := os.RemoveAll(wt); err != nil {
		r.log.Warn("remove worktree", "run", job.RunID, "error", err)
	}
	_, _ = r.git(ctx, cache, "", "", "worktree", "prune")
}

// cleanStart removes what a crash left behind: every worktree and its registration.
func (r *Runner) cleanStart(ctx context.Context) error {
	work := filepath.Join(r.opts.Dir, "work")
	if err := os.RemoveAll(work); err != nil {
		return err
	}
	if err := os.MkdirAll(work, 0o755); err != nil {
		return err
	}
	caches, err := filepath.Glob(filepath.Join(r.opts.Dir, "repos", "*", "*.git"))
	if err != nil {
		return err
	}
	for _, cache := range caches {
		if _, err := r.git(ctx, cache, "", "", "worktree", "prune"); err != nil {
			r.log.Warn("prune worktrees", "cache", cache, "error", err)
		}
	}
	return nil
}
