package server

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/github"
	"github.com/ostendorf-cloud/argus/internal/precheck"
	"github.com/ostendorf-cloud/argus/internal/scheduler"
	"github.com/ostendorf-cloud/argus/internal/store"
)

// itemTimeout bounds everything one pass does for one work item, GitHub calls included.
const itemTimeout = 2 * time.Minute

// Run calls Tick every Config.Tick until ctx ends. Only one replica may run it.
func (s *Server) Run(ctx context.Context) {
	t := time.NewTicker(s.cfg.Tick)
	defer t.Stop()
	// From here on a decision that makes work due wakes the pass of its workspace.
	s.openWakes(ctx)
	defer func() {
		s.closeWakes()
		<-s.waitWakers()
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.Tick(ctx)
		}
	}
}

// Tick is one pass of the reconcile loop. It runs the pass of every active workspace. A
// workspace that needs a new sign in or is suspended is skipped. An error in one workspace
// never stops the pass for the others.
func (s *Server) Tick(ctx context.Context) {
	s.purgeSessions(ctx)
	// Users who left the allowlist lose access before the pass looks at their workspaces.
	if s.checkList != nil {
		if err := s.checkList(ctx); err != nil {
			s.log.Error("tick: check the allowlist", "error", err)
		}
	}
	workspaces, err := s.db.Workspaces(ctx)
	if err != nil {
		s.log.Error("tick: list workspaces", "error", err)
		return
	}
	for _, w := range workspaces {
		if ctx.Err() != nil {
			return
		}
		if w.State != store.WorkspaceActive {
			continue
		}
		ws, err := s.bind(ctx, w)
		if err != nil {
			s.log.Error("tick: workspace skipped", "workspace", w.ID, "error", err)
			continue
		}
		s.safeTick(ctx, ws)
	}
}

// safeTick runs the pass of one workspace. A panic in it is logged and ends the pass of this
// workspace only. The log line carries the workspace and the panic value, never a request,
// a token or a stack of arguments.
func (s *Server) safeTick(ctx context.Context, ws *wsCtx) {
	// One pass of a workspace at a time, whether the timer or a wake started it.
	ws.tickMu.Lock()
	defer ws.tickMu.Unlock()
	// A pass may have made a step of a device due, by a decision or by the end of a wait. The
	// polls that wait try again once it ends, never before: until then the item may not be due.
	defer ws.notifyPollsAfterPass(ctx)
	defer func() {
		if r := recover(); r != nil {
			s.log.Error("tick: the pass of a workspace panicked", "workspace", ws.id, "panic", fmt.Sprint(r))
		}
	}()
	ws.tick(ctx)
}

// notifyPollsAfterPass wakes the waiting polls when a step for a device is ready, and in
// batches. A pass that leaves no such step wakes nobody. The direct hint after a decision, see
// handoffAfter, stays as it is.
func (s *wsCtx) notifyPollsAfterPass(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	s.waitMu.Lock()
	n := len(s.waiting)
	s.waitMu.Unlock()
	if n == 0 {
		return
	}
	readCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	items, err := s.store.ListOpenWorkItems(readCtx)
	if err == nil && !slices.ContainsFunc(items, func(it core.WorkItem) bool {
		return it.Phase == core.PhaseReady && it.Next.OnDevice()
	}) {
		return
	}
	s.notifyPollsStaggered()
}

// sessionPurgeEvery is how often the loop deletes the login sessions that have expired.
const sessionPurgeEvery = time.Hour

// purgeSessions deletes expired login sessions, at most once per sessionPurgeEvery. An expired
// session grants nothing, so this only keeps the table small. The first pass after a start purges.
func (s *Server) purgeSessions(ctx context.Context) {
	now := s.now()
	s.purgeMu.Lock()
	due := s.lastPurge.IsZero() || now.Sub(s.lastPurge) >= sessionPurgeEvery
	if due {
		s.lastPurge = now
	}
	s.purgeMu.Unlock()
	if !due {
		return
	}
	s.purgeDeliveries(ctx, now)
	n, err := s.db.PurgeSessions(ctx, now)
	if err != nil {
		s.log.Error("tick: purge expired sessions", "error", err)
		return
	}
	if n > 0 {
		s.log.Info("expired login sessions deleted", "count", n)
	}
}

