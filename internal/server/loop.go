package server

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/github"
	"github.com/ostendorf-cloud/argus/internal/precheck"
	"github.com/ostendorf-cloud/argus/internal/scheduler"
	"github.com/ostendorf-cloud/argus/internal/store"
)

// Run calls Tick every Config.Tick until ctx ends. Only one replica may run it.
func (s *Server) Run(ctx context.Context) {
	t := time.NewTicker(s.cfg.Tick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.Tick(ctx)
		}
	}
}

// Tick is one pass of the reconcile loop. It reads the state and does what the state asks
// for, so a crash between a decision and its action heals on the next pass.
// An error of one work item never stops the pass for the others.
func (s *Server) Tick(ctx context.Context) {
	pauses, err := s.store.Pauses(ctx)
	if err != nil {
		s.log.Error("tick: read pauses", "error", err)
		return
	}
	if pauses.Global {
		return
	}
	s.expireRuns(ctx)

	repos, err := s.store.ListRepositories(ctx)
	if err != nil {
		s.log.Error("tick: list repositories", "error", err)
		return
	}
	byID := make(map[string]store.Repository, len(repos))
	for _, r := range repos {
		byID[r.ID] = r
	}
	items, err := s.store.ListWorkItemInfos(ctx, false)
	if err != nil {
		s.log.Error("tick: list work items", "error", err)
		return
	}
	for _, item := range items {
		if ctx.Err() != nil {
			return
		}
		if item.Paused || pauses.Repositories[item.RepositoryID] {
			continue
		}
		if err := s.reconcile(ctx, item, byID[item.RepositoryID]); err != nil {
			s.log.Warn("tick: work item skipped", "work_item", item.ID, "phase", item.Phase, "step", item.Next, "error", err)
		}
	}
}

// expireRuns marks every run with an expired lease as lost and returns its step to the
// queue. It also frees an item whose run ended without an event, after a server crash.
func (s *Server) expireRuns(ctx context.Context) {
	runs, err := s.store.ExpiredRuns(ctx)
	if err != nil {
		s.log.Error("tick: expired runs", "error", err)
		return
	}
	for _, run := range runs {
		reason := "the device went silent, the lease expired"
		if err := s.store.MarkRunLost(ctx, run.ID, reason); err != nil {
			if !errors.Is(err, store.ErrNotRunning) {
				s.log.Error("tick: mark run lost", "run", run.ID, "error", err)
			}
			continue
		}
		s.stepLost(ctx, run.WorkItemID, scheduler.Event{Kind: scheduler.EventLeaseExpired, Reason: reason})
	}

	stranded, err := s.store.StrandedWorkItems(ctx, s.cfg.Lease)
	if err != nil {
		s.log.Error("tick: stranded work items", "error", err)
		return
	}
	for _, id := range stranded {
		s.stepLost(ctx, id, scheduler.Event{Kind: scheduler.EventStepFailed, Reason: "the run ended without a result"})
	}
}

// stepLost applies e. An item that is done or cancelled, or that moved on meanwhile, rejects
// the event, which is fine.
func (s *Server) stepLost(ctx context.Context, itemID string, e scheduler.Event) {
	if _, err := s.apply(ctx, itemID, e); err != nil {
		s.log.Info("tick: event ignored", "work_item", itemID, "event", e.Kind, "error", err)
	}
}

