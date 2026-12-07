package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/session"
)

const (
	stepImplement = "implement"
	stepRework    = "rework"
	stepReview    = "review"

	maxErrorChars    = 2000
	defaultHeartbeat = 20 * time.Second
)

var (
	nameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	shaRE  = regexp.MustCompile(`^[0-9a-f]{7,64}$`)
	// fullSHARE is an object name as git prints it: SHA-1 or SHA-256.
	fullSHARE = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)
)

// validateJob rejects a job whose fields would leave the state directory or read as a git
// option.
func validateJob(job api.Job) error {
	owner, repo, ok := strings.Cut(job.Repository, "/")
	switch {
	case !nameRE.MatchString(job.RunID):
		return errors.New("job has an invalid run id")
	case !ok || !nameRE.MatchString(owner) || !nameRE.MatchString(repo):
		return fmt.Errorf("job has an invalid repository %q", job.Repository)
	case strings.TrimSpace(job.Prompt) == "":
		return errors.New("job has no prompt")
	case !validRef(job.BaseBranch):
		return fmt.Errorf("job has an invalid base branch %q", job.BaseBranch)
	}
	switch job.Step {
	case stepImplement, stepRework:
		if !validRef(job.Branch) {
			return fmt.Errorf("job has an invalid branch %q", job.Branch)
		}
	case stepReview:
		if !shaRE.MatchString(job.HeadSHA) {
			return fmt.Errorf("review job has an invalid head commit %q", job.HeadSHA)
		}
	default:
		return fmt.Errorf("job has an unknown step %q", job.Step)
	}
	return nil
}

func validRef(name string) bool {
	return name != "" && !strings.HasPrefix(name, "-") && !strings.ContainsAny(name, " \t\n:\\")
}

// progress is what the heartbeat reports while the session runs.
type progress struct {
	mu            sync.Mutex
	start         time.Time
	sessionID     string
	usage         session.Usage
	contextTokens int64
}

func (p *progress) onEvent(ev session.Event) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if ev.SessionID != "" {
		p.sessionID = ev.SessionID
	}
	switch ev.Kind {
	case session.EventUsage:
		// The stream has no running total. The usage of the last message is a lower bound
		// until the result line arrives.
		p.usage = ev.Usage
		p.contextTokens = ev.Usage.ContextTokens()
	case session.EventResult:
		p.usage = ev.Result.Usage
	}
}

func (p *progress) heartbeat() api.HeartbeatRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	u := mapUsage(p.usage, 0)
	u.WallSeconds = time.Since(p.start).Seconds()
	return api.HeartbeatRequest{SessionID: p.sessionID, Usage: u, ContextTokens: p.contextTokens}
}

func mapUsage(u session.Usage, costUSD float64) api.Usage {
	return api.Usage{
		InputTokens:         u.InputTokens,
		OutputTokens:        u.OutputTokens,
		CacheReadTokens:     u.CacheReadTokens,
		CacheCreationTokens: u.CacheCreationTokens,
		EstimatedCostUSD:    costUSD,
	}
}

// runJob runs one job from the worktree to the finish request.
func (r *Runner) runJob(ctx context.Context, job api.Job) {
	log := r.log.With("run", job.RunID, "step", job.Step, "repository", job.Repository)
	log.Info("job started", "branch", job.Branch, "model", job.Model)

	// jobCtx ends when the runner stops or the server takes the run back.
	jobCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	p := &progress{start: time.Now()}
	var gone atomic.Bool

	hbCtx, stopHeartbeat := context.WithCancel(ctx)
	var hb sync.WaitGroup
	hb.Go(func() { r.heartbeatLoop(hbCtx, job, &gone, p.heartbeat, cancel, log) })

	fin := r.execute(jobCtx, job, p, log)

	stopHeartbeat()
	hb.Wait()
	if gone.Load() {
		log.Info("run is gone on the server, dropped")
		return
	}
	fin.Error = shorten(scrub(fin.Error, job.Git.Token), maxErrorChars)
	r.finish(job.RunID, fin, log)
}