// tick is the pass of one workspace. It reads the state and does what the state asks for, so
// a crash between a decision and its action heals on the next pass. What the loop remembers
// about the items of the workspace ends with their wait for CI, and only a pass that ran to
// the end prunes it.
func (s *wsCtx) tick(ctx context.Context) {
	waiting := map[string]bool{}
	branchCards := map[string]bool{}
	// The upkeep belongs to the timer. A pass that a wake started only hands work on.
	if !s.woken {
		// A dead device frees its slot also during a pause.
		s.expireRuns(ctx)
		s.cleanup(ctx)
		// The check of the configuration repository runs in the background, also during a pause.
		s.startConfigSync(ctx)
		// So does the read of the agent files of the repositories.
		s.startRepoKnowledgeSweep(ctx)
		// The poll of the GitHub issues of the intake sources, also during a pause.
		s.startIntakePoll(ctx)
	}

	pauses, err := s.store.Pauses(ctx)
	if err != nil {
		s.logger().Error("tick: read pauses", "workspace", s.id, "error", err)
		return
	}
	if pauses.Global {
		return
	}
	repos, err := s.store.ListRepositories(ctx)
	if err != nil {
		s.logger().Error("tick: list repositories", "workspace", s.id, "error", err)
		return
	}
	byID := make(map[string]store.Repository, len(repos))
	for _, r := range repos {
		byID[r.ID] = r
	}
	items, err := s.store.ListWorkItemInfos(ctx, false)
	if err != nil {
		s.logger().Error("tick: list work items", "workspace", s.id, "error", err)
		return
	}
	live := s.liveHooks(ctx)
	for _, item := range items {
		if ctx.Err() != nil {
			return
		}
		// GitHub rejected the token during this pass. The workspace is in the state reauth
		// now, and the rest of the pass would only repeat the same refusal.
		if s.guard.rejected.Load() {
			return
		}
		waiting[item.ID] = item.Phase == core.PhaseWaitingCI
		if item.Phase == core.PhaseWaitingOwner && item.CardReason == core.CardBranchReady {
			branchCards[item.ID] = true
		}
		if item.Paused || pauses.Repositories[item.RepositoryID] {
			continue
		}
		if s.woken && (item.Phase == core.PhaseWaitingOwner || item.Phase == core.PhaseWaitingCI && !s.takePoke(item.ID)) {
			// A wake looks at a waiting item only when something poked it. The polling stays
			// with the timer.
			continue
		}
		if item.Phase == core.PhaseWaitingCI {
			// A repository with a working webhook is polled slowly, an event pokes the item.
			if !s.woken && s.pollSkipped(item, live[item.RepositoryID]) {
				continue
			}
			s.lastObserved[item.ID] = s.now()
		}
		itemCtx, cancel := context.WithTimeout(ctx, itemTimeout)
		err := s.reconcile(itemCtx, item, byID[item.RepositoryID])
		cancel()
		if err != nil {
			s.logger().Warn("tick: work item skipped", "work_item", item.ID, "phase", item.Phase, "step", item.Next, "error", err)
		}
	}
	// What the loop remembers about an item of this workspace ends with its wait for CI. The
	// memory of another workspace is not touched, whatever became of its pass.
	for id := range s.greenSeen {
		if !waiting[id] {
			delete(s.greenSeen, id)
		}
	}
	for id := range s.greenAt {
		if !waiting[id] {
			delete(s.greenAt, id)
		}
	}
	for id := range s.failingSince {
		if !waiting[id] {
			delete(s.failingSince, id)
		}
	}
	for id := range s.lastObserved {
		if !waiting[id] {
			delete(s.lastObserved, id)
		}
	}
	s.prunePokes(waiting)
	// The time of the last upstream check lives as long as the card of the branch is open. The
	// owner marking the work done or cancelling it ends it.
	s.upstreamMu.Lock()
	for id := range s.upstreamAt {
		if !branchCards[id] {
			delete(s.upstreamAt, id)
		}
	}
	s.upstreamMu.Unlock()
}

