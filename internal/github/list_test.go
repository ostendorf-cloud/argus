package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

// repoPage answers a page of the generated repositories "org/repo-0000" and on.
// total is the number of repositories the fake holds.
func repoPage(t *testing.T, r *http.Request, total int) []map[string]any {
	t.Helper()
	q := r.URL.Query()
	if q.Get("per_page") != "100" {
		t.Errorf("%s: per_page = %q, want 100", r.URL.Path, q.Get("per_page"))
	}
	page, _ := strconv.Atoi(q.Get("page"))
	if page < 1 {
		t.Errorf("%s: page = %q", r.URL.Path, q.Get("page"))
	}
	out := []map[string]any{}
	for i := (page - 1) * 100; i < page*100 && i < total; i++ {
		out = append(out, map[string]any{
			"full_name": fmt.Sprintf("org/repo-%04d", i), "default_branch": "trunk",
			"private": i%2 == 0, "archived": i == 1,
		})
	}
	return out
}

func TestListRepositoriesTokenMode(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /user/repos", func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("affiliation"); got != "owner,collaborator,organization_member" {
			t.Errorf("affiliation = %q", got)
		}
		writeJSON(t, w, 200, repoPage(t, r, 103))
	})
	c := tokenClient(t, mux)
	list, err := c.ListRepositories(context.Background())
	if err != nil {
		t.Fatalf("ListRepositories: %v", err)
	}
	if len(list.Repositories) != 103 || list.Truncated {
		t.Fatalf("got %d repositories, truncated %v, want 103 and false", len(list.Repositories), list.Truncated)
	}
	first := list.Repositories[0]
	want := RepoInfo{FullName: "org/repo-0000", DefaultBranch: "trunk", Private: true}
	if first != want {
		t.Errorf("first = %+v, want %+v", first, want)
	}
	if second := list.Repositories[1]; !second.Archived || second.Private {
		t.Errorf("second = %+v, want archived and public", second)
	}
}

func TestListRepositoriesCap(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /user/repos", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, 200, repoPage(t, r, 1500))
	})
	c := tokenClient(t, mux)
	list, err := c.ListRepositories(context.Background())
	if err != nil {
		t.Fatalf("ListRepositories: %v", err)
	}
	if len(list.Repositories) != MaxListedRepositories || !list.Truncated {
		t.Errorf("got %d repositories, truncated %v, want %d and true", len(list.Repositories), list.Truncated, MaxListedRepositories)
	}
}

func TestListRepositoriesExactlyTheCapIsNotTruncated(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /user/repos", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, 200, repoPage(t, r, MaxListedRepositories))
	})
	list, err := tokenClient(t, mux).ListRepositories(context.Background())
	if err != nil {
		t.Fatalf("ListRepositories: %v", err)
	}
	if len(list.Repositories) != MaxListedRepositories || list.Truncated {
		t.Errorf("got %d repositories, truncated %v", len(list.Repositories), list.Truncated)
	}
}

func TestListRepositoriesError(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /user/repos", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, 401, map[string]any{"message": "Bad credentials"})
	})
	_, err := tokenClient(t, mux).ListRepositories(context.Background())
	if err == nil || !strings.Contains(err.Error(), "Bad credentials") || strings.Contains(err.Error(), testToken) {
		t.Errorf("error = %v", err)
	}
}

func TestInspectClassic(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /user", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-OAuth-Scopes", "repo, read:org")
		writeJSON(t, w, 200, map[string]any{"login": "octocat", "id": 583231})
	})
	mux.HandleFunc("GET /user/repos", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, 200, repoPage(t, r, 3))
	})
	info, err := tokenClient(t, mux).Inspect(context.Background())
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if info.Login != "octocat" || info.ID != 583231 || info.Kind != TokenClassic || info.Repositories != 3 || info.Truncated {
		t.Errorf("info = %+v", info)
	}
	if len(info.Scopes) != 2 || info.Scopes[0] != "repo" || info.Scopes[1] != "read:org" {
		t.Errorf("scopes = %v", info.Scopes)
	}
}

func TestInspectFineGrainedHasNoScopes(t *testing.T) {
	fine := "github_pat_fake_value_for_tests"
	mux := http.NewServeMux()
	mux.HandleFunc("GET /user", func(w http.ResponseWriter, r *http.Request) {
		// A fine-grained token sends no scopes header. A stray one must not count.
		w.Header().Set("X-OAuth-Scopes", "repo")
		writeJSON(t, w, 200, map[string]any{"login": "octocat", "id": 1})
	})
	mux.HandleFunc("GET /user/repos", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, 200, repoPage(t, r, 0))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c, err := New(Config{Token: fine, BaseURL: srv.URL}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	info, err := c.Inspect(context.Background())
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if info.Kind != TokenFineGrained || len(info.Scopes) != 0 || info.Repositories != 0 {
		t.Errorf("info = %+v", info)
	}
}

func TestInspectRejectedToken(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /user", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, 401, map[string]any{"message": "Bad credentials"})
	})
	_, err := tokenClient(t, mux).Inspect(context.Background())
	if !errors.Is(err, ErrUnauthorized) || strings.Contains(err.Error(), testToken) {
		t.Errorf("error = %v", err)
	}
}

func TestKindOfToken(t *testing.T) {
	for token, want := range map[string]string{"github_pat_x": TokenFineGrained, "ghp_x": TokenClassic, "other": TokenClassic} {
		if got := KindOfToken(token); got != want {
			t.Errorf("KindOfToken(%q) = %q, want %q", token, got, want)
		}
	}
}
