//go:build unix

package e2e

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/auth"
	"github.com/ostendorf-cloud/argus/internal/runner"
	"github.com/ostendorf-cloud/argus/internal/secretbox"
	"github.com/ostendorf-cloud/argus/internal/server"
	"github.com/ostendorf-cloud/argus/internal/store"
	"github.com/ostendorf-cloud/argus/internal/webpush"
)

const (
	envURL = "ARGUS_TEST_DATABASE_URL"
	// schemaPrefix starts the name of the schema of a scenario. The schemas keep the scenarios
	// apart from each other and from the tests of the server and of the store, which run at the
	// same time in the same database.
	schemaPrefix = "argus_e2e_"
	ownerToken   = "owner-token-of-at-least-32-characters"
	// deadline bounds every wait for the stack. A scenario takes 3 to 15 seconds on an idle
	// machine, and a busy one that scans every program it starts needs several times that.
	deadline = 100 * time.Second
	// testBudget is the longest a whole scenario may take.
	testBudget = 4 * time.Minute
)

// identity is the owner of every commit of the suite.
var identity = api.GitIdentity{Name: "Ada Owner", Email: "ada@example.com"}

// stack is the server, a fake GitHub with bare repositories, and the owner.
type stack struct {
	t       *testing.T
	root    string
	fakeDir string
	gh      *fakeGitHub
	srv     *server.Server
	url     string
	owner   *http.Client
	anon    *http.Client
	store   *store.Store
	// claude is the link the runner starts as the agent CLI.
	claude string
	began  time.Time
	// lastBody is the body of the last answer, whatever its status.
	lastBody []byte
	// logs is what the server and the runners logged. It is shown when a wait fails and never
	// asserted on.
	logs syncBuffer
	// polls makes the body of every raw poll differ: the server accepts a signature once.
	polls int
	// cfg and deps start a server again on the same database.
	cfg  server.Config
	deps server.Deps
	// handler answers the requests of the listener. It is the server, or a 503 while none runs.
	handler   http.Handler
	handlerMu sync.RWMutex
	// stop and loopDone belong to the loop of the running server, stop is nil when none runs.
	stop     chan struct{}
	loopDone chan error
}