// expireRuns marks every run with an expired lease as lost and returns its step to the
// queue. It also frees an item whose run ended without an event, after a server crash.
func (s *wsCtx) expireRuns(ctx context.Context) {
	s.sweepLearnings(ctx)
	runs, err := s.store.ExpiredRuns(ctx)
	if err != nil {
		s.logger().Error("tick: expired runs", "error", err)
		return
	}
	for _, run := range runs {
		reason := "the device went silent, the lease expired"
		if err := s.store.MarkRunLost(ctx, run.ID, reason); err != nil {
			if !errors.Is(err, store.ErrNotRunning) {
				s.logger().Error("tick: mark run lost", "run", run.ID, "error", err)
			}
			continue
		}
		// The learnings step has one attempt and belongs to no work item state.
		if run.Step == core.StepLearnings {
			if err := s.store.FailLearningOfRun(ctx, run.ID, reason); err != nil {
				s.logger().Error("tick: fail the learnings of a lost run", "run", run.ID, "error", err)
			}
			continue
		}
		s.stepLost(ctx, run.WorkItemID, scheduler.Event{Kind: scheduler.EventLeaseExpired, Reason: reason,
			Msg: core.NewMsg("reason.leaseExpired")})
	}

	stranded, err := s.store.StrandedWorkItems(ctx, s.cfg.Lease)
	if err != nil {
		s.logger().Error("tick: stranded work items", "error", err)
		return
	}
	for _, id := range stranded {
		s.stepLost(ctx, id, scheduler.Event{Kind: scheduler.EventStepFailed, Reason: "the run ended without a result",
			Msg: core.NewMsg("reason.noResult")})
	}
}

// stepLost applies e. An item that is done or cancelled, or that moved on meanwhile, rejects
// the event, which is fine.
func (s *wsCtx) stepLost(ctx context.Context, itemID string, e scheduler.Event) {
	if _, err := s.apply(ctx, itemID, e); err != nil {
		s.logger().Info("tick: event ignored", "work_item", itemID, "event", e.Kind, "error", err)
	}
}

// reconcile moves one work item as far as its state allows in this pass.
func (s *wsCtx) reconcile(ctx context.Context, item store.WorkItemInfo, repo store.Repository) error {
	if item.Phase == core.PhaseWaitingChildren {
		return s.reconcileChildren(ctx, item)
	}
	if item.Phase == core.PhaseWaitingOwner {
		// Only the card of a pushed branch has something to look at: whether it landed upstream.
		s.maybeCheckUpstream(ctx, item, repo)
		return nil
	}
	if item.Phase == core.PhaseWaitingCI {
		if err := s.waitCI(ctx, item, repo); err != nil {
			return err
		}
		// A green CI result starts the pre-checks or the merge. Both follow in this pass.
		var err error
		if item, err = s.store.GetWorkItemInfo(ctx, item.ID); err != nil {
			return err
		}
	}
	if item.Phase != core.PhaseRunning {
		return nil
	}
	switch item.Next {
	case core.StepPrecheck:
		return s.runPrechecks(ctx, item, repo)
	case core.StepMerge:
		return s.merge(ctx, item, repo)
	}
	// A session step belongs to the runner.
	return nil
}

// reconcileChildren closes a parent when every slice is finished. It is done when at least
// one slice merged, and cancelled when none did.
func (s *wsCtx) reconcileChildren(ctx context.Context, item store.WorkItemInfo) error {
	children, err := s.store.ListChildren(ctx, item.ID)
	if err != nil {
		return err
	}
	var done, cancelled int
	for _, c := range children {
		switch c.Phase {
		case core.PhaseDone:
			done++
		case core.PhaseCancelled:
			cancelled++
		default:
			return nil
		}
	}
	if len(children) == 0 {
		return errors.New("a work item waits for slices and has none")
	}
	if done == 0 {
		_, err = s.apply(ctx, item.ID, scheduler.Event{Kind: scheduler.EventCancelled, Reason: "every slice was cancelled",
			Msg: core.NewMsg("reason.slicesCancelled")})
		return err
	}
	reason := fmt.Sprintf("%d of %d slices merged", done, len(children))
	m := core.NewMsg("reason.slicesMerged", "done", done, "total", len(children))
	if cancelled > 0 {
		reason += fmt.Sprintf(", %d cancelled", cancelled)
		m = core.NewMsg("reason.slicesMergedCancelled", "done", done, "total", len(children), "cancelled", cancelled)
	}
	_, err = s.apply(ctx, item.ID, scheduler.Event{Kind: scheduler.EventChildrenDone, Reason: reason, Msg: m})
	return err
}

