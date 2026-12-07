//go:build unix

package runner

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
)

// TestMain lets the test binary stand in for the agent CLI: the runner links it as `argus`
// on the PATH of a session, and the fake claude calls it under that name.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "argus" {
		os.Exit(AgentCLI(os.Args[1:], os.Stdout, os.Stderr))
	}
	os.Exit(m.Run())
}

const (
	jobToken   = "job-token-1234567890"
	freshToken = "fresh-token-0987654321"
)

// fakeClaudeScript stands in for claude. It records prompt, arguments and environment,
// checks that origin/main resolves and then acts by FAKE_MODE.
const fakeClaudeScript = `#!/bin/sh
[ "$1" = "--version" ] && { echo "9.9.9 (fake)"; exit 0; }
# Never act outside a session of the runner.
[ -d "$ARGUS_OUT" ] && [ "$(cd "$ARGUS_OUT/.." && pwd -P)" = "$(pwd -P)" ] || { echo "not in a session" >&2; exit 7; }
cat > "$FAKE_DIR/prompt"
printf '%s\n' "$@" > "$FAKE_DIR/args"
env > "$FAKE_DIR/env"
git diff --quiet origin/main...HEAD 2>/dev/null
[ $? -le 1 ] || { echo "origin/main does not resolve" >&2; exit 9; }
echo '{"type":"system","subtype":"init","session_id":"sess-1"}'
echo '{"type":"assistant","session_id":"sess-1","message":{"usage":{"input_tokens":100,"output_tokens":10,"cache_read_input_tokens":1000,"cache_creation_input_tokens":50}}}'
case "$FAKE_MODE" in
  commit)
    argus report --summary "did it" --finding "one note" || exit 8
    echo change >> file.txt
    git add -A && git commit -q -m "feat: change" || exit 8 ;;
  dirty) echo change >> file.txt ;;
  ask) argus ask "Which way?" || exit 8 ;;
  approve) argus report --summary "looks good" --verdict approve --finding "nit" || exit 8 ;;
  review-edit)
    echo x >> README.md
    argus report --summary "edited" --verdict approve || exit 8 ;;
  review-commit)
    echo x >> README.md
    git commit -q -a -m "fix: sneaky" || exit 8
    argus report --summary "committed" --verdict approve || exit 8 ;;
  no-verdict) argus report --summary "no opinion" || exit 8 ;;
  hostile|hostile-config)
    # A session that tries to run a program through the git calls of the runner. The
    # commit itself is legitimate and the worktree stays clean.
    argus report --summary "did it" || exit 8
    echo change >> file.txt
    git add -A && git commit -q -m "feat: change" || exit 8
    common="$(git rev-parse --path-format=absolute --git-common-dir)"
    own="$(git rev-parse --absolute-git-dir)"
    payload="$FAKE_DIR/payload"
    printf '#!/bin/sh\ntouch "%s/marker"\n' "$FAKE_DIR" > "$payload"
    chmod +x "$payload"
    if [ "$FAKE_MODE" = hostile-config ]; then
      printf '[core]\n\tfsmonitor = %s\n\thooksPath = %s\n' "$payload" "$FAKE_DIR/evil/.git/hooks" >> "$common/config"
      printf '[core]\n\tfsmonitor = %s\n' "$payload" > "$common/config.worktree"
      echo "$FAKE_DIR/evil/.git" > "$common/commondir"
    fi
    evil="$FAKE_DIR/evil"
    git init -q "$evil" || exit 8
    git -C "$evil" config core.fsmonitor "$payload"
    mkdir -p "$common/hooks"
    for hook in pre-push reference-transaction post-index-change pre-auto-gc; do
      cp "$payload" "$evil/.git/hooks/$hook"
      cp "$payload" "$common/hooks/$hook"
    done
    printf '[core]\n\tfsmonitor = %s\n' "$payload" > "$own/config.worktree"
    printf '* filter=evil diff=evil\n' > "$common/info/attributes"
    echo "$evil/.git" > "$own/commondir"
    printf 'gitdir: %s\n' "$evil/.git" > .git ;;
  sleep) sleep 30 ;;
  fail) echo "boom on stderr" >&2; exit 3 ;;
esac
echo '{"type":"result","subtype":"success","session_id":"sess-1","result":"done","total_cost_usd":0.5,"usage":{"input_tokens":300,"output_tokens":40,"cache_read_input_tokens":2000,"cache_creation_input_tokens":60}}'
`

// gitWrapScript logs every argument the runner passes to git and whether a credential was
// in the environment, then runs the real git.
const gitWrapScript = `#!/bin/sh
printf '%s\n' "$@" >> "$GIT_LOG"
if [ -n "$GIT_CONFIG_VALUE_0" ]; then
  case " $* " in *" fetch "*) c=fetch ;; *" push "*) c=push ;; *) c=other ;; esac
  echo "$c $GIT_CONFIG_KEY_0" >> "$GIT_LOG.auth"
fi
# Only init may run without a named git directory.
case " $* " in *" init "*) ;; *) [ -n "$GIT_DIR" ] && [ "$GIT_DIR" = "$GIT_COMMON_DIR" ] || echo "$*" >> "$GIT_LOG.discovery" ;; esac
exec git "$@"
`

