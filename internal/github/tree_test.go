package github

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestTreeReadsEntriesWithModesAndUsesTheETag(t *testing.T) {
	var seen []string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/octo/widget/git/trees/{ref...}", func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.PathValue("ref")+"|"+r.URL.Query().Get("recursive")+"|"+r.Header.Get("If-None-Match"))
		if r.Header.Get("If-None-Match") == `"t1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"t1"`)
		writeJSON(t, w, 200, map[string]any{
			"sha": sha1Hex, "truncated": false,
			"tree": []map[string]any{
				{"path": "AGENTS.md", "mode": "100644", "type": "blob", "sha": sha2Hex, "size": 12},
				{"path": ".claude/skills", "mode": "120000", "type": "blob", "sha": sha2Hex, "size": 17},
				{"path": ".claude", "mode": "040000", "type": "tree", "sha": sha1Hex},
			},
		})
	})
	c := tokenClient(t, mux)
	first, err := c.Tree(context.Background(), testRepo, "release/v1", "")
	if err != nil || first.NotModified || first.Truncated || first.ETag != `"t1"` || first.SHA != sha1Hex || len(first.Entries) != 3 {
		t.Fatalf("Tree = %+v, %v", first, err)
	}
	if e := first.Entries[1]; e.Path != ".claude/skills" || e.Mode != ModeSymlink || e.Type != "blob" || e.Size != 17 {
		t.Fatalf("entry = %+v", e)
	}
	again, err := c.Tree(context.Background(), testRepo, "release/v1", first.ETag)
	if err != nil || !again.NotModified || again.ETag != `"t1"` || len(again.Entries) != 0 {
		t.Fatalf("Tree with the ETag = %+v, %v", again, err)
	}
	// The branch name keeps its slash, and the tree is asked for in one call.
	if len(seen) != 2 || seen[0] != "release/v1|1|" || seen[1] != `release/v1|1|"t1"` {
		t.Fatalf("requests = %v", seen)
	}
}

func TestTreeSaysWhenGitHubCutTheList(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/octo/widget/git/trees/main", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, 200, map[string]any{"sha": sha1Hex, "truncated": true, "tree": []map[string]any{
			{"path": "a", "mode": "100644", "type": "blob", "sha": sha2Hex, "size": 1}}})
	})
	got, err := tokenClient(t, mux).Tree(context.Background(), testRepo, "main", "")
	if err != nil || !got.Truncated || len(got.Entries) != 1 {
		t.Fatalf("Tree = %+v, %v", got, err)
	}
}

func TestTreeOfAMissingRepositoryIsNotFound(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/octo/widget/git/trees/main", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, 404, map[string]any{"message": "Not Found"})
	})
	if _, err := tokenClient(t, mux).Tree(context.Background(), testRepo, "main", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Tree = %v, want ErrNotFound", err)
	}
	if _, err := tokenClient(t, mux).Tree(context.Background(), testRepo, "", ""); err == nil {
		t.Fatal("Tree without a ref passed")
	}
}

func TestBlobDecodesTheContentAndHonoursTheLimit(t *testing.T) {
	text := "---\nname: x\n---\n" + strings.Repeat("line\n", 40)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/octo/widget/git/blobs/"+sha2Hex, func(w http.ResponseWriter, _ *http.Request) {
		enc := base64.StdEncoding.EncodeToString([]byte(text))
		// GitHub breaks the base64 text into lines.
		enc = enc[:60] + "\n" + enc[60:]
		writeJSON(t, w, 200, map[string]any{"content": enc, "encoding": "base64", "size": len(text)})
	})
	c := tokenClient(t, mux)
	got, err := c.Blob(context.Background(), testRepo, sha2Hex, 1<<10)
	if err != nil || string(got) != text {
		t.Fatalf("Blob = %q, %v", got, err)
	}
	if _, err := c.Blob(context.Background(), testRepo, sha2Hex, 50); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("Blob over the limit = %v, want ErrTooLarge", err)
	}
	if _, err := c.Blob(context.Background(), testRepo, "not-a-sha", 50); err == nil {
		t.Fatal("Blob of a bad sha passed")
	}
}

func TestBlobRefusesAnEncodingItDoesNotKnow(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/octo/widget/git/blobs/"+sha2Hex, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, 200, map[string]any{"content": "plain", "encoding": "utf-8", "size": 5})
	})
	if _, err := tokenClient(t, mux).Blob(context.Background(), testRepo, sha2Hex, 50); err == nil {
		t.Fatal("Blob with another encoding passed")
	}
}
