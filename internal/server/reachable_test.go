package server

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/github"
)

func TestReachableRepositories(t *testing.T) {
	e := newEnv(t)
	if status := e.call(e.anon, http.MethodGet, "/api/v1/github/repositories", nil, nil, nil); status != http.StatusUnauthorized {
		t.Fatalf("without a session = %d, want 401", status)
	}
	e.gh.set(func(f *fakeGitHub) {
		f.reachable = github.RepoList{Truncated: true, Repositories: []github.RepoInfo{
			{FullName: "acme/app", DefaultBranch: "main"},
			{FullName: "Acme/Old", DefaultBranch: "trunk", Private: true, Archived: true},
			{FullName: "acme/new", DefaultBranch: "develop"},
		}}
	})
	e.must(http.StatusOK, http.MethodPost, "/api/v1/repositories", api.NewRepository{Name: "acme/app"}, nil)
	e.must(http.StatusOK, http.MethodPost, "/api/v1/repositories", api.NewRepository{Name: "acme/old"}, nil)

	var got api.GitHubRepositories
	e.must(http.StatusOK, http.MethodGet, "/api/v1/github/repositories", nil, &got)
	if !got.Truncated || len(got.Repositories) != 3 {
		t.Fatalf("answer = %+v", got)
	}
	want := []api.GitHubRepository{
		{Name: "acme/app", DefaultBranch: "main", Added: true},
		{Name: "Acme/Old", DefaultBranch: "trunk", Private: true, Archived: true, Added: true},
		{Name: "acme/new", DefaultBranch: "develop"},
	}
	for i, w := range want {
		if got.Repositories[i] != w {
			t.Errorf("repository %d = %+v, want %+v", i, got.Repositories[i], w)
		}
	}

	// Nothing was added by listing.
	var added []api.Repository
	e.must(http.StatusOK, http.MethodGet, "/api/v1/repositories", nil, &added)
	if len(added) != 2 {
		t.Errorf("repositories after listing = %d, want 2", len(added))
	}
}

func TestReachableRepositoriesCache(t *testing.T) {
	e := newEnv(t)
	e.gh.set(func(f *fakeGitHub) {
		f.reachable = github.RepoList{Repositories: []github.RepoInfo{{FullName: "acme/one", DefaultBranch: "main"}}}
	})
	calls := func() int {
		e.gh.mu.Lock()
		defer e.gh.mu.Unlock()
		return e.gh.listCalls
	}
	var got api.GitHubRepositories
	e.must(http.StatusOK, http.MethodGet, "/api/v1/github/repositories", nil, &got)
	e.gh.set(func(f *fakeGitHub) {
		f.reachable = github.RepoList{Repositories: []github.RepoInfo{{FullName: "acme/two", DefaultBranch: "main"}}}
	})
	e.must(http.StatusOK, http.MethodGet, "/api/v1/github/repositories", nil, &got)
	if calls() != 1 || got.Repositories[0].Name != "acme/one" {
		t.Fatalf("second request: %d calls, answer %+v, want the cached list", calls(), got)
	}

	e.must(http.StatusOK, http.MethodGet, "/api/v1/github/repositories?refresh=1", nil, &got)
	if calls() != 2 || got.Repositories[0].Name != "acme/two" {
		t.Fatalf("refresh: %d calls, answer %+v", calls(), got)
	}

	e.gh.set(func(f *fakeGitHub) {
		f.reachable = github.RepoList{Repositories: []github.RepoInfo{{FullName: "acme/three", DefaultBranch: "main"}}}
	})
	e.clock.Add(2 * time.Minute)
	e.must(http.StatusOK, http.MethodGet, "/api/v1/github/repositories", nil, &got)
	if calls() != 3 || got.Repositories[0].Name != "acme/three" {
		t.Fatalf("after the cache expired: %d calls, answer %+v", calls(), got)
	}
}

func TestReachableRepositoriesGitHubFails(t *testing.T) {
	e := newEnv(t)
	e.gh.set(func(f *fakeGitHub) { f.listErr = errors.New("github: GET /user/repos: status 401: Bad credentials") })
	e.must(http.StatusBadGateway, http.MethodGet, "/api/v1/github/repositories", nil, nil)

	// A failure is not cached: the next request asks again.
	e.gh.set(func(f *fakeGitHub) {
		f.listErr = nil
		f.reachable = github.RepoList{Repositories: []github.RepoInfo{{FullName: "acme/one", DefaultBranch: "main"}}}
	})
	var got api.GitHubRepositories
	e.must(http.StatusOK, http.MethodGet, "/api/v1/github/repositories", nil, &got)
	if len(got.Repositories) != 1 {
		t.Errorf("answer after recovery = %+v", got)
	}
}
