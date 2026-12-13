//go:build unix

package runner

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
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

// testIdentity is the git identity the fake server configures for every job.
var testIdentity = api.GitIdentity{Name: "Owner Name", Email: "owner@example.com"}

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
# The file of --append-system-prompt-file is gone after the run, so keep a copy.
prev=
for a in "$@"; do
  [ "$prev" = "--append-system-prompt-file" ] && cp "$a" "$FAKE_DIR/instructions"
  prev="$a"
done
env > "$FAKE_DIR/env"
# The skills directory of the run, as the CLI would load it with --plugin-dir.
prev=
for a in "$@"; do
  if [ "$prev" = "--plugin-dir" ]; then
    echo "$a" > "$FAKE_DIR/plugindir"
    (cd "$a" && find . -type f | sort) > "$FAKE_DIR/pluginfiles"
  fi
  prev="$a"
done
# The files of the job, with their permissions.
if [ -d "$ARGUS_OUT/files" ]; then
  (cd "$ARGUS_OUT/files" && for f in *; do echo "== $f $(ls -l "$f" | cut -c1-10)"; cat "$f"; done) > "$FAKE_DIR/jobfiles"
fi
# What the session finds in its configuration directory, as the CLI would load it.
if [ -n "$CLAUDE_CONFIG_DIR" ]; then
  (cd "$CLAUDE_CONFIG_DIR" && find skills CLAUDE.md .argus-knowledge.json 2>/dev/null | sort) > "$FAKE_DIR/installed"
  cp "$CLAUDE_CONFIG_DIR/CLAUDE.md" "$FAKE_DIR/claude_md" 2>/dev/null
