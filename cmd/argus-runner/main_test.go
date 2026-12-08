package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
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
	// An empty PATH: no tool of this machine is asked, and every check of doctor fails.
	t.Setenv("PATH", t.TempDir())
	userHome := t.TempDir()
	t.Setenv("HOME", userHome)
	t.Setenv("ARGUS_ENROL_TOKEN", "")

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

	// The token may come from the environment, so it stays out of the process list.
	if code, _, stderr := invoke("argus-runner", "enrol", "--server", srv.URL, "--force"); code != 1 || !strings.Contains(stderr, "ARGUS_ENROL_TOKEN") {
		t.Fatalf("enrol without a token: code %d, stderr %q", code, stderr)
	}
	t.Setenv("ARGUS_ENROL_TOKEN", "env-tok")
	if code, _, stderr := invoke("argus-runner", "enrol", "--server", srv.URL, "--force"); code != 0 || got.Token != "env-tok" {
		t.Fatalf("enrol with the token in the environment: code %d, stderr %q, token %q", code, stderr, got.Token)
	}
	if len(got.Inventory.Checks) != 7 {
		t.Fatalf("inventory checks = %+v", got.Inventory.Checks)
	}

	// doctor prints a table and fails. run refuses to start and says how to go on.
	code, stdout, _ = invoke("argus-runner", "doctor")
	if code != 1 || !strings.Contains(stdout, "CHECK") || !strings.Contains(stdout, "FAILED") || !strings.Contains(stdout, "missing, optional") || !strings.Contains(stdout, "claude.ai/install.sh") {
		t.Fatalf("doctor: code %d\n%s", code, stdout)
	}
	code, _, stderr = invoke("argus-runner", "run")
	if code != 1 || !strings.Contains(stderr, "--skip-checks") || !strings.Contains(stderr, "FAILED") {
		t.Fatalf("run with failed checks: code %d\n%s", code, stderr)
	}

	// The service file lands in the home directory of the test, and nothing is started.
	code, stdout, stderr = invoke("argus-runner", "service", "install", "--no-start")
	var file string
	switch runtime.GOOS {
	case "darwin":
		file = filepath.Join(userHome, "Library", "LaunchAgents", "io.argus.runner.plist")
	case "linux":
		file = filepath.Join(userHome, ".config", "systemd", "user", "argus-runner.service")
	default:
		t.Skip("no service support on " + runtime.GOOS)
	}
	text, err := os.ReadFile(file)
	if code != 0 || err != nil || !strings.Contains(string(text), home) || !strings.Contains(stdout, "Not started") {
		t.Fatalf("service install: code %d, %v, stdout %q, stderr %q", code, err, stdout, stderr)
	}
	if code, stdout, _ := invoke("argus-runner", "service", "uninstall", "--no-start"); code != 0 || !strings.Contains(stdout, "Removed") {
		t.Fatalf("service uninstall: code %d, stdout %q", code, stdout)
	}
	if code, _, stderr := invoke("argus-runner", "service", "restart"); code != 1 || !strings.Contains(stderr, "install, uninstall or status") {
		t.Fatalf("unknown service command: code %d, stderr %q", code, stderr)
	}
}

