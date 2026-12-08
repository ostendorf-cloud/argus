package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	testRepo  = "octo/widget"
	testToken = "static-secret-token"
)

// writeJSON answers with a JSON body.
func writeJSON(t *testing.T, w http.ResponseWriter, status int, v any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		t.Errorf("encode response: %v", err)
	}
}

// readJSON decodes a JSON request body.
func readJSON(t *testing.T, r *http.Request) map[string]any {
	t.Helper()
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		t.Errorf("read request body: %v", err)
	}
	out := map[string]any{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Errorf("decode request body %q: %v", raw, err)
		}
	}
	return out
}

// tokenClient returns a token mode client against a fake that serves mux and checks the
// headers every request must carry.
func tokenClient(t *testing.T, mux *http.ServeMux) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer "+testToken {
			t.Errorf("%s %s: Authorization = %q", r.Method, r.URL.Path, got)
		}
		if got := r.Header.Get("X-GitHub-Api-Version"); got != "2022-11-28" {
			t.Errorf("%s %s: X-GitHub-Api-Version = %q", r.Method, r.URL.Path, got)
		}
		if got := r.Header.Get("User-Agent"); got != "argus" {
			t.Errorf("%s %s: User-Agent = %q", r.Method, r.URL.Path, got)
		}
		if got := r.Header.Get("Accept"); got != acceptJSON && got != acceptDiff {
			t.Errorf("%s %s: Accept = %q", r.Method, r.URL.Path, got)
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	c, err := New(Config{Token: testToken, BaseURL: srv.URL + "/"}, srv.Client())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c
}

func TestNewValidation(t *testing.T) {
	cases := []struct {
		name string
		cfg  Config
		ok   bool
	}{
		{"no token", Config{}, false},
		{"bad base URL", Config{Token: "t", BaseURL: "api.github.com"}, false},
		{"token", Config{Token: "t"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, err := New(tc.cfg, nil)
			if tc.ok != (err == nil) {
				t.Fatalf("New error = %v, want ok %v", err, tc.ok)
			}
			if tc.ok && c.base != defaultBaseURL {
				t.Errorf("base = %q, want the default", c.base)
			}
		})
	}
}

func TestTokenMode(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/octo/widget/pulls/7", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, 200, map[string]any{
			"number": 7, "node_id": "PR_node7", "html_url": "https://github.test/octo/widget/pull/7",
			"state": "closed", "draft": false, "merged": true,
			"head": map[string]any{"ref": "feat/x", "sha": "abc123"},
			"base": map[string]any{"ref": "main"},
		})
	})
	c := tokenClient(t, mux)
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	c.now = func() time.Time { return now }

	tok, err := c.RepoToken(context.Background(), testRepo, false)
	if err != nil {
		t.Fatalf("RepoToken: %v", err)
	}
	if tok.Value != testToken || !tok.ExpiresAt.Equal(now.Add(time.Hour)) {
		t.Errorf("RepoToken = %+v", tok)
	}

	pr, err := c.GetPR(context.Background(), testRepo, 7)
	if err != nil {
		t.Fatalf("GetPR: %v", err)
	}
	want := PR{Number: 7, NodeID: "PR_node7", URL: "https://github.test/octo/widget/pull/7",
		HeadSHA: "abc123", Head: "feat/x", Base: "main", State: "closed", Merged: true}
	if pr != want {
		t.Errorf("GetPR = %+v, want %+v", pr, want)
	}
}

func TestRepoFormat(t *testing.T) {
	c := tokenClient(t, http.NewServeMux())
	for _, repo := range []string{"", "widget", "/widget", "octo/", "octo/widget/extra"} {
		if _, err := c.GetPR(context.Background(), repo, 1); err == nil {
			t.Errorf("GetPR(%q) accepted a malformed repository", repo)
		}
	}
}