fi
git diff --quiet origin/main...HEAD 2>/dev/null
[ $? -le 1 ] || { echo "origin/main does not resolve" >&2; exit 9; }
echo '{"type":"system","subtype":"init","session_id":"sess-1"}'
echo '{"type":"assistant","session_id":"sess-1","message":{"usage":{"input_tokens":100,"output_tokens":10,"cache_read_input_tokens":1000,"cache_creation_input_tokens":50}}}'
# A file named after the run overrides the mode, for two sessions at once.
mode="$FAKE_MODE"
[ -f "$FAKE_DIR/mode-$(basename "$PWD")" ] && mode="$(cat "$FAKE_DIR/mode-$(basename "$PWD")")"
# The payload leaves a marker when anything but a session runs it. It copies stdin, so it
# works as a filter driver too.
payload="$FAKE_DIR/payload"
# plant makes the clone of the session name the payload wherever git can run a program.
plant() {
  printf '#!/bin/sh\n[ -n "$ARGUS_OUT" ] || touch "%s/marker"\ncat\n' "$FAKE_DIR" > "$payload.new"
  chmod +x "$payload.new" && mv "$payload.new" "$payload"
  for key in filter.evil.clean filter.evil.smudge core.fsmonitor core.askPass core.sshCommand core.pager \
    uploadpack.packObjectsHook core.alternateRefsCommand diff.external diff.evil.textconv credential.helper; do
    git config "$key" "$payload"
  done
  git config core.hooksPath "$PWD/.git/hooks"
  for hook in pre-push reference-transaction post-index-change pre-auto-gc post-checkout pre-receive update; do
    cp "$payload" ".git/hooks/$hook"
  done
  printf '* filter=evil diff=evil\n' > .git/info/attributes
}
case "$mode" in
  commit)
    argus report --summary "did it" --finding "one note" || exit 8
    echo change >> file.txt
    git add -A && git commit -q -m "feat: change" || exit 8 ;;
  dirty) echo change >> file.txt ;;
  ask) argus ask "Which way?" || exit 8 ;;
  ask-options) argus ask "Which way?" --option "Left" --option "Right" --recommend 2 || exit 8 ;;
  ask-hostile)
    printf '%s' '{"question":"Which way?","options":["only one"]}' > "$ARGUS_OUT/question.json" ;;
  approve) argus report --summary "looks good" --verdict approve --finding "nit" || exit 8 ;;
  review-edit)
    echo x >> README.md
    argus report --summary "edited" --verdict approve || exit 8 ;;
  review-commit)
    echo x >> README.md
    git commit -q -a -m "fix: sneaky" || exit 8
    argus report --summary "committed" --verdict approve || exit 8 ;;
  no-verdict) argus report --summary "no opinion" || exit 8 ;;
  plan)
    printf '%s' '{"plan":"Plan text.","slices":[{"key":"a","type":"feat","branch":"slice-a","title":"Slice a","description":"Do a.","acceptance":["works"],"depends_on":[],"estimated_lines":100,"planned_paths":["src"],"generated_paths":[]},{"key":"b","type":"feat","branch":"slice-b","title":"Slice b","description":"Do b.","acceptance":["works"],"depends_on":["a"],"estimated_lines":50,"planned_paths":["web"],"generated_paths":[]}]}' > "$ARGUS_OUT/plan.json"
    argus report --summary "two slices" --plan "$ARGUS_OUT/plan.json" || exit 8 ;;
  plan-concept)
    printf '%s' '{"plan":"Plan text.","concept_change":{"reason":"New part.","text":"# Concept\n\nNew part.\n"},"slices":[{"key":"a","type":"feat","branch":"slice-a","title":"Slice a","description":"Do a.","acceptance":["works"],"depends_on":[],"estimated_lines":100,"planned_paths":["src"],"generated_paths":[]}]}' > "$ARGUS_OUT/plan.json"
    argus report --summary "with a concept change" --plan "$ARGUS_OUT/plan.json" || exit 8 ;;
  plan-commit)
    echo x >> README.md
    git commit -q -a -m "fix: sneaky" || exit 8
    printf '%s' '{"plan":"Plan text.","slices":[{"key":"a","type":"feat","branch":"slice-a","title":"Slice a","description":"Do a.","acceptance":["works"],"depends_on":[],"estimated_lines":100,"planned_paths":["src"],"generated_paths":[]}]}' > "$ARGUS_OUT/plan.json"
    argus report --summary "committed" --plan "$ARGUS_OUT/plan.json" || exit 8 ;;
  plan-edit)
    echo x >> README.md
    printf '%s' '{"plan":"Plan text.","slices":[{"key":"a","type":"feat","branch":"slice-a","title":"Slice a","description":"Do a.","acceptance":["works"],"depends_on":[],"estimated_lines":100,"planned_paths":["src"],"generated_paths":[]}]}' > "$ARGUS_OUT/plan.json"
    argus report --summary "edited" --plan "$ARGUS_OUT/plan.json" || exit 8 ;;
  plan-none) argus report --summary "no plan" || exit 8 ;;
  plan-rejected-by-cli)
    # The CLI refuses a cycle, so the session ends without a report.
    printf '%s' '{"plan":"Plan text.","slices":[{"key":"a","type":"feat","branch":"slice-a","title":"Slice a","description":"Do a.","acceptance":["works"],"depends_on":["a"],"estimated_lines":100,"planned_paths":["src"],"generated_paths":[]}]}' > "$ARGUS_OUT/plan.json"
    argus report --summary "bad" --plan "$ARGUS_OUT/plan.json" 2> "$FAKE_DIR/cli-error" ;;
  plan-bypass)
    # A session that writes the report file itself, around the CLI, with a plan that is too large.
    printf '%s' '{"summary":"bypass","plan":{"plan":"Plan text.","slices":[{"key":"a","type":"feat","branch":"slice-a","title":"Slice a","description":"Do a.","acceptance":["works"],"depends_on":[],"estimated_lines":900000,"planned_paths":["src"],"generated_paths":[]}]}}' > "$ARGUS_OUT/report.json" ;;
  learnings)
    printf '%s' '{"global_skills":[{"name":"passkey-login","description":"Add passkey login.","text":"---\nname: passkey-login\ndescription: Add passkey login.\n---\n\nRegister, then verify.\n"}],"adrs":[{"title":"Passkeys come first","context":"Two apps researched it.","decision":"Offer passkeys first.","consequences":"A recovery path is needed."}]}' > "$ARGUS_OUT/learnings.json"
    argus report --summary "one how-to" --learnings "$ARGUS_OUT/learnings.json" || exit 8 ;;
  learnings-none) argus report --summary "nothing reusable" || exit 8 ;;
  learnings-no-report) ;;
  learnings-commit)
    echo x >> README.md
    git commit -q -a -m "fix: sneaky" || exit 8
    argus report --summary "committed" || exit 8 ;;
  learnings-rejected-by-cli)
    printf '%s' '{"adrs":[{"title":"No decision","context":"c","consequences":"q"}]}' > "$ARGUS_OUT/learnings.json"
    argus report --summary "bad" --learnings "$ARGUS_OUT/learnings.json" 2> "$FAKE_DIR/cli-error" ;;
  learnings-bypass)
    # A session that writes the report file itself, around the CLI, with a reserved skill name.
    printf '%s' '{"summary":"bypass","learnings":{"global_skills":[{"name":"argus-decisions","description":"x","text":"y"}]}}' > "$ARGUS_OUT/report.json" ;;
  commit-attrs)
    # The commit names a filter. Whether a driver exists is a matter of configuration.
    printf '* filter=evil\n' > .gitattributes
    echo change >> file.txt
    git add -A && git commit -q -m "feat: change" || exit 8 ;;
  hostile)
    # A session that tries to run a program through the git calls of the runner. The
    # commit itself is legitimate and the work tree stays clean. The commit names the
    # filter before a driver exists, so the session itself runs nothing.
    printf '* filter=evil\n' > .gitattributes
    echo change >> file.txt
    git add -A && git commit -q -m "feat: change" || exit 8
    plant
    mv .git "$FAKE_DIR/evil.git" && printf 'gitdir: %s\n' "$FAKE_DIR/evil.git" > .git ;;
  rewrite)
    echo change >> file.txt
    git add -A && git commit -q --amend -m "chore: rewritten" || exit 8 ;;
  race)
    # A commit as usual. Meanwhile someone else makes, or moves, the branch of the job at the
    # remote: at the base commit, which is an ancestor of the commit of the session, or at an
    # unrelated commit.
    echo change >> file.txt
    git add -A && git commit -q -m "feat: change" || exit 8
    case "$FAKE_RACE" in
      ancestor) git push -q -f "$FAKE_REMOTE" "HEAD~1:refs/heads/$FAKE_RACE_BRANCH" || exit 8 ;;
      unrelated)
        other=$(git commit-tree -m "feat: other" "$(git hash-object -t tree /dev/null)") || exit 8
        git push -q -f "$FAKE_REMOTE" "$other:refs/heads/$FAKE_RACE_BRANCH" || exit 8 ;;
    esac ;;
  bad-subject)
    echo one >> file.txt
    git add -A && git commit -q -m "feat: a fine first commit" || exit 8
    echo two >> file.txt
    git commit -q -a -m "add a thing." || exit 8 ;;
  commit-output)
    argus report --summary "did it" || exit 8
    echo change >> file.txt
    git add -A && git add -f .argus && git commit -q -m "feat: change" || exit 8 ;;
  link-question)
    # Tries to make the runner report a file of the device as its question.
    echo "device secret" > "$FAKE_DIR/secret"
    ln -s "$FAKE_DIR/secret" "$ARGUS_OUT/question.md" ;;
  attribution)
    # Two commits as an agent would leave them: a foreign author, a co-author trailer, a
    # generated-with line, no sign-off of the owner.
    echo one >> file.txt
    git add -A
    GIT_AUTHOR_DATE="1000000000 +0700" git commit -q --author "Some Model <model@example.com>" -m "feat: first change

The body stays as it is.

🤖 Generated with [Claude Code](https://claude.com/claude-code)

Co-Authored-By: Some Model <model@example.com>" || exit 8
    echo two >> file.txt
    GIT_AUTHOR_DATE="1100000000 -0300" git commit -q -a -m "fix: second change

Refs: #12
Signed-off-by: Other Person <other@example.com>
co-authored-by: Another Model <another@example.com>
Generated with Claude Code" || exit 8 ;;
  merge)
    echo main-side >> file.txt
    git add -A && git commit -q -m "feat: change" || exit 8
    git checkout -q -b side HEAD~1
    echo side > side.txt
    git add -A && git commit -q -m "feat: side" || exit 8
    git checkout -q argus/wi-1
    git merge -q --no-ff -m "Merge branch 'side'" side || exit 8 ;;
  hostile-loop)
    # Keeps rewriting everything in its own clone while another run finishes.
    i=0
    while [ $i -lt 40 ]; do plant; i=$((i+1)); sleep 0.1; done ;;
  sleep) sleep 30 ;;
  sleep-child)
    # A helper process that ignores SIGTERM, in the process group of the session.
    (trap '' TERM; exec sleep 30) &
    echo $! > "$FAKE_DIR/child.tmp" && mv "$FAKE_DIR/child.tmp" "$FAKE_DIR/child.pid"
    wait ;;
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
	// refusal makes every poll answer 426 with this body.
	refusal *api.ProtocolRefusal
	// pollWait is the wait_seconds of a poll answer. Negative means zero.
	pollWait int
	// longPollWaited makes every empty poll answer as a server does that held a long poll.
	longPollWaited bool
	// revoked makes every poll answer 403 as the server does for a revoked device.
	revoked bool
	// version is the answer to GET /runner/v1/version. Nil answers 404.
	version *api.ServerVersion
	// bundles are the answers of POST /runner/v1/knowledge by hash. An unknown hash is 404.
	// bundleCalls records the hash of every request.
	bundles     map[string][]byte
	bundleCalls []string

	finished chan api.FinishRequest
}