// The sessions use a configuration directory of their own and need a login there.
func TestLoginCommandAndHints(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake claude is a shell script")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(api.EnrolResponse{DeviceID: "dev-7"})
	}))
	defer srv.Close()
	home := filepath.Join(t.TempDir(), "argus")
	t.Setenv("ARGUS_HOME", home)
	t.Setenv("ARGUS_CLAUDE_CONFIG_DIR", "")
	t.Setenv("ARGUS_ENROL_TOKEN", "")
	t.Setenv("HOME", t.TempDir())
	// The login state of the fake is a file in the configuration directory it is given.
	bin := t.TempDir()
	fake := "#!/bin/sh\n" +
		"case \"$1 $2\" in\n" +
		"  \"--version \") echo '2.1.332 (Claude Code)' ;;\n" +
		"  \"auth status\") if [ -f \"$CLAUDE_CONFIG_DIR/logged-in\" ]; then echo '{\"loggedIn\":true}'; else echo '{\"loggedIn\":false}'; exit 1; fi ;;\n" +
		"esac\n"
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)

	const hint = "argus-runner login"
	code, stdout, stderr := invoke("argus-runner", "enrol", "--server", srv.URL, "--token", "tok")
	if code != 0 || !strings.Contains(stdout, hint) {
		t.Fatalf("enrol without a login: code %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	// run names the fix, with and without the checks.
	code, _, stderr = invoke("argus-runner", "run")
	if code != 1 || !strings.Contains(stderr, hint) || !strings.Contains(stderr, "claude_login") {
		t.Fatalf("run without a login: code %d, stderr %q", code, stderr)
	}
	if code, _, _ := invoke("argus-runner", "login", "--check"); code != 1 {
		t.Fatalf("login --check without a login: code %d", code)
	}
	// Standard input is a pipe here: no terminal.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close(); _ = w.Close() }()
	old := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = old }()
	if code, _, stderr := invoke("argus-runner", "login"); code != 1 || !strings.Contains(stderr, "needs a terminal") {
		t.Fatalf("login without a terminal: code %d, stderr %q", code, stderr)
	}

	// With a login there is no hint and the check passes.
	dir := filepath.Join(home, "claude")
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("configuration directory: %v, %v", fi, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "logged-in"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := invoke("argus-runner", "login", "--check"); code != 0 {
		t.Fatalf("login --check with a login: code %d", code)
	}
	code, stdout, _ = invoke("argus-runner", "enrol", "--server", srv.URL, "--token", "tok", "--force")
	if code != 0 || strings.Contains(stdout, hint) {
		t.Fatalf("enrol with a login: code %d, stdout %q", code, stdout)
	}
	code, _, stderr = invoke("argus-runner", "run")
	if strings.Contains(stderr, hint) {
		t.Fatalf("run with a login: code %d, stderr %q", code, stderr)
	}
}

func TestSigningKeyCommand(t *testing.T) {
	// The key is a file in the state directory. No home directory and no agent take part.
	state := filepath.Join(t.TempDir(), "argus")
	home := t.TempDir()
	t.Setenv("ARGUS_HOME", state)
	t.Setenv("HOME", home)
	t.Setenv("SSH_AUTH_SOCK", "")

	code, first, stderr := invoke("argus-runner", "signing-key")
	if code != 0 || !strings.Contains(first, "\nssh-ed25519 AAAA") || !strings.Contains(first, "SSH and GPG keys") || !strings.Contains(first, "signing") {
		t.Fatalf("signing-key: code %d, stdout %q, stderr %q", code, first, stderr)
	}
	if strings.Contains(first, "PRIVATE") {
		t.Fatal("the private key was printed")
	}
	fi, err := os.Stat(filepath.Join(state, "signing_key"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("private key: %v, %v", fi, err)
	}
	// The key stays the same: it is registered at GitHub.
	if code, second, _ := invoke("argus-runner", "signing-key"); code != 0 || second != first {
		t.Fatalf("second call: code %d, stdout %q, want %q", code, second, first)
	}
	if left, _ := os.ReadDir(home); len(left) != 0 {
		t.Fatalf("the home directory was written to: %v", left)
	}

	// Without ssh-keygen the command says what to install.
	t.Setenv("ARGUS_HOME", filepath.Join(t.TempDir(), "other"))
	t.Setenv("PATH", t.TempDir())
	if code, _, stderr := invoke("argus-runner", "signing-key"); code != 1 || !strings.Contains(stderr, "OpenSSH") {
		t.Fatalf("without ssh-keygen: code %d, stderr %q", code, stderr)
	}
}

func TestRunNeedsAnEnrolment(t *testing.T) {
	t.Setenv("ARGUS_HOME", filepath.Join(t.TempDir(), "argus"))
	if code, _, stderr := invoke("argus-runner", "run"); code != 1 || !strings.Contains(stderr, "argus-runner enrol") {
		t.Fatalf("run without enrolment: code %d, stderr %q", code, stderr)
	}
}
