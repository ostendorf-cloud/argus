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
	return PR{
		Number:  p.Number,
		NodeID:  p.NodeID,
		URL:     p.HTMLURL,
		HeadSHA: p.Head.SHA,
		Head:    p.Head.Ref,
		Base:    p.Base.Ref,
		Draft:   p.Draft,
		State:   p.State,
		Merged:  p.Merged || (p.MergedAt != nil && *p.MergedAt != ""),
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

// Merge squash merges the pull request when its head still is sha. It returns
// ErrMergeBlocked with GitHub's message when GitHub answers 405, 409 or 422.
func (c *Client) Merge(ctx context.Context, repo string, number int, sha string) error {
	r, err := parseRepo(repo)
	if err != nil {
		return err
	}
	if sha == "" {
		return errors.New("merge: the head sha is required")
	}
	in := map[string]string{"merge_method": "squash", "sha": sha}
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