// heartbeatLoop renews the lease. A cancel answer or a 409 stops the session. So does a
// lease that ran out because no heartbeat got through: the server then hands the step out
// again, and this run is gone.
func (r *Runner) heartbeatLoop(ctx context.Context, job api.Job, gone *atomic.Bool, state func() api.HeartbeatRequest,
	stop context.CancelFunc, log *slog.Logger) {
	every := time.Duration(job.LeaseSeconds) * time.Second / 3
	if every <= 0 {
		every = defaultHeartbeat
	}
	lease, renewed := 3*every, time.Now()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		var resp api.HeartbeatResponse
		// A request must not outlive the lease it is meant to renew.
		reqCtx, cancel := context.WithDeadline(ctx, renewed.Add(lease))
		err := r.client.post(reqCtx, "/runner/v1/runs/"+job.RunID+"/heartbeat", state(), &resp)
		cancel()
		if err == nil {
			renewed = time.Now()
		}
		switch {
		case isStatus(err, 409):
			gone.Store(true)
			stop()
			return
		case err != nil:
			if ctx.Err() != nil {
				return
			}
			log.Warn("heartbeat failed", "error", err)
			if time.Since(renewed) >= lease {
				log.Error("the lease ran out without a heartbeat, stopping the session")
				gone.Store(true)
				stop()
				return
			}
		case resp.Cancel:
			log.Info("server cancelled the run")
			stop()
			return
		}
	}
}

// execute does the work of a job and returns what to report. The worktree is gone when it
// returns.
func (r *Runner) execute(ctx context.Context, job api.Job, p *progress, log *slog.Logger) api.FinishRequest {
	var fin api.FinishRequest
	fail := func(format string, args ...any) api.FinishRequest {
		fin.Outcome, fin.Error = api.OutcomeFailed, fmt.Sprintf(format, args...)
		// A step interrupted by a stop is cancelled, whatever error the interruption caused.
		if ctx.Err() != nil {
			fin.Outcome = api.OutcomeCancelled
		}
		return fin
	}
	if err := validateJob(job); err != nil {
		return fail("%v", err)
	}
	// Only now are the paths of the job safe to remove.
	var co checkout
	defer func() { r.removeWorktree(job, co.gitDir) }()
	co, err := r.prepare(ctx, job)
	if err != nil {
		return fail("prepare the worktree: %v", err)
	}
	cache, wt := r.cachePath(job.Repository), r.workPath(job.RunID)
	out := filepath.Join(wt, outDirName)
	if err := os.MkdirAll(out, 0o755); err != nil {
		return fail("%v", err)
	}

	res, err := session.Run(ctx, session.Spec{
		WorkDir:          wt,
		Prompt:           job.Prompt,
		Model:            job.Model,
		SettingsJSON:     r.sessionSettings(),
		BaseEnv:          r.sessionBaseEnv(),
		MaxContextTokens: job.MaxContextTokens,
		MaxWallTime:      time.Duration(job.MaxWallSeconds) * time.Second,
		ClaudePath:       r.opts.ClaudePath,
		KillGrace:        r.killGrace,
		// The session gets no git credential. It commits locally, the runner pushes.
		Env: map[string]string{
			"ARGUS_OUT":           out,
			"PATH":                r.binDir + string(os.PathListSeparator) + os.Getenv("PATH"),
			"GIT_AUTHOR_NAME":     "Argus",
			"GIT_AUTHOR_EMAIL":    "argus@users.noreply.github.com",
			"GIT_COMMITTER_NAME":  "Argus",
			"GIT_COMMITTER_EMAIL": "argus@users.noreply.github.com",
			"GIT_TERMINAL_PROMPT": "0",
			// A signing key of the device is out of reach in the sandbox, and the commits are
			// Argus' own, not the owner's.
			"GIT_CONFIG_COUNT":   "1",
			"GIT_CONFIG_KEY_0":   "commit.gpgsign",
			"GIT_CONFIG_VALUE_0": "false",
		},
	}, p.onEvent)
	if err != nil {
		return fail("start the session: %v", err)
	}
	fin.SessionID = res.SessionID
	fin.ContextTokens = res.ContextTokens
	fin.Usage = mapUsage(res.Usage, res.TotalCostUSD)
	fin.Usage.WallSeconds = res.WallTime.Seconds()
	log.Info("session ended", "stop", string(res.Stop), "session", res.SessionID, "context_tokens", res.ContextTokens)

	if b, err := os.ReadFile(filepath.Join(out, questionFile)); err == nil && strings.TrimSpace(string(b)) != "" {
		fin.Outcome = api.OutcomeAsked
		fin.Result.Question = strings.TrimSpace(string(b))
		return fin
	}
	switch res.Stop {
	case session.StopOverTokenBudget, session.StopOverWallTime:
		fin.Outcome, fin.Error = api.OutcomeOverBudget, string(res.Stop)
		return fin
	case session.StopCancelled:
		fin.Outcome = api.OutcomeCancelled
		return fin
	case session.StopFailed:
		head := fmt.Sprintf("session failed (result %q, exit code %d): ", res.Subtype, res.ExitCode)
		detail := strings.TrimSpace(res.Text + "\n" + res.Stderr)
		return fail("%s%s", head, shorten(detail, maxErrorChars-len(head)))
	}

	// From here on the worktree and the cache are what a session left behind. Git reads
	// them as data only, see gitHardening.
	report, hasReport := readReport(out)
	if changed, err := guardConfig(cache); err != nil {
		return fail("%v", err)
	} else if changed {
		return fail("session changed the git configuration of the repository cache")
	}
	if job.Step == stepReview {
		return r.finishReview(ctx, job, co, report, fin, fail)
	}

	head, err := r.git(ctx, gitCall{cache: cache}, "rev-parse", "--verify", "refs/heads/"+job.Branch+"^{commit}")
	if err != nil {
		return fail("%v", err)
	}
	if !fullSHARE.MatchString(head) {
		return fail("branch %q does not point at a commit", job.Branch)
	}
	// The commit to push must hold exactly the files of the worktree. That also covers a
	// branch moved from outside of this session.
	if differs, err := r.worktreeDiffers(ctx, job, head, true); err != nil {
		return fail("%v", err)
	} else if differs {
		return fail("session left uncommitted changes")
	}
	if head == co.start {
		return fail("no commit")
	}
	// The token of the job may have expired during the session.
	var token api.GitToken
	if err := r.client.post(ctx, "/runner/v1/runs/"+job.RunID+"/token", nil, &token); err != nil {
		return fail("get a push token: %v", err)
	}
	remote, err := r.remote(job)
	if err != nil {
		return fail("%v", err)
	}
	// A plain push of that one commit from the cache: the remote rejects anything that is
	// not a fast forward.
	if _, err := r.git(ctx, gitCall{cache: cache, token: token.Token}, "push", "--quiet", "--", remote, head+":refs/heads/"+job.Branch); err != nil {
		return fail("push failed: %s", scrub(err.Error(), token.Token))
	}
	fin.Outcome, fin.HeadSHA = api.OutcomeSucceeded, head
	if hasReport {
		fin.Result = api.RunResult{Summary: report.Summary, Findings: report.Findings}
	}
	return fin
}

