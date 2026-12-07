package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
)

func invoke(args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := run(args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestVersionAndUsage(t *testing.T) {
	if code, stdout, _ := invoke("argus-runner", "version"); code != 0 || strings.TrimSpace(stdout) != version {
		t.Fatalf("version: code %d, stdout %q", code, stdout)
	}
	if code, _, stderr := invoke("argus-runner"); code != 2 || !strings.Contains(stderr, "usage:") {
		t.Fatalf("no command: code %d, stderr %q", code, stderr)
	}
	if code, _, stderr := invoke("argus-runner", "dance"); code != 2 || !strings.Contains(stderr, "unknown command") {
		t.Fatalf("unknown command: code %d, stderr %q", code, stderr)
	}
}

func TestAgentCLIByNameAndSubcommand(t *testing.T) {
	out := t.TempDir()
	t.Setenv("ARGUS_OUT", out)
	if code, stdout, stderr := invoke("/some/path/argus", "ask", "Which way?"); code != 0 || !strings.Contains(stdout, "Stop now.") {
		t.Fatalf("argus ask: code %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	if b, err := os.ReadFile(filepath.Join(out, "question.md")); err != nil || string(b) != "Which way?\n" {
		t.Fatalf("question = %q, %v", b, err)
	}
	if code, _, stderr := invoke("argus-runner", "agent", "report", "--summary", "done", "--verdict", "approve"); code != 0 {
		t.Fatalf("agent report: code %d, stderr %q", code, stderr)
	}
	var res api.RunResult
	b, err := os.ReadFile(filepath.Join(out, "report.json"))
	if err != nil || json.Unmarshal(b, &res) != nil || res.Summary != "done" || res.Verdict != "approve" {
		t.Fatalf("report = %q, %v", b, err)
	}
	// Under the name argus the runner commands do not exist.
	if code, _, _ := invoke("argus", "run"); code != 1 {
		t.Fatalf("argus run: code %d", code)
	}
}

func TestEnrolCommand(t *testing.T) {
	var got api.EnrolRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/runner/v1/enrol" || json.NewDecoder(r.Body).Decode(&got) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(api.EnrolResponse{DeviceID: "dev-7"})
	}))
	defer srv.Close()
	home := filepath.Join(t.TempDir(), "argus")
	t.Setenv("ARGUS_HOME", home)

	code, stdout, stderr := invoke("argus-runner", "enrol", "--server", srv.URL, "--token", "tok", "--name", "laptop", "--slots", "2")
	if code != 0 || !strings.Contains(stdout, "argus-runner run") || !strings.Contains(stdout, "dev-7") {
		t.Fatalf("enrol: code %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	if got.Token != "tok" || got.Name != "laptop" || got.Slots != 2 || len(got.PublicKey) != 32 {
		t.Fatalf("request = %+v", got)
	}
	for _, name := range []string{"config.json", "device.key"} {
		if _, err := os.Stat(filepath.Join(home, name)); err != nil {
			t.Fatal(err)
		}
	}
	if code, _, stderr := invoke("argus-runner", "enrol", "--server", srv.URL, "--token", "tok"); code != 1 || !strings.Contains(stderr, "--force") {
		t.Fatalf("second enrol: code %d, stderr %q", code, stderr)
	}
}
