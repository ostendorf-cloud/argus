package server

import (
	"context"
	"fmt"
	"strconv"

	"github.com/ostendorf-cloud/argus/internal/commitrules"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/store"
)

// maxBranchTries is how many names a work item tries for its branch: the plain name, then
// the name with -2, -3 and so on.
const maxBranchTries = 20

// numberedSlug appends "-n" to the slug for n above one. The slug is shortened to make room.
func numberedSlug(slug string, n int) string {
	if n <= 1 {
		return slug
	}
	suffix := "-" + strconv.Itoa(n)
	return commitrules.CutSlug(slug, commitrules.MaxSlug-len(suffix)) + suffix
}

// moveToNextBranch handles a create push that the runner refused because the branch exists
// although no run of the item recorded its creation. That happens when a human made the
// branch meanwhile, or when an earlier push succeeded and its report was lost. Nothing is
// adopted and nothing is deleted: the item takes the next free name for its next attempt, and
// the timeline names the leftover so the owner can delete it by hand.
func (s *wsCtx) moveToNextBranch(ctx context.Context, itemID string) {
	item, err := s.store.GetWorkItemInfo(ctx, itemID)
	if err != nil || item.BranchCreated || item.Branch == "" {
		if err != nil {
			s.logger().Error("move to the next branch", "work_item", itemID, "error", err)
		}
		return
	}
	repo, err := s.store.GetRepository(ctx, item.RepositoryID)
	if err != nil {
		s.logger().Error("move to the next branch", "work_item", itemID, "error", err)
		return
	}
	// The error text comes from the runner and may hold session output, and a network error
	// carries the same marker. Only a branch that exists at GitHub is a leftover. When it does
	// not, or GitHub cannot say, the name stays and the normal retry runs.
	exists, err := s.gh.BranchExists(ctx, repo.Policy.PushRepository(repo.Name), item.Branch)
	if err != nil {
		s.logger().Warn("move to the next branch: check the branch", "work_item", itemID, "branch", item.Branch, "error", err)
		return
	}
	if !exists {
		return
	}
	leftover := item.Branch
	if err := s.store.SetBranch(ctx, itemID, ""); err != nil {
		s.logger().Error("move to the next branch", "work_item", itemID, "error", err)
		return
	}
	item.Branch = ""
	var m core.Msg
	next, err := s.pickBranch(ctx, item, repo)
	if err != nil {
		// The next job picks again and fails with the reason if no name is free.
		s.logger().Warn("no next branch name", "work_item", itemID, "error", err)
		next = "none yet"
		m = core.NewMsg("audit.branchExistsNoNext", "leftover", leftover)
	} else {
		m = core.NewMsg("audit.branchExists", "leftover", leftover, "next", next)
	}
	s.audit(ctx, itemID, "branch_exists", fmt.Sprintf("branch %s exists at GitHub and no push of this work item is recorded for it. "+
		"It is not used and not deleted: delete it by hand if it is a leftover. The next attempt uses %s.", leftover, next), m)
}

// pickBranch chooses the branch of a work item that has none yet and stores it. The name is
// `<type>/<slug>`. It is free when no open work item of the repository holds it and it does
// not exist at GitHub: a branch that exists is never reused or adopted. When the plain name
// is taken, the next free numbered name is chosen.
func (s *wsCtx) pickBranch(ctx context.Context, item store.WorkItemInfo, repo store.Repository) (string, error) {
	typ := commitType(item.CommitType)
	slug := item.BranchSlug
	if slug == "" {
		// An item made before the naming rule has no slug. The title gives one.
		slug = commitrules.Slugify(item.GitHubTitle())
	}
	if !commitrules.ValidSlug(slug) {
		return "", fmt.Errorf("the work item has no usable branch slug (%q) and its title gives none", slug)
	}
	for n := 1; n <= maxBranchTries; n++ {
		name := commitrules.BranchName(typ, numberedSlug(slug, n))
		if err := commitrules.CheckBranch(name); err != nil {
			return "", err
		}
		used, err := s.store.BranchInUse(ctx, item.RepositoryID, name)
		if err != nil {
			return "", err
		}
		if used {
			continue
		}
		exists, err := s.gh.BranchExists(ctx, repo.Policy.PushRepository(repo.Name), name)
		if err != nil {
			return "", fmt.Errorf("check the branch %s at GitHub: %w", name, err)
		}
		if exists {
			continue
		}
		claimed, err := s.store.ClaimBranch(ctx, item.ID, name)
		if err != nil {
			return "", err
		}
		if claimed {
			return name, nil
		}
	}
	return "", fmt.Errorf("no free branch name: %s and its numbered variants up to -%d are taken in %s, so rename the branch slug of the work item or delete the old branches",
		commitrules.BranchName(typ, slug), maxBranchTries, repo.Name)
}
