package server

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ostendorf-cloud/argus/internal/commitrules"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/github"
	"github.com/ostendorf-cloud/argus/internal/store"
)

// cleanupBackoff is the wait after the first, second, and so on failed try of a cleanup. The
// last failed try gives up, so its wait is never used.
var cleanupBackoff = []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour, 4 * time.Hour}

const (
	// maxCleanupAttempts is how often the loop tries to clean up at GitHub. Then the cleanup
	// counts as failed and the owner sees why in the timeline.
	maxCleanupAttempts = 5
	// legacyBranchPrefix started the name of every branch before the naming rule. The cleanup
	// still deletes such a branch of an item that recorded its creation.
	legacyBranchPrefix = "argus/"
)

// branchRefusal says why the branch of a cleanup must not be deleted, or returns "". Only a
// branch that a push of Argus created for the item qualifies, under the exact name stored
// for it. The default branch and the names that conventionally hold shared history never do.
func branchRefusal(job store.CleanupJob) string {
	switch {
	case !job.BranchCreated:
		return "no push of the work item created it"
	case commitrules.Protected(job.Branch, job.DefaultBranch):
		return "it is the default branch or a protected name"
	case commitrules.CheckBranch(job.Branch) != nil && job.Branch != legacyBranchPrefix+job.ID:
		return "it is not a branch name the work item gets"
	}
	return ""
}

// refusal is branchRefusal plus the check that no other open work item of the repository
// holds the name now. A cancelled item frees its name, and a new item may have taken it
// before the cleanup or its second look runs.
func (s *wsCtx) refusal(ctx context.Context, job store.CleanupJob) (string, error) {
	if why := branchRefusal(job); why != "" {
		return why, nil
	}
	held, err := s.store.BranchHeldByOther(ctx, job.RepositoryID, job.Branch, job.ID)
	if err != nil {
		return "", err
	}
	if held {
		return "another open work item of the repository holds the name now", nil
	}
	return "", nil
}

// ownsBranch reports whether the cleanup has anything to do at GitHub: the item has a branch
// that a push of its own created.
func ownsBranch(job store.CleanupJob) bool {
	return job.Branch != "" && job.BranchCreated
}

// cleanup finishes what a cancel leaves open, and deletes the work items the owner asked to
// delete. It runs also during a pause: the owner asked for it, and it starts no work.
func (s *wsCtx) cleanup(ctx context.Context) {
	jobs, err := s.store.ListCleanups(ctx, s.now())
	if err != nil {
		s.logger().Error("tick: list cleanups", "error", err)
		return
	}
	for _, job := range jobs {
		if ctx.Err() != nil {
			return
		}
		// The runner may still push to the branch. It stops with the next heartbeat, or the
		// lease expires. Only then is the branch safe to delete.
		if job.Running && !job.Verify {
			continue
		}
		itemCtx, cancel := context.WithTimeout(ctx, itemTimeout)
		if job.Verify {
			s.verifyCleanup(itemCtx, job)
		} else {
			s.cleanupItem(itemCtx, job)
		}
		cancel()
	}
	ids, err := s.store.ListDeleteRequests(ctx)
	if err != nil {
		s.logger().Error("tick: list delete requests", "error", err)
		return
	}
	for _, id := range ids {
		switch err := s.store.DeleteWorkItem(ctx, id, false); {
		case err == nil:
			s.logger().Info("work item deleted", "work_item", id)
		case errors.Is(err, store.ErrDeleteBusy):
			// A slice or a run is not finished yet.
		case errors.Is(err, store.ErrCleanupFailed):
			// The cleanup gave up. The item stays, so the owner sees what is left and decides.
			if err := s.store.ClearDeleteRequest(ctx, id); err != nil {
				s.logger().Error("tick: clear delete request", "work_item", id, "error", err)
				continue
			}
			s.audit(ctx, id, "delete_stopped", "the cleanup at GitHub failed, the work item is not deleted: retry the cleanup or delete it anyway",
				core.NewMsg("audit.deleteStopped"))
		default:
			// The request cannot be met, for example because an open item waits for this one.
			s.logger().Warn("tick: delete skipped", "work_item", id, "error", err)
		}
	}
}