func TestErrorsMapAndHideTheToken(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/octo/widget/pulls/404", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, 404, map[string]any{"message": "Not Found"})
	})
	mux.HandleFunc("GET /repos/octo/widget/pulls/500", func(w http.ResponseWriter, r *http.Request) {
		// A misbehaving server that echoes the credential must not leak it either way:
		// the message is GitHub's, so this only checks the client adds nothing itself.
		writeJSON(t, w, 500, map[string]any{"message": "boom"})
	})
	c := tokenClient(t, mux)

	_, err := c.GetPR(context.Background(), testRepo, 404)
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("status 404: error = %v, want ErrNotFound", err)
	}
	_, err = c.GetPR(context.Background(), testRepo, 500)
	if err == nil || errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "boom") {
		t.Errorf("status 500: error = %v", err)
	}
	if strings.Contains(err.Error(), testToken) {
		t.Errorf("error holds the token: %v", err)
	}

	// A transport error must not hold the token either.
	dead, err := New(Config{Token: testToken, BaseURL: "http://127.0.0.1:1"}, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	_, err = dead.GetPR(context.Background(), testRepo, 1)
	if err == nil || strings.Contains(err.Error(), testToken) {
		t.Errorf("transport error = %v", err)
	}
}

func TestUnauthorizedMapsToErrUnauthorized(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/octo/widget/pulls/1", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, 401, map[string]any{"message": "Bad credentials"})
	})
	c := tokenClient(t, mux)
	_, err := c.GetPR(context.Background(), testRepo, 1)
	if !errors.Is(err, ErrUnauthorized) || errors.Is(err, ErrNotFound) {
		t.Fatalf("GetPR = %v, want ErrUnauthorized", err)
	}
	if strings.Contains(err.Error(), testToken) {
		t.Errorf("error holds the token: %v", err)
	}
}

func TestFindPR(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/octo/widget/pulls", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("state") != "open" {
			t.Errorf("state = %q", q.Get("state"))
		}
		switch q.Get("head") {
		case "octo:feat/x":
			writeJSON(t, w, 200, []map[string]any{{
				"number": 3, "node_id": "PR_3", "html_url": "u3", "state": "open", "draft": true,
				"head": map[string]any{"ref": "feat/x", "sha": "s3", "repo": map[string]any{"full_name": "Octo/Widget"}},
				"base": map[string]any{"ref": "main"},
			}})
		case "octo:forked":
			// The same branch name in a fork, and in a fork that was deleted.
			writeJSON(t, w, 200, []map[string]any{
				{"number": 4, "head": map[string]any{"ref": "forked", "sha": "s4", "repo": map[string]any{"full_name": "evil/widget"}}},
				{"number": 5, "head": map[string]any{"ref": "forked", "sha": "s5", "repo": nil}},
			})
		case "octo:unfiltered":
			// GitHub answers with every open pull request when it ignores the filter.
			writeJSON(t, w, 200, []map[string]any{{"number": 9, "head": map[string]any{"ref": "other"}}})
		default:
			writeJSON(t, w, 200, []any{})
		}
	})
	c := tokenClient(t, mux)
	ctx := context.Background()

	pr, found, err := c.FindPR(ctx, testRepo, "feat/x")
	want := PR{Number: 3, NodeID: "PR_3", URL: "u3", HeadSHA: "s3", Head: "feat/x", HeadRepo: "Octo/Widget", Base: "main", Draft: true, State: "open"}
	if err != nil || !found || pr != want {
		t.Errorf("FindPR = %+v, %v, %v, want %+v", pr, found, err, want)
	}
	for _, branch := range []string{"none", "unfiltered", "forked"} {
		if pr, found, err := c.FindPR(ctx, testRepo, branch); err != nil || found {
			t.Errorf("FindPR(%s) = %+v, %v, %v, want not found", branch, pr, found, err)
		}
	}
}