// waitCI feeds what GitHub says about the pull request and its head commit to the scheduler
// and carries out the actions that follow.
func (s *wsCtx) waitCI(ctx context.Context, item store.WorkItemInfo, repo store.Repository) error {
	if item.Branch == "" || item.HeadSHA == "" {
		return errors.New("waiting for CI without a branch or a head commit")
	}
	e, err := s.observe(ctx, &item, repo)
	if err != nil {
		// One failed call changes nothing: the next pass tries again. A failure that lasts
		// longer than the grace counts as an unavailable CI result, so the owner hears of
		// a repository that is gone or a permission that is missing.
		delete(s.greenSeen, item.ID)
		since, failing := s.failingSince[item.ID]
		if !failing {
			s.failingSince[item.ID] = s.now()
			return err
		}
		if s.now().Sub(since) < s.cfg.CIGrace {
			return err
		}
		delete(s.failingSince, item.ID)
		e = &scheduler.Event{Kind: scheduler.EventCI, Gate: core.GateUnavailable, SHA: item.HeadSHA,
			Reason: "GitHub calls keep failing: " + err.Error(), Msg: core.NewMsg("reason.githubFailing", "error", err.Error())}
	} else {
		delete(s.failingSince, item.ID)
	}

	// CI can read green while later jobs are not registered yet. Only the second green
	// result in a row for the same head commit counts.
	green := e != nil && e.Kind == scheduler.EventCI && e.Gate == core.GateGreen
	switch {
	case !green:
		delete(s.greenSeen, item.ID)
		delete(s.greenAt, item.ID)
	case s.greenSeen[item.ID] != item.HeadSHA:
		s.greenSeen[item.ID] = item.HeadSHA
		s.greenAt[item.ID] = time.Now()
		// The second look comes after a short pause, not with the next pass of the timer.
		s.recheckSoon(item.ID)
		return nil
	case s.woken && time.Since(s.greenAt[item.ID]) < greenRecheck:
		// An event woke the pass too early for the second look. The timer of the first look
		// comes back at the end of the pause. The pass of the timer is a tick apart anyway.
		return nil
	default:
		delete(s.greenSeen, item.ID)
		delete(s.greenAt, item.ID)
	}
	if e == nil {
		return nil
	}

	actions, err := s.apply(ctx, item.ID, *e)
	if err != nil {
		return err
	}
	for _, a := range actions {
		switch a.Kind {
		case scheduler.ActionMarkReady:
			// A draft stays a draft. The scheduler does not ask for it, and this is the second lock.
			if repo.Policy.PullRequestMode != core.PullRequestReady {
				continue
			}
			if err := s.gh.MarkReady(ctx, repo.Name, item.PRNumber); err != nil {
				s.actionFailed(ctx, item.ID, a, err)
				continue
			}
			if _, err := s.apply(ctx, item.ID, scheduler.Event{Kind: scheduler.EventMarkedReady, SHA: a.SHA}); err != nil {
				return err
			}
		case scheduler.ActionRerunCI:
			if err := s.gh.RerunFailed(ctx, repo.Name, a.SHA); err != nil {
				s.actionFailed(ctx, item.ID, a, err)
				continue
			}
			if err := s.store.SetCIWaitSince(ctx, item.ID, s.now().UTC()); err != nil {
				return err
			}
		}
	}
	return nil
}

