package github

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func commitBody(n int) []map[string]any {
	var out []map[string]any
	for i := 0; i < n; i++ {
		out = append(out, map[string]any{"sha": strings.Repeat("a", 39) + string(rune('a'+i%26)), "parents": []any{map[string]any{}},
			"commit": map[string]any{"message": "feat: x", "verification": map[string]any{"verified": true, "reason": "valid"}}})
	}
	return out
}

func TestCompareAcrossAForkNamesBothSidesWithTheirOwners(t *testing.T) {
	var seen []string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/octo/widget/compare/{spec...}", func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.PathValue("spec")+"?"+r.URL.RawQuery)
		if r.Header.Get("Accept") == acceptDiff {
			_, _ = w.Write([]byte("diff --git a/x b/x\n"))
			return
		}
		writeJSON(t, w, 200, map[string]any{"status": "ahead", "total_commits": 2, "commits": commitBody(2)})
	})
	c := tokenClient(t, mux)
	ctx := context.Background()

	diff, err := c.CompareDiff(ctx, testRepo, "octo:main", "me:feat/x")
	if err != nil || diff != "diff --git a/x b/x\n" {
		t.Fatalf("diff = %q, %v", diff, err)
	}
	commits, err := c.CompareCommits(ctx, testRepo, "octo:main", "me:feat/x")
	if err != nil || len(commits) != 2 || !commits[0].Verified {
		t.Fatalf("commits = %+v, %v", commits, err)
	}
	status, err := c.CompareStatus(ctx, testRepo, "main", "feat/x")
	if err != nil || status != "ahead" {
		t.Fatalf("status = %q, %v", status, err)
	}
	want := []string{"octo:main...me:feat/x?", "octo:main...me:feat/x?page=1&per_page=100", "main...feat/x?per_page=1"}
	if strings.Join(seen, "|") != strings.Join(want, "|") {
		t.Fatalf("requests = %q, want %q", seen, want)
	}
}

func TestCompareRefusesARefThatIsNoBranch(t *testing.T) {
	c := tokenClient(t, http.NewServeMux())
	for _, head := range []string{"", "a...b", "a b", "x?y"} {
		if _, err := c.CompareDiff(context.Background(), testRepo, "main", head); err == nil {
			t.Errorf("head %q: want an error", head)
		}
	}
}

func TestCompareCommitsStopsAtTheLimitGitHubLists(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/octo/widget/compare/{spec...}", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, 200, map[string]any{"status": "ahead", "total_commits": 400, "commits": commitBody(100)})
	})
	c := tokenClient(t, mux)
	if _, err := c.CompareCommits(context.Background(), testRepo, "main", "feat/x"); !errors.Is(err, ErrTooManyCommits) {
		t.Fatalf("error = %v", err)
	}
}

func TestFindForkPRMatchesTheHeadRepositoryOfTheFork(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/octo/widget/pulls", func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("head"); got != "me:feat/x" {
			t.Errorf("head = %q", got)
		}
		writeJSON(t, w, 200, []map[string]any{
			{"number": 3, "head": map[string]any{"ref": "feat/x", "sha": "s3", "repo": map[string]any{"full_name": "other/widget"}}},
			{"number": 4, "head": map[string]any{"ref": "feat/x", "sha": "s4", "repo": map[string]any{"full_name": "me/widget"}}},
		})
	})
	c := tokenClient(t, mux)
	pr, found, err := c.FindForkPR(context.Background(), testRepo, "me/widget", "feat/x")
	if err != nil || !found || pr.Number != 4 {
		t.Fatalf("pr = %+v, %v, %v", pr, found, err)
	}
	if _, found, _ := c.FindForkPR(context.Background(), testRepo, "me/else", "feat/x"); found {
		t.Fatal("a pull request of another repository must not match")
	}
}