func TestCreateDraftPR(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /repos/octo/widget/pulls", func(w http.ResponseWriter, r *http.Request) {
		body := readJSON(t, r)
		want := map[string]any{"title": "T", "body": "B", "head": "feat/x", "base": "main", "draft": true}
		for k, v := range want {
			if body[k] != v {
				t.Errorf("body[%s] = %v, want %v", k, body[k], v)
			}
		}
		if r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("Content-Type = %q", r.Header.Get("Content-Type"))
		}
		writeJSON(t, w, 201, map[string]any{"number": 12, "draft": true, "state": "open",
			"head": map[string]any{"ref": "feat/x", "sha": "s"}, "base": map[string]any{"ref": "main"}})
	})
	c := tokenClient(t, mux)
	pr, err := c.CreateDraftPR(context.Background(), testRepo, "feat/x", "main", "T", "B")
	if err != nil {
		t.Fatalf("CreateDraftPR: %v", err)
	}
	if pr.Number != 12 || !pr.Draft || pr.Head != "feat/x" || pr.Base != "main" {
		t.Errorf("CreateDraftPR = %+v", pr)
	}
}

func TestClosePRAndComment(t *testing.T) {
	var closed, commented bool
	mux := http.NewServeMux()
	mux.HandleFunc("PATCH /repos/octo/widget/pulls/7", func(w http.ResponseWriter, r *http.Request) {
		body := readJSON(t, r)
		if body["state"] != "closed" || len(body) != 1 {
			t.Errorf("close body = %v", body)
		}
		closed = true
		writeJSON(t, w, 200, map[string]any{"number": 7, "state": "closed"})
	})
	mux.HandleFunc("POST /repos/octo/widget/issues/7/comments", func(w http.ResponseWriter, r *http.Request) {
		if body := readJSON(t, r); body["body"] != "Cancelled in Argus." || len(body) != 1 {
			t.Errorf("comment body = %v", body)
		}
		commented = true
		writeJSON(t, w, 201, map[string]any{"id": 1})
	})
	mux.HandleFunc("PATCH /repos/octo/widget/pulls/8", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, 404, map[string]any{"message": "Not Found"})
	})
	c := tokenClient(t, mux)
	if err := c.ClosePR(context.Background(), testRepo, 7); err != nil || !closed {
		t.Errorf("ClosePR = %v, closed %v", err, closed)
	}
	if err := c.CommentPR(context.Background(), testRepo, 7, "Cancelled in Argus."); err != nil || !commented {
		t.Errorf("CommentPR = %v, commented %v", err, commented)
	}
	if err := c.ClosePR(context.Background(), testRepo, 8); !errors.Is(err, ErrNotFound) {
		t.Errorf("ClosePR of a missing pull request = %v, want not found", err)
	}
}

func TestDeleteBranch(t *testing.T) {
	var deleted []string
	mux := http.NewServeMux()
	mux.HandleFunc("DELETE /repos/octo/widget/git/refs/", func(w http.ResponseWriter, r *http.Request) {
		ref := strings.TrimPrefix(r.URL.EscapedPath(), "/repos/octo/widget/git/refs/")
		deleted = append(deleted, ref)
		switch ref {
		case "heads/argus/gone":
			writeJSON(t, w, 422, map[string]any{"message": "Reference does not exist"})
		case "heads/argus/missing":
			writeJSON(t, w, 404, map[string]any{"message": "Not Found"})
		case "heads/main":
			writeJSON(t, w, 422, map[string]any{"message": "Cannot delete the default branch"})
		default:
			w.WriteHeader(204)
		}
	})
	c := tokenClient(t, mux)
	ctx := context.Background()
	for _, branch := range []string{"argus/wi-1", "argus/gone", "argus/missing"} {
		if err := c.DeleteBranch(ctx, testRepo, branch); err != nil {
			t.Errorf("DeleteBranch(%q) = %v", branch, err)
		}
	}
	if err := c.DeleteBranch(ctx, testRepo, "main"); err == nil || !strings.Contains(err.Error(), "default branch") {
		t.Errorf("DeleteBranch(main) = %v, want GitHub's refusal", err)
	}
	for _, bad := range []string{"", "/x", "x/", "a/../b"} {
		if err := c.DeleteBranch(ctx, testRepo, bad); err == nil {
			t.Errorf("DeleteBranch(%q) succeeded", bad)
		}
	}
	want := "heads/argus/wi-1 heads/argus/gone heads/argus/missing heads/main"
	if got := strings.Join(deleted, " "); got != want {
		t.Errorf("deleted refs = %q, want %q", got, want)
	}
}

