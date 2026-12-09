package github

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

const (
	sha1Hex = "1111111111111111111111111111111111111111"
	sha2Hex = "2222222222222222222222222222222222222222"
)

func TestRepoReadsTheDefaultBranch(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/octo/widget", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, 200, map[string]any{"full_name": "octo/widget", "default_branch": "trunk", "private": true})
	})
	mux.HandleFunc("GET /repos/octo/gone", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, 404, map[string]any{"message": "Not Found"})
	})
	c := tokenClient(t, mux)
	got, err := c.Repo(context.Background(), testRepo)
	if err != nil || got.DefaultBranch != "trunk" || !got.Private || got.FullName != "octo/widget" {
		t.Fatalf("Repo = %+v, %v", got, err)
	}
	if _, err := c.Repo(context.Background(), "octo/gone"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Repo of a missing repository = %v, want ErrNotFound", err)
	}
}

func TestRateLimitAnswersAreNamed(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/octo/a", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, 403, map[string]any{"message": "API rate limit exceeded for user"})
	})
	mux.HandleFunc("GET /repos/octo/b", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, 429, map[string]any{"message": "slow down"})
	})
	mux.HandleFunc("GET /repos/octo/c", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, 403, map[string]any{"message": "Resource not accessible"})
	})
	c := tokenClient(t, mux)
	for repo, want := range map[string]bool{"octo/a": true, "octo/b": true, "octo/c": false} {
		_, err := c.Repo(context.Background(), repo)
		if err == nil || errors.Is(err, ErrRateLimited) != want {
			t.Errorf("Repo(%s) = %v, want rate limited %v", repo, err, want)
		}
	}
}

func TestTagsUseTheETagAndTakeNothingOnA304(t *testing.T) {
	var seen []string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/octo/widget/tags", func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Get("If-None-Match"))
		if r.URL.Query().Get("per_page") != "100" {
			t.Errorf("per_page = %q, want 100", r.URL.Query().Get("per_page"))
		}
		if r.Header.Get("If-None-Match") == `"v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		writeJSON(t, w, 200, []map[string]any{
			{"name": "v2", "commit": map[string]any{"sha": sha2Hex}},
			{"name": "v1", "commit": map[string]any{"sha": sha1Hex}},
			{"name": "bad", "commit": map[string]any{"sha": "not-a-sha"}},
		})
	})
	c := tokenClient(t, mux)
	first, err := c.Tags(context.Background(), testRepo, "")
	if err != nil || first.NotModified || first.Truncated || first.ETag != `"v1"` || len(first.Tags) != 2 || first.Tags[0] != (Tag{Name: "v2", SHA: sha2Hex}) {
		t.Fatalf("first Tags = %+v, %v", first, err)
	}
	second, err := c.Tags(context.Background(), testRepo, first.ETag)
	if err != nil || !second.NotModified || second.ETag != `"v1"` || len(second.Tags) != 0 {
		t.Fatalf("second Tags = %+v, %v", second, err)
	}
	if len(seen) != 2 || seen[0] != "" || seen[1] != `"v1"` {
		t.Fatalf("If-None-Match of the two requests = %q", seen)
	}
}

func TestTagsReadTheFirstHundredAndSayWhenMoreExist(t *testing.T) {
	page := func(n int) []map[string]any {
		out := make([]map[string]any, n)
		for i := range out {
			out[i] = map[string]any{"name": "t" + strconv.Itoa(i), "commit": map[string]any{"sha": sha1Hex}}
		}
		return out
	}
	for _, tc := range []struct {
		second    int
		truncated bool
	}{{0, false}, {1, true}} {
		var requests []string
		mux := http.NewServeMux()
		mux.HandleFunc("GET /repos/octo/widget/tags", func(w http.ResponseWriter, r *http.Request) {
			requests = append(requests, r.URL.Query().Get("page"))
			if r.URL.Query().Get("page") == "2" {
				writeJSON(t, w, 200, page(tc.second))
				return
			}
			writeJSON(t, w, 200, page(100))
		})
		got, err := tokenClient(t, mux).Tags(context.Background(), testRepo, "")
		if err != nil || len(got.Tags) != 100 || got.Truncated != tc.truncated {
			t.Fatalf("second page of %d: Tags = %d tags, truncated %v, %v", tc.second, len(got.Tags), got.Truncated, err)
		}
		if len(requests) != 2 || requests[0] != "1" || requests[1] != "2" {
			t.Fatalf("pages asked = %v", requests)
		}
	}
}

func TestBranchHeadEscapesTheBranchAndNamesAMissingOne(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/octo/widget/branches/{branch...}", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("branch") != "release/1.0" {
			writeJSON(t, w, 404, map[string]any{"message": "Branch not found"})
			return
		}
		writeJSON(t, w, 200, map[string]any{"commit": map[string]any{"sha": sha1Hex}})
	})
	c := tokenClient(t, mux)
	got, err := c.BranchHead(context.Background(), testRepo, "release/1.0")
	if err != nil || got != sha1Hex {
		t.Fatalf("BranchHead = %q, %v", got, err)
	}
	if _, err := c.BranchHead(context.Background(), testRepo, "main"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("BranchHead of a missing branch = %v, want ErrNotFound", err)
	}
}

// tarballFake is the API host and the archive host of the tarball route, as two servers.
type tarballFake struct {
	api, archive *httptest.Server
	mu           sync.Mutex
	// archiveHeaders is what the archive host received.
	archiveHeaders http.Header
	archiveHits    int
}

// newTarballFake starts both servers. body is what the archive host sends, redirect makes the
// API host answer with that status.
func newTarballFake(t *testing.T, body []byte, redirect int) (*tarballFake, *Client) {
	t.Helper()
	f := &tarballFake{}
	f.archive = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.archiveHeaders, f.archiveHits = r.Header.Clone(), f.archiveHits+1
		f.mu.Unlock()
		if r.URL.Query().Get("token") != "secret-in-the-url" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		_, _ = w.Write(body)
	}))
	t.Cleanup(f.archive.Close)
	f.api = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+testToken {
			t.Errorf("the API host got Authorization %q", r.Header.Get("Authorization"))
		}
		if r.URL.Path != "/repos/octo/widget/tarball/"+sha1Hex {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"Not Found"}`))
			return
		}
		http.Redirect(w, r, f.archive.URL+"/codeload/archive.tar.gz?token=secret-in-the-url", redirect)
	}))
	t.Cleanup(f.api.Close)
	c, err := New(Config{Token: testToken, BaseURL: f.api.URL}, f.api.Client())
	if err != nil {
		t.Fatal(err)
	}
	return f, c
}

