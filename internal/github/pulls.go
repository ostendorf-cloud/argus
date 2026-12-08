package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// prJSON is the part of a REST pull request this package reads.
type prJSON struct {
	Number   int     `json:"number"`
	Title    string  `json:"title"`
	NodeID   string  `json:"node_id"`
	HTMLURL  string  `json:"html_url"`
	State    string  `json:"state"`
	Draft    bool    `json:"draft"`
	Merged   bool    `json:"merged"`
	MergedAt *string `json:"merged_at"`
	Head     struct {
		Ref string `json:"ref"`
		SHA string `json:"sha"`
		// Repo is null when the head repository, a fork, was deleted.
		Repo *struct {
			FullName string `json:"full_name"`
		} `json:"repo"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`
}

// pr converts the REST form. The list endpoint has no "merged" field, so merged_at counts too.
func (p prJSON) pr() PR {
	headRepo := ""
	if p.Head.Repo != nil {
		headRepo = p.Head.Repo.FullName
	}
	return PR{
		Number:   p.Number,
		Title:    p.Title,
		NodeID:   p.NodeID,
		URL:      p.HTMLURL,
		HeadSHA:  p.Head.SHA,
		Head:     p.Head.Ref,
		HeadRepo: headRepo,
		Base:     p.Base.Ref,
		Draft:    p.Draft,
		State:    p.State,
		Merged:   p.Merged || (p.MergedAt != nil && *p.MergedAt != ""),
	}
}

// FindPR returns the open pull request whose head is branch of the same repository, if any.
func (c *Client) FindPR(ctx context.Context, repo, branch string) (PR, bool, error) {
	r, err := parseRepo(repo)
	if err != nil {
		return PR{}, false, err
	}
	query := url.Values{
		"head":     {r.owner + ":" + branch},
		"state":    {"open"},
		"per_page": {"100"},
	}
	var list []prJSON
	if err := c.call(ctx, r, http.MethodGet, pathf(r, "/pulls", query), nil, &list); err != nil {
		return PR{}, false, fmt.Errorf("find pull request of %s on %s: %w", branch, repo, err)
	}
	for _, p := range list {
		// GitHub ignores a head filter it cannot parse, so the branch is checked again here.
		// The head must live in the repository itself: a fork may carry the same branch name.
		if p.Head.Ref == branch && p.Head.Repo != nil && strings.EqualFold(p.Head.Repo.FullName, repo) {
			return p.pr(), true, nil
		}
	}
	return PR{}, false, nil
}

// CreateDraftPR opens a draft pull request from head into base.
func (c *Client) CreateDraftPR(ctx context.Context, repo, head, base, title, body string) (PR, error) {
	r, err := parseRepo(repo)
	if err != nil {
		return PR{}, err
	}
	in := map[string]any{"title": title, "head": head, "base": base, "body": body, "draft": true}
	var out prJSON
	if err := c.call(ctx, r, http.MethodPost, r.path("/pulls"), in, &out); err != nil {
		return PR{}, fmt.Errorf("create draft pull request of %s on %s: %w", head, repo, err)
	}
	return out.pr(), nil
}

// GetPR loads one pull request.
func (c *Client) GetPR(ctx context.Context, repo string, number int) (PR, error) {
	r, err := parseRepo(repo)
	if err != nil {
		return PR{}, err
	}
	var out prJSON
	if err := c.call(ctx, r, http.MethodGet, r.path(fmt.Sprintf("/pulls/%d", number)), nil, &out); err != nil {
		return PR{}, fmt.Errorf("get pull request %s#%d: %w", repo, number, err)
	}
	return out.pr(), nil
}

// Diff returns the unified diff of the pull request. A diff above 20 MB is an error.
func (c *Client) Diff(ctx context.Context, repo string, number int) (string, error) {
	r, err := parseRepo(repo)
	if err != nil {
		return "", err
	}
	raw, err := c.callRaw(ctx, r, http.MethodGet, r.path(fmt.Sprintf("/pulls/%d", number)), acceptDiff, nil, c.diffLimit)
	if err != nil {
		return "", fmt.Errorf("diff of %s#%d: %w", repo, number, err)
	}
	return string(raw), nil
}

const markReadyMutation = `mutation($id: ID!) {
  markPullRequestReadyForReview(input: {pullRequestId: $id}) {
    pullRequest { isDraft }
  }
}`

// MarkReady turns a draft pull request into a ready one. A pull request that is ready
// already is no error. It uses GraphQL, the REST API cannot do this.
func (c *Client) MarkReady(ctx context.Context, repo string, number int) error {
	r, err := parseRepo(repo)
	if err != nil {
		return err
	}
	pr, err := c.GetPR(ctx, repo, number)
	if err != nil {
		return fmt.Errorf("mark ready: %w", err)
	}
	if !pr.Draft {
		return nil
	}
	in := map[string]any{
		"query":     markReadyMutation,
		"variables": map[string]string{"id": pr.NodeID},
	}
	raw, err := c.callRaw(ctx, r, http.MethodPost, "/graphql", acceptJSON, in, jsonLimit)
	if err != nil {
		return fmt.Errorf("mark %s#%d ready: %w", repo, number, err)
	}
	var out struct {
		Errors []struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return fmt.Errorf("mark %s#%d ready: decode response: %w", repo, number, err)
	}
	if len(out.Errors) == 0 {
		return nil
	}
	// GraphQL reports errors in the body of a 200 response.
	msgs := make([]string, 0, len(out.Errors))
	notFound := false
	for _, e := range out.Errors {
		msgs = append(msgs, e.Message)
		notFound = notFound || e.Type == "NOT_FOUND"
	}
	msg := strings.Join(msgs, "; ")
	if len(msg) > maxMessage {
		msg = msg[:maxMessage] + "..."
	}
	if notFound {
		return fmt.Errorf("mark %s#%d ready: %w: %s", repo, number, ErrNotFound, msg)
	}
	return fmt.Errorf("mark %s#%d ready: %s", repo, number, msg)
}

// commitJSON is the part of a commit of a pull request this package reads.
type commitJSON struct {
	SHA     string            `json:"sha"`
	Parents []json.RawMessage `json:"parents"`
	Commit  struct {
		Message   string `json:"message"`
		Author    person `json:"author"`
		Committer person `json:"committer"`
		// Verification is what GitHub found about the signature of the commit.
		Verification struct {
			Verified bool   `json:"verified"`
			Reason   string `json:"reason"`
		} `json:"verification"`
	} `json:"commit"`
}

// person is the author or committer as git recorded it.
type person struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

// Commits lists the commits of the pull request, oldest first, with what GitHub found
// about their signatures. GitHub lists at most 250: a pull request that reaches that
// number gets ErrTooManyCommits, because the rest cannot be seen.
func (c *Client) Commits(ctx context.Context, repo string, number int) ([]Commit, error) {
	r, err := parseRepo(repo)
	if err != nil {
		return nil, err
	}
	var all []Commit
	for page := 1; len(all) < maxPRCommits; page++ {
		var list []commitJSON
		path := pathf(r, fmt.Sprintf("/pulls/%d/commits", number), pageQuery(page, nil))
		if err := c.call(ctx, r, http.MethodGet, path, nil, &list); err != nil {
			return nil, fmt.Errorf("commits of %s#%d: %w", repo, number, err)
		}
		for _, x := range list {
			all = append(all, Commit{
				SHA: x.SHA, Message: x.Commit.Message,
				AuthorName: x.Commit.Author.Name, AuthorEmail: x.Commit.Author.Email,
				CommitterName: x.Commit.Committer.Name, CommitterEmail: x.Commit.Committer.Email,
				Verified: x.Commit.Verification.Verified, Reason: x.Commit.Verification.Reason,
				Parents: len(x.Parents),
			})
		}
		if len(list) < perPage && len(all) < maxPRCommits {
			return all, nil
		}
	}
	return nil, fmt.Errorf("commits of %s#%d: %w", repo, number, ErrTooManyCommits)
}

// mergeMethod is how every pull request is merged. Squash is a rule of the owner, not a
// choice per call: one signed commit per pull request on the default branch.
const mergeMethod = "squash"

// maxPRCommits is the most commits GitHub lists for one pull request.
const maxPRCommits = 250

// Merge squash merges the pull request when its head still is sha. title and message
// become the subject and the body of the squash commit, both are required: without them
// GitHub would build the commit from the pull request and the messages of its commits.
// It returns ErrMergeBlocked with GitHub's message when GitHub answers 405, 409 or 422.
func (c *Client) Merge(ctx context.Context, repo string, number int, sha, title, message string) error {
	r, err := parseRepo(repo)
	if err != nil {
		return err
	}
	if sha == "" || title == "" || message == "" {
		return errors.New("merge: the head sha, the commit title and the commit message are required")
	}
	in := map[string]string{"merge_method": mergeMethod, "sha": sha, "commit_title": title, "commit_message": message}
	var out struct {
		Merged  bool   `json:"merged"`
		Message string `json:"message"`
	}
	err = c.call(ctx, r, http.MethodPut, r.path(fmt.Sprintf("/pulls/%d/merge", number)), in, &out)
	switch statusOf(err) {
	case http.StatusMethodNotAllowed, http.StatusConflict, http.StatusUnprocessableEntity:
		return fmt.Errorf("merge %s#%d: %w: %s", repo, number, ErrMergeBlocked, messageOf(err))
	}
	if err != nil {
		return fmt.Errorf("merge %s#%d: %w", repo, number, err)
	}
	if !out.Merged {
		return fmt.Errorf("merge %s#%d: GitHub reports the pull request as not merged: %s", repo, number, out.Message)
	}
	return nil
}

// ClosePR closes the pull request without merging it. A pull request that is closed
// already is no error.
func (c *Client) ClosePR(ctx context.Context, repo string, number int) error {
	r, err := parseRepo(repo)
	if err != nil {
		return err
	}
	in := map[string]string{"state": "closed"}
	if err := c.call(ctx, r, http.MethodPatch, r.path(fmt.Sprintf("/pulls/%d", number)), in, nil); err != nil {
		return fmt.Errorf("close pull request %s#%d: %w", repo, number, err)
	}
	return nil
}

// CommentPR adds a comment to the pull request. Pull requests share the comments of issues.
func (c *Client) CommentPR(ctx context.Context, repo string, number int, body string) error {
	r, err := parseRepo(repo)
	if err != nil {
		return err
	}
	in := map[string]string{"body": body}
	if err := c.call(ctx, r, http.MethodPost, r.path(fmt.Sprintf("/issues/%d/comments", number)), in, nil); err != nil {
		return fmt.Errorf("comment on %s#%d: %w", repo, number, err)
	}
	return nil
}

// branchPath is the path of a branch ref below suffix, "/git/ref/heads/<branch>" for example.
// Each segment is escaped, the slashes of the name stay.
func branchPath(r repoRef, kind, branch string) (string, error) {
	if branch == "" || strings.HasPrefix(branch, "/") || strings.HasSuffix(branch, "/") || strings.Contains(branch, "..") {
		return "", fmt.Errorf("%q is not a branch name", branch)
	}
	parts := strings.Split(branch, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return r.path("/git/" + kind + "/heads/" + strings.Join(parts, "/")), nil
}

// BranchExists reports whether the branch exists in the repository.
func (c *Client) BranchExists(ctx context.Context, repo, branch string) (bool, error) {
	r, err := parseRepo(repo)
	if err != nil {
		return false, err
	}
	path, err := branchPath(r, "ref", branch)
	if err != nil {
		return false, fmt.Errorf("look up branch of %s: %w", repo, err)
	}
	err = c.call(ctx, r, http.MethodGet, path, nil, nil)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, ErrNotFound):
		return false, nil
	}
	return false, fmt.Errorf("look up branch %s of %s: %w", branch, repo, err)
}

// DeleteBranch deletes a branch of the repository. GitHub answers 422 for a branch that
// does not exist and for the default branch, so the message tells them apart. A branch that
// is gone already is no error.
func (c *Client) DeleteBranch(ctx context.Context, repo, branch string) error {
	r, err := parseRepo(repo)
	if err != nil {
		return err
	}
	path, err := branchPath(r, "refs", branch)
	if err != nil {
		return fmt.Errorf("delete branch of %s: %w", repo, err)
	}
	err = c.call(ctx, r, http.MethodDelete, path, nil, nil)
	switch {
	case err == nil, errors.Is(err, ErrNotFound):
		return nil
	case statusOf(err) == http.StatusUnprocessableEntity && strings.Contains(strings.ToLower(messageOf(err)), "does not exist"):
		return nil
	}
	return fmt.Errorf("delete branch %s of %s: %w", branch, repo, err)
}
