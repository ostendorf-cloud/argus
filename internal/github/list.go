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

// ListRepositories lists the repositories the token can reach, sorted by name: GET /user/repos
// for the owner, collaborator and organization member affiliations. At most
// MaxListedRepositories are returned.
func (c *Client) ListRepositories(ctx context.Context) (RepoList, error) {
	all, err := c.listUserRepos(ctx)
	if err != nil {
		return RepoList{}, fmt.Errorf("list repositories: %w", err)
	}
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