func TestTarballDoesNotSendTheCredentialToTheRedirectHost(t *testing.T) {
	for _, status := range []int{http.StatusFound, http.StatusMovedPermanently, http.StatusTemporaryRedirect} {
		f, c := newTarballFake(t, []byte("archive bytes"), status)
		// Both servers listen on 127.0.0.1. Go compares only the host name, not the port, and
		// would hand the header over. The client must not.
		rc, err := c.Tarball(context.Background(), testRepo, sha1Hex, 1<<20)
		if err != nil {
			t.Fatalf("status %d: Tarball: %v", status, err)
		}
		got, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil || string(got) != "archive bytes" {
			t.Fatalf("status %d: body = %q, %v", status, got, err)
		}
		f.mu.Lock()
		h, hits := f.archiveHeaders, f.archiveHits
		f.mu.Unlock()
		if hits != 1 {
			t.Fatalf("status %d: the archive host was asked %d times, want 1", status, hits)
		}
		for _, name := range []string{"Authorization", "X-Github-Api-Version", "Cookie"} {
			if v := h.Get(name); v != "" {
				t.Errorf("status %d: the archive host received %s: %q", status, name, v)
			}
		}
		if strings.Contains(strings.Join(h.Values("Authorization"), ""), testToken) {
			t.Errorf("status %d: the archive host received the token", status)
		}
	}
}

func TestTarballStopsAnOversizeBodyWhileReading(t *testing.T) {
	big := bytes.Repeat([]byte("x"), 10<<10)
	_, c := newTarballFake(t, big, http.StatusFound)
	// The archive host announces its length, so the call fails before the body is read.
	if _, err := c.Tarball(context.Background(), testRepo, sha1Hex, 1<<10); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("Tarball with a long Content-Length = %v, want ErrTooLarge", err)
	}

	// A host that does not announce a length is stopped while the body is read.
	archive := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		for range 100 {
			if _, err := w.Write(big[:1<<10]); err != nil {
				return
			}
			w.(http.Flusher).Flush()
		}
	}))
	t.Cleanup(archive.Close)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, archive.URL+"/a.tar.gz", http.StatusFound)
	}))
	t.Cleanup(api.Close)
	c2, err := New(Config{Token: testToken, BaseURL: api.URL}, api.Client())
	if err != nil {
		t.Fatal(err)
	}
	rc, err := c2.Tarball(context.Background(), testRepo, sha1Hex, 4<<10)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rc.Close() }()
	n, err := io.Copy(io.Discard, rc)
	if !errors.Is(err, ErrTooLarge) || n != 4<<10 {
		t.Fatalf("read %d bytes with %v, want 4096 bytes and ErrTooLarge", n, err)
	}
}

func TestTarballErrors(t *testing.T) {
	_, c := newTarballFake(t, []byte("x"), http.StatusFound)
	if _, err := c.Tarball(context.Background(), testRepo, sha2Hex, 1<<10); !errors.Is(err, ErrNotFound) {
		t.Errorf("Tarball of an unknown commit = %v, want ErrNotFound", err)
	}
	if _, err := c.Tarball(context.Background(), testRepo, "main", 1<<10); err == nil {
		t.Error("Tarball of a branch name succeeded, want an error")
	}

	// The archive host refuses. The error names the host and the status, never the URL with its token.
	archive := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) }))
	t.Cleanup(archive.Close)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, archive.URL+"/a?token=secret-in-the-url", http.StatusFound)
	}))
	t.Cleanup(api.Close)
	c2, _ := New(Config{Token: testToken, BaseURL: api.URL}, api.Client())
	_, err := c2.Tarball(context.Background(), testRepo, sha1Hex, 1<<10)
	if err == nil || strings.Contains(err.Error(), "secret-in-the-url") || strings.Contains(err.Error(), testToken) {
		t.Errorf("error of a refused archive = %v, want one without the URL token", err)
	}

	// A loop of redirects ends.
	var loop *httptest.Server
	loop = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, loop.URL+"/again?token=secret-in-the-url", http.StatusFound)
	}))
	t.Cleanup(loop.Close)
	c3, _ := New(Config{Token: testToken, BaseURL: loop.URL}, loop.Client())
	if _, err := c3.Tarball(context.Background(), testRepo, sha1Hex, 1<<10); err == nil || strings.Contains(err.Error(), "secret-in-the-url") {
		t.Errorf("error of a redirect loop = %v", err)
	}
}