// cleanupItem closes the pull request of a cancelled item and deletes its branch. A failed
// call changes nothing: the next pass tries again, up to maxCleanupAttempts times.
func (s *wsCtx) cleanupItem(ctx context.Context, job store.CleanupJob) {
	done, err := s.cleanupGitHub(ctx, job)
	if err == nil {
		// Without a branch nothing was touched and there is nothing to look at again.
		finish := s.store.FinishCleanup
		if !ownsBranch(job) {
			finish = s.store.FinishVerify
		}
		if err := finish(ctx, job.ID); err != nil {
			s.logger().Error("tick: finish cleanup", "work_item", job.ID, "error", err)
			return
		}
		if len(done) > 0 {
			s.audit(ctx, job.ID, "cleanup", joinDone(done), core.NewMsg("audit.cleanup", "done", doneMsgs(done)))
		}
		return
	}
	s.logger().Warn("tick: cleanup failed", "work_item", job.ID, "attempt", job.Attempts+1, "error", err)
	reason := fmt.Sprintf("try %d of %d: %v", job.Attempts+1, maxCleanupAttempts, err)
	wait := cleanupBackoff[min(job.Attempts, len(cleanupBackoff)-1)]
	m := core.NewMsg("audit.cleanupFailed", "try", job.Attempts+1, "max", maxCleanupAttempts, "error", err.Error())
	if job.Attempts+1 < maxCleanupAttempts {
		reason += fmt.Sprintf(" (next try in %s)", wait)
		m = core.NewMsg("audit.cleanupFailedRetry", "try", job.Attempts+1, "max", maxCleanupAttempts, "error", err.Error(),
			"minutes", int(wait.Minutes()))
	}
	if len(done) > 0 {
		reason = joinDone(done) + "; " + reason
		m = core.NewMsg("audit.cleanupFailedAfter", "done", doneMsgs(done), "failure", m)
	}
	s.audit(ctx, job.ID, "cleanup_failed", reason, m)
	next := s.now().Add(cleanupBackoff[min(job.Attempts, len(cleanupBackoff)-1)])
	gaveUp, ferr := s.store.FailCleanup(ctx, job.ID, maxCleanupAttempts, next)
	if ferr != nil {
		s.logger().Error("tick: count failed cleanup", "work_item", job.ID, "error", ferr)
		return
	}
	if gaveUp {
		s.audit(ctx, job.ID, "cleanup_gave_up", "the pull request or the branch may still be open at GitHub, close or delete it by hand",
			core.NewMsg("audit.cleanupGaveUp"))
	}
}

// verifyCleanup looks once more at the branch of a cleaned up item, one pass after the
// delete. A runner whose run was marked lost may still hold a token and push late. When the
// branch is back it is deleted once more and the timeline says so. That is the last look.
func (s *wsCtx) verifyCleanup(ctx context.Context, job store.CleanupJob) {
	if !ownsBranch(job) {
		if err := s.store.FinishVerify(ctx, job.ID); err != nil {
			s.logger().Error("tick: finish verify", "work_item", job.ID, "error", err)
		}
		return
	}
	policy, err := s.store.RepositoryPolicy(ctx, job.RepositoryID)
	if err != nil {
		s.logger().Warn("tick: verify cleanup failed", "work_item", job.ID, "error", err)
		return
	}
	pushRepo := policy.PushRepository(job.RepositoryName)
	exists, err := s.gh.BranchExists(ctx, pushRepo, job.Branch)
	if err == nil && exists {
		why, rerr := s.refusal(ctx, job)
		switch {
		case rerr != nil:
			err = rerr
		case why != "":
			err = fmt.Errorf("the stored branch %q is not deleted: %s", job.Branch, why)
		default:
			err = s.gh.DeleteBranch(ctx, pushRepo, job.Branch)
		}
		if err == nil {
			s.audit(ctx, job.ID, "cleanup_branch_returned", "branch "+job.Branch+" existed again after the cleanup, deleted once more",
				core.NewMsg("audit.cleanupBranchReturned", "branch", job.Branch))
		}
	}
	if err != nil {
		s.logger().Warn("tick: verify cleanup failed", "work_item", job.ID, "error", err)
		s.audit(ctx, job.ID, "cleanup_verify_failed", fmt.Sprintf("branch %s: %v", job.Branch, err),
			core.NewMsg("audit.cleanupVerifyFailed", "branch", job.Branch, "error", err.Error()))
	}
	// One extra pass only, whatever it found.
	if err := s.store.FinishVerify(ctx, job.ID); err != nil {
		s.logger().Error("tick: finish verify", "work_item", job.ID, "error", err)
	}
}