func TestHasMergedPRNeedsAMergedPullRequestFromTheHeadRepository(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/octo/widget/pulls", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("head") != "me:feat/x" || q.Get("state") != "closed" {
			t.Errorf("query = %v", q)
		}
		merged := "2026-12-01T10:00:00Z"
		writeJSON(t, w, 200, []map[string]any{
			// Closed without a merge.
			{"number": 1, "state": "closed", "head": map[string]any{"ref": "feat/x", "repo": map[string]any{"full_name": "me/widget"}}},
			// Merged, but from another repository.
			{"number": 2, "state": "closed", "merged_at": merged, "head": map[string]any{"ref": "feat/x", "repo": map[string]any{"full_name": "other/widget"}}},
			// Merged from another branch.
			{"number": 3, "state": "closed", "merged_at": merged, "head": map[string]any{"ref": "feat/y", "repo": map[string]any{"full_name": "me/widget"}}},
		})
	})
	c := tokenClient(t, mux)
	if ok, err := c.HasMergedPR(context.Background(), testRepo, "me/widget", "feat/x"); err != nil || ok {
		t.Fatalf("merged = %v, %v", ok, err)
	}
	mux2 := http.NewServeMux()
	mux2.HandleFunc("GET /repos/octo/widget/pulls", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, 200, []map[string]any{
			{"number": 4, "state": "closed", "merged_at": "2026-12-01T10:00:00Z",
				"head": map[string]any{"ref": "feat/x", "repo": map[string]any{"full_name": "Me/Widget"}}},
		})
	})
	c2 := tokenClient(t, mux2)
	if ok, err := c2.HasMergedPR(context.Background(), testRepo, "me/widget", "feat/x"); err != nil || !ok {
		t.Fatalf("merged = %v, %v", ok, err)
	}
	// A head repository that was deleted has no repo in the answer and never matches.
	mux3 := http.NewServeMux()
	mux3.HandleFunc("GET /repos/octo/widget/pulls", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, 200, []map[string]any{{"number": 5, "state": "closed", "merged_at": "2026-12-01T10:00:00Z", "head": map[string]any{"ref": "feat/x"}}})
	})
	c3 := tokenClient(t, mux3)
	if ok, err := c3.HasMergedPR(context.Background(), testRepo, "me/widget", "feat/x"); err != nil || ok {
		t.Fatalf("merged = %v, %v", ok, err)
	}
}

func TestHasMergedPRReadsFurtherPagesUpToACap(t *testing.T) {
	pull := func(n int, merged bool) map[string]any {
		pr := map[string]any{"number": n, "state": "closed", "head": map[string]any{"ref": "feat/x", "repo": map[string]any{"full_name": "me/widget"}}}
		if merged {
			pr["merged_at"] = "2026-12-01T10:00:00Z"
		}
		return pr
	}
	page := func(merged bool) []map[string]any {
		out := make([]map[string]any, 0, 100)
		for i := 0; i < 100; i++ {
			out = append(out, pull(i, merged && i == 99))
		}
		return out
	}
	var pages []string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/octo/widget/pulls", func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Query().Get("page")
		pages = append(pages, p)
		writeJSON(t, w, 200, page(p == "3"))
	})
	c := tokenClient(t, mux)
	if ok, err := c.HasMergedPR(context.Background(), testRepo, "me/widget", "feat/x"); err != nil || !ok {
		t.Fatalf("merged = %v, %v", ok, err)
	}
	if strings.Join(pages, ",") != "1,2,3" {
		t.Fatalf("pages = %v", pages)
	}
	// Full pages without a merge stop at the cap.
	pages = nil
	mux2 := http.NewServeMux()
	mux2.HandleFunc("GET /repos/octo/widget/pulls", func(w http.ResponseWriter, r *http.Request) {
		pages = append(pages, r.URL.Query().Get("page"))
		writeJSON(t, w, 200, page(false))
	})
	c2 := tokenClient(t, mux2)
	if ok, err := c2.HasMergedPR(context.Background(), testRepo, "me/widget", "feat/x"); err != nil || ok || len(pages) != maxMergedPRPages {
		t.Fatalf("merged = %v, %v, pages = %v", ok, err, pages)
	}
}

func TestRepoReportsTheForkAndThePushPermission(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/me/widget", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, 200, map[string]any{"full_name": "me/widget", "default_branch": "main", "fork": true,
			"parent": map[string]any{"full_name": "octo/widget"}, "permissions": map[string]any{"push": true}})
	})
	mux.HandleFunc("GET /repos/octo/widget", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, 200, map[string]any{"full_name": "octo/widget", "default_branch": "main"})
	})
	c := tokenClient(t, mux)
	info, err := c.Repo(context.Background(), "me/widget")
	if err != nil || !info.Fork || info.Parent != "octo/widget" || !info.CanPush {
		t.Fatalf("info = %+v, %v", info, err)
	}
	plain, err := c.Repo(context.Background(), testRepo)
	if err != nil || plain.Fork || plain.Parent != "" || plain.CanPush {
		t.Fatalf("plain = %+v, %v", plain, err)
	}
}
