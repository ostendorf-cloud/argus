package github

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

func TestListIssues(t *testing.T) {
	var query map[string]string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/octo/widget/issues", func(w http.ResponseWriter, r *http.Request) {
		query = map[string]string{}
		for k := range r.URL.Query() {
			query[k] = r.URL.Query().Get(k)
		}
		writeJSON(t, w, 200, []map[string]any{
			{"number": 7, "node_id": "I_7", "title": "Fix it", "body": "Details", "html_url": "https://github.com/octo/widget/issues/7",
				"state": "open", "user": map[string]any{"login": "ada", "id": 42}, "labels": []map[string]any{{"name": "argus"}},
				"updated_at": "2026-01-02T03:04:05Z"},
			{"number": 8, "title": "A pull request", "state": "open", "user": map[string]any{"login": "ada"},
				"pull_request": map[string]any{"url": "x"}, "updated_at": "2026-01-02T03:05:05Z"},
		})
	})
	mux.HandleFunc("GET /repos/octo/widget/issues/7", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, 200, map[string]any{"number": 7, "title": "Fix it", "state": "closed", "user": map[string]any{"login": "ada"},
			"updated_at": "2026-01-03T00:00:00Z"})
	})
	mux.HandleFunc("GET /repos/octo/widget/issues/9", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, 404, map[string]any{"message": "Not Found"})
	})
	c := tokenClient(t, mux)
	ctx := context.Background()

	since := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	list, err := c.ListIssues(ctx, testRepo, "argus", since, 1, 500)
	if err != nil || len(list) != 2 {
		t.Fatalf("ListIssues = %v, %v", list, err)
	}
	if query["state"] != "open" || query["labels"] != "argus" || query["sort"] != "updated" || query["direction"] != "asc" ||
		query["since"] != "2026-01-01T00:00:00Z" || query["per_page"] != "100" {
		t.Errorf("query = %v", query)
	}
	first := list[0]
	if first.Number != 7 || first.Author != "ada" || first.AuthorID != 42 || first.IsPull || len(first.Labels) != 1 || first.Labels[0] != "argus" ||
		!first.UpdatedAt.Equal(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)) {
		t.Errorf("first = %+v", first)
	}
	if !list[1].IsPull {
		t.Errorf("a pull request was not marked: %+v", list[1])
	}
	if _, err := c.ListIssues(ctx, testRepo, "argus", time.Time{}, 3, 1); err != nil || query["since"] != "" || query["per_page"] != "1" || query["page"] != "3" {
		t.Errorf("without since: %v, query %v", err, query)
	}

	one, err := c.GetIssue(ctx, testRepo, 7)
	if err != nil || one.State != "closed" {
		t.Errorf("GetIssue = %+v, %v", one, err)
	}
	if _, err := c.GetIssue(ctx, testRepo, 9); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetIssue(9) = %v, want ErrNotFound", err)
	}
}