// finishReview checks that a review only reviewed and gave a verdict.
func (r *Runner) finishReview(ctx context.Context, job api.Job, co checkout, report api.RunResult,
	fin api.FinishRequest, fail func(string, ...any) api.FinishRequest) api.FinishRequest {
	// The HEAD file of the worktree is read as plain text, not through git. A review
	// starts detached, so any commit or checkout changes it.
	head, err := os.ReadFile(filepath.Join(co.gitDir, "HEAD"))
	if err != nil || strings.TrimSpace(string(head)) != co.start {
		return fail("review made a commit")
	}
	if differs, err := r.worktreeDiffers(ctx, job, co.start, false); err != nil {
		return fail("%v", err)
	} else if differs {
		return fail("review changed tracked files")
	}
	if !validVerdict(report.Verdict) {
		return fail("review gave no verdict")
	}
	fin.Outcome, fin.HeadSHA = api.OutcomeSucceeded, co.start
	fin.Result = api.RunResult{Summary: report.Summary, Verdict: report.Verdict, Findings: report.Findings}
	return fin
}

// readReport reads what `argus report` stored. ok is false without a readable report.
func readReport(out string) (res api.RunResult, ok bool) {
	b, err := os.ReadFile(filepath.Join(out, reportFile))
	if err != nil || json.Unmarshal(b, &res) != nil {
		return api.RunResult{}, false
	}
	return res, true
}