// shortTempDir is a temporary directory with a short path: a socket needs one.
func shortTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "e2e")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// newStack starts the server on a fresh schema. The reconcile loop of the server runs every
// 100 ms, so a scenario never waits for a tick.
func newStack(t *testing.T) *stack {
	t.Helper()
	url := os.Getenv(envURL)
	if url == "" {
		if os.Getenv("CI") != "" {
			t.Fatalf("%s is not set in CI, the end to end tests must run", envURL)
		}
		t.Skipf("%s is not set, skipping the end to end tests", envURL)
	}
	// Every scenario has a schema, a state, ports and directories of its own, so the scenarios run
	// side by side. At most parallelScenarios hold a stack at once: the machine and the
	// connections of the database are limited.
	t.Parallel()
	scenarios <- struct{}{}
	t.Cleanup(func() { <-scenarios })
	// A hang fails fast: a scenario takes 2 to 40 seconds, every wait ends after deadline, and a
	// call that blocks for ever ends the run here. The package timeout of go test is the second net.
	watchdog := time.AfterFunc(testBudget, func() {
		panic(fmt.Sprintf("%s did not end within %s", t.Name(), testBudget))
	})
	t.Cleanup(func() { watchdog.Stop() })
	root := shortTempDir(t)
	s := &stack{t: t, root: root, fakeDir: filepath.Join(root, "fake"), began: time.Now()}
	if err := os.MkdirAll(s.fakeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// The fake agent CLI finds its directory next to its own link, see fakeDirOf.
	self := helperBinary()
	s.claude = filepath.Join(root, "claude")
	if err := os.Symlink(self, s.claude); err != nil {
		t.Fatal(err)
	}
	s.gh = newFakeGitHub(t, root)
	s.gh.seed(map[string]string{
		"README.md":                "app\n",
		"internal/foo/foo.go":      "package foo\n\nfunc Add(a, b int) int { return a + b }\n",
		"internal/foo/foo_test.go": "package foo\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif Add(1, 2) != 3 {\n\t\tt.Fatal(\"add\")\n\t}\n}\n",
	})

	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(cfg.ConnConfig.Database, "_test") {
		t.Fatalf("%s names database %q, the tests need a name ending in _test", envURL, cfg.ConnConfig.Database)
	}
	ctx := context.Background()
	admin, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	var tag [6]byte
	if _, err := rand.Read(tag[:]); err != nil {
		t.Fatal(err)
	}
	testSchema := schemaPrefix + hex.EncodeToString(tag[:])
	if _, err := admin.Exec(ctx, `CREATE SCHEMA `+testSchema); err != nil {
		t.Fatal(err)
	}
	// Registered first, so it runs after the pool of the store closed.
	t.Cleanup(func() {
		pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
		if err != nil {
			return
		}
		defer pool.Close()
		_, _ = pool.Exec(context.Background(), `DROP SCHEMA IF EXISTS `+testSchema+` CASCADE`)
	})
	// The store opens like the server does: its pool and timeout defaults apply and it migrates.
	sep := "?"
	if strings.Contains(url, "?") {
		sep = "&"
	}
	dbh, err := store.Open(ctx, url+sep+"search_path="+testSchema+"&pool_max_conns="+strconv.Itoa(poolConns))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(dbh.Close)
	box, err := secretbox.New(bytes.Repeat([]byte{3}, 32))
	if err != nil {
		t.Fatal(err)
	}
	dbh.SetVault(box)
	login, err := auth.New(auth.Config{OwnerToken: ownerToken, CookieKey: bytes.Repeat([]byte{7}, 32)}, dbh, nil)
	if err != nil {
		t.Fatal(err)
	}
	s.cfg = server.Config{
		PublicURL: "https://argus.example", Tick: 100 * time.Millisecond, Lease: 90 * time.Second,
		MaxWallTime: 10 * time.Minute, CIGrace: 10 * time.Minute, PushPublicKey: "vapid-public", Version: "e2e",
	}
	s.deps = server.Deps{
		DB: dbh, Push: quietPush{}, Auth: login,
		GitHubFor: func(context.Context, string) (server.GitHub, error) { return s.gh, nil },
		Log:       slog.New(slog.NewTextHandler(&s.logs, nil)),
	}
	s.handler = s.down()
	// The listener stays when the server is replaced, so the runners keep their address.
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.handlerMu.RLock()
		h := s.handler
		s.handlerMu.RUnlock()
		h.ServeHTTP(w, r)
	}))
	s.startServer()
	// Registered last, so it runs first: the loop, the server and its background work end before
	// the pool closes.
	t.Cleanup(func() {
		s.stopServer()
		ts.Close()
	})
	s.url = ts.URL
	// A verbose run shows what the server and the runners logged. No test asserts on it.
	t.Cleanup(func() {
		if testing.Verbose() {
			t.Logf("logs:\n%s", s.logs.String())
		}
	})

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	s.owner, s.anon = &http.Client{Jar: jar}, &http.Client{}
	if status := s.call(s.owner, http.MethodPost, "/auth/token", api.TokenLogin{Token: ownerToken}, nil, nil); status != http.StatusNoContent {
		t.Fatalf("token login = %d", status)
	}
	list, err := dbh.Workspaces(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("workspaces after the login = %+v, %v", list, err)
	}
	s.store = dbh.Workspace(list[0].ID)
	if err := s.store.SetProfile(ctx, identity.Name, identity.Email); err != nil {
		t.Fatal(err)
	}
	if err := s.store.SaveToken(ctx, "ghp_fake_owner_token", store.TokenRecord{Kind: "classic", GitHubLogin: "octocat", GitHubID: 1, Scopes: []string{"repo"}}); err != nil {
		t.Fatal(err)
	}
	return s
}