func TestBranchExistsAndHeadRepo(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/octo/widget/git/ref/heads/argus/there", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, 200, map[string]any{"ref": "refs/heads/argus/there"})
	})
	mux.HandleFunc("GET /repos/octo/widget/git/ref/heads/argus/gone", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, 404, map[string]any{"message": "Not Found"})
	})
	mux.HandleFunc("GET /repos/octo/widget/git/ref/heads/argus/broken", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, 500, map[string]any{"message": "Server Error"})
	})
	mux.HandleFunc("GET /repos/octo/widget/pulls/9", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, 200, map[string]any{"number": 9, "state": "open",
			"head": map[string]any{"ref": "argus/x", "sha": "s", "repo": map[string]any{"full_name": "fork/widget"}},
			"base": map[string]any{"ref": "main"}})
	})
	c := tokenClient(t, mux)
	ctx := context.Background()
	if ok, err := c.BranchExists(ctx, testRepo, "argus/there"); err != nil || !ok {
		t.Errorf("BranchExists(there) = %v, %v", ok, err)
	}
	if ok, err := c.BranchExists(ctx, testRepo, "argus/gone"); err != nil || ok {
		t.Errorf("BranchExists(gone) = %v, %v", ok, err)
	}
	if _, err := c.BranchExists(ctx, testRepo, "argus/broken"); err == nil {
		t.Error("BranchExists(broken) succeeded")
	}
	if _, err := c.BranchExists(ctx, testRepo, ""); err == nil {
		t.Error("BranchExists(empty) succeeded")
	}
	pr, err := c.GetPR(ctx, testRepo, 9)
	if err != nil || pr.HeadRepo != "fork/widget" {
		t.Errorf("GetPR = %+v, %v, want the head repository", pr, err)
	}
}

func TestDiff(t *testing.T) {
	const diff = "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-a\n+b\n"
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/octo/widget/pulls/5", func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Accept"); got != "application/vnd.github.diff" {
			t.Errorf("Accept = %q", got)
		}
		_, _ = io.WriteString(w, diff)
	})
	c := tokenClient(t, mux)
	got, err := c.Diff(context.Background(), testRepo, 5)
	if err != nil || got != diff {
		t.Errorf("Diff = %q, %v", got, err)
	}

	c.diffLimit = int64(len(diff))
	if _, err := c.Diff(context.Background(), testRepo, 5); err != nil {
		t.Errorf("Diff at the limit: %v", err)
	}
	c.diffLimit = int64(len(diff)) - 1
	if _, err := c.Diff(context.Background(), testRepo, 5); !errors.Is(err, errTooLarge) {
		t.Errorf("Diff above the limit: error = %v, want too large", err)
	}
}