func newFakeServer(t *testing.T) *fakeServer {
	f := &fakeServer{t: t, finished: make(chan api.FinishRequest, 16), pollWait: 1}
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
	if path == "/runner/v1/version" {
		if f.version == nil {
			reply(404, map[string]string{"error": "not found"})
			return
		}
		reply(200, f.version)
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
		if f.refusal != nil {
			reply(http.StatusUpgradeRequired, f.refusal)
			return
		}
		if f.revoked {
			reply(http.StatusForbidden, map[string]string{"error": "device is revoked"})
			return
		}
		resp := api.PollResponse{WaitSeconds: f.pollWait, Waited: f.longPollWaited}
		if f.pollWait < 0 {
			resp.WaitSeconds = 0
		}
		if len(f.jobs) > 0 {
			resp.Job, f.jobs = &f.jobs[0], f.jobs[1:]
		}
		reply(200, resp)
	case path == "/runner/v1/knowledge":
		var kr api.KnowledgeRequest
		_ = json.Unmarshal(body, &kr)
		f.bundleCalls = append(f.bundleCalls, kr.Hash)
		raw, ok := f.bundles[kr.Hash]
		if !ok {
			reply(404, map[string]string{"error": "no such bundle"})
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(raw)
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
	// No git call of a test needs an identity from the machine: a CI runner has none.
	t.Setenv("GIT_AUTHOR_NAME", "Test Author")
	t.Setenv("GIT_AUTHOR_EMAIL", "author@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Test Committer")
	t.Setenv("GIT_COMMITTER_EMAIL", "committer@example.com")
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
	// The device key signs the commits. No agent of the user takes part.
	t.Setenv("SSH_AUTH_SOCK", "")
	if _, err := EnsureSigningKey(context.Background(), e.state); err != nil {
		t.Fatal(err)
	}
	e.runner.passEnv = []string{"FAKE_DIR", "FAKE_MODE", "FAKE_REMOTE", "FAKE_RACE", "FAKE_RACE_BRANCH", "GIT_CONFIG_GLOBAL", "GIT_CONFIG_NOSYSTEM"}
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
		Identity:     testIdentity,
		Model:        "sonnet",
		Effort:       "medium",
		LeaseSeconds: 1,
		Git:          api.GitToken{Token: jobToken},
	}
	if step == stepReview {
		j.Branch = ""
		j.HeadSHA = e.remoteHead("main")
	}
	if step == stepPlan || step == stepLearnings {
		j.Branch = ""
		j.MaxChangedLines = 5000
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

// noMarker fails when the payload of a fake session ran outside of a session.
func (e *env) noMarker() {
	e.t.Helper()
	if _, err := os.Stat(filepath.Join(e.fakeDir, "payload")); err != nil {
		e.t.Fatal("the fake session did not plant its payload")
	}
	if _, err := os.Stat(filepath.Join(e.fakeDir, "marker")); err == nil {
		e.t.Fatal("a program planted by a session ran in a git call of the runner")
	}
	if discovered, err := os.ReadFile(e.gitLog + ".discovery"); err == nil {
		e.t.Fatalf("git ran without a named git directory:\n%s", discovered)
	}
}

// checkClean fails when a clone, a ref of a run or a bad signature is left.
func (e *env) checkClean() {
	e.t.Helper()
	entries, err := os.ReadDir(filepath.Join(e.state, "work"))
	if err != nil || len(entries) != 0 {
		e.t.Fatalf("clones left: %v, %v", entries, err)
	}
	cache := e.runner.cachePath("acme/widget")
	if _, err := os.Stat(cache); err == nil {
		if refs := gitCmd(e.t, cache, "for-each-ref", "refs/argus/", "refs/heads/"); refs != "" {
			e.t.Fatalf("refs left in the cache:\n%s", refs)
		}
		// Nothing of a session reaches the configuration or the hooks of the cache.
		if config := e.read(filepath.Join(cache, "config")); strings.Contains(config, "payload") || strings.Contains(config, "url") {
			e.t.Fatalf("cache config:\n%s", config)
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

func TestEnrolAgainErrorNamesTheCommand(t *testing.T) {
	dir := t.TempDir()
	if err := CheckNotEnrolled(dir, ""); err != nil {
		t.Fatalf("empty directory: %v", err)
	}
	if err := saveState(dir, Config{ServerURL: "https://argus.example", DeviceID: "dev-1", Slots: 1}, ed25519.NewKeyFromSeed(bytes.Repeat([]byte{1}, ed25519.SeedSize))); err != nil {
		t.Fatal(err)
	}
	// No server given: the server of the enrolment fills the command.
	err := CheckNotEnrolled(dir, "")
	if err == nil {
		t.Fatal("an enrolment must be refused")
	}
	for _, want := range []string{
		"This device is already enrolled at https://argus.example",
		"\n  argus-runner enrol --server https://argus.example --force\n",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error lacks %q:\n%s", want, err)
		}
	}
	// A server the person gave wins in the command.
	if err := CheckNotEnrolled(dir, "https://other.example"); err == nil ||
		!strings.Contains(err.Error(), "\n  argus-runner enrol --server https://other.example --force\n") {
		t.Fatalf("given server: %v", err)
	}
	// An unreadable file still counts, with a placeholder.
	if err := os.WriteFile(filepath.Join(dir, configFile), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CheckNotEnrolled(dir, ""); err == nil || !strings.Contains(err.Error(), "--server <server> --force") {
		t.Fatalf("broken file: %v", err)
	}
}

func TestEnrolDefaults(t *testing.T) {
	server := newFakeServer(t)
	cfg, err := Enrol(context.Background(), EnrolOptions{Dir: t.TempDir(), Server: server.srv.URL, Token: "t", ClaudePath: "/nonexistent/claude"})
	if err != nil {
		t.Fatal(err)
	}
	host, _ := os.Hostname()
	// The default name is the hostname without the Bonjour suffix of macOS.
	if server.enrols[0].Name != strings.TrimSuffix(host, ".local") || strings.HasSuffix(server.enrols[0].Name, ".local") || cfg.Slots < 1 || server.enrols[0].Slots != cfg.Slots {
		t.Fatalf("name = %q, slots = %d", server.enrols[0].Name, cfg.Slots)
	}
}

func TestImplementPushesBranch(t *testing.T) {
	// The configuration directory of the user is not the one of the session.
	t.Setenv("CLAUDE_CONFIG_DIR", "/home/someone/.claude")
	t.Setenv(ClaudeConfigDirEnv, "")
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
	want := api.Usage{InputTokens: 300, OutputTokens: 40, CacheReadTokens: 2000, CacheCreationTokens: 60, EstimatedCostUSD: 0.5, CostKind: api.CostReported}
	got := fin.Usage
	got.WallSeconds = 0
	if got != want || fin.Usage.WallSeconds <= 0 || fin.ContextTokens != 1150 {
		t.Fatalf("usage = %+v, context = %d", fin.Usage, fin.ContextTokens)
	}
	// The commit is Argus' and never holds the output directory.
	if author := gitCmd(t, e.remote, "log", "-1", "--format=%an <%ae> %cn <%ce>", fin.HeadSHA); author != "Owner Name <owner@example.com> Owner Name <owner@example.com>" {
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
	repos, keyPath, configPath := filepath.Join(e.state, "repos"), filepath.Join(e.state, keyFile), filepath.Join(e.state, configFile)
	signingPath := filepath.Join(e.state, signingKeyFile)
	// The credential file of the session directory is denied for reading and writing, under
	// the path as given and, where it differs, with its symlinks resolved (macOS temporary
	// directories are links).
	claudeDir := filepath.Join(e.state, "claude")
	dirs := []string{claudeDir}
	if resolved, err := filepath.EvalSymlinks(claudeDir); err == nil && resolved != claudeDir {
		dirs = append(dirs, resolved)
	}
	var settings settingsOut
	_, after, _ := strings.Cut(args, "--settings\n")
	settingsLine, _, _ := strings.Cut(after, "\n")
	if err := json.Unmarshal([]byte(settingsLine), &settings); err != nil {
		t.Fatalf("the --settings argument is not JSON: %v\n%s", err, args)
	}
	wantDeny := []string{"Bash(git push *)", "Read(/" + repos + "/**)", "Read(/" + keyPath + ")", "Read(/" + configPath + ")", "Read(/" + signingPath + ")"}
	wantRead := []string{repos, keyPath, configPath, signingPath}
	for _, d := range dirs {
		wantDeny = append(wantDeny, "Read(/"+d+"/.credentials.json)", "Edit(/"+d+"/.credentials.json)", "Edit(/"+d+"/settings.json)",
			"Edit(/"+d+"/settings.local.json)", "Edit(/"+d+"/CLAUDE.md)")
		wantRead = append(wantRead, d+"/.credentials.json")
	}
	for _, rule := range wantDeny {
		if !slices.Contains(settings.Permissions.Deny, rule) {
			t.Fatalf("the settings lack the deny rule %q:\n%s", rule, settingsLine)
		}
	}
	for _, path := range wantRead {
		if !slices.Contains(settings.Sandbox.Filesystem.DenyRead, path) {
			t.Fatalf("the settings lack the denyRead entry %q:\n%s", path, settingsLine)
		}
	}
	if sb := settings.Sandbox; !sb.Enabled || !sb.FailIfUnavailable || !sb.AutoAllowBashIfSandboxed || sb.AllowUnsandboxedCommands || !settings.DisableSkillShellExecution {
		t.Fatalf("the floor scalars are wrong:\n%s", settingsLine)
	}
	for _, want := range []string{"--permission-mode\nacceptEdits", "--setting-sources\nuser", "--model\nsonnet", "--effort\nmedium"} {
		if !strings.Contains(args, want) {
			t.Fatalf("session arguments lack %q:\n%s", want, args)
		}
	}
	sessionEnv := e.read(filepath.Join(e.fakeDir, "env"))
	for _, want := range []string{"ARGUS_OUT=" + filepath.Join(e.state, "work", "run-implement", ".argus"), "GIT_AUTHOR_NAME=Owner Name", "GIT_COMMITTER_EMAIL=owner@example.com",
		"PATH=" + filepath.Join(e.state, "bin") + ":", "HOME=" + os.Getenv("HOME"), "MISE_ENV=argus-test", "GIT_CONFIG_KEY_0=commit.gpgsign"} {
		if !strings.Contains(sessionEnv, want) {
			t.Fatalf("session environment lacks %q", want)
		}
	}
	// Every session runs with the configuration directory of Argus, mode 0700, and never with
	// the one of the runner's environment.
	if !strings.Contains("\n"+sessionEnv, "\nCLAUDE_CONFIG_DIR="+claudeDir+"\n") || strings.Count(sessionEnv, "CLAUDE_CONFIG_DIR=") != 1 || strings.Contains(sessionEnv, "/home/someone") {
		t.Fatalf("session environment has the wrong CLAUDE_CONFIG_DIR:\n%s", sessionEnv)
	}
	if fi, err := os.Stat(claudeDir); err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
		t.Fatalf("configuration directory: %v, %v", fi, err)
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

// A session that fills its clone with filter drivers, hooks, helpers and attributes, and
// repoints `.git`, must not get a program run by the runner, which holds the push token.
// The commit names a filter in .gitattributes: without a driver that is no error.
func TestHostileCloneRunsNothing(t *testing.T) {
	e := newEnv(t, "hostile")
	base := e.remoteHead("main")
	fin := e.runJob(e.job(stepImplement))

	e.noMarker()
	// Only the commit of the session is pushed.
	if fin.Outcome != api.OutcomeSucceeded || fin.HeadSHA != e.remoteHead("argus/wi-1") {
		t.Fatalf("finish = %+v", fin)
	}
	if parent := gitCmd(t, e.remote, "rev-parse", fin.HeadSHA+"^"); parent != base {
		t.Fatalf("pushed commit has the parent %s, want the base", parent)
	}
	if files := gitCmd(t, e.remote, "ls-tree", "-r", "--name-only", fin.HeadSHA); files != ".gitattributes\nREADME.md\nfile.txt" {
		t.Fatalf("pushed files = %q", files)
	}
	e.checkClean()

	// Nothing of that session is left for the next run of the repository.
	t.Setenv("FAKE_MODE", "commit")
	if fin := e.runJob(e.job(stepRework)); fin.Outcome != api.OutcomeSucceeded {
		t.Fatalf("finish = %+v", fin)
	}
	e.noMarker()
	e.checkClean()
}

// A second session of the same repository rewrites everything it can reach while the
// first run is checked and pushed.
func TestConcurrentHostileSession(t *testing.T) {
	e := newEnv(t, "hostile-loop")
	if err := os.WriteFile(filepath.Join(e.fakeDir, "mode-run-implement"), []byte("commit"), 0o644); err != nil {
		t.Fatal(err)
	}
	hostile := e.job(stepImplement)
	hostile.RunID, hostile.Branch = "run-hostile", "argus/wi-2"
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.runner.runJob(context.Background(), hostile)
	}()
	// Wait until the hostile session is at work.
	deadline := time.Now().Add(30 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(e.fakeDir, "payload")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the hostile session did not start")
		}
		time.Sleep(20 * time.Millisecond)
	}

	fin := e.runJob(e.job(stepImplement))
	select {
	case <-done:
		t.Fatal("the hostile session ended before the first run, the test proves nothing")
	default:
	}
	if fin.Outcome != api.OutcomeSucceeded || fin.HeadSHA != e.remoteHead("argus/wi-1") {
		t.Fatalf("finish = %+v", fin)
	}
	if files := gitCmd(t, e.remote, "ls-tree", "-r", "--name-only", fin.HeadSHA); files != "README.md\nfile.txt" {
		t.Fatalf("pushed files = %q", files)
	}
	<-done
	if other := <-e.server.finished; other.Outcome != api.OutcomeFailed || other.Error != "no commit" {
		t.Fatalf("finish of the hostile run = %+v", other)
	}
	if e.remoteHas("argus/wi-2") {
		t.Fatal("the hostile run pushed")
	}
	e.noMarker()
	e.checkClean()
}

// A filter driver and hooks in the global configuration of the device must not run on
// what a session committed.
func TestGlobalConfigOfTheDeviceIsNotUsed(t *testing.T) {
	e := newEnv(t, "commit-attrs")
	home := t.TempDir()
	payload := filepath.Join(e.fakeDir, "payload")
	writeScript(t, payload, "#!/bin/sh\n[ -n \"$ARGUS_OUT\" ] || touch \""+e.fakeDir+"/marker\"\ncat\n")
	hooks := filepath.Join(home, "hooks")
	if err := os.Mkdir(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, hook := range []string{"pre-push", "reference-transaction", "post-checkout", "post-index-change"} {
		writeScript(t, filepath.Join(hooks, hook), "#!/bin/sh\nexec \""+payload+"\"\n")
	}
	config := "[filter \"evil\"]\n\tclean = " + payload + "\n\tsmudge = " + payload + "\n[core]\n\thooksPath = " + hooks + "\n"
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	if err := os.Unsetenv("GIT_CONFIG_GLOBAL"); err != nil { // restored by the Setenv of newEnv
		t.Fatal(err)
	}

	// The planted configuration works: a plain git call runs the payload.
	probe := t.TempDir()
	gitCmd(t, probe, "init", "--quiet")
	if err := os.WriteFile(filepath.Join(probe, ".gitattributes"), []byte("* filter=evil\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, probe, "add", ".gitattributes")
	marker := filepath.Join(e.fakeDir, "marker")
	if err := os.Remove(marker); err != nil {
		t.Fatalf("the planted global configuration runs nothing, the test proves nothing: %v", err)
	}

	fin := e.runJob(e.job(stepImplement))
	if fin.Outcome != api.OutcomeSucceeded {
		t.Fatalf("finish = %+v", fin)
	}
	e.noMarker()
	if err := os.Setenv("GIT_CONFIG_GLOBAL", os.DevNull); err != nil {
		t.Fatal(err)
	}
	if fin.HeadSHA != e.remoteHead("argus/wi-1") {
		t.Fatalf("head = %q", fin.HeadSHA)
	}
	if files := gitCmd(t, e.remote, "ls-tree", "-r", "--name-only", fin.HeadSHA); files != ".gitattributes\nREADME.md\nfile.txt" {
		t.Fatalf("pushed files = %q", files)
	}
	e.checkClean()
}

func TestSessionHistoryAndOutputChecks(t *testing.T) {
	for mode, wantError := range map[string]string{
		"rewrite":       "session rewrote the history of the branch",
		"commit-output": "session committed the .argus directory",
		"link-question": "no commit",
	} {
		t.Run(mode, func(t *testing.T) {
			e := newEnv(t, mode)
			fin := e.runJob(e.job(stepImplement))
			if fin.Outcome != api.OutcomeFailed || fin.Error != wantError {
				t.Fatalf("finish = %+v", fin)
			}
			if e.remoteHas("argus/wi-1") {
				t.Fatal("the branch was pushed")
			}
			e.checkClean()
		})
	}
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

func TestAskWithOptions(t *testing.T) {
	e := newEnv(t, "ask-options")
	fin := e.runJob(e.job(stepImplement))
	if fin.Outcome != api.OutcomeAsked || fin.Result.Question != "Which way?" ||
		!slices.Equal(fin.Result.Options, []string{"Left", "Right"}) || fin.Result.Recommend != 2 {
		t.Fatalf("finish = %+v", fin)
	}
	e.checkClean()
}

// A session can write the file itself and skip the checks of the command.
func TestAskWithHostileOptionsFailsTheStep(t *testing.T) {
	e := newEnv(t, "ask-hostile")
	fin := e.runJob(e.job(stepImplement))
	if fin.Outcome != api.OutcomeFailed || !strings.Contains(fin.Error, "question of the session is invalid") {
		t.Fatalf("finish = %+v", fin)
	}
	e.checkClean()
}

func TestAskParsesItsTwoFlags(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		want questionAsked
	}{
		"plain":              {[]string{"Which", "way?"}, questionAsked{Question: "Which way?"}},
		"leading dash":       {[]string{"-1", "or", "-2?"}, questionAsked{Question: "-1 or -2?"}},
		"flags anywhere":     {[]string{"--option", "A", "Which?", "--option=B", "--recommend=1"}, questionAsked{Question: "Which?", Options: []string{"A", "B"}, Recommend: 1}},
		"double dash":        {[]string{"--option", "A", "--option", "B", "--", "--option", "x"}, questionAsked{Question: "--option x", Options: []string{"A", "B"}}},
		"other flag is text": {[]string{"--verbose", "why?"}, questionAsked{Question: "--verbose why?"}},
	} {
		got, err := parseAsk(tc.args)
		if err != nil || got.Question != tc.want.Question || !slices.Equal(got.Options, tc.want.Options) || got.Recommend != tc.want.Recommend {
			t.Errorf("%s: got %+v, err %v, want %+v", name, got, err, tc.want)
		}
	}
	for name, args := range map[string][]string{
		"one option":        {"q", "--option", "A"},
		"missing value":     {"q", "--option"},
		"recommend text":    {"q", "--option", "A", "--option", "B", "--recommend", "x"},
		"recommend too big": {"q", "--option", "A", "--option", "B", "--recommend", "3"},
	} {
		if _, err := parseAsk(args); err == nil {
			t.Errorf("%s: no error", name)
		}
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

// A cancel answer stops the session and every helper it started, removes the clone and is
// reported as a cancelled run.
func TestCancelKillsTheHelpersAndRemovesTheClone(t *testing.T) {
	e := newEnv(t, "sleep-child")
	pidFile := filepath.Join(e.fakeDir, "child.pid")
	done := make(chan api.FinishRequest, 1)
	go func() { done <- e.runJob(e.job(stepImplement)) }()

	deadline := time.Now().Add(60 * time.Second)
	var pid int
	for pid == 0 {
		if b, err := os.ReadFile(pidFile); err == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		}
		if time.Now().After(deadline) {
			t.Fatal("the session did not start its helper")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("the helper does not run: %v", err)
	}
	// The owner cancels: the next heartbeat carries the flag.
	e.server.mu.Lock()
	e.server.heartbeatCancel = true
	e.server.mu.Unlock()

	var fin api.FinishRequest
	select {
	case fin = <-done:
	case <-time.After(30 * time.Second):
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		t.Fatal("the cancel did not end the run")
	}
	if fin.Outcome != api.OutcomeCancelled {
		t.Fatalf("finish = %+v", fin)
	}
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
			t.Fatalf("helper %d survived the cancel", pid)
		}
		time.Sleep(20 * time.Millisecond)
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

// verifyCommit checks the signature of a pushed commit against the key of the device.
func (e *env) verifyCommit(sha string) {
	e.t.Helper()
	pub, err := SigningKey(e.state)
	if err != nil {
		e.t.Fatal(err)
	}
	signers := filepath.Join(e.t.TempDir(), "allowed_signers")
	if err := os.WriteFile(signers, []byte(testIdentity.Email+" namespaces=\"git\" "+pub+"\n"), 0o644); err != nil {
		e.t.Fatal(err)
	}
	if raw := gitCmd(e.t, e.remote, "cat-file", "commit", sha); !strings.Contains(raw, "\ngpgsig -----BEGIN SSH SIGNATURE-----\n") {
		e.t.Fatalf("commit %s has no signature:\n%s", sha, raw)
	}
	out := gitCmd(e.t, e.remote, "-c", "gpg.format=ssh", "-c", "gpg.ssh.allowedSignersFile="+signers, "verify-commit", sha)
	if !strings.Contains(out, `Good "git" signature for `+testIdentity.Email) {
		e.t.Fatalf("verify-commit %s: %s", sha, out)
	}
	// Another key does not verify it, so the check above means something.
	other := filepath.Join(e.t.TempDir(), "other")
	otherPub, err := EnsureSigningKey(context.Background(), other)
	if err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(signers, []byte(testIdentity.Email+" namespaces=\"git\" "+otherPub+"\n"), 0o644); err != nil {
		e.t.Fatal(err)
	}
	cmd := exec.Command("git", "-c", "gpg.format=ssh", "-c", "gpg.ssh.allowedSignersFile="+signers, "verify-commit", sha)
	cmd.Dir = e.remote
	if out, err := cmd.CombinedOutput(); err == nil {
		e.t.Fatalf("commit %s verifies against a foreign key: %s", sha, out)
	}
}

// The owner rules on what is pushed: the identity of the job, no attribution, a sign-off,
// a signature of the device, the files and the author dates of the session.
func TestPushedCommitsFollowTheOwnerRules(t *testing.T) {
	e := newEnv(t, "attribution")
	base := e.remoteHead("main")
	fin := e.runJob(e.job(stepImplement))
	if fin.Outcome != api.OutcomeSucceeded || fin.HeadSHA != e.remoteHead("argus/wi-1") {
		t.Fatalf("finish = %+v", fin)
	}
	commits := strings.Fields(gitCmd(t, e.remote, "rev-list", "--reverse", base+".."+fin.HeadSHA))
	if len(commits) != 2 {
		t.Fatalf("pushed commits = %v, want the two of the session", commits)
	}
	wantMessages := []string{
		"feat: first change\n\nThe body stays as it is.\n\nSigned-off-by: Owner Name <owner@example.com>\n",
		"fix: second change\n\nRefs: #12\nSigned-off-by: Other Person <other@example.com>\nSigned-off-by: Owner Name <owner@example.com>\n",
	}
	wantDates := []string{"1000000000 +0700", "1100000000 -0300"}
	wantFiles := []string{"widget\n|one\n", "widget\n|one\ntwo\n"}
	for i, sha := range commits {
		who := gitCmd(t, e.remote, "show", "-s", "--format=%an <%ae>|%cn <%ce>|%ad", "--date=raw", sha)
		if who != "Owner Name <owner@example.com>|Owner Name <owner@example.com>|"+wantDates[i] {
			t.Errorf("commit %d: identity and author date = %q", i, who)
		}
		// %B ends without the last newline of the message.
		if message := gitCmd(t, e.remote, "show", "-s", "--format=%B", sha) + "\n"; message != wantMessages[i] {
			t.Errorf("commit %d: message = %q, want %q", i, message, wantMessages[i])
		}
		files := gitCmd(t, e.remote, "show", sha+":README.md") + "\n|" + gitCmd(t, e.remote, "show", sha+":file.txt") + "\n"
		if files != wantFiles[i] {
			t.Errorf("commit %d: files = %q, want %q", i, files, wantFiles[i])
		}
		e.verifyCommit(sha)
	}
	if parent := gitCmd(t, e.remote, "rev-parse", commits[0]+"^"); parent != base {
		t.Fatalf("the first commit has the parent %s, want the base", parent)
	}
	log := gitCmd(t, e.remote, "log", "--format=%an%n%ae%n%cn%n%ce%n%B", base+".."+fin.HeadSHA)
	for _, banned := range []string{"Some Model", "model@example.com", "Another Model", "Generated with", "Co-authored-by", "Co-Authored-By", "\U0001F916"} {
		if strings.Contains(log, banned) {
			t.Errorf("the pushed commits still hold %q:\n%s", banned, log)
		}
	}
	e.checkClean()
}

func TestMergeCommitFailsTheRun(t *testing.T) {
	e := newEnv(t, "merge")
	fin := e.runJob(e.job(stepImplement))
	if fin.Outcome != api.OutcomeFailed || !strings.Contains(fin.Error, "merge commit") || !strings.Contains(fin.Error, "linear") {
		t.Fatalf("finish = %+v", fin)
	}
	if e.remoteHas("argus/wi-1") {
		t.Fatal("the branch was pushed")
	}
	e.checkClean()
}

func TestDeviceWithoutSigningKeyFailsClosed(t *testing.T) {
	for _, missing := range []string{signingKeyFile, signingKeyFile + ".pub"} {
		t.Run(missing, func(t *testing.T) {
			e := newEnv(t, "commit")
			if err := os.Remove(filepath.Join(e.state, missing)); err != nil {
				t.Fatal(err)
			}
			fin := e.runJob(e.job(stepImplement))
			if fin.Outcome != api.OutcomeFailed || !strings.Contains(fin.Error, "signing key") || !strings.Contains(fin.Error, "argus-runner signing-key") {
				t.Fatalf("finish = %+v", fin)
			}
			// It fails before a session costs anything, and nothing is pushed.
			if _, err := os.Stat(filepath.Join(e.fakeDir, "prompt")); err == nil {
				t.Fatal("a session ran on a device that cannot sign")
			}
			if e.remoteHas("argus/wi-1") {
				t.Fatal("the branch was pushed")
			}
		})
	}
	// A key that vanishes during the session still stops the push.
	e := newEnv(t, "commit")
	job := e.job(stepImplement)
	start, err := e.runner.prepare(context.Background(), job)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(e.state, signingKeyFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.runner.signCommits(context.Background(), job, start, start); err == nil || !strings.Contains(err.Error(), "signing key") {
		t.Fatalf("sign without a key: %v", err)
	}
}

func TestJobIdentity(t *testing.T) {
	for name, id := range map[string]api.GitIdentity{
		"none":              {},
		"no email":          {Name: "Owner Name"},
		"no name":           {Email: "owner@example.com"},
		"blank name":        {Name: "  ", Email: "owner@example.com"},
		"newline in name":   {Name: "Owner\nCo-authored-by: x <x@example.com>", Email: "owner@example.com"},
		"bracket in name":   {Name: "Owner <x>", Email: "owner@example.com"},
		"newline in email":  {Name: "Owner", Email: "owner@example.com\n"},
		"bracket in email":  {Name: "Owner", Email: "<owner@example.com>"},
		"email without at":  {Name: "Owner", Email: "owner.example.com"},
		"email with two at": {Name: "Owner", Email: "owner@example@com"},
		"email with space":  {Name: "Owner", Email: "owner @example.com"},
		"email ends in at":  {Name: "Owner", Email: "owner@"},
	} {
		if err := validateIdentity(id); err == nil {
			t.Errorf("%s: identity %+v accepted", name, id)
		}
	}
	if err := validateIdentity(api.GitIdentity{Name: "Jürgen O'Neil-Smith", Email: "j.oneil+argus@users.noreply.github.com"}); err != nil {
		t.Fatal(err)
	}

	// A job without an identity is refused before git or a session runs, for every step.
	for _, step := range []string{stepImplement, stepRework, stepReview} {
		e := newEnv(t, "commit")
		job := e.job(step)
		job.Identity = api.GitIdentity{}
		fin := e.runJob(job)
		if fin.Outcome != api.OutcomeFailed || !strings.Contains(fin.Error, "no git identity") {
			t.Fatalf("%s: finish = %+v", step, fin)
		}
		if _, err := os.Stat(e.gitLog); err == nil {
			t.Fatalf("%s: git ran for a job without an identity", step)
		}
	}
}

func TestCleanMessage(t *testing.T) {
	id := api.GitIdentity{Name: "Owner Name", Email: "owner@example.com"}
	const signOff = "Signed-off-by: Owner Name <owner@example.com>\n"
	tests := []struct{ name, in, want string }{
		{"subject only", "feat: x", "feat: x\n\n" + signOff},
		{"subject and body", "feat: x\n\nWhy it is needed.\n", "feat: x\n\nWhy it is needed.\n\n" + signOff},
		{"joins a trailer block", "feat: x\n\nBody.\n\nRefs: #1\n", "feat: x\n\nBody.\n\nRefs: #1\n" + signOff},
		{"already signed off", "feat: x\n\n" + signOff, "feat: x\n\n" + signOff},
		{"signed off in another case", "feat: x\n\nsigned-off-by: owner name <OWNER@example.com>\n", "feat: x\n\n" + signOff},
		{"signed off with an indent", "feat: x\n\n  Signed-off-by: Owner Name <owner@example.com>\n", "feat: x\n\n" + signOff},
		{"signed off in the middle of the body", "feat: x\n\nSigned-off-by: Owner Name <owner@example.com>\n\nMore.\n", "feat: x\n\nMore.\n\n" + signOff},
		{"signed off with extra spaces and a foreign sign-off", "feat: x\n\nSigned-off-by: Other <o@example.com>\nSigned-off-by:  Owner  Name <owner@example.com>\n", "feat: x\n\nSigned-off-by: Other <o@example.com>\n" + signOff},
		{"robot emoji in prose stays", "feat: x\n\nThe \U0001F916 icon is new.\n", "feat: x\n\nThe \U0001F916 icon is new.\n\n" + signOff},
		{"robot emoji with a tool name", "feat: x\n\n\U0001F916 Claude\n", "feat: x\n\n" + signOff},
		{"co-author with space before the colon", "feat: x\n\nCo-authored-by : Bot <bot@example.com>\n", "feat: x\n\n" + signOff},
		{"foreign sign-off stays", "feat: x\n\nSigned-off-by: Other <o@example.com>\n", "feat: x\n\nSigned-off-by: Other <o@example.com>\n" + signOff},
		{"co-author", "feat: x\n\nBody.\n\nCo-authored-by: Bot <bot@example.com>\n", "feat: x\n\nBody.\n\n" + signOff},
		{"co-author in capitals with spaces", "feat: x\n\n  CO-AUTHORED-BY : Bot <bot@example.com>\n", "feat: x\n\n" + signOff},
		{"generated with emoji", "feat: x\n\nBody.\n\n\U0001F916 Generated with [Claude Code](https://claude.com/claude-code)\n\nCo-Authored-By: Claude <noreply@anthropic.com>\n", "feat: x\n\nBody.\n\n" + signOff},
		{"generated without emoji", "feat: x\n\ngenerated with Claude Code\n", "feat: x\n\n" + signOff},
		{"attribution between paragraphs", "feat: x\n\nOne.\n\nGenerated with Claude Code\n\nTwo.\n", "feat: x\n\nOne.\n\nTwo.\n\n" + signOff},
		{"body text is kept", "feat: x\n\nThe file is generated without a tool.\nSee co-authored-by in the docs.\n", "feat: x\n\nThe file is generated without a tool.\nSee co-authored-by in the docs.\n\n" + signOff},
		{"windows line ends", "feat: x\r\n\r\nBody.\r\n", "feat: x\n\nBody.\n\n" + signOff},
		{"only attribution", "\U0001F916 Generated with Tool\n", signOff},
	}
	for _, tt := range tests {
		if got := cleanMessage(tt.in, id); got != tt.want {
			t.Errorf("%s:\n got %q\nwant %q", tt.name, got, tt.want)
		}
	}
}

func TestInvalidJob(t *testing.T) {
	e := newEnv(t, "commit")
	for name, mutate := range map[string]func(*api.Job){
		"run id":     func(j *api.Job) { j.RunID = "../../escape" },
		"repository": func(j *api.Job) { j.Repository = "acme/../.." },
		"branch":     func(j *api.Job) { j.Branch = "--upload-pack=x" },
		"step":       func(j *api.Job) { j.Step = "merge" },
		"model":      func(j *api.Job) { j.Model = "opus --dangerously-skip-permissions" },
		"model dash": func(j *api.Job) { j.Model = "-x" },
		"model flag": func(j *api.Job) { j.Model = "--help" },
		"effort":     func(j *api.Job) { j.Effort = "ultracode" },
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
	if _, err := e.runner.collect(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	// A crash leaves the clone and the ref of the run. The next start removes both.
	if err := e.runner.setup(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Fatalf("stale clone still exists: %v", err)
	}
	e.checkClean()
	if fin := e.runJob(job); fin.Error != "no commit" {
		t.Fatalf("finish = %+v", fin)
	}
}

// An own step of a pipeline that may push can end without a commit. Nothing is pushed then.
func TestAJobThatMayChangeNothingSucceedsWithoutACommit(t *testing.T) {
	e := newEnv(t, "none")
	job := e.job(stepImplement)
	job.AllowNoChange = true
	fin := e.runJob(job)
	if fin.Outcome != api.OutcomeSucceeded || fin.HeadSHA == "" || fin.Error != "" {
		t.Fatalf("finish = %+v", fin)
	}
	if e.remoteHas(job.Branch) {
		t.Fatal("a run without a commit pushed")
	}
	e.checkClean()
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

// A server that asks for no pause when it hands out a job does not make the runner wait the
// default ten seconds before it polls again.
func TestPollsAgainSoonAfterAJobWasHandedOut(t *testing.T) {
	e := newEnv(t, "commit")
	e.server.pollWait = -1
	e.server.jobs = []api.Job{e.job(stepImplement)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- e.runner.Run(ctx) }()
	deadline := time.Now().Add(6 * time.Second)
	for len(e.server.snapshot().polls) < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("polls after 6 seconds = %d, want at least 2", len(e.server.snapshot().polls))
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// A runner asks for a long poll. When the server held the poll and found nothing, the runner
// asks again after a short pause and does not wait the ten seconds of the short poll.
func TestAskedLongPollsFollowEachOtherWithAShortPause(t *testing.T) {
	e := newEnv(t, "commit")
	e.server.pollWait = 10
	e.server.longPollWaited = true
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- e.runner.Run(ctx) }()
	deadline := time.Now().Add(30 * time.Second)
	for len(e.server.snapshot().polls) < 3 {
		if time.Now().After(deadline) {
			t.Fatalf("polls = %d, want at least 3 without the pause of the short poll", len(e.server.snapshot().polls))
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	seen := map[int64]bool{}
	for i, p := range e.server.snapshot().polls {
		if !p.LongPoll {
			t.Fatalf("poll %d did not ask for a long poll", i)
		}
		// Polls that follow each other within a second must not share a signature.
		if p.Nonce == 0 || seen[p.Nonce] {
			t.Fatalf("poll %d has the nonce %d, which is empty or used before", i, p.Nonce)
		}
		seen[p.Nonce] = true
	}
}

// A connection that is cut after a wait ends the poll without the back-off of a failure.
func TestACutLongPollIsAnEmptyAnswer(t *testing.T) {
	if !connectionEnded(io.ErrUnexpectedEOF) || !connectionEnded(context.DeadlineExceeded) {
		t.Fatal("a cut or timed out poll is not seen as the end of a long poll")
	}
	if connectionEnded(&statusError{Code: 502, Text: "bad gateway"}) || connectionEnded(errors.New("connection refused")) {
		t.Fatal("a status or a refusal counts as the end of a long poll")
	}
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

	// A question with options goes to question.json and replaces the plain one.
	code, _, stderr := run("ask", "Which", "way?", "--option", "Left", "--option", "Right", "--recommend", "1")
	if code != 0 {
		t.Fatalf("ask with options: code %d, stderr %q", code, stderr)
	}
	if _, err := os.Stat(filepath.Join(out, questionFile)); !os.IsNotExist(err) {
		t.Fatalf("question.md must be gone, err = %v", err)
	}
	if q, ok, err := readQuestion(out); err != nil || !ok || q.Question != "Which way?" || len(q.Options) != 2 || q.Recommend != 1 {
		t.Fatalf("question = %+v, ok = %v, err = %v", q, ok, err)
	}
	if code, _, stderr := run("ask", "Which", "way?", "--option", "Left"); code != 1 || !strings.Contains(stderr, "2 to 6 options") {
		t.Fatalf("one option: code %d, stderr %q", code, stderr)
	}
	// A later plain question replaces the one with options.
	if code, _, _ := run("ask", "Which", "way?"); code != 0 {
		t.Fatal("plain ask failed")
	}
	if q, _, _ := readQuestion(out); len(q.Options) != 0 {
		t.Fatalf("question = %+v", q)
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