// down is the handler of a stopped server.
func (s *stack) down() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "the server is down", http.StatusServiceUnavailable)
	})
}

// startServer starts a server on the database and its loop, the way cmd/argus-api runs it: until
// a stop channel closes, with a grace time. It takes over the address of the stack.
func (s *stack) startServer() {
	s.t.Helper()
	s.srv = server.New(s.cfg, s.deps)
	s.handlerMu.Lock()
	s.handler = s.srv.Handler()
	s.handlerMu.Unlock()
	s.stop, s.loopDone = make(chan struct{}), make(chan error, 1)
	srv, stop, done := s.srv, s.stop, s.loopDone
	go func() { done <- srv.RunUntil(stop, 10*time.Second) }()
}

// stopServer stops the loop of the server, waits for it and for its background work, and leaves a
// handler that answers 503. It does nothing when the server is stopped already.
func (s *stack) stopServer() {
	s.t.Helper()
	if s.stop == nil {
		return
	}
	close(s.stop)
	err := <-s.loopDone
	s.stop = nil
	s.handlerMu.Lock()
	s.handler = s.down()
	s.handlerMu.Unlock()
	if err != nil {
		s.t.Errorf("the loop ended with %v", err)
	}
	s.srv.Wait()
}

// restartServer replaces the running server by a new one on the same database. The listener
// never answers 503 in between, so no runner starts a back-off that outlasts the scenario.
func (s *stack) restartServer() {
	s.t.Helper()
	if s.stop == nil {
		s.t.Fatal("no server runs")
	}
	old := s.srv
	close(s.stop)
	err := <-s.loopDone
	s.stop = nil
	s.startServer()
	if err != nil {
		s.t.Errorf("the loop ended with %v", err)
	}
	old.Wait()
}

type quietPush struct{}

func (quietPush) Send(context.Context, webpush.Subscription, []byte) error { return nil }

// call sends one request and decodes a 2xx JSON answer into out. It returns the status.
func (s *stack) call(c *http.Client, method, path string, body, out any, edit func(*http.Request, []byte)) int {
	s.t.Helper()
	var raw []byte
	if body != nil {
		var err error
		if raw, err = json.Marshal(body); err != nil {
			s.t.Fatal(err)
		}
	}
	req, err := http.NewRequest(method, s.url+path, bytes.NewReader(raw))
	if err != nil {
		s.t.Fatal(err)
	}
	if edit != nil {
		edit(req, raw)
	}
	resp, err := c.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		s.t.Fatal(err)
	}
	s.lastBody = data
	if out != nil && resp.StatusCode < 300 {
		if err := json.Unmarshal(data, out); err != nil {
			s.t.Fatalf("%s %s: answer %q is not JSON: %v", method, path, data, err)
		}
	}
	return resp.StatusCode
}

// api calls the owner API with the CSRF header.
func (s *stack) api(method, path string, body, out any) int {
	s.t.Helper()
	return s.call(s.owner, method, path, body, out, func(r *http.Request, _ []byte) { r.Header.Set("X-Argus-CSRF", "1") })
}

// must is api with a required status.
func (s *stack) must(want int, method, path string, body, out any) {
	s.t.Helper()
	if got := s.api(method, path, body, out); got != want {
		s.t.Fatalf("%s %s = %d, want %d", method, path, got, want)
	}
}

// signed calls the runner protocol as a device would, with a raw request.
func (s *stack) signed(d device, path string, body, out any) int {
	s.t.Helper()
	return s.call(s.anon, http.MethodPost, path, body, out, func(r *http.Request, raw []byte) {
		api.Sign(r, d.id, d.key, raw, time.Now())
	})
}

// device is an enrolled device the test speaks for, without a runner process.
type device struct {
	id  string
	key ed25519.PrivateKey
	dir string
}

// enrol enrols a device through the enrolment flow of the runner and returns its state.
func (s *stack) enrol(name string) device { return s.enrolSlots(name, 1) }

