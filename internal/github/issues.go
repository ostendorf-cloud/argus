package github

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// Issue is an issue of a repository, as far as the intake reads it.
type Issue struct {
	Number int
	NodeID string
	Title  string
	Body   string
	URL    string
	// State is "open" or "closed".
	State string
	// Author is the login of the account that wrote the issue.
	Author string
	// AuthorID is the numeric id of the author account.
	AuthorID int64
	Labels   []string
	// IsPull is true for a pull request: the issue list of GitHub holds them too.
	IsPull    bool
	UpdatedAt time.Time
}

// issueJSON is the part of a REST issue this package reads.
type issueJSON struct {
	Number  int    `json:"number"`
	NodeID  string `json:"node_id"`
	Title   string `json:"title"`
	Body    string `json:"body"`
	HTMLURL string `json:"html_url"`
	State   string `json:"state"`
	User    struct {
		Login string `json:"login"`
		ID    int64  `json:"id"`
	} `json:"user"`
	Labels []struct {
		Name string `json:"name"`
	} `json:"labels"`
	PullRequest *struct{} `json:"pull_request"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func (i issueJSON) issue() Issue {
	out := Issue{Number: i.Number, NodeID: i.NodeID, Title: i.Title, Body: i.Body, URL: i.HTMLURL,
		State: i.State, Author: i.User.Login, AuthorID: i.User.ID, IsPull: i.PullRequest != nil, UpdatedAt: i.UpdatedAt.UTC(),
		Labels: []string{}}
	for _, l := range i.Labels {
		out.Labels = append(out.Labels, l.Name)
	}
	return out
}

// ListIssues returns open issues of the repository that carry the label and changed at or after
// since (the zero time means no bound), oldest change first. One call reads one page of
// perPage issues (1 to 100), page counts from 1. Pull requests are in the answer with IsPull
// set: GitHub lists them as issues. The caller pages until a page is short and moves since to
// the last UpdatedAt it read.
func (c *Client) ListIssues(ctx context.Context, repo, label string, since time.Time, page, perPage int) ([]Issue, error) {
	r, err := parseRepo(repo)
	if err != nil {
		return nil, err
	}
	perPage = min(max(perPage, 1), 100)
	q := url.Values{"state": {"open"}, "labels": {label}, "sort": {"updated"}, "direction": {"asc"},
		"per_page": {strconv.Itoa(perPage)}, "page": {strconv.Itoa(max(page, 1))}}
	if !since.IsZero() {
		q.Set("since", since.UTC().Format(time.RFC3339))
	}
	var raw []issueJSON
	if err := c.call(ctx, r, http.MethodGet, pathf(r, "/issues", q), nil, &raw); err != nil {
		return nil, fmt.Errorf("list issues of %s: %w", repo, err)
	}
	out := make([]Issue, 0, len(raw))
	for _, i := range raw {
		out = append(out, i.issue())
	}
	return out, nil
}

// GetIssue returns one issue. An issue that does not exist, or one the token cannot see, gives
// ErrNotFound.
func (c *Client) GetIssue(ctx context.Context, repo string, number int) (Issue, error) {
	r, err := parseRepo(repo)
	if err != nil {
		return Issue{}, err
	}
	var raw issueJSON
	if err := c.call(ctx, r, http.MethodGet, r.path(fmt.Sprintf("/issues/%d", number)), nil, &raw); err != nil {
		return Issue{}, fmt.Errorf("get issue %s#%d: %w", repo, number, err)
	}
	return raw.issue(), nil
}