// observe makes sure the pull request exists and reads it and the CI result of the head
// commit. It returns the event that follows, or nil when there is nothing to decide yet.
// It stores the number of a new pull request in item.
func (s *wsCtx) observe(ctx context.Context, item *store.WorkItemInfo, repo store.Repository) (*scheduler.Event, error) {
	fork := repo.Policy.Fork
	if repo.Policy.PullRequestMode == core.PullRequestNone {
		return s.observeBranch(ctx, item, repo)
	}
	if item.PRNumber == 0 {
		var (
			pr    github.PR
			found bool
			err   error
		)
		if fork == "" {
			pr, found, err = s.gh.FindPR(ctx, repo.Name, item.Branch)
		} else {
			pr, found, err = s.gh.FindForkPR(ctx, repo.Name, fork, item.Branch)
		}
		if err != nil {
			return nil, fmt.Errorf("find pull request: %w", err)
		}
		if !found {
			if pr, err = s.gh.CreateDraftPR(ctx, repo.Name, pullHead(fork, item.Branch), repo.DefaultBranch,
				prTitle(item.CommitType, item.GitHubTitle()), prBodyFor(item.Body, item.GitHubTitle(), item.PlannedPaths)); err != nil {
				return nil, fmt.Errorf("create pull request: %w", err)
			}
		}
		if err := s.store.SetPRNumber(ctx, item.ID, pr.Number); err != nil {
			return nil, err
		}
		item.PRNumber = pr.Number
	}
	pr, err := s.gh.GetPR(ctx, repo.Name, item.PRNumber)
	if err != nil {
		return nil, fmt.Errorf("get pull request: %w", err)
	}
	if pr.Merged || pr.State == "closed" {
		// Argus never merges here. A merge by somebody else after the approval is the end of
		// the work, not a cancel. A close is a cancel as before.
		// Only the commit the review approved counts. A merge of more commits than that was not
		// reviewed, so it cancels as before.
		if pr.Merged && !repo.Policy.Merges() && item.Next == core.StepMerge && item.ApprovedSHA != "" && pr.HeadSHA == item.ApprovedSHA {
			if err := s.store.AppendAudit(ctx, item.ID, "pull_request_merged", pr.HeadSHA, "pull request merged outside Argus",
				core.NewMsg("reason.prMergedOutside")); err != nil {
				return nil, err
			}
			return &scheduler.Event{Kind: scheduler.EventMergedOutside, SHA: pr.HeadSHA}, nil
		}
		reason, m := "pull request closed outside Argus", core.NewMsg("reason.prClosedOutside")
		if pr.Merged {
			reason, m = "pull request merged outside Argus", core.NewMsg("reason.prMergedOutside")
		}
		// The scheduler knows only the owner as the source of a cancel. The audit log says why.
		if err := s.store.AppendAudit(ctx, item.ID, "pull_request_closed", pr.HeadSHA, reason, m); err != nil {
			return nil, err
		}
		return &scheduler.Event{Kind: scheduler.EventCancelled, Reason: reason, Msg: m}, nil
	}
	if pr.HeadSHA != item.HeadSHA {
		return &scheduler.Event{Kind: scheduler.EventHeadMoved, SHA: pr.HeadSHA, Reason: "the head of the pull request moved",
			Msg: core.NewMsg("reason.headMoved")}, nil
	}

	// An approved change that somebody else merges needs no more CI. The pull request is ready
	// already, or it stays a draft. The wait ends with the merge or the close, which the
	// reads above notice.
	if awaitsOutside(item, repo.Policy) {
		return nil, nil
	}
	ci, err := s.gh.CI(ctx, repo.Name, item.HeadSHA)
	if err != nil {
		return nil, fmt.Errorf("read CI: %w", err)
	}
	e := &scheduler.Event{Kind: scheduler.EventCI, SHA: item.HeadSHA}
	switch ci.State {
	case github.CIGreen:
		e.Gate = core.GateGreen
	case github.CIRed:
		e.Gate = core.GateRed
		e.CIFailure = scheduler.CIFailureCode
		if ci.Infrastructure {
			e.CIFailure = scheduler.CIFailureInfrastructure
		}
		e.Reason = ci.Summary
	case github.CINone:
		// A commit without any check may just be too fresh. Only after the grace it counts.
		if item.CIWaitSince == nil {
			return nil, s.store.SetCIWaitSince(ctx, item.ID, s.now().UTC())
		}
		if s.now().Sub(*item.CIWaitSince) < s.cfg.CIGrace {
			return nil, nil
		}
		e.Gate = core.GateUnavailable
		e.Reason, e.Msg = "no check reported", core.NewMsg("reason.noCheck")
	default:
		return nil, nil
	}
	return e, nil
}

// actionFailed tells the scheduler that an action on GitHub failed.
func (s *wsCtx) actionFailed(ctx context.Context, itemID string, a scheduler.Action, cause error) {
	s.logger().Warn("action failed", "work_item", itemID, "action", a.Kind, "error", cause)
	e := scheduler.Event{Kind: scheduler.EventActionFailed, Action: a.Kind, SHA: a.SHA, Reason: cause.Error()}
	if _, err := s.apply(ctx, itemID, e); err != nil {
		s.logger().Error("apply action_failed", "work_item", itemID, "action", a.Kind, "error", err)
	}
}

// finding renders one pre-check finding as "check file:line: message".
func finding(f precheck.Finding) string {
	out := f.Check
	if f.File != "" {
		out += " " + f.File
		if f.Line > 0 {
			out += fmt.Sprintf(":%d", f.Line)
		}
	}
	return out + ": " + f.Message
}

// agentConfigNames are the files that steer an agent, wherever they lie in the tree.
var agentConfigNames = []string{"CLAUDE.md", "CLAUDE.local.md", "AGENTS.md", ".mcp.json"}

// agentConfigDirs are the directories whose content steers an agent: .claude for the claude
// CLI, .agents for the skills that a repository carries for every agent.
var agentConfigDirs = []string{".claude", ".agents"}