// audit writes a timeline row. A failure is logged and changes nothing.
// m is the reason as a message for the web app. The English reason stays the fallback.
func (s *wsCtx) audit(ctx context.Context, id, event, reason string, m core.Msg) {
	if err := s.store.AppendAudit(ctx, id, event, "", reason, m); err != nil {
		s.logger().Error("tick: append audit", "work_item", id, "event", event, "error", err)
	}
}

// doneStep is one thing the cleanup did at GitHub, as English text and as a message.
type doneStep struct {
	en string
	m  core.Msg
}

func joinDone(done []doneStep) string {
	parts := make([]string, 0, len(done))
	for _, d := range done {
		parts = append(parts, d.en)
	}
	return strings.Join(parts, ", ")
}

func doneMsgs(done []doneStep) []any {
	out := make([]any, 0, len(done))
	for _, d := range done {
		out = append(out, d.m)
	}
	return out
}

// cleanupGitHub closes the open pull request of the item and deletes its branch. It touches
// only the pull request and the branch Argus stored for the item, and only a branch that a
// push of Argus created, see branchRefusal. done lists what it did.
func (s *wsCtx) cleanupGitHub(ctx context.Context, job store.CleanupJob) (done []doneStep, err error) {
	branch := job.Branch
	if !ownsBranch(job) {
		// The item never reached a push that creates its branch, so there is nothing of ours.
		return nil, nil
	}
	why, err := s.refusal(ctx, job)
	if err != nil {
		return nil, err
	}
	if why != "" {
		return nil, fmt.Errorf("the stored branch %q is not deleted: %s, nothing is touched", branch, why)
	}
	// The branch lives in the fork when the repository has one, the pull request upstream.
	policy, err := s.store.RepositoryPolicy(ctx, job.RepositoryID)
	if err != nil {
		return nil, err
	}
	pushRepo := policy.PushRepository(job.RepositoryName)
	// Without a pull request mode Argus opened none, so it closes none and comments on none: a
	// pull request upstream from that branch is the work of the owner. A draft is closed only by
	// the number Argus stored for it, never one found by its head.
	number := job.PRNumber
	if policy.PullRequestMode == core.PullRequestNone {
		number = 0
	}
	if number == 0 && policy.PullRequestMode == core.PullRequestReady {
		// The pull request may exist although the number was not stored.
		var (
			pr    github.PR
			found bool
		)
		if policy.Fork == "" {
			pr, found, err = s.gh.FindPR(ctx, job.RepositoryName, branch)
		} else {
			pr, found, err = s.gh.FindForkPR(ctx, job.RepositoryName, policy.Fork, branch)
		}
		if err != nil {
			return nil, err
		}
		if found {
			number = pr.Number
		}
	}
	if number > 0 {
		pr, err := s.gh.GetPR(ctx, job.RepositoryName, number)
		switch {
		case errors.Is(err, github.ErrNotFound):
			// Gone already.
		case err != nil:
			return nil, err
		case pr.State == "open" && !pr.Merged:
			// Only a pull request from the branch of the item is closed.
			// The head must live in the repository itself: a fork may carry the same branch name.
			if pr.Head != branch || !strings.EqualFold(pr.HeadRepo, pushRepo) {
				return nil, fmt.Errorf("pull request #%d has the head %q of %q, not %q of %q, it stays open",
					number, pr.Head, pr.HeadRepo, branch, pushRepo)
			}
			if err := s.gh.ClosePR(ctx, job.RepositoryName, number); err != nil {
				return nil, err
			}
			done = append(done, doneStep{fmt.Sprintf("pull request #%d closed", number),
				core.NewMsg("cleanup.prClosed", "number", number)})
			// The comment is a courtesy. The pull request is closed, a retry would not post it.
			if err := s.gh.CommentPR(ctx, job.RepositoryName, number, closedComment); err != nil {
				s.logger().Warn("tick: comment on the closed pull request failed", "work_item", job.ID, "error", err)
			}
		}
	}
	if err := s.gh.DeleteBranch(ctx, pushRepo, branch); err != nil {
		return done, err
	}
	return append(done, doneStep{"branch " + branch + " deleted", core.NewMsg("cleanup.branchDeleted", "branch", branch)}), nil
}
