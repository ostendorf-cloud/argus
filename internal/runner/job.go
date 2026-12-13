package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/commitrules"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/session"
	"github.com/ostendorf-cloud/argus/internal/sshkey"
)

const (
	stepPlan      = "plan"
	stepImplement = "implement"
	stepRework    = "rework"
	stepReview    = "review"
	// stepLearnings is the short read only session after a merge. Like a plan it reads the
	// default branch and has no branch of its own.
	stepLearnings = "learnings"
	// stepResign signs the commits of the branch again. It has no session, no clone and no
	// agent CLI, see resign.go.
	stepResign = "resign"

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
	if job.PushRepository != "" {
		if err := validPushRepository(job); err != nil {
			return err
		}
	}
	// The server validates both. The runner does not trust it for a command line.
	if job.Model != "" {
		if err := core.ValidModel(job.Model); err != nil {
			return fmt.Errorf("job has an invalid model: %w", err)
		}
	}
	if job.Effort != "" {
		if err := core.ValidEffort(job.Effort); err != nil {
			return fmt.Errorf("job has an invalid effort: %w", err)
		}
	}
	if err := validateIdentity(job.Identity); err != nil {
		return err
	}
	if job.SigningKey != "" {
		if n, ok := sshkey.Normalize(job.SigningKey); !ok || n != job.SigningKey {
			return errors.New("job has a signing key that is not a public key line without comment")
		}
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
	case stepResign:
		if err := validateResign(job); err != nil {
			return err
		}
	case stepPlan, stepLearnings:
		// A plan and a learnings step read the default branch. They have no branch and no
		// commit of their own.
	default:
		return fmt.Errorf("job has an unknown step %q", job.Step)
	}
	if err := validateReferences(job); err != nil {
		return err
	}
	return validateJobFiles(job.Files)
}

// validPushRepository checks the fork a job names: "owner/name" with the same strict parts as
// the repository, and a repository other than the one of the job. A plan has no branch and
// takes none. The runner never pushes to a place that fails this check.
func validPushRepository(job api.Job) error {
	owner, name, ok := strings.Cut(job.PushRepository, "/")
	switch {
	case !ok || !nameRE.MatchString(owner) || !nameRE.MatchString(name) || strings.Contains(name, ".."):
		return fmt.Errorf("job has an invalid push repository %q", job.PushRepository)
	case strings.EqualFold(job.PushRepository, job.Repository):
		return fmt.Errorf("job names the repository %q as its own fork", job.PushRepository)
	case readsDefaultBranch(job.Step):
		return fmt.Errorf("a %s job has no push repository", job.Step)
	}
	return nil
}

// readsDefaultBranch reports whether a step starts from the default branch of the repository,
// detached, and never touches the fork.
func readsDefaultBranch(step string) bool { return step == stepPlan || step == stepLearnings }

// jobFilesDir is the directory below the out directory that holds the files of a job.
const jobFilesDir = "files"

// validateJobFiles checks the files of a job: a bounded number of files with strict names,
// each once, a bounded size and valid text. The server checks the same rules. The runner does
// not trust it for a path.
func validateJobFiles(files []api.JobFile) error {
	if len(files) > api.MaxJobFiles {
		return fmt.Errorf("job has %d files, the limit is %d", len(files), api.MaxJobFiles)
	}
	seen := map[string]bool{}
	for _, f := range files {
		switch {
		case !api.JobFileNameRE.MatchString(f.Name):
			return fmt.Errorf("job has a file with the invalid name %q", shorten(f.Name, 60))
		case seen[f.Name]:
			return fmt.Errorf("job has the file %s twice", f.Name)
		case len(f.Content) > api.MaxJobFile:
			return fmt.Errorf("the job file %s is larger than %d KiB", f.Name, api.MaxJobFile>>10)
		case !utf8.ValidString(f.Content) || strings.ContainsRune(f.Content, 0):
			return fmt.Errorf("the job file %s is not valid text", f.Name)
		}
		seen[f.Name] = true
	}
	return nil
}