// agentConfig reports whether p is configuration an agent session loads by itself: a file
// with one of the agentConfigNames, or anything inside a directory named .claude or .agents.
// dir is that directory, or empty. Names compare without case, as some file systems do.
func agentConfig(p string) (dir string, ok bool) {
	parts := strings.Split(p, "/")
	for i, part := range parts {
		if slices.ContainsFunc(agentConfigDirs, func(d string) bool { return strings.EqualFold(part, d) }) {
			return strings.Join(parts[:i+1], "/"), true
		}
	}
	for _, name := range agentConfigNames {
		if strings.EqualFold(parts[len(parts)-1], name) {
			return "", true
		}
	}
	return "", false
}

// agentConfigFindings lists the files of the diff that change agent configuration without
// the plan naming them. The reviewer runs in a checkout of the change, so such a file
// would steer the review of the change that brings it. A planned parent directory is not
// enough: the plan must name the file itself, or a directory at or below its .claude or
// .agents directory.
//
// The planned path .claude/skills, written without a wildcard or a trailing slash, names the
// link of that name and nothing below it. A link in .claude or .agents is accepted only as
// .claude/skills with the target ../.agents/skills, whatever the plan says. The target of a
// link is the one added line of its diff.
func agentConfigFindings(raw string, planned []string) []precheck.Finding {
	diff, err := precheck.Parse(raw)
	if err != nil {
		// precheck.CheckRaw reports a diff that does not parse as unavailable.
		return nil
	}
	named := func(file, dir string) bool {
		for _, q := range planned {
			q = strings.TrimSpace(q)
			// A bare .claude/skills is the link and has no content to name.
			linkOnly := !strings.HasSuffix(q, "/") && !strings.HasSuffix(q, "/**") && !strings.HasSuffix(q, "/*") &&
				strings.TrimPrefix(path.Clean("/"+q), "/") == allowedLink
			q = strings.TrimSuffix(strings.TrimSuffix(q, "/**"), "/*")
			q = strings.TrimPrefix(path.Clean("/"+q), "/")
			if q == file {
				return true
			}
			inside := q == dir || strings.HasPrefix(q, dir+"/")
			if dir != "" && inside && !linkOnly && strings.HasPrefix(file, q+"/") {
				return true
			}
		}
		return false
	}
	var out []precheck.Finding
	seen := map[string]bool{}
	for _, f := range diff.Files {
		// A rename counts on both sides: it removes one configuration and adds another.
		for _, p := range []string{f.OldPath, f.NewPath} {
			dir, ok := agentConfig(p)
			if p == "" || seen[p] || !ok || named(p, dir) {
				continue
			}
			seen[p] = true
			out = append(out, precheck.Finding{Check: "agent-config", Severity: precheck.SeverityRed, File: p,
				Message: "changes agent configuration"})
		}
		if msg := linkProblem(f); msg != "" {
			out = append(out, precheck.Finding{Check: "agent-config-link", Severity: precheck.SeverityRed, File: f.NewPath, Message: msg})
		}
	}
	return out
}

// allowedLink and allowedTarget are the one link a repository may add in an agent configuration
// directory: the .claude CLI finds the skills of .agents through it.
const (
	allowedLink   = ".claude/skills"
	allowedTarget = "../.agents/skills"
)

// linkProblem says what is wrong with a symbolic link that a file of the diff adds or changes
// as agent configuration: inside a .claude or .agents directory, or under one of the names
// CLAUDE.md, CLAUDE.local.md, AGENTS.md and .mcp.json. It is empty for any other file and for
// the two accepted links: .claude/skills to ../.agents/skills, and a CLAUDE.md to AGENTS.md
// next to it. The reverse, an AGENTS.md that points at CLAUDE.md, is not accepted.
func linkProblem(f precheck.File) string {
	if f.NewPath == "" {
		return ""
	}
	if _, ok := agentConfig(f.NewPath); !ok {
		return ""
	}
	// A rename or copy without any change shows neither the mode nor the content, so a link
	// cannot be told from a file. That holds inside a configuration directory and for a file
	// that takes the name of an instruction file, such as CLAUDE.md, even when the plan names it.
	moved := f.Status == precheck.StatusRenamed || (f.Status == precheck.StatusAdded && f.OldPath != "")
	if moved && f.NewMode == "" && f.IndexMode == "" {
		return "a renamed or copied file in agent configuration whose mode the diff does not show"
	}
	if !f.IsLink() {
		return ""
	}
	target, shown := f.LinkTarget()
	if !shown {
		return "a link in agent configuration whose target the diff does not show"
	}
	resolved := path.Join(path.Dir(f.NewPath), target)
	if path.IsAbs(target) || resolved == ".." || strings.HasPrefix(resolved, "../") {
		return "a link in agent configuration points outside the repository"
	}
	if f.NewPath == allowedLink && target == allowedTarget {
		return ""
	}
	if path.Base(f.NewPath) == "CLAUDE.md" && target == "AGENTS.md" {
		return ""
	}
	return "a link in agent configuration, only " + allowedLink + " to " + allowedTarget + " and CLAUDE.md to AGENTS.md are accepted"
}

