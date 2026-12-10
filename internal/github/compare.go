package github

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// The compare calls read a branch against a base without a pull request. They follow the
// endpoint "Compare two commits" of the GitHub REST API:
// https://docs.github.com/en/rest/commits/commits#compare-two-commits
// A comparison across a fork names both sides as "owner:branch". Without a fork, both are
// plain branch names of the repository.

// comparePath is the path of a comparison of head against base in repo, with a query.
func comparePath(r repoRef, base, head string, query url.Values) (string, error) {
	for _, ref := range []string{base, head} {
		if ref == "" || strings.Contains(ref, "...") || strings.ContainsAny(ref, " \t\n?#") {
			return "", fmt.Errorf("%q is not a branch to compare", ref)
		}
	}
	spec := strings.ReplaceAll(url.PathEscape(base+"..."+head), "%2F", "/")
	spec = strings.ReplaceAll(spec, "%3A", ":")
	p := r.path("/compare/" + spec)
	if len(query) > 0 {
		p += "?" + query.Encode()
	}
	return p, nil
}

// CompareDiff returns the unified diff of head against the merge base with base, like the diff
// of a pull request. A diff above the limit is an error.
func (c *Client) CompareDiff(ctx context.Context, repo, base, head string) (string, error) {
	r, err := parseRepo(repo)
	if err != nil {
		return "", err
	}
	path, err := comparePath(r, base, head, nil)
	if err != nil {
		return "", fmt.Errorf("diff of %s on %s: %w", head, repo, err)
	}
	raw, err := c.callRaw(ctx, r, http.MethodGet, path, acceptDiff, nil, c.diffLimit)
	if err != nil {
		return "", fmt.Errorf("diff of %s on %s: %w", head, repo, err)
	}
	return string(raw), nil
}

// CompareCommits lists the commits of head that base does not have, oldest first, with what
// GitHub found about their signatures. At most maxPRCommits are listed: more give
// ErrTooManyCommits, because the rest cannot be seen.
func (c *Client) CompareCommits(ctx context.Context, repo, base, head string) ([]Commit, error) {
	r, err := parseRepo(repo)
	if err != nil {
		return nil, err
	}
	var all []Commit
	for page := 1; len(all) < maxPRCommits; page++ {
		path, err := comparePath(r, base, head, pageQuery(page, nil))
		if err != nil {
			return nil, fmt.Errorf("commits of %s on %s: %w", head, repo, err)
		}
		var out struct {
			TotalCommits int          `json:"total_commits"`
			Commits      []commitJSON `json:"commits"`
		}
		if err := c.call(ctx, r, http.MethodGet, path, nil, &out); err != nil {
			return nil, fmt.Errorf("commits of %s on %s: %w", head, repo, err)
		}
		if out.TotalCommits > maxPRCommits {
			return nil, fmt.Errorf("commits of %s on %s: %w", head, repo, ErrTooManyCommits)
		}
		for _, x := range out.Commits {
			all = append(all, Commit{
				SHA: x.SHA, Message: x.Commit.Message,
				AuthorName: x.Commit.Author.Name, AuthorEmail: x.Commit.Author.Email,
				CommitterName: x.Commit.Committer.Name, CommitterEmail: x.Commit.Committer.Email,
				Verified: x.Commit.Verification.Verified, Reason: x.Commit.Verification.Reason,
				Parents: len(x.Parents),
			})
		}
		if len(out.Commits) < perPage || len(all) >= out.TotalCommits {
			return all, nil
		}
	}
	return all, nil
}

// CompareStatus returns the status of head against base: "ahead", "behind", "identical" or
// "diverged". It asks for one commit only, so the call stays small. A head that is "behind" or
// "identical" is part of the history of base.
func (c *Client) CompareStatus(ctx context.Context, repo, base, head string) (string, error) {
	r, err := parseRepo(repo)
	if err != nil {
		return "", err
	}
	path, err := comparePath(r, base, head, url.Values{"per_page": {"1"}})
	if err != nil {
		return "", fmt.Errorf("compare %s on %s: %w", head, repo, err)
	}
	var out struct {
		Status string `json:"status"`
	}
	if err := c.call(ctx, r, http.MethodGet, path, nil, &out); err != nil {
		return "", fmt.Errorf("compare %s on %s: %w", head, repo, err)
	}
	return out.Status, nil
}

// HasMergedPR reports whether repo has a merged pull request whose head is branch of headRepo,
// the repository the branch was pushed to: the repository itself or a fork. One call lists the
// closed pull requests of that head. A squash or a rebase merge leaves the commits of the branch
// out of the default branch, so the merged pull request is the only trace.
func (c *Client) HasMergedPR(ctx context.Context, repo, headRepo, branch string) (bool, error) {
	r, err := parseRepo(repo)
	if err != nil {
		return false, err
	}
	h, err := parseRepo(headRepo)
	if err != nil {
		return false, err
	}
	// A head names one branch, so one page is the usual answer. A branch with more closed pull
	// requests than a page is read page by page, up to maxMergedPRPages.
	for page := 1; page <= maxMergedPRPages; page++ {
		query := pageQuery(page, url.Values{"head": {h.owner + ":" + branch}, "state": {"closed"}})
		var list []prJSON
		if err := c.call(ctx, r, http.MethodGet, pathf(r, "/pulls", query), nil, &list); err != nil {
			return false, fmt.Errorf("find merged pull request of %s from %s on %s: %w", branch, headRepo, repo, err)
		}
		for _, p := range list {
			if p.pr().Merged && p.Head.Ref == branch && p.Head.Repo != nil && strings.EqualFold(p.Head.Repo.FullName, headRepo) {
				return true, nil
			}
		}
		if len(list) < perPage {
			break
		}
	}
	return false, nil
}

// maxMergedPRPages bounds the pages HasMergedPR reads.
const maxMergedPRPages = 5

// FindForkPR returns the open pull request of repo whose head is branch of the fork, if any.
// A pull request from another repository with the same branch name never counts.
func (c *Client) FindForkPR(ctx context.Context, repo, fork, branch string) (PR, bool, error) {
	r, err := parseRepo(repo)
	if err != nil {
		return PR{}, false, err
	}
	f, err := parseRepo(fork)
	if err != nil {
		return PR{}, false, err
	}
	query := url.Values{
		"head":     {f.owner + ":" + branch},
		"state":    {"open"},
		"per_page": {"100"},
	}
	var list []prJSON
	if err := c.call(ctx, r, http.MethodGet, pathf(r, "/pulls", query), nil, &list); err != nil {
		return PR{}, false, fmt.Errorf("find pull request of %s from %s on %s: %w", branch, fork, repo, err)
	}
	for _, p := range list {
		if p.Head.Ref == branch && p.Head.Repo != nil && strings.EqualFold(p.Head.Repo.FullName, fork) {
			return p.pr(), true, nil
		}
	}
	return PR{}, false, nil
}