// writeJobFiles writes the files of a job to <out>/files/<name>. The out directory must be a
// plain directory and files must not exist yet: a link in the way fails the job and is never
// followed. A file is created with O_EXCL, so nothing that exists is overwritten.
func writeJobFiles(out string, files []api.JobFile) error {
	if len(files) == 0 {
		return nil
	}
	fi, err := os.Lstat(out)
	if err != nil {
		return err
	}
	if !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s is not a directory", outDirName)
	}
	dir := filepath.Join(out, jobFilesDir)
	if err := os.Mkdir(dir, 0o755); err != nil {
		return err
	}
	for _, f := range files {
		file, err := os.OpenFile(filepath.Join(dir, f.Name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return err
		}
		_, werr := file.WriteString(f.Content)
		if cerr := file.Close(); werr == nil {
			werr = cerr
		}
		if werr != nil {
			return werr
		}
	}
	return nil
}

// validateIdentity refuses an identity that cannot stand in a commit header or a
// sign-off line. Every commit of a job carries it, so a job without one is refused.
func validateIdentity(id api.GitIdentity) error {
	if strings.TrimSpace(id.Name) == "" || strings.TrimSpace(id.Email) == "" {
		return errors.New("job has no git identity: give the identity profile of the repository a name and an email in the profile of the user")
	}
	// The same rules as the server applies to the configured identity.
	if err := commitrules.ValidIdentity(id.Name, id.Email); err != nil {
		return fmt.Errorf("the git identity of the job is invalid: %w", err)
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
	totals        session.Totals
	contextTokens int64
	model         string
	limits        []session.RateLimit
}

func (p *progress) onEvent(ev session.Event) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if ev.SessionID != "" {
		p.sessionID = ev.SessionID
	}
	switch ev.Kind {
	case session.EventUsage:
		// Run keeps the running total of the session, each message counted once.
		p.totals = *ev.Totals
		if !ev.Subagent {
			p.contextTokens = ev.Usage.ContextTokens()
			if ev.Model != "" {
				p.model = ev.Model
			}
		}
	case session.EventResult:
		p.totals = *ev.Totals
	case session.EventRateLimit:
		for _, l := range ev.Limits() {
			p.limits = mergeLimits(p.limits, l)
		}
	}
}

// mergeLimits replaces the entry of the same window or appends a new one.
func mergeLimits(list []session.RateLimit, l session.RateLimit) []session.RateLimit {
	for i := range list {
		if list[i].Type == l.Type {
			list[i] = l
			return list
		}
	}
	return append(list, l)
}

func (p *progress) heartbeat() api.HeartbeatRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	u := mapUsage(p.totals)
	u.WallSeconds = time.Since(p.start).Seconds()
	return api.HeartbeatRequest{SessionID: p.sessionID, Usage: u, ContextTokens: p.contextTokens,
		Model: p.model, RateLimits: mapLimits(p.limits)}
}

func mapUsage(t session.Totals) api.Usage {
	kind := api.CostUnknown
	switch t.CostKind {
	case session.CostReported:
		kind = api.CostReported
	case session.CostEstimated:
		kind = api.CostEstimated
	}
	return api.Usage{
		InputTokens:         t.Usage.InputTokens,
		OutputTokens:        t.Usage.OutputTokens,
		CacheReadTokens:     t.Usage.CacheReadTokens,
		CacheCreationTokens: t.Usage.CacheCreationTokens,
		EstimatedCostUSD:    t.CostUSD,
		CostKind:            kind,
	}
}

func mapLimits(in []session.RateLimit) []api.RateLimit {
	var out []api.RateLimit
	for _, l := range in {
		out = append(out, api.RateLimit{Type: l.Type, Status: l.Status, Utilization: l.Utilization, ResetsAt: l.ResetsAt})
	}
	return out
}