func TestMerge(t *testing.T) {
	cases := []struct {
		number  int
		status  int
		body    map[string]any
		blocked bool
		missing bool
		ok      bool
		text    string
	}{
		{200, 200, map[string]any{"merged": true, "sha": "m", "message": "Pull Request successfully merged"}, false, false, true, ""},
		{405, 405, map[string]any{"message": "Pull Request is not mergeable"}, true, false, false, "Pull Request is not mergeable"},
		{409, 409, map[string]any{"message": "Head branch was modified. Review and try the merge again."}, true, false, false, "Head branch was modified"},
		{422, 422, map[string]any{"message": "Required status check \"ci\" is expected."}, true, false, false, "Required status check"},
		{404, 404, map[string]any{"message": "Not Found"}, false, true, false, ""},
		{403, 403, map[string]any{"message": "Resource not accessible by integration"}, false, false, false, "Resource not accessible"},
		{500, 500, map[string]any{"message": "Server Error"}, false, false, false, "Server Error"},
	}
	mux := http.NewServeMux()
	for _, tc := range cases {
		mux.HandleFunc(fmt.Sprintf("PUT /repos/octo/widget/pulls/%d/merge", tc.number), func(w http.ResponseWriter, r *http.Request) {
			body := readJSON(t, r)
			if body["merge_method"] != "squash" || body["sha"] != "headsha" || body["commit_title"] != "Title (#7)" ||
				body["commit_message"] != "Body\n\nSigned-off-by: A <a@example.com>" || len(body) != 4 {
				t.Errorf("merge body = %v", body)
			}
			writeJSON(t, w, tc.status, tc.body)
		})
	}
	c := tokenClient(t, mux)
	for _, tc := range cases {
		t.Run(strconv.Itoa(tc.status), func(t *testing.T) {
			err := c.Merge(context.Background(), testRepo, tc.number, "headsha", "Title (#7)", "Body\n\nSigned-off-by: A <a@example.com>")
			if tc.ok != (err == nil) {
				t.Fatalf("error = %v, want ok %v", err, tc.ok)
			}
			if errors.Is(err, ErrMergeBlocked) != tc.blocked {
				t.Errorf("error = %v, want blocked %v", err, tc.blocked)
			}
			if errors.Is(err, ErrNotFound) != tc.missing {
				t.Errorf("error = %v, want not found %v", err, tc.missing)
			}
			if tc.text != "" && !strings.Contains(err.Error(), tc.text) {
				t.Errorf("error = %v, want GitHub's message %q", err, tc.text)
			}
		})
	}
	// Without a title or a message GitHub would write the squash commit itself.
	for _, args := range [][3]string{{"", "T", "M"}, {"headsha", "", "M"}, {"headsha", "T", ""}} {
		if err := c.Merge(context.Background(), testRepo, 200, args[0], args[1], args[2]); err == nil {
			t.Errorf("Merge(%q, %q, %q) succeeded", args[0], args[1], args[2])
		}
	}
}

func TestCommits(t *testing.T) {
	commit := func(i int, verified bool, reason string) map[string]any {
		parents := []any{map[string]any{"sha": "parent"}}
		if i == 3 {
			// A merge commit has two parents.
			parents = append(parents, map[string]any{"sha": "other"})
		}
		return map[string]any{"sha": fmt.Sprintf("sha%03d", i), "parents": parents, "commit": map[string]any{
			"message":      fmt.Sprintf("feat: change %d\n\nSigned-off-by: A <a@example.com>", i),
			"author":       map[string]any{"name": "A", "email": "a@example.com"},
			"committer":    map[string]any{"name": "C", "email": "c@example.com"},
			"verification": map[string]any{"verified": verified, "reason": reason, "signature": nil, "payload": nil},
		}}
	}
	pages := map[int][][]map[string]any{1: {{commit(1, true, "valid"), commit(2, false, "unsigned"), commit(3, false, "gpgverify_unavailable")}}}
	// 150 commits come in two pages, 250 are more than GitHub lists.
	for number, total := range map[int]int{2: 150, 3: 250} {
		var all []map[string]any
		for i := range total {
			all = append(all, commit(i, true, "valid"))
		}
		for len(all) > 0 {
			n := min(len(all), 100)
			pages[number] = append(pages[number], all[:n])
			all = all[n:]
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/octo/widget/pulls/{n}/commits", func(w http.ResponseWriter, r *http.Request) {
		number, _ := strconv.Atoi(r.PathValue("n"))
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		if r.URL.Query().Get("per_page") != "100" || page < 1 {
			t.Errorf("query = %s", r.URL.RawQuery)
		}
		list, ok := pages[number]
		switch {
		case !ok:
			writeJSON(t, w, 404, map[string]any{"message": "Not Found"})
		case page > len(list):
			writeJSON(t, w, 200, []any{})
		default:
			writeJSON(t, w, 200, list[page-1])
		}
	})
	c := tokenClient(t, mux)
	ctx := context.Background()

	got, err := c.Commits(ctx, testRepo, 1)
	if err != nil || len(got) != 3 {
		t.Fatalf("Commits = %+v, %v", got, err)
	}
	want := Commit{SHA: "sha002", Message: "feat: change 2\n\nSigned-off-by: A <a@example.com>", AuthorName: "A",
		AuthorEmail: "a@example.com", CommitterName: "C", CommitterEmail: "c@example.com", Reason: "unsigned", Parents: 1}
	if got[2].Parents != 2 {
		t.Errorf("a merge commit has %d parents", got[2].Parents)
	}
	if got[1] != want || !got[0].Verified || got[0].Reason != "valid" {
		t.Errorf("commits = %+v", got)
	}
	// Only a failure of the verification service leaves the result open.
	if got[0].VerificationPending() || got[1].VerificationPending() || !got[2].VerificationPending() {
		t.Errorf("pending = %v %v %v, want false false true", got[0].VerificationPending(), got[1].VerificationPending(), got[2].VerificationPending())
	}
	if got, err := c.Commits(ctx, testRepo, 2); err != nil || len(got) != 150 || got[149].SHA != "sha149" {
		t.Errorf("two pages: %d commits, %v", len(got), err)
	}
	if _, err := c.Commits(ctx, testRepo, 3); !errors.Is(err, ErrTooManyCommits) {
		t.Errorf("250 commits: error = %v, want ErrTooManyCommits", err)
	}
	if _, err := c.Commits(ctx, testRepo, 9); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown pull request: error = %v, want ErrNotFound", err)
	}
}

