package server

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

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
	// branchPrefix starts the name of every branch Argus creates.
	branchPrefix = "argus/"
	// cancelComment is what the pull request of a cancelled item gets.
	cancelComment = "Cancelled in Argus."
)

// cleanup finishes what a cancel leaves open, and deletes the work items the owner asked to
// delete. It runs also during a pause: the owner asked for it, and it starts no work.
func (s *Server) cleanup(ctx context.Context) {
	jobs, err := s.store.ListCleanups(ctx, s.now())
	if err != nil {
		s.log.Error("tick: list cleanups", "error", err)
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
		s.log.Error("tick: list delete requests", "error", err)
		return
	}
	for _, id := range ids {
		switch err := s.store.DeleteWorkItem(ctx, id, false); {
		case err == nil:
			s.log.Info("work item deleted", "work_item", id)
		case errors.Is(err, store.ErrDeleteBusy):
			// A slice or a run is not finished yet.
		case errors.Is(err, store.ErrCleanupFailed):
			// The cleanup gave up. The item stays, so the owner sees what is left and decides.
			if err := s.store.ClearDeleteRequest(ctx, id); err != nil {
				s.log.Error("tick: clear delete request", "work_item", id, "error", err)
				continue
			}
			s.audit(ctx, id, "delete_stopped", "the cleanup at GitHub failed, the work item is not deleted: retry the cleanup or delete it anyway")
		default:
			// The request cannot be met, for example because an open item waits for this one.
			s.log.Warn("tick: delete skipped", "work_item", id, "error", err)
		}
	}
}

// cleanupItem closes the pull request of a cancelled item and deletes its branch. A failed
// call changes nothing: the next pass tries again, up to maxCleanupAttempts times.
func (s *Server) cleanupItem(ctx context.Context, job store.CleanupJob) {
	done, err := s.cleanupGitHub(ctx, job)
	if err == nil {
		// Without a branch nothing was touched and there is nothing to look at again.
		finish := s.store.FinishCleanup
		if job.Branch == "" {
			finish = s.store.FinishVerify
		}
		if err := finish(ctx, job.ID); err != nil {
			s.log.Error("tick: finish cleanup", "work_item", job.ID, "error", err)
			return
		}
		if len(done) > 0 {
			s.audit(ctx, job.ID, "cleanup", strings.Join(done, ", "))
		}
		return
	}
	s.log.Warn("tick: cleanup failed", "work_item", job.ID, "attempt", job.Attempts+1, "error", err)
	reason := fmt.Sprintf("try %d of %d: %v", job.Attempts+1, maxCleanupAttempts, err)
	if job.Attempts+1 < maxCleanupAttempts {
		reason += fmt.Sprintf(" (next try in %s)", cleanupBackoff[min(job.Attempts, len(cleanupBackoff)-1)])
	}
	if len(done) > 0 {
		reason = strings.Join(done, ", ") + "; " + reason
	}
	s.audit(ctx, job.ID, "cleanup_failed", reason)
	next := s.now().Add(cleanupBackoff[min(job.Attempts, len(cleanupBackoff)-1)])
	gaveUp, ferr := s.store.FailCleanup(ctx, job.ID, maxCleanupAttempts, next)
	if ferr != nil {
		s.log.Error("tick: count failed cleanup", "work_item", job.ID, "error", ferr)
		return
	}
	if gaveUp {
		s.audit(ctx, job.ID, "cleanup_gave_up", "the pull request or the branch may still be open at GitHub, close or delete it by hand")
	}
}

// verifyCleanup looks once more at the branch of a cleaned up item, one pass after the
// delete. A runner whose run was marked lost may still hold a token and push late. When the
// branch is back it is deleted once more and the timeline says so. That is the last look.
func (s *Server) verifyCleanup(ctx context.Context, job store.CleanupJob) {
	exists, err := s.gh.BranchExists(ctx, job.RepositoryName, job.Branch)
	if err == nil && exists {
		if job.Branch != branchPrefix+job.ID || job.Branch == job.DefaultBranch {
			err = fmt.Errorf("the stored branch %q is not the branch of the work item", job.Branch)
		} else {
			err = s.gh.DeleteBranch(ctx, job.RepositoryName, job.Branch)
		}
		if err == nil {
			s.audit(ctx, job.ID, "cleanup_branch_returned", "branch "+job.Branch+" existed again after the cleanup, deleted once more")
		}
	}
	if err != nil {
		s.log.Warn("tick: verify cleanup failed", "work_item", job.ID, "error", err)
		s.audit(ctx, job.ID, "cleanup_verify_failed", fmt.Sprintf("branch %s: %v", job.Branch, err))
	}
	// One extra pass only, whatever it found.
	if err := s.store.FinishVerify(ctx, job.ID); err != nil {
		s.log.Error("tick: finish verify", "work_item", job.ID, "error", err)
	}
}

// audit writes a timeline row. A failure is logged and changes nothing.
func (s *Server) audit(ctx context.Context, id, event, reason string) {
	if err := s.store.AppendAudit(ctx, id, event, "", reason); err != nil {
		s.log.Error("tick: append audit", "work_item", id, "event", event, "error", err)
	}
}

// cleanupGitHub closes the open pull request of the item and deletes its branch. It touches
// only the pull request and the branch Argus stored for the item, and only a branch named
// "argus/" plus the id of the item that is not the default branch. done lists what it did.
func (s *Server) cleanupGitHub(ctx context.Context, job store.CleanupJob) (done []string, err error) {
	branch := job.Branch
	if branch == "" {
		// The item never reached a session that pushes.
		return nil, nil
	}
	if branch != branchPrefix+job.ID || branch == job.DefaultBranch {
		return nil, fmt.Errorf("the stored branch %q is not the branch of the work item, nothing is touched", branch)
	}
	number := job.PRNumber
	if number == 0 {
		// The pull request may exist although the number was not stored.
		pr, found, err := s.gh.FindPR(ctx, job.RepositoryName, branch)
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
			if pr.Head != branch || !strings.EqualFold(pr.HeadRepo, job.RepositoryName) {
				return nil, fmt.Errorf("pull request #%d has the head %q of %q, not %q of %q, it stays open",
					number, pr.Head, pr.HeadRepo, branch, job.RepositoryName)
			}
			if err := s.gh.ClosePR(ctx, job.RepositoryName, number); err != nil {
				return nil, err
			}
			done = append(done, fmt.Sprintf("pull request #%d closed", number))
			// The comment is a courtesy. The pull request is closed, a retry would not post it.
			if err := s.gh.CommentPR(ctx, job.RepositoryName, number, cancelComment); err != nil {
				s.log.Warn("tick: comment on the closed pull request failed", "work_item", job.ID, "error", err)
			}
		}
	}
	if err := s.gh.DeleteBranch(ctx, job.RepositoryName, branch); err != nil {
		return done, err
	}
	return append(done, "branch "+branch+" deleted"), nil
}