// runJob runs one job from the worktree to the finish request.
func (r *Runner) runJob(ctx context.Context, job api.Job) {
	log := r.log.With("run", job.RunID, "step", job.Step, "repository", job.Repository)
	log.Info("job started", "branch", job.Branch, "model", job.Model, "effort", job.Effort)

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
	// The re-sign job has no session, no configuration bundle and no clone.
	if job.Step == stepResign {
		return r.resign(ctx, job, fin, fail)
	}
	// A device that cannot sign fails before a session spends anything. Only a step that
	// pushes signs.
	if job.Step == stepImplement || job.Step == stepRework {
		if _, err := signingKeyFor(ctx, r.opts.Dir, job.SigningKey); err != nil {
			return fail("%v, so its commits cannot be signed.%s", err, signingFix())
		}
		// git signs with ssh-keygen, and a missing tool must show before tokens are spent.
		if _, err := exec.LookPath("ssh-keygen"); err != nil {
			return fail("ssh-keygen is missing on the device, so its commits cannot be signed: install OpenSSH")
		}
	}
	// The knowledge of the job comes before any clone work: a bundle that does not verify
	// fails the run before it costs anything. The empty set needs no download.
	bundle, unpin, err := r.fetchBundle(ctx, job.Knowledge)
	if err != nil {
		return fail("fetch the configuration: %v", err)
	}
	defer unpin()
	// Only now are the paths of the job safe to remove.
	defer r.removeClone(job)
	start, err := r.prepare(ctx, job)
	if err != nil {
		return fail("prepare the clone: %v", err)
	}
	cache, wt := r.cachePath(job.Repository), r.workPath(job.RunID)
	out := filepath.Join(wt, outDirName)
	if err := os.MkdirAll(out, 0o755); err != nil {
		return fail("%v", err)
	}
	// The files of the job go below the out directory before the session starts.
	if err := writeJobFiles(out, job.Files); err != nil {
		return fail("write the files of the job: %v", err)
	}

	// The reference repositories of the slice are read only checkouts below the state
	// directory. One that cannot be fetched is named as missing and never fails the job.
	defer r.removeReferences(job.RunID)
	references := r.prepareReferences(ctx, job)

	// The skills of the repository of the job lie in a directory of this run. The skills of
	// another repository never reach it, and the directory is gone when the job ends.
	defer r.removeRunSkills(job.RunID)
	skills, err := r.buildRunSkills(job.RunID, bundle, job.Repository)
	if err != nil {
		return fail("prepare the skills of the run: %v", err)
	}

	// The session loads no file of the clone itself, so the repository instructions come
	// from the start commit in the cache and reach it as system prompt text.
	// The rules of the owner for this repository come first. They lie in the bundle, which the
	// runner has verified, and the repository name only picks an entry of it. The references
	// come last.
	owner := ownerRules(bundle, job.Repository)
	if text := skillInstructions(skills, job.Prompt); text != "" {
		if owner != "" {
			owner += "\n"
		}
		owner += text
	}
	instructions, err := r.writeInstructions(ctx, job.RunID, cache, start, owner, referenceInstructions(references))
	if err != nil {
		return fail("read the instructions of the repository: %v", err)
	}
	if instructions != "" {
		defer func() { _ = os.Remove(instructions) }()
	}

	// The settings pass the floor before the gate: a configuration that violates it fails the
	// run without it waiting for other sessions.
	// The build cache of the repository holds a shared lock until the session ends. The size
	// limit is applied here, at the start, and never touches this cache or one in use.
	// A system without file locks cannot tell a cache in use from an idle one. The session
	// then runs without the redirected caches, as it did before.
	var buildCache *cacheLease
	cacheDir := ""
	if cacheLocksSupported {
		if buildCache, err = r.openBuildCache(ctx, job.Repository); err != nil {
			return fail("prepare the build cache: %v", err)
		}
		defer buildCache.release()
		r.enforceCacheLimit(buildCache.name)
		cacheDir = buildCache.dir
	} else {
		log.Warn("this system has no file locks, so the session runs without a build cache of its own")
	}
	settings, err := r.sessionSettingsFor(bundle, wt, cacheDir, referenceDirs(references), skills.Dir)
	if err != nil {
		return fail("%v", err)
	}
	// Sessions at the same time share one installed version. The gate is held until the
	// session ends, and the hook files are checked against the bundle once it is held.
	release, err := r.enterKnowledge(ctx, job, bundle)
	if err != nil {
		return fail("install the configuration: %v", err)
	}
	defer release()

	sessionVars := map[string]string{
		"ARGUS_OUT": out,
		"PATH":      r.binDir + string(os.PathListSeparator) + os.Getenv("PATH"),
		// The agent CLI checks a plan against the size limit of the work item.
		"ARGUS_MAX_CHANGED_LINES": strconv.Itoa(job.MaxChangedLines),
		// What the session sees is what the pushed commits will carry.
		"GIT_AUTHOR_NAME":     job.Identity.Name,
		"GIT_AUTHOR_EMAIL":    job.Identity.Email,
		"GIT_COMMITTER_NAME":  job.Identity.Name,
		"GIT_COMMITTER_EMAIL": job.Identity.Email,
	}
	// No git configuration of the device applies in the session (gitenv.go).
	maps.Copy(sessionVars, sessionGitEnv())
	// The caches of the build tools lie in the cache of the repository, not in the home
	// directory of the owner, which a session cannot write.
	if buildCache != nil {
		maps.Copy(sessionVars, buildCache.env())
	}
	res, err := session.Run(ctx, session.Spec{
		WorkDir:                wt,
		Prompt:                 job.Prompt,
		Model:                  job.Model,
		Effort:                 job.Effort,
		AppendSystemPromptFile: instructions,
		PluginDirs:             skills.pluginDirs(),
		SettingsJSON:           settings,
		BaseEnv:                r.sessionBaseEnv(),
		MaxContextTokens:       job.MaxContextTokens,
		MaxWallTime:            time.Duration(job.MaxWallSeconds) * time.Second,
		ClaudePath:             r.opts.ClaudePath,
		KillGrace:              r.killGrace,
		// The session gets no git credential. It commits locally, the runner pushes.
		Env: sessionVars,
	}, p.onEvent)
	// The session is over: another version may be installed from here on, and the cache of
	// the repository may be removed.
	release()
	buildCache.release()
	if err != nil {
		return fail("start the session: %v", err)
	}
	fin.SessionID = res.SessionID
	fin.ContextTokens = res.ContextTokens
	fin.Model = res.Model
	fin.Usage = mapUsage(session.Totals{Usage: res.Usage, CostUSD: res.CostUSD, CostKind: res.CostKind})
	fin.RateLimits = mapLimits(res.RateLimits)
	fin.Usage.WallSeconds = res.WallTime.Seconds()
	log.Info("session ended", "stop", string(res.Stop), "session", res.SessionID, "context_tokens", res.ContextTokens)

	// From here on the clone is what a session left behind: hostile input.
	if q, ok, err := readQuestion(out); err != nil {
		return fail("the question of the session is invalid: %v", err)
	} else if ok {
		fin.Outcome = api.OutcomeAsked
		fin.Result.Question, fin.Result.Options, fin.Result.Recommend = q.Question, q.Options, q.Recommend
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

	report, hasReport := readReport(out)
	head, err := r.collect(ctx, job)
	if err != nil {
		return fail("read the commit of the session: %v", err)
	}
	if job.Step == stepReview || readsDefaultBranch(job.Step) {
		return r.finishReadOnly(ctx, job, start, head, report, fin, fail)
	}

	// The commit to push must hold exactly the files of the work tree.
	if differs, err := r.worktreeDiffers(ctx, job, head, true); err != nil {
		return fail("%v", err)
	} else if differs {
		return fail("session left uncommitted changes")
	}
	if head == start {
		if !job.AllowNoChange {
			return fail("no commit")
		}
		// An own step of a pipeline may find nothing to change. Nothing is pushed then, and the
		// head the step started from is the result.
		fin.Outcome, fin.HeadSHA = api.OutcomeSucceeded, start
		if hasReport {
			fin.Result = api.RunResult{Summary: report.Summary, Verdict: report.Verdict, Findings: report.Findings}
		}
		return fin
	}
	// The push forces nothing: it carries no force option, and the only flag that looks like one is
	// the empty lease of a create push, which only guards against an existing branch. A rewritten
	// history could not land anyway. This check gives the session a clear message.
	if ok, err := r.descends(ctx, job, start, head); err != nil {
		return fail("%v", err)
	} else if !ok {
		return fail("session rewrote the history of the branch")
	}
	if names, err := r.git(ctx, gitCall{dir: cache}, "ls-tree", "--name-only", head, "--", outDirName); err != nil {
		return fail("%v", err)
	} else if names != "" {
		return fail("session committed the %s directory", outDirName)
	}
	// Only commits the runner made itself are pushed: the identity of the job, cleaned
	// messages, a sign-off and the signature of the device.
	signed, err := r.signCommits(ctx, job, start, head)
	if err != nil {
		return fail("%v", err)
	}
	head = signed
	// The token of the job may have expired during the session.
	var token api.GitToken
	if err := r.client.post(ctx, "/runner/v1/runs/"+job.RunID+"/token", nil, &token); err != nil {
		return fail("get a push token: %v", err)
	}
	remote, err := r.pushRemote(job)
	if err != nil {
		return fail("%v", err)
	}
	// The push of that one commit from the cache is guarded by a lease, so a branch that
	// someone else made or moved after the session started is never touched.
	created, err := r.push(ctx, job, cache, remote, token.Token, head)
	if err != nil {
		return fail("%s", scrub(err.Error(), token.Token))
	}
	fin.Outcome, fin.HeadSHA = api.OutcomeSucceeded, head
	// Only a push that made the ref counts as the creation of the branch.
	fin.BranchCreated = created
	if hasReport {
		// The verdict is read for an own step that blocks. The server ignores it for any other step.
		fin.Result = api.RunResult{Summary: report.Summary, Verdict: report.Verdict, Findings: report.Findings}
	}
	return fin
}

// maxPlanSummary is the longest summary of a plan step the runner reports, in characters.
const maxPlanSummary = 2000

// finishReadOnly checks that a review, a plan or a learnings step only read the repository. A
// review must give a verdict. A plan step must give a valid plan, which is checked again here:
// the file came from a session, so the agent CLI may have been bypassed. A learnings step must
// give a summary and may give proposals.
func (r *Runner) finishReadOnly(ctx context.Context, job api.Job, start, head string, report api.RunResult,
	fin api.FinishRequest, fail func(string, ...any) api.FinishRequest) api.FinishRequest {
	if head != start {
		return fail("%s made a commit", job.Step)
	}
	if differs, err := r.worktreeDiffers(ctx, job, start, false); err != nil {
		return fail("%v", err)
	} else if differs {
		return fail("%s changed tracked files", job.Step)
	}
	fin.Outcome, fin.HeadSHA = api.OutcomeSucceeded, start
	if job.Step == stepPlan {
		if report.Plan == nil {
			return fail("plan gave no plan")
		}
		maxLines := job.MaxChangedLines
		if maxLines <= 0 {
			maxLines = defaultMaxChangedLines
		}
		if err := report.Plan.Validate(maxLines); err != nil {
			return fail("plan report is invalid: %v", err)
		}
		fin.Result = api.RunResult{Summary: shorten(report.Summary, maxPlanSummary), Plan: report.Plan}
		return fin
	}
	if job.Step == stepLearnings {
		// A report without learnings is the normal answer. One with learnings is checked again.
		if strings.TrimSpace(report.Summary) == "" {
			return fail("learnings gave no report")
		}
		if report.Learnings != nil {
			if err := report.Learnings.Validate(); err != nil {
				return fail("learnings report is invalid: %v", err)
			}
			if report.Learnings.Empty() {
				report.Learnings = nil
			}
		}
		fin.Result = api.RunResult{Summary: shorten(report.Summary, maxPlanSummary), Learnings: report.Learnings}
		return fin
	}
	if !validVerdict(report.Verdict) {
		return fail("review gave no verdict")
	}
	fin.Result = api.RunResult{Summary: report.Summary, Verdict: report.Verdict, Findings: report.Findings}
	return fin
}

// readQuestion reads the question `argus ask` stored. ok is false without a question. A
// question with options is checked again here: the file is what a session left behind.
func readQuestion(out string) (q questionAsked, ok bool, err error) {
	if b, found := readOut(out, questionJSONFile); found {
		if err := json.Unmarshal(b, &q); err != nil {
			return questionAsked{}, false, errors.New("question.json does not parse")
		}
		q.Question = strings.TrimSpace(q.Question)
		if q.Question == "" {
			return questionAsked{}, false, errors.New("question.json has no question")
		}
		if q.Options, q.Recommend, err = api.CleanOptions(q.Options, q.Recommend); err != nil {
			return questionAsked{}, false, err
		}
		return q, true, nil
	}
	if b, found := readOut(out, questionFile); found && strings.TrimSpace(string(b)) != "" {
		return questionAsked{Question: strings.TrimSpace(string(b))}, true, nil
	}
	return questionAsked{}, false, nil
}

// readReport reads what `argus report` stored. ok is false without a readable report.
func readReport(out string) (res api.RunResult, ok bool) {
	b, ok := readOut(out, reportFile)
	if !ok || json.Unmarshal(b, &res) != nil {
		return api.RunResult{}, false
	}
	return res, true
}

// readOut reads a file the agent CLI wrote. It follows no symbolic link, so a session
// cannot make the runner report a file of the device, and it reads at most 1 MiB.
func readOut(out, name string) ([]byte, bool) {
	path := filepath.Join(out, name)
	for _, p := range []string{out, path} {
		fi, err := os.Lstat(p)
		if err != nil || fi.Mode()&os.ModeSymlink != 0 || (p == path && !fi.Mode().IsRegular()) {
			return nil, false
		}
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, 1<<20))
	return b, err == nil
}