// reconcile moves one work item as far as its state allows in this pass.
func (s *Server) reconcile(ctx context.Context, item store.WorkItemInfo, repo store.Repository) error {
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

// waitCI makes sure the pull request exists and feeds the CI result of the head commit to
// the scheduler. A GitHub error is returned and changes nothing: the next pass tries again.
func (s *Server) waitCI(ctx context.Context, item store.WorkItemInfo, repo store.Repository) error {
	if item.Branch == "" || item.HeadSHA == "" {
		return errors.New("waiting for CI without a branch or a head commit")
	}
	if item.PRNumber == 0 {
		pr, found, err := s.gh.FindPR(ctx, repo.Name, item.Branch)
		if err != nil {
			return fmt.Errorf("find pull request: %w", err)
		}
		if !found {
			if pr, err = s.gh.CreateDraftPR(ctx, repo.Name, item.Branch, repo.DefaultBranch, item.Title, item.Body); err != nil {
				return fmt.Errorf("create pull request: %w", err)
			}
		}
		if err := s.store.SetPRNumber(ctx, item.ID, pr.Number); err != nil {
			return err
		}
		item.PRNumber = pr.Number
	}
	pr, err := s.gh.GetPR(ctx, repo.Name, item.PRNumber)
	if err != nil {
		return fmt.Errorf("get pull request: %w", err)
	}
	if pr.Merged || pr.State == "closed" {
		reason := "pull request closed outside Argus"
		if pr.Merged {
			reason = "pull request merged outside Argus"
		}
		// The scheduler knows only the owner as the source of a cancel. The audit log says why.
		if err := s.store.AppendAudit(ctx, item.ID, "pull_request_closed", pr.HeadSHA, reason); err != nil {
			return err
		}
		_, err := s.apply(ctx, item.ID, scheduler.Event{Kind: scheduler.EventCancelled, Reason: reason})
		return err
	}
	if pr.HeadSHA != item.HeadSHA {
		_, err := s.apply(ctx, item.ID, scheduler.Event{Kind: scheduler.EventHeadMoved, SHA: pr.HeadSHA,
			Reason: "the head of the pull request moved"})
		return err
	}

	ci, err := s.gh.CI(ctx, repo.Name, item.HeadSHA)
	if err != nil {
		return fmt.Errorf("read CI: %w", err)
	}
	e := scheduler.Event{Kind: scheduler.EventCI, SHA: item.HeadSHA}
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
			return s.store.SetCIWaitSince(ctx, item.ID, s.now().UTC())
		}
		if s.now().Sub(*item.CIWaitSince) < s.cfg.CIGrace {
			return nil
		}
		e.Gate = core.GateUnavailable
		e.Reason = "no check reported"
	default:
		return nil
	}
	actions, err := s.apply(ctx, item.ID, e)
	if err != nil {
		return err
	}
	for _, a := range actions {
		switch a.Kind {
		case scheduler.ActionMarkReady:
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

// actionFailed tells the scheduler that an action on GitHub failed.
func (s *Server) actionFailed(ctx context.Context, itemID string, a scheduler.Action, cause error) {
	s.log.Warn("action failed", "work_item", itemID, "action", a.Kind, "error", cause)
	e := scheduler.Event{Kind: scheduler.EventActionFailed, Action: a.Kind, SHA: a.SHA, Reason: cause.Error()}
	if _, err := s.apply(ctx, itemID, e); err != nil {
		s.log.Error("apply action_failed", "work_item", itemID, "action", a.Kind, "error", err)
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

// runPrechecks checks the diff of the pull request in code and stores the notes for the reviewer.
func (s *Server) runPrechecks(ctx context.Context, item store.WorkItemInfo, repo store.Repository) error {
	action := scheduler.Action{Kind: scheduler.ActionRunPrechecks, SHA: item.HeadSHA}
	diff, err := s.gh.Diff(ctx, repo.Name, item.PRNumber)
	if err != nil {
		s.actionFailed(ctx, item.ID, action, err)
		return nil
	}
	report := precheck.CheckRaw(diff, precheck.Plan{Paths: item.PlannedPaths, Generated: item.GeneratedPaths, Limits: item.Limits})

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

// merge merges the pull request. The scheduler asked for it: approve and green CI on the head.
func (s *Server) merge(ctx context.Context, item store.WorkItemInfo, repo store.Repository) error {
	action := scheduler.Action{Kind: scheduler.ActionMerge, SHA: item.HeadSHA}
	merged := scheduler.Event{Kind: scheduler.EventMerged, SHA: item.HeadSHA}
	pr, err := s.gh.GetPR(ctx, repo.Name, item.PRNumber)
	if err != nil {
		s.actionFailed(ctx, item.ID, action, err)
		return nil
	}
	if !pr.Merged {
		err = s.gh.Merge(ctx, repo.Name, item.PRNumber, item.HeadSHA)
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
	return err
}