// enrolSlots is enrol for a device that runs this many sessions at once.
func (s *stack) enrolSlots(name string, slots int) device {
	s.t.Helper()
	var token api.EnrolmentToken
	s.must(http.StatusOK, http.MethodPost, "/api/v1/enrolment-tokens", nil, &token)
	dir := filepath.Join(s.root, "state-"+name)
	if _, err := runner.Enrol(context.Background(), runner.EnrolOptions{Dir: dir, Server: s.url, Token: token.Token, Name: name,
		Slots: slots, Version: "e2e", ClaudePath: s.claude}); err != nil {
		s.t.Fatalf("enrol %s: %v", name, err)
	}
	cfg, key, err := runner.LoadState(dir)
	if err != nil {
		s.t.Fatal(err)
	}
	return device{id: cfg.DeviceID, key: key, dir: dir}
}

// runningRunner is a runner that polls the server.
type runningRunner struct {
	stop func()
}

// start runs the runner of the device in this process until stop is called or the test ends.
func (s *stack) start(d device) *runningRunner {
	s.t.Helper()
	cfg, key, err := runner.LoadState(d.dir)
	if err != nil {
		s.t.Fatal(err)
	}
	self := helperBinary()
	r, err := runner.New(runner.Options{Dir: d.dir, Config: cfg, Key: key, Version: "e2e", ClaudePath: s.claude,
		SelfPath: self, CloneBase: filepath.Join(s.root, "github"), Logger: slog.New(slog.NewTextHandler(&s.logs, nil))})
	if err != nil {
		s.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			select {
			case err := <-done:
				if err != nil {
					s.t.Errorf("runner: %v", err)
				}
			case <-time.After(30 * time.Second):
				s.t.Error("the runner did not stop")
			}
		})
	}
	s.t.Cleanup(stop)
	return &runningRunner{stop: stop}
}

