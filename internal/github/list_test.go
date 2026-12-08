package github

import (
	"context"
	"fmt"
	"net/http"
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

func TestListRepositoriesAppMode(t *testing.T) {
	key, pkcs1, _ := testKey(t)
	f, c := newFakeApp(t, pkcs1, key)
	f.mux.HandleFunc("GET /app/installations", func(w http.ResponseWriter, r *http.Request) {
		if !f.verifyJWT(r) {
			w.WriteHeader(401)
			return
		}
		writeJSON(t, w, 200, []map[string]any{{"id": 99}, {"id": 100}})
	})
	f.mux.HandleFunc("POST /app/installations/100/access_tokens", func(w http.ResponseWriter, r *http.Request) {
		if !f.verifyJWT(r) {
			w.WriteHeader(401)
			return
		}
		writeJSON(t, w, 201, map[string]any{"token": "ghs_second", "expires_at": f.now().Add(f.expiresIn).Format("2006-01-02T15:04:05Z")})
	})
	f.mux.HandleFunc("GET /installation/repositories", func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		switch {
		case strings.HasPrefix(auth, "Bearer ghs_installation_"):
			// Installation 99 holds 130 repositories on two pages.
			writeJSON(t, w, 200, map[string]any{"total_count": 130, "repositories": repoPage(t, r, 130)})
		case auth == "Bearer ghs_second":
			// Installation 100 holds one repository of its own and one of the first.
			writeJSON(t, w, 200, map[string]any{"total_count": 2, "repositories": []map[string]any{
				{"full_name": "Org/Repo-0000", "default_branch": "trunk"},
				{"full_name": "other/app", "default_branch": "main", "private": true},
			}})
		default:
			t.Errorf("installation repositories with Authorization %q", auth)
			w.WriteHeader(401)
		}
	})
	list, err := c.ListRepositories(context.Background())
	if err != nil {
		t.Fatalf("ListRepositories: %v", err)
	}
	if len(list.Repositories) != 131 || list.Truncated {
		t.Fatalf("got %d repositories, truncated %v, want 131 (130 plus one new, one duplicate dropped)", len(list.Repositories), list.Truncated)
	}
	last := list.Repositories[130]
	if last.FullName != "other/app" || !last.Private || last.DefaultBranch != "main" {
		t.Errorf("last = %+v", last)
	}
}

// serveHealthyInstallation lets installation 99 list one repository.
func serveHealthyInstallation(t *testing.T, f *fakeApp) {
	t.Helper()
	f.mux.HandleFunc("GET /installation/repositories", func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ghs_installation_") {
			t.Errorf("installation repositories with Authorization %q", r.Header.Get("Authorization"))
		}
		writeJSON(t, w, 200, map[string]any{"total_count": 1, "repositories": []map[string]any{
			{"full_name": "acme/app", "default_branch": "main"},
		}})
	})
}

func TestListRepositoriesSkipsSuspendedInstallation(t *testing.T) {
	key, pkcs1, _ := testKey(t)
	f, c := newFakeApp(t, pkcs1, key)
	serveHealthyInstallation(t, f)
	f.mux.HandleFunc("GET /app/installations", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, 200, []map[string]any{
			{"id": 100, "suspended_at": "2026-01-02T03:04:05Z"},
			{"id": 99, "suspended_at": nil},
		})
	})
	f.mux.HandleFunc("POST /app/installations/100/access_tokens", func(w http.ResponseWriter, r *http.Request) {
		t.Error("a token was requested for the suspended installation")
		w.WriteHeader(500)
	})
	list, err := c.ListRepositories(context.Background())
	if err != nil {
		t.Fatalf("ListRepositories: %v", err)
	}
	if len(list.Repositories) != 1 || list.Repositories[0].FullName != "acme/app" {
		t.Errorf("repositories = %+v", list.Repositories)
	}
}

func TestListRepositoriesTokenCallStatus(t *testing.T) {
	for status, skipped := range map[int]bool{403: true, 404: true, 401: false, 500: false} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			key, pkcs1, _ := testKey(t)
			f, c := newFakeApp(t, pkcs1, key)
			serveHealthyInstallation(t, f)
			f.mux.HandleFunc("GET /app/installations", func(w http.ResponseWriter, r *http.Request) {
				writeJSON(t, w, 200, []map[string]any{{"id": 100}, {"id": 99}})
			})
			f.mux.HandleFunc("POST /app/installations/100/access_tokens", func(w http.ResponseWriter, r *http.Request) {
				writeJSON(t, w, status, map[string]any{"message": "no token for you"})
			})
			list, err := c.ListRepositories(context.Background())
			if skipped {
				if err != nil || len(list.Repositories) != 1 {
					t.Errorf("list = %+v, error = %v, want the healthy installation only", list, err)
				}
				return
			}
			if err == nil {
				t.Errorf("status %d did not fail the list", status)
			}
		})
	}
}

func TestListRepositoriesAppModeError(t *testing.T) {
	key, pkcs1, _ := testKey(t)
	f, c := newFakeApp(t, pkcs1, key)
	f.mux.HandleFunc("GET /app/installations", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, 401, map[string]any{"message": "A JSON web token could not be decoded"})
	})
	if _, err := c.ListRepositories(context.Background()); err == nil || !strings.Contains(err.Error(), "could not be decoded") {
		t.Errorf("error = %v", err)
	}
}