func TestMarkReady(t *testing.T) {
	var mutations atomic.Int32
	mux := http.NewServeMux()
	pull := func(number int, draft bool) {
		mux.HandleFunc(fmt.Sprintf("GET /repos/octo/widget/pulls/%d", number), func(w http.ResponseWriter, r *http.Request) {
			writeJSON(t, w, 200, map[string]any{"number": number, "node_id": fmt.Sprintf("PR_node%d", number), "draft": draft})
		})
	}
	pull(1, true)
	pull(2, false)
	pull(3, true)
	pull(4, true)
	mux.HandleFunc("POST /graphql", func(w http.ResponseWriter, r *http.Request) {
		mutations.Add(1)
		body := readJSON(t, r)
		query, _ := body["query"].(string)
		if !strings.Contains(query, "markPullRequestReadyForReview") || !strings.Contains(query, "pullRequestId: $id") {
			t.Errorf("query = %q", query)
		}
		vars, _ := body["variables"].(map[string]any)
		switch vars["id"] {
		case "PR_node1":
			writeJSON(t, w, 200, map[string]any{"data": map[string]any{
				"markPullRequestReadyForReview": map[string]any{"pullRequest": map[string]any{"isDraft": false}}}})
		case "PR_node3":
			writeJSON(t, w, 200, map[string]any{"data": nil, "errors": []map[string]any{
				{"type": "FORBIDDEN", "message": "Resource not accessible by integration"}}})
		case "PR_node4":
			writeJSON(t, w, 200, map[string]any{"data": nil, "errors": []map[string]any{
				{"type": "NOT_FOUND", "message": "Could not resolve to a node with the global id of 'PR_node4'"}}})
		default:
			t.Errorf("variables = %v", body["variables"])
			w.WriteHeader(400)
		}
	})
	c := tokenClient(t, mux)
	ctx := context.Background()

	if err := c.MarkReady(ctx, testRepo, 1); err != nil {
		t.Errorf("MarkReady of a draft: %v", err)
	}
	if got := mutations.Load(); got != 1 {
		t.Errorf("mutations = %d, want 1", got)
	}
	if err := c.MarkReady(ctx, testRepo, 2); err != nil {
		t.Errorf("MarkReady of a ready pull request: %v", err)
	}
	if got := mutations.Load(); got != 1 {
		t.Errorf("mutations after a ready pull request = %d, want still 1", got)
	}
	err := c.MarkReady(ctx, testRepo, 3)
	if err == nil || errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "Resource not accessible") {
		t.Errorf("MarkReady with a GraphQL error = %v", err)
	}
	if err := c.MarkReady(ctx, testRepo, 4); !errors.Is(err, ErrNotFound) {
		t.Errorf("MarkReady with NOT_FOUND = %v, want ErrNotFound", err)
	}
	if err := c.MarkReady(ctx, testRepo, 5); !errors.Is(err, ErrNotFound) {
		t.Errorf("MarkReady of a missing pull request = %v, want ErrNotFound", err)
	}
}
