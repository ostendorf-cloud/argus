package server

import (
	"net/http"
	"strings"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/github"
)

// reachableTTL is how long the list of the repositories at GitHub is reused. Opening the
// form twice then costs one GitHub call.
const reachableTTL = time.Minute

// reachableCache holds the last list GitHub gave.
type reachableCache struct {
	list github.RepoList
	at   time.Time
	ok   bool
}

// reachableRepositories returns the cached list, or asks GitHub when the cache is empty,
// too old, or refresh is set. A failed call is not cached.
func (s *Server) reachableRepositories(r *http.Request, refresh bool) (github.RepoList, error) {
	s.reachableMu.Lock()
	defer s.reachableMu.Unlock()
	if !refresh && s.reachable.ok && s.now().Sub(s.reachable.at) < reachableTTL {
		return s.reachable.list, nil
	}
	list, err := s.gh.ListRepositories(r.Context())
	if err != nil {
		return github.RepoList{}, err
	}
	s.reachable = reachableCache{list: list, at: s.now(), ok: true}
	return list, nil
}

// listReachableRepositories answers the repositories the GitHub credentials reach, each
// marked when Argus has it already. It adds nothing.
func (s *Server) listReachableRepositories(w http.ResponseWriter, r *http.Request) {
	list, err := s.reachableRepositories(r, r.URL.Query().Get("refresh") == "1")
	if err != nil {
		s.log.Warn("list repositories at GitHub failed", "error", err)
		writeError(w, http.StatusBadGateway, "GitHub did not list the repositories: "+err.Error())
		return
	}
	added, err := s.store.ListRepositories(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	known := make(map[string]bool, len(added))
	for _, a := range added {
		known[strings.ToLower(a.Name)] = true
	}
	out := api.GitHubRepositories{Repositories: make([]api.GitHubRepository, 0, len(list.Repositories)), Truncated: list.Truncated}
	for _, g := range list.Repositories {
		out.Repositories = append(out.Repositories, api.GitHubRepository{
			Name: g.FullName, DefaultBranch: g.DefaultBranch, Private: g.Private, Archived: g.Archived,
			Added: known[strings.ToLower(g.FullName)],
		})
	}
	writeJSON(w, http.StatusOK, out)
}
