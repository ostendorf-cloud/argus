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
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
)

// The git design of the runner:
//
//   - The cache <state>/repos/<owner>/<repo>.git belongs to the runner. No session can
//     write it, and the session settings deny reading it. Only the cache ever sees a
//     credential.
//   - Each run gets its own repository: an independent clone in <state>/work/<run id>
//     with its own objects. The session may do anything to it.
//   - After the session the clone is hostile input. The runner never uses it as git
//     directory and never reads its configuration or hooks. It fetches HEAD from the clone
//     into the cache and checks the files of the work tree against that commit, with the
//     cache as git directory and a scratch index.
//   - No git call of the runner reads the global or system configuration of the device,
//     so no filter driver, helper or hook of the device runs on what a session wrote.
//
// One assumption remains: the fetch from the clone starts `git upload-pack` in the clone,
// and that process reads the configuration of the clone. Git builds upload-pack for
// untrusted repositories: uploadpack.packObjectsHook, the one setting that would run a
// program there, counts only in protected configuration (`git help config`, checked
// against git 2.56.1). upload-pack runs no hook.

const (
	gitTimeout = 15 * time.Minute
	// originSpec keeps the branches of GitHub under origin/ in the cache. cloneSpec copies
	// them into the clone of a run, where `origin/<base>` must resolve for the agent.
	originSpec = "+refs/heads/*:refs/remotes/origin/*"
	cloneSpec  = "+refs/remotes/origin/*:refs/remotes/origin/*"
	// forkSpec keeps the branches of the fork of a job under fork/ in the cache, and
	// cloneForkSpec copies them into the clone, so a review finds the commit it looks at.
	forkSpec      = "+refs/heads/*:refs/remotes/fork/*"
	cloneForkSpec = "+refs/remotes/fork/*:refs/remotes/fork/*"
	excludeLine   = "/" + outDirName + "/"
	// gitHost is the only host a job may name and the only host that gets the credential.
	gitHost   = "https://github.com/"
	headerKey = "http." + gitHost + ".extraheader"
)

// gitHardening switches off what would run a program named by a configuration. The
// repositories the runner names as git directory are its own, so this is a second line.
var gitHardening = []string{
	"--no-pager",
	"-c", "core.hooksPath=" + os.DevNull,
	"-c", "core.fsmonitor=false",
	"-c", "core.sshCommand=false",
	"-c", "core.askPass=",
	"-c", "core.attributesFile=",
	"-c", "credential.helper=",
	"-c", "protocol.ext.allow=never",
	// Automatic maintenance after a fetch, commit or merge must finish inside the call. A
	// detached process would outlive it and race with the removal of a clone or the next
	// job. gc.autoDetach is the older key and the fallback of maintenance.autoDetach, which
	// git knows since 2.47. An older git ignores an unknown key.
	"-c", "gc.autoDetach=false",
	"-c", "maintenance.autoDetach=false",
}

// gitCall says which repository a git command works on.
type gitCall struct {
	// dir is the git directory: the cache, or the clone of a run before its session.
	// Empty only for `git init`.
	dir string
	// workTree is the work tree of a clone. index replaces the index of dir.
	workTree string
	index    string
	// token is passed through the environment only: never in argv, never in a config file.
	token string
	// local allows the file transport and nothing else: a fetch between cache and clone.
	local bool
	// config holds more settings for this one call, as "key=value". env holds more
	// environment, as "NAME=value". stdin is the standard input of the command.
	config []string
	env    []string
	stdin  string
}

