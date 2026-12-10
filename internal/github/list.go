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
	// Fork is true when the repository is a fork. Parent is "owner/repo" of the repository it
	// was forked from. Both are set by Repo only, a list does not carry them.
	Fork   bool
	Parent string
	// CanPush is true when the token may push to the repository. Set by Repo only.
	CanPush bool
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
	Fork          bool   `json:"fork"`
	Parent        *struct {
		FullName string `json:"full_name"`
	} `json:"parent"`
	Permissions *struct {
		Push bool `json:"push"`
	} `json:"permissions"`
}

// info converts the REST form.
func (r repoJSON) info() RepoInfo {
	out := RepoInfo{FullName: r.FullName, DefaultBranch: r.DefaultBranch, Private: r.Private, Archived: r.Archived, Fork: r.Fork}
	if r.Parent != nil {
		out.Parent = r.Parent.FullName
	}
	out.CanPush = r.Permissions != nil && r.Permissions.Push
	return out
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
		out = append(out, r.info())
	}
	return out
}