// waitFor polls until check returns true. The message says what was awaited.
func (s *stack) waitFor(what string, check func() bool) {
	s.t.Helper()
	end := time.Now().Add(deadline)
	for !check() {
		if time.Now().After(end) {
			s.t.Fatalf("timed out waiting for %s\n%s", what, s.dump())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// dump shows the work items and the sessions, for a failure.
func (s *stack) dump() string {
	var b strings.Builder
	var items []api.WorkItem
	if s.api(http.MethodGet, "/api/v1/work-items", nil, &items) == http.StatusOK {
		for _, it := range items {
			var d api.WorkItemDetail
			s.api(http.MethodGet, "/api/v1/work-items/"+it.ID, nil, &d)
			fmt.Fprintf(&b, "item %q %s/%s card=%q head=%s\n", d.Title, d.Phase, d.NextStep, d.CardReason, d.HeadSHA)
			for _, a := range d.Audit {
				fmt.Fprintf(&b, "  audit %s: %s\n", a.Event, a.Reason)
			}
			for _, r := range d.Runs {
				fmt.Fprintf(&b, "  run %s %s %s %s\n", r.StepID, r.Step, r.Status, r.Error)
			}
		}
	}
	if raw, err := os.ReadFile(filepath.Join(s.fakeDir, "errors.log")); err == nil {
		b.WriteString("fake agent errors:\n" + string(raw))
	}
	b.WriteString("logs:\n" + s.logs.String())
	return b.String()
}

// syncBuffer is a log sink that the server and the runner goroutines write at the same time.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (s *stack) detail(id string) api.WorkItemDetail {
	s.t.Helper()
	var d api.WorkItemDetail
	s.must(http.StatusOK, http.MethodGet, "/api/v1/work-items/"+id, nil, &d)
	return d
}

// awaitState waits for a phase and next step of a work item and returns its detail.
func (s *stack) awaitState(id, phase, next string) api.WorkItemDetail {
	s.t.Helper()
	var d api.WorkItemDetail
	s.waitFor(fmt.Sprintf("work item %s to be %s/%s", id, phase, next), func() bool {
		d = s.detail(id)
		return d.Phase == phase && d.NextStep == next
	})
	s.t.Logf("%s: item is %s/%s", time.Since(s.began).Round(time.Millisecond), phase, next)
	return d
}

// repo registers the target repository.
func (s *stack) repo() api.Repository {
	s.t.Helper()
	var r api.Repository
	s.must(http.StatusOK, http.MethodPost, "/api/v1/repositories", api.NewRepository{Name: targetRepo}, &r)
	return r
}

func (s *stack) newIdea(repoID, title, idea string) api.WorkItem {
	s.t.Helper()
	var item api.WorkItem
	s.must(http.StatusOK, http.MethodPost, "/api/v1/work-items", api.NewWorkItem{RepositoryID: repoID, Title: title, Body: idea}, &item)
	return item
}

func (s *stack) approvePlan(id string, round int) {
	s.t.Helper()
	s.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+id+"/plan/approve", api.PlanApproval{Round: round}, nil)
}

// sessions returns what the fake agent CLI recorded, in the order of the sessions.
func (s *stack) sessions() []session {
	s.t.Helper()
	raw, err := os.ReadFile(filepath.Join(s.fakeDir, "sessions.jsonl"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		s.t.Fatal(err)
	}
	var out []session
	for line := range strings.SplitSeq(strings.TrimSpace(string(raw)), "\n") {
		var rec session
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			s.t.Fatalf("sessions.jsonl: %v", err)
		}
		out = append(out, rec)
	}
	return out
}

// noAgentErrors fails when a fake session found something wrong in its brief or work tree.
func (s *stack) noAgentErrors() {
	s.t.Helper()
	if raw, err := os.ReadFile(filepath.Join(s.fakeDir, "errors.log")); err == nil {
		s.t.Fatalf("the fake agent CLI found problems:\n%s", raw)
	}
}

// audited counts the audit entries of an event whose reason contains part.
func audited(d api.WorkItemDetail, event, part string) int {
	n := 0
	for _, a := range d.Audit {
		if a.Event == event && strings.Contains(a.Reason, part) {
			n++
		}
	}
	return n
}

// stepIDs maps the run ids of an item to the step ids the server recorded.
func stepIDs(d api.WorkItemDetail) map[string]string {
	ids := map[string]string{}
	for _, r := range d.Runs {
		ids[r.ID] = r.StepID
	}
	return ids
}

// pollJob polls as the devices, without a runner, until the server hands out a job. The server
// picks the device with the lowest id among equals, so every device polls. It returns the
// device that got the job.
func (s *stack) pollJob(ds ...device) (device, api.Job) {
	s.t.Helper()
	var got device
	var job *api.Job
	s.waitFor("a job for a device", func() bool {
		for _, d := range ds {
			s.polls++
			var resp api.PollResponse
			inv := api.Inventory{Protocol: api.ProtocolVersion, OS: "linux", CPUCores: s.polls}
			if status := s.signed(d, "/runner/v1/poll", api.PollRequest{Inventory: inv}, &resp); status != http.StatusOK {
				s.t.Fatalf("poll = %d: %s", status, s.lastBody)
			}
			if resp.Job != nil {
				got, job = d, resp.Job
				return true
			}
		}
		return false
	})
	return got, *job
}

// finish ends a run as the device, without a runner, and returns the status.
func (s *stack) finish(d device, job api.Job, req api.FinishRequest) int {
	s.t.Helper()
	return s.signed(d, "/runner/v1/runs/"+job.RunID+"/finish", req, nil)
}

// throwawayKey makes an SSH key for the test and returns the path of the private key and the
// public key line.
func (s *stack) throwawayKey(name string) (path, pub string) {
	s.t.Helper()
	path = filepath.Join(s.root, name)
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "", "-f", path).CombinedOutput(); err != nil {
		s.t.Fatalf("ssh-keygen: %v: %s", err, out)
	}
	raw, err := os.ReadFile(path + ".pub")
	if err != nil {
		s.t.Fatal(err)
	}
	return path, strings.TrimSpace(string(raw))
}

