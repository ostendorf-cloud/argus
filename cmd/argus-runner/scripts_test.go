//go:build unix

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
)

// These tests run the shell scripts of scripts/ against a local HTTP server that plays
// the GitHub release or the Argus server. HOME, ARGUS_HOME and TMPDIR point into the test
// directory, and the PATH holds the system tools only.

const systemPath = "/usr/bin:/bin"

// fakeRunner is what the release serves as argus-runner. It logs how it is called.
const fakeRunner = `#!/bin/sh
printf '%s\n' "$*" >> "$FAKE_LOG"
if [ "$1" = enrol ]; then
  printf 'token in environment: %s\n' "$ARGUS_ENROL_TOKEN" >> "$FAKE_LOG"
  mkdir -p "$ARGUS_HOME" && : > "$ARGUS_HOME/config.json"
fi
`

type installEnv struct {
	t       *testing.T
	home    string
	binDir  string
	log     string
	release *httptest.Server
	// asset is the file the script asks for on this platform.
	asset string

	mu       sync.Mutex
	served   string // the asset the release holds
	checksum string // its line in checksums.txt
}

// serve changes what the release holds.
func (e *installEnv) serve(asset, checksum string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if asset != "" {
		e.served = asset
	}
	e.checksum = checksum
}

func newInstallEnv(t *testing.T) *installEnv {
	t.Helper()
	root := t.TempDir()
	e := &installEnv{
		t:      t,
		home:   filepath.Join(root, "home"),
		binDir: filepath.Join(root, "home", "bin"),
		log:    filepath.Join(root, "runner.log"),
		asset:  "argus-runner_" + runtime.GOOS + "_" + runtime.GOARCH,
	}
	sum := sha256.Sum256([]byte(fakeRunner))
	e.serve(e.asset, hex.EncodeToString(sum[:]))
	e.release = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.mu.Lock()
		served, checksum := e.served, e.checksum
		e.mu.Unlock()
		switch r.URL.Path {
		case "/release/" + served:
			_, _ = io.WriteString(w, fakeRunner)
		case "/release/checksums.txt":
			_, _ = io.WriteString(w, "0000  argus-runner_other_arch\n"+checksum+"  "+served+"\n")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(e.release.Close)
	for _, dir := range []string{e.home, filepath.Join(root, "tmp")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return e
}

// run starts scripts/install.sh. extraEnv is added to a minimal environment.
func (e *installEnv) run(extraEnv []string, args ...string) (string, error) {
	e.t.Helper()
	cmd := exec.Command("sh", append([]string{filepath.Join("..", "..", "scripts", "install.sh")}, args...)...)
	cmd.Env = append([]string{
		"PATH=" + systemPath,
		"HOME=" + e.home,
		"TMPDIR=" + filepath.Join(filepath.Dir(e.home), "tmp"),
		"ARGUS_HOME=" + filepath.Join(e.home, "state"),
		"ARGUS_BIN_DIR=" + e.binDir,
		"ARGUS_DOWNLOAD_BASE=" + e.release.URL + "/release",
		"FAKE_LOG=" + e.log,
	}, extraEnv...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (e *installEnv) calls() string {
	b, err := os.ReadFile(e.log)
	if err != nil && !os.IsNotExist(err) {
		e.t.Fatal(err)
	}
	return string(b)
}

func TestInstallScript(t *testing.T) {
	e := newInstallEnv(t)
	out, err := e.run([]string{"ARGUS_ENROL_TOKEN=enrol-secret"},
		"--skip-mise", "--skip-claude", "--server", "https://argus.example", "--name", "laptop", "--slots", "2")
	if err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	installed := filepath.Join(e.binDir, "argus-runner")
	fi, err := os.Stat(installed)
	if err != nil || fi.Mode().Perm() != 0o755 {
		t.Fatalf("installed binary: %v, %v\n%s", fi, err, out)
	}
	if b, _ := os.ReadFile(installed); string(b) != fakeRunner {
		t.Fatal("the installed binary is not the downloaded one")
	}
	want := "enrol --server https://argus.example --name laptop --slots 2\ntoken in environment: enrol-secret\nservice install\ndoctor\n"
	if got := e.calls(); got != want {
		t.Fatalf("runner calls = %q, want %q", got, want)
	}
	for _, text := range []string{"Checksum verified", "is not on your PATH", "mise: missing, skipped", "claude: missing, skipped"} {
		if !strings.Contains(out, text) {
			t.Errorf("output lacks %q:\n%s", text, out)
		}
	}
	if strings.Contains(out, "enrol-secret") {
		t.Fatalf("the token is in the output:\n%s", out)
	}
	if left, _ := os.ReadDir(filepath.Join(filepath.Dir(e.home), "tmp")); len(left) != 0 {
		t.Fatalf("temporary files left: %v", left)
	}

	// A second run updates the binary and keeps the enrolment.
	if err := os.Remove(e.log); err != nil {
		t.Fatal(err)
	}
	out, err = e.run(nil, "--skip-mise", "--skip-claude", "--server", "https://argus.example", "--token", "other")
	if err != nil || !strings.Contains(out, "already enrolled") {
		t.Fatalf("second install: %v\n%s", err, out)
	}
	if got := e.calls(); got != "service install\ndoctor\n" {
		t.Fatalf("runner calls of the second run = %q", got)
	}
}

func TestInstallScriptRefusesBadDownloads(t *testing.T) {
	t.Run("checksum mismatch", func(t *testing.T) {
		e := newInstallEnv(t)
		e.serve("", strings.Repeat("0", 64))
		out, err := e.run(nil, "--skip-mise", "--skip-claude")
		if err == nil || !strings.Contains(out, "checksum mismatch") {
			t.Fatalf("install: %v\n%s", err, out)
		}
		if _, err := os.Stat(e.binDir); !os.IsNotExist(err) {
			t.Fatalf("something was installed: %v", err)
		}
	})
	t.Run("release without this platform", func(t *testing.T) {
		e := newInstallEnv(t)
		e.serve("argus-runner_plan9_mips", strings.Repeat("0", 64))
		out, err := e.run(nil, "--skip-mise", "--skip-claude")
		if err == nil || !strings.Contains(out, "the download failed") {
			t.Fatalf("install: %v\n%s", err, out)
		}
	})
	t.Run("unknown option", func(t *testing.T) {
		e := newInstallEnv(t)
		if out, err := e.run(nil, "--frobnicate"); err == nil || !strings.Contains(out, "unknown option") {
			t.Fatalf("install: %v\n%s", err, out)
		}
	})
	t.Run("server without token", func(t *testing.T) {
		e := newInstallEnv(t)
		out, err := e.run(nil, "--skip-mise", "--skip-claude", "--server", "https://argus.example")
		if err == nil || !strings.Contains(out, "ARGUS_ENROL_TOKEN") || strings.Contains(e.calls(), "enrol") {
			t.Fatalf("install: %v\n%s", err, out)
		}
	})
}

func TestInstallScriptDryRun(t *testing.T) {
	e := newInstallEnv(t)
	t.Setenv("PATH", systemPath)
	out, err := e.run([]string{"ARGUS_DOWNLOAD_BASE=", "ARGUS_REPO=someone/fork", "ARGUS_VERSION=v1.2.3"},
		"--dry-run", "--server", "https://argus.example", "--token", "enrol-secret", "--name", "laptop")
	if err != nil {
		t.Fatalf("dry run: %v\n%s", err, out)
	}
	base := "https://github.com/someone/fork/releases/download/v1.2.3/"
	wanted := []string{}
	// A system that ships one of the tools in a system directory is not asked to install it.
	for tool, line := range map[string]string{
		"mise":   "would run: curl -fsSL https://mise.run | sh",
		"claude": "would run: curl -fsSL https://claude.ai/install.sh | bash",
	} {
		if _, err := exec.LookPath(tool); err != nil {
			wanted = append(wanted, line)
		}
	}
	for _, text := range append(wanted,
		"would download "+base+e.asset,
		"would verify it against "+base+"checksums.txt",
		"would install it as "+filepath.Join(e.binDir, "argus-runner"),
		"enrol --server https://argus.example --name laptop",
		"service install",
		"doctor",
	) {
		if !strings.Contains(out, text) {
			t.Errorf("output lacks %q", text)
		}
	}
	if strings.Contains(out, "enrol-secret") {
		t.Fatalf("the token is in the output:\n%s", out)
	}
	if _, err := os.Stat(e.binDir); !os.IsNotExist(err) || e.calls() != "" {
		t.Fatalf("the dry run changed something: %v, calls %q", err, e.calls())
	}

	// The default is the latest release of the upstream repository.
	out, err = e.run([]string{"ARGUS_DOWNLOAD_BASE="}, "--dry-run", "--skip-mise", "--skip-claude")
	if err != nil || !strings.Contains(out, "would download https://github.com/ostendorf-cloud/argus/releases/latest/download/"+e.asset) {
		t.Fatalf("dry run: %v\n%s", err, out)
	}
}

// fakeGo stands in for the go command in the dev runner script.
const fakeGo = `#!/bin/sh
printf '%s\n' "$*" >> "$FAKE_LOG"
case "$*" in
  *" enrol "*)
    printf 'token in environment: %s\n' "$ARGUS_ENROL_TOKEN" >> "$FAKE_LOG"
    mkdir -p "$ARGUS_HOME" && : > "$ARGUS_HOME/config.json" ;;
esac
`

func TestDevRunnerScript(t *testing.T) {
	const ownerToken = "owner-token-with-at-least-32-characters"
	var mu sync.Mutex
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		requests = append(requests, r.Method+" "+r.URL.Path)
		switch r.URL.Path {
		case "/auth/token":
			var login api.TokenLogin
			if json.NewDecoder(r.Body).Decode(&login) != nil || login.Token != ownerToken {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "argus_session", Value: "session-1", Path: "/"})
			w.WriteHeader(http.StatusNoContent)
		case "/api/v1/enrolment-tokens":
			cookie, err := r.Cookie("argus_session")
			if err != nil || cookie.Value != "session-1" || r.Header.Get("X-Argus-CSRF") != "1" || r.Method != http.MethodPost {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(api.EnrolmentToken{Token: "enrol-secret", Command: "argus-runner enrol --token enrol-secret"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	// A copy of the script in its own tree, so the repository root it works on is the test's.
	root := t.TempDir()
	script, err := os.ReadFile(filepath.Join("..", "..", "scripts", "dev-runner.sh"))
	if err != nil {
		t.Fatal(err)
	}
	bin, tmp, log := filepath.Join(root, "bin"), filepath.Join(root, "tmp"), filepath.Join(root, "go.log")
	for _, dir := range []string{bin, tmp, filepath.Join(root, "scripts")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		filepath.Join(root, "scripts", "dev-runner.sh"): string(script),
		filepath.Join(bin, "go"):                        fakeGo,
		filepath.Join(root, ".env"):                     "ARGUS_GITHUB_TOKEN=unrelated\nARGUS_OWNER_TOKEN=\"" + ownerToken + "\"\n",
	}
	for path, content := range files {
		if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("sh", append([]string{filepath.Join(root, "scripts", "dev-runner.sh")}, args...)...)
		cmd.Env = []string{"PATH=" + bin + ":" + systemPath, "HOME=" + root, "TMPDIR=" + tmp, "ARGUS_DEV_SERVER=" + server.URL, "FAKE_LOG=" + log}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("dev-runner: %v\n%s", err, out)
		}
		return string(out)
	}

	out := run()
	calls, _ := os.ReadFile(log)
	want := "run ./cmd/argus-runner enrol --server " + server.URL + " --name dev\ntoken in environment: enrol-secret\nrun ./cmd/argus-runner run\n"
	if string(calls) != want {
		t.Fatalf("go calls = %q, want %q", calls, want)
	}
	if strings.Contains(out, ownerToken) || strings.Contains(out, "enrol-secret") {
		t.Fatalf("a token is in the output:\n%s", out)
	}
	if left, _ := os.ReadDir(tmp); len(left) != 0 {
		t.Fatalf("the cookie jar was left behind: %v", left)
	}
	if _, err := os.Stat(filepath.Join(root, ".argus-dev", "config.json")); err != nil {
		t.Fatal(err)
	}

	// The second start reuses the enrolment: no login, no new token.
	count := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(requests)
	}
	before := count()
	if before != 2 {
		t.Fatalf("requests of the first start = %d, want a login and one token", before)
	}
	if out := run("other-name"); !strings.Contains(out, "Using the enrolment") {
		t.Fatalf("second start:\n%s", out)
	}
	calls, _ = os.ReadFile(log)
	if count() != before || !strings.HasSuffix(string(calls), "run ./cmd/argus-runner run\nrun ./cmd/argus-runner run\n") {
		t.Fatalf("second start: %d new requests, go calls %q", count()-before, calls)
	}
}
