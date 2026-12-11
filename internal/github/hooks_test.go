package github

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestCreateHook(t *testing.T) {
	var body map[string]any
	mux := http.NewServeMux()
	mux.HandleFunc("POST /repos/octo/widget/hooks", func(w http.ResponseWriter, r *http.Request) {
		body = readJSON(t, r)
		writeJSON(t, w, 201, map[string]any{"id": 4711, "type": "Repository"})
	})
	mux.HandleFunc("POST /repos/octo/private/hooks", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, 404, map[string]any{"message": "Not Found"})
	})
	mux.HandleFunc("POST /repos/octo/forbidden/hooks", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, 403, map[string]any{"message": "Resource not accessible by personal access token"})
	})
	mux.HandleFunc("POST /repos/octo/invalid/hooks", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, 422, map[string]any{"message": "Validation Failed", "errors": []any{map[string]any{"message": "Hook already exists on this repository"}}})
	})
	c := tokenClient(t, mux)
	ctx := context.Background()

	id, err := c.CreateHook(ctx, testRepo, "https://hooks.example/webhooks/github/key", "s3cret")
	if err != nil || id != 4711 {
		t.Fatalf("CreateHook = %d, %v", id, err)
	}
	cfg, _ := body["config"].(map[string]any)
	if body["name"] != "web" || body["active"] != true || cfg["url"] != "https://hooks.example/webhooks/github/key" ||
		cfg["content_type"] != "json" || cfg["secret"] != "s3cret" {
		t.Errorf("body = %v", body)
	}
	events, _ := body["events"].([]any)
	if len(events) != 6 || events[0] != "check_run" || events[4] != "push" || events[5] != "issues" {
		t.Errorf("events = %v", events)
	}

	for _, repo := range []string{"octo/private", "octo/forbidden"} {
		_, err := c.CreateHook(ctx, repo, "https://hooks.example/x", "s")
		if !errors.Is(err, ErrHookPermission) {
			t.Errorf("CreateHook(%s) = %v, want ErrHookPermission", repo, err)
		}
	}
	if _, err := c.CreateHook(ctx, "octo/invalid", "https://hooks.example/x", "s"); err == nil ||
		errors.Is(err, ErrHookPermission) || !strings.Contains(err.Error(), "Hook already exists") {
		t.Errorf("CreateHook(invalid) = %v", err)
	}
	if _, err := c.CreateHook(ctx, "nonsense", "u", "s"); err == nil {
		t.Error("a repository name without a slash was accepted")
	}
}

func TestDeleteHook(t *testing.T) {
	var deleted []string
	mux := http.NewServeMux()
	mux.HandleFunc("DELETE /repos/octo/widget/hooks/{id}", func(w http.ResponseWriter, r *http.Request) {
		deleted = append(deleted, r.PathValue("id"))
		switch r.PathValue("id") {
		case "404":
			writeJSON(t, w, 404, map[string]any{"message": "Not Found"})
		case "403":
			writeJSON(t, w, 403, map[string]any{"message": "Must have admin rights to Repository."})
		case "500":
			writeJSON(t, w, 500, map[string]any{"message": "Server Error"})
		default:
			w.WriteHeader(204)
		}
	})
	c := tokenClient(t, mux)
	ctx := context.Background()
	for _, id := range []int64{4711, 404} {
		if err := c.DeleteHook(ctx, testRepo, id); err != nil {
			t.Errorf("DeleteHook(%d) = %v", id, err)
		}
	}
	if err := c.DeleteHook(ctx, testRepo, 403); !errors.Is(err, ErrHookPermission) {
		t.Errorf("DeleteHook(403) = %v", err)
	}
	if err := c.DeleteHook(ctx, testRepo, 500); err == nil || errors.Is(err, ErrHookPermission) {
		t.Errorf("DeleteHook(500) = %v", err)
	}
	if got := strings.Join(deleted, " "); got != "4711 404 403 500" {
		t.Errorf("deleted = %q", got)
	}
}