// pushCommits pushes a branch of the target with the commits a session leaves behind, made by
// the identity of the owner with a sign-off. It signs them with the private key at keyPath, or
// leaves them unsigned when keyPath is empty. It returns the new head.
func (s *stack) pushCommits(branch, keyPath string) string {
	s.t.Helper()
	dir := filepath.Join(s.root, "clone-"+strings.ReplaceAll(branch, "/", "-"))
	owner := []string{"GIT_AUTHOR_NAME=" + identity.Name, "GIT_AUTHOR_EMAIL=" + identity.Email,
		"GIT_COMMITTER_NAME=" + identity.Name, "GIT_COMMITTER_EMAIL=" + identity.Email}
	run := func(args ...string) string {
		s.t.Helper()
		out, err := runGitWith(dir, owner, args...)
		if err != nil {
			s.t.Fatal(err)
		}
		return out
	}
	if out, err := runGit(s.root, "clone", "--quiet", s.gh.bare, dir); err != nil {
		s.t.Fatalf("%v: %s", err, out)
	}
	run("switch", "--quiet", "-c", branch)
	var sign []string
	if keyPath != "" {
		sign = append(sign, "-c", "gpg.format=ssh", "-c", "user.signingkey="+keyPath, "-c", "commit.gpgsign=true")
	}
	commit := func(file, content, subject string) {
		s.t.Helper()
		if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o644); err != nil {
			s.t.Fatal(err)
		}
		run("add", "-A")
		run(append(sign, "commit", "--quiet", "-m", subject+"\n\nSigned-off-by: "+identity.Name+" <"+identity.Email+">")...)
	}
	commit("internal/foo/foo.go", "package foo\n\nfunc Add(a, b int) int { return a + b }\n\n// Sum adds two numbers.\nfunc Sum(a, b int) int { return Add(a, b) }\n", "feat: add a named sum")
	commit("internal/foo/foo_test.go", "package foo\n\nimport \"testing\"\n\nfunc TestSum(t *testing.T) {\n\tif Sum(1, 2) != 3 {\n\t\tt.Fatal(\"sum\")\n\t}\n}\n", "test: cover the sum")
	run("push", "--quiet", "origin", branch)
	return run("rev-parse", "HEAD")
}

// newSlice creates a work item that is a finished plan on internal/foo and starts at implement.
func (s *stack) newSlice(repoID, title string) api.WorkItem {
	return s.newSliceAt(repoID, title, "Add the function Sum to internal/foo and test it.", "internal/foo")
}

// newSliceAt is newSlice with a body and a planned path of its own.
func (s *stack) newSliceAt(repoID, title, body, path string) api.WorkItem {
	s.t.Helper()
	var item api.WorkItem
	s.must(http.StatusOK, http.MethodPost, "/api/v1/work-items", api.NewWorkItem{RepositoryID: repoID, Title: title, Body: body,
		ReadySlice: true, CommitType: "feat", PlannedPaths: []string{path}}, &item)
	return item
}

const cfgBase = "/api/v1/knowledge/config"

// configFiles is the smallest valid configuration repository, plus the extra files.
func configFiles(extra map[string]string) map[string]string {
	files := map[string]string{
		"argus.yaml":             "version: 1\n",
		"AGENTS.md":              "# Rules\n\nWrite tests.\n",
		"skills/review/SKILL.md": "---\nname: review\ndescription: How to review a change\nmetadata:\n  argus-tags: review\n---\n\nRead the diff first.\n",
	}
	for k, v := range extra {
		files[k] = v
	}
	return files
}

// activateConfig names the configuration repository, reads the commit and activates its state.
// The runner downloads and verifies the bundle of the state with every job.
func (s *stack) activateConfig(commit string, files map[string]string) {
	s.t.Helper()
	s.gh.setConfig(commit, files)
	var ov api.ConfigOverview
	s.must(http.StatusOK, http.MethodPut, cfgBase+"/repository", api.ConfigRepositoryUpdate{Repository: configRepo}, &ov)
	// The check of the owner does not run while the periodic check of the loop runs, which the
	// loop starts for a new repository. The overview then says Syncing and holds no state yet.
	// Ask again until the state of the commit shows, within the deadline.
	s.activateState(commit)
}