// runPrechecks checks the diff and the commits of the pull request in code and stores the
// notes for the reviewer.
func (s *wsCtx) runPrechecks(ctx context.Context, item store.WorkItemInfo, repo store.Repository) error {
	action := scheduler.Action{Kind: scheduler.ActionRunPrechecks, SHA: item.HeadSHA}
	diff, err := s.changeDiff(ctx, item, repo)
	if err != nil {
		s.actionFailed(ctx, item.ID, action, err)
		return nil
	}
	report := precheck.CheckRaw(diff, precheck.Plan{Paths: item.PlannedPaths, Generated: item.GeneratedPaths, Limits: item.Limits})
	if config := agentConfigFindings(diff, item.PlannedPaths); len(config) > 0 && report.Gate != core.GateUnavailable {
		report.Findings = append(report.Findings, config...)
		report.Gate = core.GateRed
	}
	// The settings of the repository bind the real diff, whatever the plan names.
	if found := policyFindings(diff, repo.Policy); len(found) > 0 && report.Gate != core.GateUnavailable {
		report.Findings = append(report.Findings, found...)
		report.Gate = core.GateRed
	}
	// The attached files are compared byte for byte with the diff.
	if report.Gate != core.GateUnavailable {
		attached, err := s.attachedFindings(ctx, item, repo, diff)
		if err != nil {
			return err
		}
		if len(attached) > 0 {
			report.Findings = append(report.Findings, attached...)
			report.Gate = core.GateRed
		}
	}
	if report.Gate != core.GateUnavailable {
		commits, err := s.changeCommits(ctx, item, repo)
		if err != nil && !errors.Is(err, github.ErrTooManyCommits) {
			s.actionFailed(ctx, item.ID, action, err)
			return nil
		}
		// err above may hold ErrTooManyCommits, which the switch below reads, so the identity
		// has an error of its own.
		identity, identityErr := s.identityOf(ctx, repo.ID)
		if identityErr != nil {
			return identityErr
		}
		red, pending := commitFindings(commits, identity)
		if text := subjectCardText(red); text != "" {
			m := subjectCardMsg(commits, identity)
			// The commits of the pull request are pushed. No session can rewrite them, and the
			// runner refuses to push such a subject, so this is the owner's to fix. A rework
			// loop would only repeat it.
			_, err := s.apply(ctx, item.ID, scheduler.Event{Kind: scheduler.EventSubjectFailed, SHA: item.HeadSHA, Reason: text, Msg: m})
			return err
		}
		if bad := unverifiedCommits(commits); len(bad) > 0 {
			// Only the owner can fix a signature GitHub does not verify.
			e, serr := s.signatureEvent(ctx, item, repo, commits, bad, err == nil)
			if serr != nil {
				return serr
			}
			_, serr = s.apply(ctx, item.ID, e)
			return serr
		}
		switch {
		case len(red) > 0:
			report.Findings = append(report.Findings, red...)
			report.Gate = core.GateRed
		case report.Gate == core.GateRed:
			// The diff is red already. What is still open about the commits changes nothing.
		case err != nil:
			report.Gate, report.Reason = core.GateUnavailable, "the commits cannot be checked: "+err.Error()
		case len(commits) == 0:
			report.Gate, report.Reason = core.GateUnavailable, "the pull request lists no commits"
		case len(pending) > 0:
			report.Gate, report.Reason = core.GateUnavailable, strings.Join(pending, "\n")
		}
	}

	var red, notes []string
	for _, f := range report.Findings {
		if f.Severity == precheck.SeverityRed {
			red = append(red, "- "+finding(f))
			continue
		}
		notes = append(notes, fmt.Sprintf("- [%s] %s", f.Severity, finding(f)))
	}
	text := "CI is green on commit " + item.HeadSHA + "."
	if len(notes) > 0 {
		text += "\nPre-check notes:\n" + strings.Join(notes, "\n")
	}
	if err := s.store.SetReviewNotes(ctx, item.ID, text); err != nil {
		return err
	}

	e := scheduler.Event{Kind: scheduler.EventPrecheck, Gate: report.Gate, SHA: item.HeadSHA}
	switch report.Gate {
	case core.GateRed:
		e.Reason = strings.Join(red, "\n")
	case core.GateUnavailable:
		e.Reason = report.Reason
	}
	_, err = s.apply(ctx, item.ID, e)
	return err
}

