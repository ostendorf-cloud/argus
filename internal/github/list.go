package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

// MaxListedRepositories is the most repositories ListRepositories returns.
const MaxListedRepositories = 1000

// RepoInfo is one repository the credentials can reach.
type RepoInfo struct {
	// FullName is "owner/repo".
	FullName      string
	DefaultBranch string
	Private       bool
	Archived      bool
}

// RepoList is the answer of ListRepositories.
type RepoList struct {
	Repositories []RepoInfo
	// Truncated is true when more than MaxListedRepositories are reachable and the rest is left out.
	Truncated bool
}

// repoJSON is the part of a REST repository this package reads.
type repoJSON struct {
	FullName      string `json:"full_name"`
	DefaultBranch string `json:"default_branch"`
	Private       bool   `json:"private"`
	Archived      bool   `json:"archived"`
}

// ListRepositories lists the repositories the credentials can reach, sorted by name.
// Token mode: GET /user/repos for the owner, collaborator and organization member
// affiliations. App mode: the repositories of every installation of the App, each read
// with the token of that installation. At most MaxListedRepositories are returned.
func (c *Client) ListRepositories(ctx context.Context) (RepoList, error) {
	var all []RepoInfo
	var err error
	if c.app == nil {
		all, err = c.listUserRepos(ctx)
	} else {
		all, err = c.listInstallationRepos(ctx)
	}
	if err != nil {
		return RepoList{}, fmt.Errorf("list repositories: %w", err)
	}
	// An installation list and a user list can name a repository twice.
	seen := map[string]bool{}
	out := all[:0]
	for _, r := range all {
		key := strings.ToLower(r.FullName)
		if r.FullName == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return strings.ToLower(out[i].FullName) < strings.ToLower(out[j].FullName)
	})
	list := RepoList{Repositories: out}
	if len(out) > MaxListedRepositories {
		list.Repositories = out[:MaxListedRepositories]
		list.Truncated = true
	}
	return list, nil
}

// pages loads the pages of one list until a short page, or until limit items are held.
func pages(limit int, fetch func(page int) ([]RepoInfo, error)) ([]RepoInfo, error) {
	var all []RepoInfo
	for page := 1; page <= maxPages; page++ {
		items, err := fetch(page)
		if err != nil {
			return nil, err
		}
		all = append(all, items...)
		if len(items) < perPage || len(all) > limit {
			return all, nil
		}
	}
	return all, nil
}

func (c *Client) listUserRepos(ctx context.Context) ([]RepoInfo, error) {
	extra := url.Values{"affiliation": {"owner,collaborator,organization_member"}}
	return pages(MaxListedRepositories, func(page int) ([]RepoInfo, error) {
		path := "/user/repos?" + pageQuery(page, extra).Encode()
		raw, err := c.send(ctx, http.MethodGet, path, c.cfg.Token, acceptJSON, nil, jsonLimit)
		if err != nil {
			return nil, err
		}
		var list []repoJSON
		if err := json.Unmarshal(raw, &list); err != nil {
			return nil, fmt.Errorf("github: GET /user/repos: decode response: %w", err)
		}
		return mapInfo(list), nil
	})
}

func mapInfo(list []repoJSON) []RepoInfo {
	out := make([]RepoInfo, 0, len(list))
	for _, r := range list {
		out = append(out, RepoInfo(r))
	}
	return out
}

func (c *Client) listInstallationRepos(ctx context.Context) ([]RepoInfo, error) {
	var ids []int64
	for page := 1; page <= maxPages; page++ {
		jwt, err := c.app.jwt(c.now())
		if err != nil {
			return nil, err
		}
		path := "/app/installations?" + pageQuery(page, nil).Encode()
		raw, err := c.send(ctx, http.MethodGet, path, jwt, acceptJSON, nil, jsonLimit)
		if err != nil {
			return nil, err
		}
		var list []struct {
			ID          int64   `json:"id"`
			SuspendedAt *string `json:"suspended_at"`
		}
		if err := json.Unmarshal(raw, &list); err != nil {
			return nil, fmt.Errorf("github: GET /app/installations: decode response: %w", err)
		}
		for _, x := range list {
			// A suspended installation has no usable token. The others still count.
			if x.SuspendedAt == nil {
				ids = append(ids, x.ID)
			}
		}
		if len(list) < perPage {
			break
		}
	}

	var all []RepoInfo
	for _, id := range ids {
		items, err := c.installationRepos(ctx, id)
		if err != nil {
			return nil, err
		}
		all = append(all, items...)
		if len(all) > MaxListedRepositories*2 {
			// Enough to know the list is cut. The duplicates are not worth more calls.
			break
		}
	}
	return all, nil
}

// installationRepos lists the repositories of one installation with a token of its own.
func (c *Client) installationRepos(ctx context.Context, id int64) ([]RepoInfo, error) {
	jwt, err := c.app.jwt(c.now())
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/app/installations/%d/access_tokens", id)
	raw, err := c.send(ctx, http.MethodPost, path, jwt, acceptJSON, nil, jsonLimit)
	if err != nil {
		if s := statusOf(err); s == http.StatusForbidden || s == http.StatusNotFound {
			// The installation is suspended or gone since the listing. Skip it.
			return nil, nil
		}
		return nil, err
	}
	var tok struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(raw, &tok); err != nil || tok.Token == "" {
		return nil, fmt.Errorf("github: POST %s: no token in the response", path)
	}
	return pages(MaxListedRepositories, func(page int) ([]RepoInfo, error) {
		path := "/installation/repositories?" + pageQuery(page, nil).Encode()
		raw, err := c.send(ctx, http.MethodGet, path, tok.Token, acceptJSON, nil, jsonLimit)
		if err != nil {
			return nil, err
		}
		var out struct {
			Repositories []repoJSON `json:"repositories"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			return nil, fmt.Errorf("github: GET /installation/repositories: decode response: %w", err)
		}
		return mapInfo(out.Repositories), nil
	})
}