// activateState waits until the check of the configuration repository shows the state of a
// commit as a candidate and activates it.
func (s *stack) activateState(commit string) {
	s.t.Helper()
	var ov api.ConfigOverview
	var state *api.ConfigState
	s.waitFor("the configuration state of "+commit, func() bool {
		s.must(http.StatusOK, http.MethodPost, cfgBase+"/check", nil, &ov)
		for _, c := range ov.Candidates {
			if c.CommitSHA == commit {
				state = &c
			}
		}
		return state != nil
	})
	if !state.Valid {
		s.t.Fatalf("the configuration state of %s is invalid: %+v", commit, state.Problems)
	}
	s.activateConfirmed(state.ID)
}

// activateConfirmed activates a state as an owner does after he read the diff and ticked every
// box: it sends the tokens of the diff. A state that changes a review step or the pipelines is
// refused first when no token comes with the request.
func (s *stack) activateConfirmed(stateID string) {
	s.t.Helper()
	var d api.ConfigDiff
	s.must(http.StatusOK, http.MethodGet, cfgBase+"/states/"+stateID+"/diff", nil, &d)
	if len(d.Gates) > 0 {
		s.must(http.StatusConflict, http.MethodPost, cfgBase+"/states/"+stateID+"/activate", api.ConfigConfirm{ConfirmLoosening: d.LooseningToken}, nil)
	}
	s.must(http.StatusOK, http.MethodPost, cfgBase+"/states/"+stateID+"/activate",
		api.ConfigConfirm{ConfirmLoosening: d.LooseningToken, ConfirmGates: d.GateTokens}, nil)
}

// useConfigRepository makes acme/config a real repository of the fake with these files,
// registers it as a repository of the workspace, names it as the configuration repository and
// activates its first state. Work items of that repository run through a runner like any other.
// It returns the repository.
func (s *stack) useConfigRepository(files map[string]string) api.Repository {
	s.t.Helper()
	commit := s.gh.addConfig(files)
	var repo api.Repository
	s.must(http.StatusOK, http.MethodPost, "/api/v1/repositories", api.NewRepository{Name: configRepo}, &repo)
	var ov api.ConfigOverview
	s.must(http.StatusOK, http.MethodPut, cfgBase+"/repository", api.ConfigRepositoryUpdate{Repository: configRepo}, &ov)
	s.activateState(commit)
	return repo
}

// stateCandidates asks the check of the configuration repository and returns the states it
// found that are not active.
func (s *stack) stateOf(commit string) (api.ConfigState, bool) {
	s.t.Helper()
	var ov api.ConfigOverview
	s.must(http.StatusOK, http.MethodPost, cfgBase+"/check", nil, &ov)
	for _, c := range ov.Candidates {
		if c.CommitSHA == commit {
			return c, true
		}
	}
	return api.ConfigState{}, false
}

// signingKeyOf is the public key the runner of the device signs with.
func signingKeyOf(d device) (string, error) { return runner.SigningKey(d.dir) }

// awaitLearnings waits until the learnings step of the item has ended and returns its state.
func (s *stack) awaitLearnings(id string) api.LearningInfo {
	s.t.Helper()
	var info api.LearningInfo
	s.waitFor("the learnings step of "+id, func() bool {
		l := s.detail(id).Learning
		if l == nil {
			return false
		}
		info = *l
		return l.State != api.LearningPending && l.State != api.LearningRunning
	})
	return info
}

// awaitDone waits for the phase done of an item.
func (s *stack) awaitDone(id string) api.WorkItemDetail {
	s.t.Helper()
	var d api.WorkItemDetail
	s.waitFor("work item "+id+" to be done", func() bool {
		d = s.detail(id)
		return d.Phase == "done"
	})
	return d
}