// git runs one git command and returns its trimmed standard output.
func (r *Runner) git(ctx context.Context, c gitCall, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	full := append([]string{}, gitHardening...)
	for _, kv := range c.config {
		full = append(full, "-c", kv)
	}
	cmd := exec.CommandContext(ctx, r.opts.GitPath, append(full, args...)...)
	cmd.Dir = r.opts.Dir
	protocols := "https"
	if c.local || r.opts.CloneBase != "" {
		protocols = "file"
	}
	cmd.Env = append(gitBaseEnv(os.Environ()),
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_ATTR_NOSYSTEM=1",
		"GIT_ASKPASS=",
		"SSH_ASKPASS=",
		// Signing uses the key file of the device, never an agent of the user.
		"SSH_AUTH_SOCK=",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_OPTIONAL_LOCKS=0",
		"GIT_NO_LAZY_FETCH=1",
		"GIT_ALLOW_PROTOCOL="+protocols,
	)
	if c.dir != "" {
		// Naming both directories means git discovers nothing from the work tree.
		cmd.Env = append(cmd.Env, "GIT_DIR="+c.dir, "GIT_COMMON_DIR="+c.dir)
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
	cmd.Env = append(cmd.Env, c.env...)
	if c.stdin != "" {
		cmd.Stdin = strings.NewReader(c.stdin)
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

// exitedWith reports whether err is a git command that ended with this exit code.
func exitedWith(err error, code int) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == code
}

func basicAuth(token string) string {
	return base64.StdEncoding.EncodeToString([]byte("x-access-token:" + token))
}

// tokenShape matches what a GitHub token looks like, by its prefix: ghp_ (classic personal
// access token), github_pat_ (fine-grained), gho_ (OAuth), ghu_ (user to server), ghr_
// (refresh) and ghs_ (installation). It catches a token that is not the one the job carries,
// for example one that a session printed.
var tokenShape = regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{8,}|github_pat_[A-Za-z0-9_]{8,})`)

// scrub removes credentials from text that may reach a log or the server: the tokens that are
// given, their basic auth form, and anything that has the shape of a GitHub token.
func scrub(s string, tokens ...string) string {
	for _, t := range tokens {
		if t == "" {
			continue
		}
		s = strings.ReplaceAll(s, t, "[redacted]")
		s = strings.ReplaceAll(s, basicAuth(t), "[redacted]")
	}
	return tokenShape.ReplaceAllString(s, "[redacted]")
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

// pushRemote is the URL the branch of the job is fetched from and pushed to: the fork the job
// names, or the repository itself. Like remote, it names a repository on GitHub and nothing
// else. The runner pushes nowhere that the job does not name.
func (r *Runner) pushRemote(job api.Job) (string, error) {
	if job.PushRepository == "" {
		return r.remote(job)
	}
	if err := validPushRepository(job); err != nil {
		return "", err
	}
	if r.opts.CloneBase != "" {
		return r.opts.CloneBase + "/" + job.PushRepository + ".git", nil
	}
	return gitHost + job.PushRepository + ".git", nil
}

// branchRef is the ref in the cache that holds the branch of the job as the remote has it.
func branchRef(job api.Job) string {
	if job.PushRepository != "" {
		return "refs/remotes/fork/" + job.Branch
	}
	return "refs/remotes/origin/" + job.Branch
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

// runRef is where the cache keeps the commit a session produced, until the run ends.
func runRef(runID string) string { return "refs/argus/runs/" + runID }

// repoLock returns the lock that guards the changes of one cache.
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

// prepare updates the cache and creates the clone of the run. It returns the commit the
// session starts from.
func (r *Runner) prepare(ctx context.Context, job api.Job) (string, error) {
	remote, err := r.remote(job)
	if err != nil {
		return "", err
	}
	cache, wt := r.cachePath(job.Repository), r.workPath(job.RunID)
	lock := r.repoLock(job.Repository)
	lock.Lock()
	defer lock.Unlock()

	if _, err := os.Stat(filepath.Join(cache, "HEAD")); err != nil {
		if err := os.MkdirAll(filepath.Dir(cache), 0o755); err != nil {
			return "", err
		}
		if _, err := r.git(ctx, gitCall{}, "init", "--quiet", "--bare", cache); err != nil {
			return "", err
		}
	}
	// The checks after the session ignore the output directory through the cache.
	if err := ensureExclude(cache); err != nil {
		return "", err
	}
	inCache := gitCall{dir: cache}
	if _, err := r.git(ctx, gitCall{dir: cache, token: job.Git.Token}, "fetch", "--quiet", "--prune", "--no-tags", "--", remote, originSpec); err != nil {
		return "", err
	}
	if _, err := r.git(ctx, inCache, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+job.BaseBranch); err != nil {
		return "", fmt.Errorf("base branch %q does not exist on the remote", job.BaseBranch)
	}
	// The branches of the fork come in the same cache. The base always comes from the repository.
	if !readsDefaultBranch(job.Step) && job.PushRepository != "" {
		forkRemote, err := r.pushRemote(job)
		if err != nil {
			return "", err
		}
		if _, err := r.git(ctx, gitCall{dir: cache, token: job.Git.Token}, "fetch", "--quiet", "--prune", "--no-tags", "--", forkRemote, forkSpec); err != nil {
			return "", err
		}
	}
	// A review looks at the commit of the job. A plan and a learnings step read the default
	// branch. All stay detached, so nothing can be committed to a branch.
	detached := job.Step == stepReview || readsDefaultBranch(job.Step)
	start := job.HeadSHA
	switch {
	case readsDefaultBranch(job.Step):
		start = "refs/remotes/origin/" + job.BaseBranch
	case job.Step != stepReview:
		start = branchRef(job)
		if _, err := r.git(ctx, inCache, "show-ref", "--verify", "--quiet", start); err != nil {
			start = "refs/remotes/origin/" + job.BaseBranch
		} else if job.CreateBranch {
			// The server checked that the name is free and no push of ours created it. A
			// branch that exists is somebody else's: it is never adopted.
			return "", fmt.Errorf("branch %q exists on the remote %s, so it is not reused", job.Branch, api.BranchExistsMarker)
		}
	}
	startSHA, err := r.git(ctx, inCache, "rev-parse", "--verify", start+"^{commit}")
	if err != nil {
		return "", err
	}

	// The clone is still the runner's own here, so it may be the git directory. It gets
	// its own copy of every object: nothing links it to the cache.
	if err := os.MkdirAll(filepath.Dir(wt), 0o755); err != nil {
		return "", err
	}
	if _, err := r.git(ctx, gitCall{}, "init", "--quiet", wt); err != nil {
		return "", err
	}
	clone := gitCall{dir: filepath.Join(wt, ".git"), workTree: wt, local: true}
	specs := []string{cloneSpec}
	if !readsDefaultBranch(job.Step) && job.PushRepository != "" {
		specs = append(specs, cloneForkSpec)
	}
	if _, err := r.git(ctx, clone, append([]string{"fetch", "--quiet", "--no-tags", "--", cache}, specs...)...); err != nil {
		return "", err
	}
	// origin names GitHub without a credential, never the cache.
	if _, err := r.git(ctx, clone, "remote", "add", "origin", remote); err != nil {
		return "", err
	}
	if err := ensureExclude(clone.dir); err != nil {
		return "", err
	}
	checkout := []string{"checkout", "--quiet", "--detach", startSHA}
	if !detached {
		checkout = []string{"checkout", "--quiet", "--no-track", "-B", job.Branch, startSHA}
	}
	if _, err := r.git(ctx, clone, checkout...); err != nil {
		return "", err
	}
	return startSHA, nil
}

// ensureExclude keeps the output directory of the agent CLI out of commits and checks.
func ensureExclude(gitDir string) error {
	path := filepath.Join(gitDir, "info", "exclude")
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

// collect fetches the commit the session left at HEAD from the clone into the cache and
// returns it. See the note at the top of this file for why a fetch is safe here.
func (r *Runner) collect(ctx context.Context, job api.Job) (string, error) {
	cache := r.cachePath(job.Repository)
	lock := r.repoLock(job.Repository)
	lock.Lock()
	defer lock.Unlock()
	ref := runRef(job.RunID)
	if _, err := r.git(ctx, gitCall{dir: cache, local: true, config: []string{"fetch.fsckObjects=true"}},
		"fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--", r.workPath(job.RunID), "+HEAD:"+ref); err != nil {
		return "", err
	}
	sha, err := r.git(ctx, gitCall{dir: cache}, "rev-parse", "--verify", ref+"^{commit}")
	if err != nil {
		return "", err
	}
	if !fullSHARE.MatchString(sha) {
		return "", fmt.Errorf("HEAD of the session is %q, not a commit", sha)
	}
	return sha, nil
}

// descends reports whether commit has start in its history.
func (r *Runner) descends(ctx context.Context, job api.Job, start, commit string) (bool, error) {
	_, err := r.git(ctx, gitCall{dir: r.cachePath(job.Repository)}, "merge-base", "--is-ancestor", start, commit)
	if exitedWith(err, 1) {
		return false, nil
	}
	return err == nil, err
}

// worktreeDiffers reports whether the files of the work tree differ from the tree of
// commit. With untracked set, a file that is neither committed nor ignored is a difference
// too. The cache is the git directory and the index is a scratch file, so the files of the
// clone are read as data only. A filter that .gitattributes names has no driver here.
func (r *Runner) worktreeDiffers(ctx context.Context, job api.Job, commit string, untracked bool) (bool, error) {
	index := r.indexPath(job.RunID)
	if err := os.MkdirAll(filepath.Dir(index), 0o700); err != nil {
		return false, err
	}
	defer func() {
		_ = os.Remove(index)
		_ = os.Remove(index + ".lock")
	}()
	c := gitCall{dir: r.cachePath(job.Repository), workTree: r.workPath(job.RunID), index: index}
	if _, err := r.git(ctx, c, "read-tree", commit); err != nil {
		return false, err
	}
	if _, err := r.git(ctx, c, "diff", "--quiet", "--no-ext-diff", "--no-textconv", "--ignore-submodules", commit, "--"); err != nil {
		if exitedWith(err, 1) {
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

// removeClone deletes the clone of a run and what the cache kept of it. It works after a
// cancelled context too.
func (r *Runner) removeClone(job api.Job) {
	if err := os.RemoveAll(r.workPath(job.RunID)); err != nil {
		r.log.Warn("remove the clone", "run", job.RunID, "error", err)
	}
	cache := r.cachePath(job.Repository)
	if _, err := os.Stat(cache); err != nil {
		return
	}
	lock := r.repoLock(job.Repository)
	lock.Lock()
	defer lock.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	// The ref does not exist when the session never ended.
	_, _ = r.git(ctx, gitCall{dir: cache}, "update-ref", "-d", runRef(job.RunID))
}

// cleanStart removes what a crash left behind: every clone and every ref of a run.
func (r *Runner) cleanStart(ctx context.Context) error {
	for _, dir := range []string{"work", "tmp", referenceDirName, runSkillsDirName} {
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
		c := gitCall{dir: cache}
		refs, err := r.git(ctx, c, "for-each-ref", "--format=%(refname)", "refs/argus/")
		if err != nil {
			r.log.Warn("list the refs of old runs", "cache", cache, "error", err)
			continue
		}
		for ref := range strings.FieldsSeq(refs) {
			if _, err := r.git(ctx, c, "update-ref", "-d", ref); err != nil {
				r.log.Warn("delete the ref of an old run", "cache", cache, "error", err)
			}
		}
	}
	return nil
}

// remoteTip returns the commit that the branch ref has at the remote, empty when it has none.
func (r *Runner) remoteTip(ctx context.Context, cache, remote, token, ref string) (string, error) {
	out, err := r.git(ctx, gitCall{dir: cache, token: token}, "ls-remote", "--", remote, ref)
	if err != nil {
		return "", err
	}
	for line := range strings.SplitSeq(out, "\n") {
		sha, name, ok := strings.Cut(strings.TrimSpace(line), "\t")
		if ok && name == ref && fullSHARE.MatchString(sha) {
			return sha, nil
		}
	}
	return "", nil
}

// push sends head to the branch of the job and reports whether the push created the branch.
// The push never rewrites the history of the branch: git refuses it unless head descends from
// the commit the remote has. The runner reads the tip of the branch just before and refuses a
// branch that is not as the server expects.
//
//   - With CreateBranch the branch must not exist. The check before the push refuses a branch
//     that exists at any commit. The push itself carries a lease that expects no ref, so a
//     branch that appears between the check and the push, an ancestor of head included, is
//     refused by the remote and left as it is. A branch at head itself is no refusal for git,
//     the push is then a no-op, so the porcelain output must show a new ref.
//   - Otherwise the branch must be at the head the server stored, when there is one, so a push
//     of someone else onto the branch in between fails the push as well.
func (r *Runner) push(ctx context.Context, job api.Job, cache, remote, token, head string) (created bool, err error) {
	ref := "refs/heads/" + job.Branch
	if job.CreateBranch || fullSHARE.MatchString(job.HeadSHA) {
		tip, err := r.remoteTip(ctx, cache, remote, token, ref)
		if err != nil {
			if job.CreateBranch {
				return false, fmt.Errorf("push failed, the branch %q %s: %w", job.Branch, api.BranchExistsMarker, err)
			}
			return false, fmt.Errorf("push failed: %w", err)
		}
		switch {
		case job.CreateBranch && tip != "":
			return false, fmt.Errorf("push failed, the branch %q %s", job.Branch, api.BranchExistsMarker)
		case !job.CreateBranch && tip != job.HeadSHA:
			have := "no such branch"
			if tip != "" {
				have = short(tip)
			}
			return false, fmt.Errorf("push failed: the branch moved, the remote has %s, the server expected %s", have, short(job.HeadSHA))
		}
	}
	args := []string{"push", "--porcelain"}
	if job.CreateBranch {
		// A normal push carries no force option, and only the re-sign step forces, under a lease
		// on the head it knows. This flag is a creation guard and forces nothing: the lease
		// expects that the ref does not exist, so the remote refuses the push when the branch
		// exists by the time it arrives, also at an ancestor of head, which a push without the
		// flag would fast forward. It can create a branch and can never move or rewrite one.
		args = append(args, "--force-with-lease="+ref+":")
	}
	out, err := r.git(ctx, gitCall{dir: cache, token: token}, append(args, "--", remote, head+":"+ref)...)
	if err != nil {
		if job.CreateBranch {
			return false, fmt.Errorf("push failed, the branch %q %s: %w", job.Branch, api.BranchExistsMarker, err)
		}
		return false, fmt.Errorf("push failed: the branch moved or the remote refused the push: %w", err)
	}
	if !job.CreateBranch {
		return false, nil
	}
	for line := range strings.SplitSeq(out, "\n") {
		if strings.HasPrefix(line, "*\t") {
			return true, nil
		}
	}
	return false, fmt.Errorf("the branch %q %s: the push made no new ref", job.Branch, api.BranchExistsMarker)
}
