package server

import (
	"context"
	"fmt"
	"time"

	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/github"
	"github.com/ostendorf-cloud/argus/internal/scheduler"
	"github.com/ostendorf-cloud/argus/internal/store"
)

const (
	// upstreamCheckEvery is how often the loop asks GitHub whether a branch landed upstream.
	upstreamCheckEvery = 24 * time.Hour
	// upstreamRetryAfter is the wait after a failed check.
	upstreamRetryAfter = time.Hour
	// upstreamCheckTimeout bounds the one call of a check.
	upstreamCheckTimeout = 20 * time.Second
)

// awaitsOutside reports whether the work item is approved and waits for somebody else to merge
// or close its pull request: Argus does not merge, and the pull request is ready or is to stay
// a draft.
func awaitsOutside(item *store.WorkItemInfo, p core.RepositoryPolicy) bool {
	return !p.Merges() && item.Phase == core.PhaseWaitingCI && item.Next == core.StepMerge &&
		item.ApprovedSHA != "" && item.ApprovedSHA == item.HeadSHA &&
		(item.Ready || p.PullRequestMode == core.PullRequestDraft)
}

// observeBranch is observe for a repository without pull requests: it reads the head of the
// pushed branch and counts CI as green. Nothing runs CI on a branch that no pull request
// carries, so the pre-checks and the review are the gates.
func (s *wsCtx) observeBranch(ctx context.Context, item *store.WorkItemInfo, repo store.Repository) (*scheduler.Event, error) {
	head, err := s.gh.BranchHead(ctx, repo.Policy.PushRepository(repo.Name), item.Branch)
	if err != nil {
		return nil, fmt.Errorf("read the branch: %w", err)
	}
	if head != item.HeadSHA {
		return &scheduler.Event{Kind: scheduler.EventHeadMoved, SHA: head, Reason: "the head of the branch moved",
			Msg: core.NewMsg("reason.headMoved")}, nil
	}
	return &scheduler.Event{Kind: scheduler.EventCI, SHA: item.HeadSHA, Gate: core.GateGreen}, nil
}

// changeDiff reads the diff of the change: the diff of the pull request, or the comparison of
// the branch with the base when the repository has no pull requests.
func (s *wsCtx) changeDiff(ctx context.Context, item store.WorkItemInfo, repo store.Repository) (string, error) {
	if repo.Policy.PullRequestMode != core.PullRequestNone {
		return s.gh.Diff(ctx, repo.Name, item.PRNumber)
	}
	var out string
	err := s.atHead(ctx, item, repo, func() (err error) {
		base, head := compareHeads(repo.Name, repo.DefaultBranch, repo.Policy.Fork, item.Branch)
		out, err = s.gh.CompareDiff(ctx, repo.Name, base, head)
		return err
	})
	return out, err
}

// atHead runs a comparison of the branch and fails when the branch is not at the head commit of
// the work item before the comparison or after it. The compare endpoint takes branch names
// across a fork, so the head commit is checked around the call: what was compared is what the
// item holds, or nothing counts.
func (s *wsCtx) atHead(ctx context.Context, item store.WorkItemInfo, repo store.Repository, compare func() error) error {
	push := repo.Policy.PushRepository(repo.Name)
	check := func(when string) error {
		head, err := s.gh.BranchHead(ctx, push, item.Branch)
		if err != nil {
			return fmt.Errorf("read the branch %s the comparison: %w", when, err)
		}
		if head != item.HeadSHA {
			return fmt.Errorf("the branch %s is at %s %s the comparison, the work item holds %s", item.Branch, head, when, item.HeadSHA)
		}
		return nil
	}
	if err := check("before"); err != nil {
		return err
	}
	if err := compare(); err != nil {
		return err
	}
	return check("after")
}

// changeCommits lists the commits of the change, like changeDiff reads its diff.
func (s *wsCtx) changeCommits(ctx context.Context, item store.WorkItemInfo, repo store.Repository) ([]github.Commit, error) {
	if repo.Policy.PullRequestMode != core.PullRequestNone {
		return s.gh.Commits(ctx, repo.Name, item.PRNumber)
	}
	var out []github.Commit
	err := s.atHead(ctx, item, repo, func() (err error) {
		base, head := compareHeads(repo.Name, repo.DefaultBranch, repo.Policy.Fork, item.Branch)
		out, err = s.gh.CompareCommits(ctx, repo.Name, base, head)
		return err
	})
	return out, err
}

// maybeCheckUpstream starts the daily check for a work item that waits on the card of its
// branch and whose repository ends such work when the branch landed upstream. The loop never
// waits for it: the call runs in the background with its own deadline, and it is one call per
// item and day.
func (s *wsCtx) maybeCheckUpstream(ctx context.Context, item store.WorkItemInfo, repo store.Repository) {
	p := repo.Policy
	if item.CardReason != core.CardBranchReady || p.PullRequestMode != core.PullRequestNone ||
		p.BranchDone != core.BranchDoneUpstream || item.Branch == "" {
		return
	}
	now := s.now()
	s.upstreamMu.Lock()
	last, seen := s.upstreamAt[item.ID]
	due := !seen || now.Sub(last) >= upstreamCheckEvery
	if due {
		s.upstreamAt[item.ID] = now
	}
	s.upstreamMu.Unlock()
	if !due {
		return
	}
	bg := context.WithoutCancel(ctx)
	s.background.Add(1)
	go func() {
		defer s.background.Done()
		if err := s.checkUpstream(bg, item, repo); err != nil {
			s.logger().Warn("check whether the branch landed upstream", "work_item", item.ID, "error", err)
			// A failed call is tried again after the back-off, not on every pass: an error that
			// lasts, such as a fork that is gone, must not call GitHub all the time.
			s.upstreamMu.Lock()
			s.upstreamAt[item.ID] = s.now().Add(upstreamRetryAfter - upstreamCheckEvery)
			s.upstreamMu.Unlock()
		}
	}()
}

// checkUpstream asks GitHub once whether the branch is part of the default branch of the
// upstream repository and ends the work item when it is. A branch that landed by squash or
// rebase has other commits upstream and is not seen: the owner marks that work done.
func (s *wsCtx) checkUpstream(ctx context.Context, item store.WorkItemInfo, repo store.Repository) error {
	ctx, cancel := context.WithTimeout(ctx, upstreamCheckTimeout)
	defer cancel()
	base, head := compareHeads(repo.Name, repo.DefaultBranch, repo.Policy.Fork, item.Branch)
	status, err := s.gh.CompareStatus(ctx, repo.Name, base, head)
	if err != nil {
		return err
	}
	// The branch is behind the default branch, or identical to it, when the default branch
	// contains every commit of the branch.
	if status != "behind" && status != "identical" {
		// A squash or a rebase merge writes new commits. Its trace is a merged pull request
		// from the branch. This is the second and last call of the day.
		merged, err := s.gh.HasMergedPR(ctx, repo.Name, repo.Policy.PushRepository(repo.Name), item.Branch)
		if err != nil {
			return err
		}
		if !merged {
			return nil
		}
	}
	if _, err = s.apply(ctx, item.ID, scheduler.Event{Kind: scheduler.EventLanded, SHA: item.HeadSHA}); err != nil {
		return err
	}
	// The work item is done, so its time of the last check is not needed any more.
	s.upstreamMu.Lock()
	delete(s.upstreamAt, item.ID)
	s.upstreamMu.Unlock()
	return nil
}