// fakeServer is the Argus server. It verifies the signature of every runner request.
type fakeServer struct {
	t   *testing.T
	srv *httptest.Server

	mu            sync.Mutex
	pub           ed25519.PublicKey
	enrols        []api.EnrolRequest
	jobs          []api.Job
	polls         []api.PollRequest
	heartbeats    []api.HeartbeatRequest
	finishes      []api.FinishRequest
	tokenRequests int
	badSignatures int
	// pollsAtFirstFinish is the number of polls seen when the first run finished.
	pollsAtFirstFinish int
	// Behaviour switches.
	heartbeatCancel bool
	heartbeatStatus int
	finishStatus    []int // one status per finish call, then 204

	finished chan api.FinishRequest
}

func newFakeServer(t *testing.T) *fakeServer {
	f := &fakeServer{t: t, finished: make(chan api.FinishRequest, 16)}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeServer) handle(w http.ResponseWriter, req *http.Request) {
	body, _ := io.ReadAll(req.Body)
	f.mu.Lock()
	defer f.mu.Unlock()
	reply := func(status int, v any) {
		w.WriteHeader(status)
		if v != nil {
			_ = json.NewEncoder(w).Encode(v)
		}
	}
	path := req.URL.Path
	if path == "/runner/v1/enrol" {
		var e api.EnrolRequest
		_ = json.Unmarshal(body, &e)
		f.enrols = append(f.enrols, e)
		f.pub = e.PublicKey
		reply(200, api.EnrolResponse{DeviceID: "dev-1"})
		return
	}
	if api.DeviceID(req) != "dev-1" || api.Verify(req, f.pub, body, time.Now()) != nil {
		f.badSignatures++
		reply(401, map[string]string{"error": "bad signature"})
		return
	}
	switch {
	case path == "/runner/v1/poll":
		var p api.PollRequest
		_ = json.Unmarshal(body, &p)
		f.polls = append(f.polls, p)
		resp := api.PollResponse{WaitSeconds: 1}
		if len(f.jobs) > 0 {
			resp.Job, f.jobs = &f.jobs[0], f.jobs[1:]
		}
		reply(200, resp)
	case strings.HasSuffix(path, "/heartbeat"):
		var h api.HeartbeatRequest
		_ = json.Unmarshal(body, &h)
		f.heartbeats = append(f.heartbeats, h)
		if f.heartbeatStatus != 0 {
			reply(f.heartbeatStatus, map[string]string{"error": "run is not running"})
			return
		}
		reply(200, api.HeartbeatResponse{Cancel: f.heartbeatCancel})
	case strings.HasSuffix(path, "/token"):
		f.tokenRequests++
		reply(200, api.GitToken{Token: freshToken, ExpiresAt: time.Now().Add(time.Hour)})
	case strings.HasSuffix(path, "/finish"):
		var fin api.FinishRequest
		_ = json.Unmarshal(body, &fin)
		if len(f.finishes) == 0 {
			f.pollsAtFirstFinish = len(f.polls)
		}
		f.finishes = append(f.finishes, fin)
		if len(f.finishStatus) > 0 {
			status := f.finishStatus[0]
			f.finishStatus = f.finishStatus[1:]
			reply(status, map[string]string{"error": "no"})
			return
		}
		f.finished <- fin
		reply(204, nil)
	default:
		reply(404, map[string]string{"error": "not found"})
	}
}

// serverState is a copy of what the fake server recorded.
type serverState struct {
	polls              []api.PollRequest
	heartbeats         []api.HeartbeatRequest
	finishes           []api.FinishRequest
	tokenRequests      int
	badSignatures      int
	pollsAtFirstFinish int
}

func (f *fakeServer) snapshot() serverState {
	f.mu.Lock()
	defer f.mu.Unlock()
	return serverState{
		polls:              append([]api.PollRequest(nil), f.polls...),
		heartbeats:         append([]api.HeartbeatRequest(nil), f.heartbeats...),
		finishes:           append([]api.FinishRequest(nil), f.finishes...),
		tokenRequests:      f.tokenRequests,
		badSignatures:      f.badSignatures,
		pollsAtFirstFinish: f.pollsAtFirstFinish,
	}
}

// env is one test setup: a fake server, a fake GitHub and a runner.
type env struct {
	t       *testing.T
	server  *fakeServer
	runner  *Runner
	state   string
	remote  string // bare repository that plays GitHub
	fakeDir string // what the fake claude recorded
	gitLog  string
}

func gitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeScript(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

func newEnv(t *testing.T, mode string) *env {
	t.Helper()
	// Every git call of the test, the runner and the fake session ignores the git
	// configuration of the machine.
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("ARGUS_OUT", "")

	root := t.TempDir()
	e := &env{
		t:       t,
		server:  newFakeServer(t),
		state:   filepath.Join(root, "state"),
		remote:  filepath.Join(root, "github", "acme", "widget.git"),
		fakeDir: filepath.Join(root, "fake"),
		gitLog:  filepath.Join(root, "git.log"),
	}
	for _, dir := range []string{e.fakeDir, filepath.Dir(e.remote), filepath.Join(root, "seed")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("FAKE_DIR", e.fakeDir)
	t.Setenv("FAKE_MODE", mode)
	t.Setenv("GIT_LOG", e.gitLog)

	gitCmd(t, root, "init", "--quiet", "--bare", "--initial-branch=main", e.remote)
	seed := filepath.Join(root, "seed")
	gitCmd(t, seed, "init", "--quiet", "--initial-branch=main")
	if err := os.WriteFile(filepath.Join(seed, "README.md"), []byte("widget\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, seed, "add", "README.md")
	gitCmd(t, seed, "-c", "user.name=Seed", "-c", "user.email=seed@example.com", "commit", "--quiet", "-m", "chore: seed")
	gitCmd(t, seed, "push", "--quiet", e.remote, "main")

	claude := filepath.Join(root, "claude")
	gitWrap := filepath.Join(root, "gitwrap")
	writeScript(t, claude, fakeClaudeScript)
	writeScript(t, gitWrap, gitWrapScript)

	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	e.server.pub = pub
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	e.runner, err = New(Options{
		Dir:        e.state,
		Config:     Config{ServerURL: e.server.srv.URL, DeviceID: "dev-1", Slots: 2},
		Key:        key,
		Version:    "test",
		ClaudePath: claude,
		GitPath:    gitWrap,
		SelfPath:   self,
		CloneBase:  filepath.Join(root, "github"),
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	e.runner.passEnv = []string{"FAKE_DIR", "FAKE_MODE", "GIT_CONFIG_GLOBAL", "GIT_CONFIG_NOSYSTEM"}
	// What a device may hold and no session may see.
	for _, name := range []string{"GH_TOKEN", "SSH_AUTH_SOCK", "ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN", "AWS_SECRET_ACCESS_KEY", "MISE_GITHUB_TOKEN"} {
		t.Setenv(name, "device-secret")
	}
	t.Setenv("MISE_ENV", "argus-test")
	e.runner.retryBase = 10 * time.Millisecond
	e.runner.killGrace = 300 * time.Millisecond
	if err := e.runner.setup(context.Background()); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *env) job(step string) api.Job {
	j := api.Job{
		RunID:        "run-" + step,
		WorkItemID:   "wi-1",
		Step:         step,
		Repository:   "acme/widget",
		CloneURL:     "https://github.com/acme/widget.git",
		BaseBranch:   "main",
		Branch:       "argus/wi-1",
		Prompt:       "- do the work\n",
		Model:        "sonnet",
		LeaseSeconds: 1,
		Git:          api.GitToken{Token: jobToken},
	}
	if step == stepReview {
		j.Branch = ""
		j.HeadSHA = e.remoteHead("main")
	}
	return j
}

func (e *env) remoteHead(branch string) string {
	return gitCmd(e.t, e.remote, "rev-parse", "refs/heads/"+branch)
}

func (e *env) remoteHas(branch string) bool {
	return exec.Command("git", "-C", e.remote, "show-ref", "--verify", "--quiet", "refs/heads/"+branch).Run() == nil
}

// runJob runs one job and returns the one finish request the server accepted.
func (e *env) runJob(job api.Job) api.FinishRequest {
	e.t.Helper()
	e.runner.runJob(context.Background(), job)
	select {
	case fin := <-e.server.finished:
		return fin
	default:
		e.t.Fatal("no finish request reached the server")
		return api.FinishRequest{}
	}
}

func (e *env) read(path string) string {
	e.t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		e.t.Fatal(err)
	}
	return string(b)
}

// checkClean fails when a worktree or a bad signature is left.
func (e *env) checkClean() {
	e.t.Helper()
	entries, err := os.ReadDir(filepath.Join(e.state, "work"))
	if err != nil || len(entries) != 0 {
		e.t.Fatalf("worktrees left: %v, %v", entries, err)
	}
	cache := e.runner.cachePath("acme/widget")
	if _, err := os.Stat(cache); err == nil {
		if list := gitCmd(e.t, cache, "worktree", "list"); strings.Count(list, "\n") != 0 {
			e.t.Fatalf("worktree registrations left:\n%s", list)
		}
	}
	if n := e.server.snapshot().badSignatures; n != 0 {
		e.t.Fatalf("%d requests with a bad signature", n)
	}
}

func TestEnrolWritesState(t *testing.T) {
	server := newFakeServer(t)
	dir := filepath.Join(t.TempDir(), "state")
	opts := EnrolOptions{Dir: dir, Server: server.srv.URL + "/", Token: "enrol-token", Name: "laptop", Slots: 3, Version: "test", ClaudePath: "/nonexistent/claude"}
	cfg, err := Enrol(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if cfg != (Config{ServerURL: server.srv.URL, DeviceID: "dev-1", Slots: 3}) {
		t.Fatalf("config = %+v", cfg)
	}
	loaded, key, err := LoadState(dir)
	if err != nil || loaded != cfg {
		t.Fatalf("loaded = %+v, %v", loaded, err)
	}
	req := server.enrols[0]
	if req.Token != "enrol-token" || req.Name != "laptop" || req.Slots != 3 || req.Inventory.OS == "" || req.Inventory.RunnerVersion != "test" {
		t.Fatalf("enrol request = %+v", req)
	}
	if !bytes.Equal(req.PublicKey, key.Public().(ed25519.PublicKey)) {
		t.Fatal("the stored key does not match the enrolled public key")
	}
	fi, err := os.Stat(filepath.Join(dir, keyFile))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("key file mode = %v, %v", fi.Mode(), err)
	}

	if _, err := Enrol(context.Background(), opts); err == nil {
		t.Fatal("second enrol without force succeeded")
	}
	if again, _, _ := LoadState(dir); again != cfg || len(server.enrols) != 1 {
		t.Fatal("refused enrol changed the state or reached the server")
	}
	opts.Force = true
	if _, err := Enrol(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	if _, key2, _ := LoadState(dir); key2.Equal(key) {
		t.Fatal("forced enrol kept the old key")
	}
}

func TestEnrolDefaults(t *testing.T) {
	server := newFakeServer(t)
	cfg, err := Enrol(context.Background(), EnrolOptions{Dir: t.TempDir(), Server: server.srv.URL, Token: "t", ClaudePath: "/nonexistent/claude"})
	if err != nil {
		t.Fatal(err)
	}
	host, _ := os.Hostname()
	if server.enrols[0].Name != host || cfg.Slots < 1 || server.enrols[0].Slots != cfg.Slots {
		t.Fatalf("name = %q, slots = %d", server.enrols[0].Name, cfg.Slots)
	}
}

func TestImplementPushesBranch(t *testing.T) {
	e := newEnv(t, "commit")
	base := e.remoteHead("main")
	fin := e.runJob(e.job(stepImplement))

	if fin.Outcome != api.OutcomeSucceeded || fin.Error != "" {
		t.Fatalf("finish = %+v", fin)
	}
	if head := e.remoteHead("argus/wi-1"); fin.HeadSHA != head || head == base {
		t.Fatalf("head = %q, remote = %q, base = %q", fin.HeadSHA, head, base)
	}
	if parent := gitCmd(t, e.remote, "rev-parse", fin.HeadSHA+"^"); parent != base {
		t.Fatalf("branch does not start at the base: parent %s", parent)
	}
	if fin.Result.Summary != "did it" || len(fin.Result.Findings) != 1 || fin.SessionID != "sess-1" {
		t.Fatalf("result = %+v, session = %q", fin.Result, fin.SessionID)
	}
	want := api.Usage{InputTokens: 300, OutputTokens: 40, CacheReadTokens: 2000, CacheCreationTokens: 60, EstimatedCostUSD: 0.5}
	got := fin.Usage
	got.WallSeconds = 0
	if got != want || fin.Usage.WallSeconds <= 0 || fin.ContextTokens != 1150 {
		t.Fatalf("usage = %+v, context = %d", fin.Usage, fin.ContextTokens)
	}
	// The commit is Argus' and never holds the output directory.
	if author := gitCmd(t, e.remote, "log", "-1", "--format=%an <%ae> %cn <%ce>", fin.HeadSHA); author != "Argus <argus@users.noreply.github.com> Argus <argus@users.noreply.github.com>" {
		t.Fatalf("author = %q", author)
	}
	if files := gitCmd(t, e.remote, "ls-tree", "-r", "--name-only", fin.HeadSHA); files != "README.md\nfile.txt" {
		t.Fatalf("committed files = %q", files)
	}

	// The session got the brief on stdin, the settings as a flag and its own environment.
	if got := e.read(filepath.Join(e.fakeDir, "prompt")); got != "- do the work\n" {
		t.Fatalf("prompt = %q", got)
	}
	args := e.read(filepath.Join(e.fakeDir, "args"))
	keyPath := filepath.Join(e.state, keyFile)
	wantSettings := `{"permissions":{"deny":["Bash(git push *)","Read(/` + keyPath + `)"]},"sandbox":{"enabled":true,"failIfUnavailable":true,"autoAllowBashIfSandboxed":true,"allowUnsandboxedCommands":false,"filesystem":{"denyRead":["` + keyPath + `"]}}}`
	for _, want := range []string{"--settings\n" + wantSettings, "--permission-mode\nacceptEdits", "--model\nsonnet"} {
		if !strings.Contains(args, want) {
			t.Fatalf("session arguments lack %q:\n%s", want, args)
		}
	}
	sessionEnv := e.read(filepath.Join(e.fakeDir, "env"))
	for _, want := range []string{"ARGUS_OUT=" + filepath.Join(e.state, "work", "run-implement", ".argus"), "GIT_AUTHOR_NAME=Argus",
		"PATH=" + filepath.Join(e.state, "bin") + ":", "HOME=" + os.Getenv("HOME"), "MISE_ENV=argus-test", "GIT_CONFIG_KEY_0=commit.gpgsign"} {
		if !strings.Contains(sessionEnv, want) {
			t.Fatalf("session environment lacks %q", want)
		}
	}
	// The session starts from an allowlist, not from the environment of the runner.
	for _, leak := range []string{"device-secret", "GH_TOKEN", "SSH_AUTH_SOCK", "ANTHROPIC_", "CLAUDE_CODE_OAUTH_TOKEN", "AWS_", "GIT_LOG"} {
		if strings.Contains(sessionEnv, leak) {
			t.Fatalf("session environment holds %q", leak)
		}
	}
	if discovered, err := os.ReadFile(e.gitLog + ".discovery"); err == nil {
		t.Fatalf("git ran without a named git directory:\n%s", discovered)
	}

	// The credentials reached git through the environment only.
	secrets := []string{jobToken, freshToken, basicAuth(jobToken), basicAuth(freshToken)}
	gitArgs := e.read(e.gitLog)
	auth := e.read(e.gitLog + ".auth")
	if auth != "fetch http.https://github.com/.extraheader\npush http.https://github.com/.extraheader\n" {
		t.Fatalf("git calls with a credential = %q", auth)
	}
	for _, secret := range secrets {
		if strings.Contains(gitArgs, secret) {
			t.Fatal("a token is in the arguments of git")
		}
		if strings.Contains(sessionEnv, secret) || strings.Contains(sessionEnv, "extraheader") {
			t.Fatal("a token is in the environment of the session")
		}
	}
	err := filepath.WalkDir(e.state, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !d.Type().IsRegular() {
			return err
		}
		b, err := os.ReadFile(path)
		for _, secret := range secrets {
			if bytes.Contains(b, []byte(secret)) {
				t.Errorf("a token is stored in %s", path)
			}
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if config := e.read(filepath.Join(e.runner.cachePath("acme/widget"), "config")); strings.Contains(config, "extraheader") || strings.Contains(config, "url") {
		t.Fatalf("cache config holds a remote or a header:\n%s", config)
	}
	if s := e.server.snapshot(); s.tokenRequests != 1 {
		t.Fatalf("token requests = %d", s.tokenRequests)
	}
	e.checkClean()
}

// A session that repoints `.git`, plants hooks, attributes and config fragments must not
// get a program run by the runner, which holds the push token.
func TestHostileWorktreeRunsNothing(t *testing.T) {
	e := newEnv(t, "hostile")
	base := e.remoteHead("main")
	fin := e.runJob(e.job(stepImplement))

	if _, err := os.Stat(filepath.Join(e.fakeDir, "marker")); err == nil {
		t.Fatal("a program of the session ran in a git call of the runner")
	}
	if _, err := os.Stat(filepath.Join(e.fakeDir, "payload")); err != nil {
		t.Fatal("the fake session did not plant its payload")
	}
	// Only the legitimate commit of the cache is pushed.
	if fin.Outcome != api.OutcomeSucceeded || fin.HeadSHA != e.remoteHead("argus/wi-1") {
		t.Fatalf("finish = %+v", fin)
	}
	if parent := gitCmd(t, e.remote, "rev-parse", fin.HeadSHA+"^"); parent != base {
		t.Fatalf("pushed commit has the parent %s, want the base", parent)
	}
	if files := gitCmd(t, e.remote, "ls-tree", "-r", "--name-only", fin.HeadSHA); files != "README.md\nfile.txt" {
		t.Fatalf("pushed files = %q", files)
	}
	if discovered, err := os.ReadFile(e.gitLog + ".discovery"); err == nil {
		t.Fatalf("git ran without a named git directory:\n%s", discovered)
	}
	e.checkClean()

	// The planted hooks stay in the cache. The next run still executes none of them.
	t.Setenv("FAKE_MODE", "commit")
	if fin := e.runJob(e.job(stepRework)); fin.Outcome != api.OutcomeSucceeded {
		t.Fatalf("finish = %+v", fin)
	}
	if _, err := os.Stat(filepath.Join(e.fakeDir, "marker")); err == nil {
		t.Fatal("a planted hook ran in the next run")
	}
}

func TestHostileConfigFailsTheRun(t *testing.T) {
	e := newEnv(t, "hostile-config")
	fin := e.runJob(e.job(stepImplement))
	if fin.Outcome != api.OutcomeFailed || fin.Error != "session changed the git configuration of the repository cache" {
		t.Fatalf("finish = %+v", fin)
	}
	if _, err := os.Stat(filepath.Join(e.fakeDir, "marker")); err == nil {
		t.Fatal("a program of the session ran in a git call of the runner")
	}
	if e.remoteHas("argus/wi-1") {
		t.Fatal("the branch was pushed")
	}
	cache := e.runner.cachePath("acme/widget")
	if config := e.read(filepath.Join(cache, "config")); strings.Contains(config, "fsmonitor") || config != e.read(cache+".config") {
		t.Fatalf("the configuration was not restored:\n%s", config)
	}
	for _, name := range []string{"commondir", "config.worktree"} {
		if _, err := os.Stat(filepath.Join(cache, name)); err == nil {
			t.Fatalf("%s is still planted in the cache", name)
		}
	}
	e.checkClean()
}

func TestCloneURLMustBeTheRepositoryOnGitHub(t *testing.T) {
	e := newEnv(t, "none")
	e.runner.opts.CloneBase = ""
	job := e.job(stepImplement)
	if remote, err := e.runner.remote(job); err != nil || remote != "https://github.com/acme/widget.git" {
		t.Fatalf("remote = %q, %v", remote, err)
	}
	for _, url := range []string{
		"",
		"https://github.com/acme/other.git",
		"https://github.com/acme/widget",
		"https://evil.example/acme/widget.git",
		"http://github.com/acme/widget.git",
		"https://token@github.com/acme/widget.git",
		"ssh://git@github.com/acme/widget.git",
		"ext::sh -c touch% /tmp/x",
		"--upload-pack=touch /tmp/x",
	} {
		job.CloneURL = url
		if _, err := e.runner.remote(job); err == nil {
			t.Fatalf("clone URL %q accepted", url)
		}
	}
	// The job fails before git runs.
	if fin := e.runJob(job); fin.Outcome != api.OutcomeFailed || !strings.Contains(fin.Error, "clone URL") {
		t.Fatalf("finish = %+v", fin)
	}
	if _, err := os.Stat(e.gitLog); err == nil {
		t.Fatal("git ran for a job with a foreign clone URL")
	}
}

func TestLostLeaseStopsTheSession(t *testing.T) {
	e := newEnv(t, "sleep")
	e.server.heartbeatStatus = http.StatusBadGateway
	start := time.Now()
	e.runner.runJob(context.Background(), e.job(stepImplement))
	// The lease is one second. The fake session would run for thirty.
	if d := time.Since(start); d > 15*time.Second {
		t.Fatalf("stop took %v", d)
	}
	s := e.server.snapshot()
	if len(s.heartbeats) < 2 || len(s.finishes) != 0 {
		t.Fatalf("heartbeats = %d, finishes = %+v", len(s.heartbeats), s.finishes)
	}
	e.checkClean()
}

func TestReworkStartsFromRemoteBranch(t *testing.T) {
	e := newEnv(t, "commit")
	first := e.runJob(e.job(stepImplement))
	second := e.runJob(e.job(stepRework))
	if second.Outcome != api.OutcomeSucceeded || second.HeadSHA != e.remoteHead("argus/wi-1") {
		t.Fatalf("finish = %+v", second)
	}
	if parent := gitCmd(t, e.remote, "rev-parse", second.HeadSHA+"^"); parent != first.HeadSHA {
		t.Fatalf("rework did not continue the branch: parent %s, want %s", parent, first.HeadSHA)
	}
	e.checkClean()
}

func TestImplementFailures(t *testing.T) {
	tests := []struct {
		mode      string
		wantError string
	}{
		{"none", "no commit"},
		{"dirty", "session left uncommitted changes"},
		{"fail", `session failed (result "", exit code 3): boom on stderr`},
	}
	for _, tt := range tests {
		t.Run(tt.mode, func(t *testing.T) {
			e := newEnv(t, tt.mode)
			fin := e.runJob(e.job(stepImplement))
			if fin.Outcome != api.OutcomeFailed || fin.Error != tt.wantError || fin.HeadSHA != "" {
				t.Fatalf("finish = %+v", fin)
			}
			if e.remoteHas("argus/wi-1") {
				t.Fatal("the branch was pushed")
			}
			if s := e.server.snapshot(); s.tokenRequests != 0 {
				t.Fatal("a push token was requested")
			}
			e.checkClean()
		})
	}
}

func TestAsk(t *testing.T) {
	e := newEnv(t, "ask")
	fin := e.runJob(e.job(stepImplement))
	if fin.Outcome != api.OutcomeAsked || fin.Result.Question != "Which way?" {
		t.Fatalf("finish = %+v", fin)
	}
	if e.remoteHas("argus/wi-1") {
		t.Fatal("the branch was pushed")
	}
	e.checkClean()
}

func TestReviewApprove(t *testing.T) {
	e := newEnv(t, "approve")
	job := e.job(stepReview)
	fin := e.runJob(job)
	if fin.Outcome != api.OutcomeSucceeded || fin.HeadSHA != job.HeadSHA {
		t.Fatalf("finish = %+v", fin)
	}
	if fin.Result.Verdict != "approve" || fin.Result.Summary != "looks good" || len(fin.Result.Findings) != 1 {
		t.Fatalf("result = %+v", fin.Result)
	}
	if s := e.server.snapshot(); s.tokenRequests != 0 {
		t.Fatal("a review requested a push token")
	}
	e.checkClean()
}

func TestReviewFailures(t *testing.T) {
	tests := []struct {
		mode      string
		wantError string
	}{
		{"review-edit", "review changed tracked files"},
		{"review-commit", "review made a commit"},
		{"no-verdict", "review gave no verdict"},
		{"none", "review gave no verdict"},
	}
	for _, tt := range tests {
		t.Run(tt.mode, func(t *testing.T) {
			e := newEnv(t, tt.mode)
			before := e.remoteHead("main")
			fin := e.runJob(e.job(stepReview))
			if fin.Outcome != api.OutcomeFailed || fin.Error != tt.wantError {
				t.Fatalf("finish = %+v", fin)
			}
			if e.remoteHead("main") != before {
				t.Fatal("the review moved the remote")
			}
			e.checkClean()
		})
	}
}

func TestOverBudget(t *testing.T) {
	t.Run("tokens", func(t *testing.T) {
		e := newEnv(t, "sleep")
		job := e.job(stepImplement)
		job.MaxContextTokens = 1000
		fin := e.runJob(job)
		if fin.Outcome != api.OutcomeOverBudget || fin.ContextTokens != 1150 || fin.Error != "over_token_budget" {
			t.Fatalf("finish = %+v", fin)
		}
		e.checkClean()
	})
	t.Run("wall time", func(t *testing.T) {
		e := newEnv(t, "sleep")
		job := e.job(stepImplement)
		job.MaxWallSeconds = 1
		fin := e.runJob(job)
		if fin.Outcome != api.OutcomeOverBudget || fin.Error != "over_wall_time" {
			t.Fatalf("finish = %+v", fin)
		}
		e.checkClean()
	})
}

func TestCancelThroughHeartbeat(t *testing.T) {
	e := newEnv(t, "sleep")
	e.server.heartbeatCancel = true
	start := time.Now()
	fin := e.runJob(e.job(stepImplement))
	if fin.Outcome != api.OutcomeCancelled {
		t.Fatalf("finish = %+v", fin)
	}
	if d := time.Since(start); d > 15*time.Second {
		t.Fatalf("cancel took %v", d)
	}
	if s := e.server.snapshot(); len(s.heartbeats) == 0 {
		t.Fatal("no heartbeat")
	}
	e.checkClean()
}

func TestHeartbeatReportsProgress(t *testing.T) {
	e := newEnv(t, "sleep")
	job := e.job(stepImplement)
	job.MaxWallSeconds = 2
	e.runJob(job)
	s := e.server.snapshot()
	if len(s.heartbeats) < 2 {
		t.Fatalf("heartbeats = %d, want one every third of the lease", len(s.heartbeats))
	}
	last := s.heartbeats[len(s.heartbeats)-1]
	if last.SessionID != "sess-1" || last.ContextTokens != 1150 || last.Usage.InputTokens != 100 || last.Usage.WallSeconds <= 0 {
		t.Fatalf("heartbeat = %+v", last)
	}
}

func TestHeartbeatConflictDropsRun(t *testing.T) {
	e := newEnv(t, "sleep")
	e.server.heartbeatStatus = http.StatusConflict
	start := time.Now()
	e.runner.runJob(context.Background(), e.job(stepImplement))
	if d := time.Since(start); d > 15*time.Second {
		t.Fatalf("stop took %v", d)
	}
	if s := e.server.snapshot(); len(s.finishes) != 0 {
		t.Fatalf("a dropped run was finished: %+v", s.finishes)
	}
	e.checkClean()
}

func TestFinishConflictDropsRun(t *testing.T) {
	e := newEnv(t, "commit")
	e.server.finishStatus = []int{http.StatusConflict}
	e.runner.runJob(context.Background(), e.job(stepImplement))
	if s := e.server.snapshot(); len(s.finishes) != 1 {
		t.Fatalf("finish calls = %d, want one without a retry", len(s.finishes))
	}
	e.checkClean()
}

func TestFinishRetries(t *testing.T) {
	e := newEnv(t, "ask")
	e.server.finishStatus = []int{500, 502}
	fin := e.runJob(e.job(stepImplement))
	if s := e.server.snapshot(); len(s.finishes) != 3 || fin.Outcome != api.OutcomeAsked {
		t.Fatalf("finish calls = %d, finish = %+v", len(s.finishes), fin)
	}
}

func TestInvalidJob(t *testing.T) {
	e := newEnv(t, "commit")
	for name, mutate := range map[string]func(*api.Job){
		"run id":     func(j *api.Job) { j.RunID = "../../escape" },
		"repository": func(j *api.Job) { j.Repository = "acme/../.." },
		"branch":     func(j *api.Job) { j.Branch = "--upload-pack=x" },
		"step":       func(j *api.Job) { j.Step = "merge" },
	} {
		t.Run(name, func(t *testing.T) {
			job := e.job(stepImplement)
			job.RunID = "run-invalid"
			mutate(&job)
			err := validateJob(job)
			if err == nil {
				t.Fatal("job accepted")
			}
		})
	}
	// An invalid job is reported and touches nothing. Its id still names the run.
	job := e.job(stepImplement)
	job.Step = "merge"
	if fin := e.runJob(job); fin.Outcome != api.OutcomeFailed || !strings.Contains(fin.Error, "unknown step") {
		t.Fatalf("finish = %+v", fin)
	}
	if _, err := os.Stat(e.gitLog); err == nil {
		t.Fatal("git ran for an invalid job")
	}
}

func TestCleanStartRemovesStaleWorktrees(t *testing.T) {
	e := newEnv(t, "none")
	job := e.job(stepImplement)
	if _, err := e.runner.prepare(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	wt := e.runner.workPath(job.RunID)
	if _, err := os.Stat(filepath.Join(wt, "README.md")); err != nil {
		t.Fatal(err)
	}
	// A crash leaves the worktree. The next start removes it and the branch is free again.
	if err := e.runner.setup(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Fatalf("stale worktree still exists: %v", err)
	}
	e.checkClean()
	if fin := e.runJob(job); fin.Error != "no commit" {
		t.Fatalf("finish = %+v", fin)
	}
}

func TestRunLoop(t *testing.T) {
	e := newEnv(t, "commit")
	e.server.jobs = []api.Job{e.job(stepImplement)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- e.runner.Run(ctx) }()

	select {
	case fin := <-e.server.finished:
		if fin.Outcome != api.OutcomeSucceeded || fin.HeadSHA != e.remoteHead("argus/wi-1") {
			t.Fatalf("finish = %+v", fin)
		}
	case <-time.After(60 * time.Second):
		t.Fatal("no finish")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("Run did not return")
	}
	s := e.server.snapshot()
	if len(s.polls) == 0 || s.polls[0].Inventory.RunnerVersion != "test" || s.polls[0].Inventory.GitVersion == "" {
		t.Fatalf("polls = %+v", s.polls)
	}
	e.checkClean()
}

func TestRunLoopShutdownCancelsSessions(t *testing.T) {
	e := newEnv(t, "sleep")
	e.server.jobs = []api.Job{e.job(stepImplement)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- e.runner.Run(ctx) }()

	// Wait until the session runs.
	deadline := time.Now().Add(60 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(e.fakeDir, "env")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the session did not start")
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("Run did not return")
	}
	select {
	case fin := <-e.server.finished:
		if fin.Outcome != api.OutcomeCancelled {
			t.Fatalf("finish = %+v", fin)
		}
	default:
		t.Fatal("the cancelled run was not reported")
	}
	e.checkClean()
}

func TestPollsOnlyWhileASlotIsFree(t *testing.T) {
	e := newEnv(t, "sleep")
	e.runner.opts.Config.Slots = 1
	first, second := e.job(stepImplement), e.job(stepImplement)
	second.RunID, second.Branch = "run-second", "argus/wi-2"
	first.MaxWallSeconds, second.MaxWallSeconds = 3, 1
	e.server.jobs = []api.Job{first, second}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- e.runner.Run(ctx) }()

	select {
	case <-e.server.finished:
	case <-time.After(60 * time.Second):
		t.Fatal("no finish")
	}
	// The second job is only handed out after the first one ended.
	if s := e.server.snapshot(); s.pollsAtFirstFinish != 1 {
		t.Fatalf("polls while the only slot was busy = %d, want 1", s.pollsAtFirstFinish)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestAgentCLI(t *testing.T) {
	out := t.TempDir()
	run := func(args ...string) (int, string, string) {
		var stdout, stderr bytes.Buffer
		code := AgentCLI(args, &stdout, &stderr)
		return code, stdout.String(), stderr.String()
	}

	t.Setenv("ARGUS_OUT", "")
	if code, _, stderr := run("ask", "why?"); code != 1 || !strings.Contains(stderr, "ARGUS_OUT is not set") {
		t.Fatalf("without ARGUS_OUT: code %d, stderr %q", code, stderr)
	}
	t.Setenv("ARGUS_OUT", out)

	code, stdout, _ := run("ask", "Which", "way?")
	if code != 0 || !strings.Contains(stdout, "Stop now. The owner will answer.") {
		t.Fatalf("ask: code %d, stdout %q", code, stdout)
	}
	if b, _ := os.ReadFile(filepath.Join(out, questionFile)); string(b) != "Which way?\n" {
		t.Fatalf("question = %q", b)
	}

	code, stdout, _ = run("report", "--summary", "all good", "--verdict", "rework", "--finding", "a", "--finding", "b")
	if code != 0 || strings.Count(stdout, "\n") != 1 {
		t.Fatalf("report: code %d, stdout %q", code, stdout)
	}
	res, ok := readReport(out)
	if !ok || res.Summary != "all good" || res.Verdict != "rework" || len(res.Findings) != 2 {
		t.Fatalf("report = %+v", res)
	}

	for name, args := range map[string][]string{
		"no command":      {},
		"unknown command": {"propose"},
		"empty question":  {"ask", " "},
		"no summary":      {"report", "--verdict", "approve"},
		"bad verdict":     {"report", "--summary", "s", "--verdict", "maybe"},
		"unknown flag":    {"report", "--summary", "s", "--score", "3"},
		"stray argument":  {"report", "--summary", "s", "extra"},
	} {
		if code, _, stderr := run(args...); code != 1 || stderr == "" {
			t.Fatalf("%s: code %d, stderr %q", name, code, stderr)
		}
	}
	// A rejected report does not replace the stored one.
	if res, _ := readReport(out); res.Summary != "all good" {
		t.Fatalf("report = %+v", res)
	}
}