// numberClashAtMerge reads the pending record files of the work item and the diff of the pull
// request and checks the numbers of the records against the default branch as it is now. It
// returns the findings as text and the message that names the number and the file of the first
// one, or "" when no number is taken.
func (s *wsCtx) numberClashAtMerge(ctx context.Context, item store.WorkItemInfo, repo store.Repository) (string, core.Msg, error) {
	files, err := s.store.PendingWorkItemFiles(ctx, item.ID)
	if err != nil {
		return "", core.Msg{}, err
	}
	hasRecord := false
	for _, f := range files {
		hasRecord = hasRecord || f.Kind == store.FileKindDecision
	}
	if !hasRecord {
		return "", core.Msg{}, nil
	}
	raw, err := s.changeDiff(ctx, item, repo)
	if err != nil {
		return "", core.Msg{}, err
	}
	d, err := precheck.Parse(raw)
	if err != nil {
		return "", core.Msg{}, nil
	}
	found, err := s.recordNumberClashes(ctx, repo, d, files)
	if err != nil || len(found) == 0 {
		return "", core.Msg{}, err
	}
	lines := make([]string, 0, len(found))
	for _, c := range found {
		lines = append(lines, "- "+finding(c.finding))
	}
	text := "a decision record takes a number that is used on the default branch now:\n" + strings.Join(lines, "\n")
	return text, core.NewMsg("why.mergeNumberTaken", "number", found[0].number, "file", found[0].file), nil
}

// merge merges the pull request. The scheduler asked for it: approve and green CI on the head.
func (s *wsCtx) merge(ctx context.Context, item store.WorkItemInfo, repo store.Repository) error {
	// The scheduler does not ask for a merge when the settings forbid it. This is the second
	// lock: Argus never merges a pull request of a repository that says so.
	if !repo.Policy.Merges() {
		s.actionFailed(ctx, item.ID, scheduler.Action{Kind: scheduler.ActionMerge, SHA: item.HeadSHA},
			errors.New("the settings of the repository do not allow Argus to merge"))
		return nil
	}
	action := scheduler.Action{Kind: scheduler.ActionMerge, SHA: item.HeadSHA}
	merged := scheduler.Event{Kind: scheduler.EventMerged, SHA: item.HeadSHA}
	pr, err := s.gh.GetPR(ctx, repo.Name, item.PRNumber)
	if err != nil {
		s.actionFailed(ctx, item.ID, action, err)
		return nil
	}
	if !pr.Merged {
		// The owner may have changed the title of the pull request. It still is the subject
		// as long as it is a Conventional Commit.
		identity, err := s.identityOf(ctx, repo.ID)
		if err != nil {
			return err
		}
		// The default branch may have moved since the pre-check of this head. A record that takes
		// a number which another record uses now goes back to a round of rework.
		taken, takenMsg, err := s.numberClashAtMerge(ctx, item, repo)
		if err != nil {
			s.actionFailed(ctx, item.ID, action, err)
			return nil
		}
		if taken != "" {
			_, err = s.apply(ctx, item.ID, scheduler.Event{Kind: scheduler.EventMergeNumberTaken, SHA: item.HeadSHA, Reason: taken, Msg: takenMsg})
			return err
		}
		title, message := squashCommit(pr.Title, item.CommitType, item.GitHubTitle(), item.Body, item.PRNumber, identity)
		err = s.gh.Merge(ctx, repo.Name, item.PRNumber, item.HeadSHA, title, message)
		if errors.Is(err, github.ErrMergeBlocked) {
			_, err = s.apply(ctx, item.ID, scheduler.Event{Kind: scheduler.EventMergeBlocked, SHA: item.HeadSHA, Reason: err.Error()})
			return err
		}
		if err != nil {
			s.actionFailed(ctx, item.ID, action, err)
			return nil
		}
	}
	_, err = s.apply(ctx, item.ID, merged)
	if err == nil {
		// The merge may have changed the agent files. The read runs in the background.
		// The context of the item ends with this pass, the read must outlive it.
		s.startRepoRefresh(context.WithoutCancel(ctx), repo, true)
	}
	return err
}
