package server

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/auth"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/ghoauth"
	"github.com/ostendorf-cloud/argus/internal/github"
	"github.com/ostendorf-cloud/argus/internal/secretbox"
	"github.com/ostendorf-cloud/argus/internal/store"
	"github.com/ostendorf-cloud/argus/internal/webpush"
)

const (
	envURL = "ARGUS_TEST_DATABASE_URL"
	// testSchema keeps these tests apart from the store tests, which drop the schema public
	// in the same database at the same time.
	testSchema = "argus_server_test"
	ownerToken = "owner-token-of-at-least-32-characters"
)

// greenDiff passes every pre-check for a plan on internal/foo. redDiff changes code without a test.
const (
	redDiff = `diff --git a/internal/foo/foo.go b/internal/foo/foo.go
index 1111111..2222222 100644
--- a/internal/foo/foo.go
+++ b/internal/foo/foo.go
@@ -1,5 +1,6 @@
 package foo

 func Add(a, b int) int {
-	return a + b
+	sum := a + b
+	return sum
 }
`
	greenDiff = redDiff + `diff --git a/internal/foo/foo_test.go b/internal/foo/foo_test.go
index 3333333..4444444 100644
--- a/internal/foo/foo_test.go
+++ b/internal/foo/foo_test.go
@@ -3,3 +3,6 @@ import "testing"
 func TestAdd(t *testing.T) {
 	_ = Add(1, 2)
 }
+
+func TestAddNegative(t *testing.T) {
+}
`
)

// ---- fakes --------------------------------------------------------------------------

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// fakeGitHub is GitHub in memory. Tests set the fields directly between calls.
type fakeGitHub struct {
	mu    sync.Mutex
	prs   map[int]*github.PR
	heads map[string]string          // branch -> head commit
	ci    map[string]github.CIResult // commit -> result, missing means no check at all
	diff  string

	// commits are the commits of every pull request. Nil means one good commit on the head.
	commits []github.Commit

	// tokenWait runs at the start of every mint of a git token, outside the lock of the fake.
	tokenWait func()

	// prErr fails every read of a pull request.
	tokenErr, prErr, ciErr, diffErr, commitsErr, readyErr, rerunErr, mergeErr error
	reruns                                                                    []string
	// titles holds the title each pull request was opened with, squash the title and the
	// message of the last merge.
	titles map[int]string
	bodies map[int]string
	squash [2]string

	// closeErr and branchErr fail ClosePR and DeleteBranch. comments holds what each pull
	// request was commented with, deleted the branches that were deleted, in order.
	closeErr, branchErr, existsErr error
	comments                       map[int][]string
	deleted                        []string

	// reachable is what ListRepositories answers, listErr makes it fail, listCalls counts the calls.
	reachable github.RepoList
	listErr   error
	listCalls int

	// configs are the configuration repositories, see configfake_test.go.
	configs map[string]*fakeConfigRepo

	// repoTrees are the trees of target repositories, see repoknowledge_test.go.
	repoTrees map[string]*fakeRepoTree

	// hooks are the webhooks CreateHook made, hookErr fails it, deleted are the ids DeleteHook
	// got, deleteHookErr fails it. getPRCalls counts the reads of a pull request.
	// compareStatus is what CompareStatus answers, compareCalls lists "repo base...head" of
	// every compare call, compareErr fails them, headSpecs holds the head a pull request was
	// opened with.
	compareStatus string
	compareCalls  []string
	compareErr    error
	// mergedFrom holds "headRepo:branch" of the pull requests that were merged, mergedCalls the
	// calls of HasMergedPR.
	mergedFrom map[string]bool
	// duringCompare runs inside a compare call, under the lock of the fake.
	duringCompare func()
	mergedCalls   []string
	headErr       error
	headSpecs     map[int]string
	hooks         []fakeHook
	hookErr       error
	deletedHooks  []int64
	deleteHookErr error
	// deleteHookDeadline is true when the last DeleteHook got a context with a deadline.
	deleteHookDeadline bool
	getPRCalls         int

	// issues are the issues of each repository, see intake_test.go. issueErr fails the reads,
	// issueCalls counts the calls of ListIssues.
	issues     map[string][]github.Issue
	issueErr   error
	issueCalls int
}

// fakeHook is a webhook the fake made.
type fakeHook struct {
	id        int64
	repo, url string
	secret    string
}

func (f *fakeGitHub) CreateHook(_ context.Context, repo, hookURL, secret string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.hookErr != nil {
		return 0, f.hookErr
	}
	id := int64(100 + len(f.hooks))
	f.hooks = append(f.hooks, fakeHook{id: id, repo: repo, url: hookURL, secret: secret})
	return id, nil
}

func (f *fakeGitHub) DeleteHook(ctx context.Context, _ string, hookID int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, f.deleteHookDeadline = ctx.Deadline()
	if f.deleteHookErr != nil {
		return f.deleteHookErr
	}
	f.deletedHooks = append(f.deletedHooks, hookID)
	return nil
}

// ListIssues answers like GitHub: the open issues with the label that changed at or after since,
// the oldest change first, at most limit of them.
func (f *fakeGitHub) ListIssues(_ context.Context, repo, label string, since time.Time, page, perPage int) ([]github.Issue, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.issueCalls++
	if f.issueErr != nil {
		return nil, f.issueErr
	}
	var out []github.Issue
	for _, i := range f.issues[repo] {
		if i.State == "open" && i.UpdatedAt.Compare(since) >= 0 && slices.Contains(i.Labels, label) {
			out = append(out, i)
		}
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].UpdatedAt.Before(out[b].UpdatedAt) })
	from := min((page-1)*perPage, len(out))
	return out[from:min(from+perPage, len(out))], nil
}

func (f *fakeGitHub) GetIssue(_ context.Context, repo string, number int) (github.Issue, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.issueErr != nil {
		return github.Issue{}, f.issueErr
	}
	for _, i := range f.issues[repo] {
		if i.Number == number {
			return i, nil
		}
	}
	return github.Issue{}, github.ErrNotFound
}

func (f *fakeGitHub) ListRepositories(context.Context) (github.RepoList, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listCalls++
	return f.reachable, f.listErr
}

// testIdentity is the configured owner of every commit in the tests.
var testIdentity = api.GitIdentity{Name: "Ada Owner", Email: "ada@example.com"}

// goodCommit is a commit that keeps every rule of the owner.
func goodCommit(sha string) github.Commit {
	return github.Commit{SHA: sha, Message: "feat: named sum\n\nSigned-off-by: Ada Owner <ada@example.com>",
		AuthorName: "Ada Owner", AuthorEmail: "ada@example.com", CommitterName: "Ada Owner", CommitterEmail: "ada@example.com",
		Verified: true, Reason: "valid"}
}

func (f *fakeGitHub) Commits(_ context.Context, _ string, number int) ([]github.Commit, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.commitsErr != nil {
		return nil, f.commitsErr
	}
	if f.commits != nil {
		return f.commits, nil
	}
	return []github.Commit{goodCommit(f.prs[number].HeadSHA)}, nil
}

func newFakeGitHub() *fakeGitHub {
	return &fakeGitHub{prs: map[int]*github.PR{}, heads: map[string]string{}, ci: map[string]github.CIResult{}, diff: greenDiff,
		titles: map[int]string{}, bodies: map[int]string{}, comments: map[int][]string{}}
}

func (f *fakeGitHub) ClosePR(_ context.Context, _ string, number int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closeErr != nil {
		return f.closeErr
	}
	pr, ok := f.prs[number]
	if !ok {
		return github.ErrNotFound
	}
	pr.State = "closed"
	return nil
}

func (f *fakeGitHub) CommentPR(_ context.Context, _ string, number int, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.comments[number] = append(f.comments[number], body)
	return nil
}

func (f *fakeGitHub) BranchExists(_ context.Context, _, branch string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.existsErr != nil {
		return false, f.existsErr
	}
	_, ok := f.heads[branch]
	return ok, nil
}

func (f *fakeGitHub) DeleteBranch(_ context.Context, _, branch string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.branchErr != nil {
		return f.branchErr
	}
	f.deleted = append(f.deleted, branch)
	delete(f.heads, branch)
	return nil
}

// pushed records what the runner pushed after a session.
func (f *fakeGitHub) pushed(branch, sha string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.heads[branch] = sha
	for _, pr := range f.prs {
		if pr.Head == branch {
			pr.HeadSHA = sha
		}
	}
}

func (f *fakeGitHub) setCI(sha string, r github.CIResult) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ci[sha] = r
}

func (f *fakeGitHub) pr(number int) github.PR {
	f.mu.Lock()
	defer f.mu.Unlock()
	return *f.prs[number]
}

// RepoToken hands out "git-token-write" or "git-token-read".
func (f *fakeGitHub) RepoToken(_ context.Context, _ string, write bool) (github.Token, error) {
	f.mu.Lock()
	wait := f.tokenWait
	f.mu.Unlock()
	// A test makes the token slow here. The fake is not locked meanwhile.
	if wait != nil {
		wait()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	value := "git-token-read"
	if write {
		value = "git-token-write"
	}
	return github.Token{Value: value, ExpiresAt: time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)}, f.tokenErr
}

// set changes the fake under its lock.
func (f *fakeGitHub) set(change func(f *fakeGitHub)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(f)
}

func (f *fakeGitHub) FindPR(_ context.Context, _, branch string) (github.PR, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.prErr != nil {
		return github.PR{}, false, f.prErr
	}
	for _, pr := range f.prs {
		if pr.Head == branch && pr.State == "open" {
			return *pr, true, nil
		}
	}
	return github.PR{}, false, nil
}

func (f *fakeGitHub) FindForkPR(_ context.Context, _, fork, branch string) (github.PR, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.prErr != nil {
		return github.PR{}, false, f.prErr
	}
	owner, _, _ := strings.Cut(fork, "/")
	for n, pr := range f.prs {
		if pr.Head == branch && pr.State == "open" && f.headSpecs[n] == owner+":"+branch {
			return *pr, true, nil
		}
	}
	return github.PR{}, false, nil
}

func (f *fakeGitHub) compare(repo, base, head string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.compareCalls = append(f.compareCalls, repo+" "+base+"..."+head)
	if f.duringCompare != nil {
		f.duringCompare()
	}
	return f.compareErr
}

func (f *fakeGitHub) CompareDiff(_ context.Context, repo, base, head string) (string, error) {
	if err := f.compare(repo, base, head); err != nil {
		return "", err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.diff, f.diffErr
}

func (f *fakeGitHub) CompareCommits(_ context.Context, repo, base, head string) ([]github.Commit, error) {
	if err := f.compare(repo, base, head); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.commitsErr != nil {
		return nil, f.commitsErr
	}
	if f.commits != nil {
		return f.commits, nil
	}
	_, branch, _ := strings.Cut(head, ":")
	if branch == "" {
		branch = head
	}
	return []github.Commit{goodCommit(f.heads[branch])}, nil
}

func (f *fakeGitHub) HasMergedPR(_ context.Context, repo, headRepo, branch string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mergedCalls = append(f.mergedCalls, repo+" "+headRepo+":"+branch)
	if f.compareErr != nil {
		return false, f.compareErr
	}
	return f.mergedFrom[headRepo+":"+branch], nil
}

func (f *fakeGitHub) CompareStatus(_ context.Context, repo, base, head string) (string, error) {
	if err := f.compare(repo, base, head); err != nil {
		return "", err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.compareStatus, nil
}

func (f *fakeGitHub) CreateDraftPR(_ context.Context, repo, head, base, title, body string) (github.PR, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	spec, headRepo := head, repo
	if owner, b, ok := strings.Cut(head, ":"); ok {
		// A pull request from a fork: the fork has the name of the repository under its owner.
		head, headRepo = b, owner+"/"+repo[strings.Index(repo, "/")+1:]
	}
	pr := &github.PR{Number: len(f.prs) + 1, Title: title, Head: head, HeadRepo: headRepo, Base: base, HeadSHA: f.heads[head], Draft: true, State: "open"}
	if f.headSpecs == nil {
		f.headSpecs = map[int]string{}
	}
	f.headSpecs[pr.Number] = spec
	f.prs[pr.Number] = pr
	f.titles[pr.Number] = title
	f.bodies[pr.Number] = body
	return *pr, nil
}

func (f *fakeGitHub) GetPR(_ context.Context, _ string, number int) (github.PR, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.getPRCalls++
	if f.prErr != nil {
		return github.PR{}, f.prErr
	}
	pr, ok := f.prs[number]
	if !ok {
		return github.PR{}, github.ErrNotFound
	}
	return *pr, nil
}

func (f *fakeGitHub) Diff(context.Context, string, int) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.diff, f.diffErr
}

func (f *fakeGitHub) CI(_ context.Context, _, sha string) (github.CIResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ciErr != nil {
		return github.CIResult{}, f.ciErr
	}
	if r, ok := f.ci[sha]; ok {
		return r, nil
	}
	return github.CIResult{State: github.CINone}, nil
}

func (f *fakeGitHub) RerunFailed(_ context.Context, _, sha string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.rerunErr != nil {
		return f.rerunErr
	}
	f.reruns = append(f.reruns, sha)
	return nil
}

func (f *fakeGitHub) MarkReady(_ context.Context, _ string, number int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.readyErr != nil {
		return f.readyErr
	}
	f.prs[number].Draft = false
	return nil
}

func (f *fakeGitHub) Merge(_ context.Context, _ string, number int, sha, title, message string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.squash = [2]string{title, message}
	if f.mergeErr != nil {
		return f.mergeErr
	}
	pr := f.prs[number]
	if pr.HeadSHA != sha || pr.Draft {
		return fmt.Errorf("%w: head moved or draft", github.ErrMergeBlocked)
	}
	pr.Merged, pr.State = true, "closed"
	return nil
}

// fakePush records the messages per endpoint. An endpoint in gone answers webpush.ErrGone.
type fakePush struct {
	mu   sync.Mutex
	sent map[string][]api.PushMessage
	gone map[string]bool
}

func (p *fakePush) Send(_ context.Context, sub webpush.Subscription, payload []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.gone[sub.Endpoint] {
		return webpush.ErrGone
	}
	var m api.PushMessage
	if err := json.Unmarshal(payload, &m); err != nil {
		return err
	}
	p.sent[sub.Endpoint] = append(p.sent[sub.Endpoint], m)
	return nil
}

// ---- environment --------------------------------------------------------------------

// syncBuffer is a log sink that the server goroutines and the test may use at the same time.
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

type env struct {
	// logs is what the server logged.
	logs  syncBuffer
	t     *testing.T
	db    *store.DB
	store *store.Store
	pool  *pgxpool.Pool
	srv   *Server
	url   string
	gh    *fakeGitHub
	push  *fakePush
	clock *fakeClock
	// owner is logged in, anon is not.
	owner *http.Client
	anon  *http.Client

	// inspectErr and inspectInfo set what the fake token check answers. inspected lists the
	// tokens it was asked about.
	inspectMu   sync.Mutex
	inspectErr  error
	inspectInfo github.TokenInfo
	inspected   []string

	// freshenFn plays the refresh of an OAuth token. accountEmails and accountEmailsErr are the
	// answer of GET /user/emails, emailTokens the tokens it was asked with.
	freshenFn        func(ctx context.Context, workspaceID string) error
	accountEmails    []ghoauth.Email
	accountEmailsErr error
	emailTokens      []string
	// accountKeys and accountKeysErr are the answer of GET /user/ssh_signing_keys, keyAdded the
	// keys a test registered with the title they got, addKeyErr what POST answers.
	accountKeys    []ghoauth.SigningKey
	accountKeysErr error
	keyAdded       []keyAddition
	addKeyErr      error
	// freshens counts the calls of the refresh hook, allowlistChecks those of the allowlist hook.
	freshens        int
	allowlistChecks int
	checkErr        error
}

// freshenCount returns how often the refresh hook ran.
func (e *env) freshenCount() int {
	e.inspectMu.Lock()
	defer e.inspectMu.Unlock()
	return e.freshens
}

// keyAddition is one call of POST /user/ssh_signing_keys the fake saw.
type keyAddition struct{ Title, Key string }

// device is an enrolled fake runner.
type device struct {
	id  string
	key ed25519.PrivateKey
}

// newEnv starts a server on a fresh schema with fake GitHub, fake push and a fake
// clock that starts at the real time, because leases run on the database clock.
func newEnv(t *testing.T) *env { return newEnvWith(t, nil) }

// newEnvWith is newEnv with a change to the configuration of the server.
func newEnvWith(t *testing.T, tweak func(*Config)) *env {
	t.Helper()
	url := os.Getenv(envURL)
	if url == "" {
		if os.Getenv("CI") != "" {
			t.Fatalf("%s is not set in CI, the server tests must run", envURL)
		}
		t.Skipf("%s is not set, skipping the server tests", envURL)
	}
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(cfg.ConnConfig.Database, "_test") {
		t.Fatalf("%s names database %q, the tests need a name ending in _test", envURL, cfg.ConnConfig.Database)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = testSchema
	ctx := context.Background()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, `DROP SCHEMA IF EXISTS `+testSchema+` CASCADE; CREATE SCHEMA `+testSchema); err != nil {
		t.Fatal(err)
	}
	dbh := store.NewDB(pool)
	box, err := secretbox.New(bytes.Repeat([]byte{3}, 32))
	if err != nil {
		t.Fatal(err)
	}
	dbh.SetVault(box)
	dbh.StepSeed = map[core.StepType]core.StepSetting{
		core.StepPlan:      {Model: "model-plan", Effort: "max"},
		core.StepImplement: {Model: "model-implement", Effort: "low"},
		core.StepRework:    {Model: "model-rework", Effort: "xhigh"},
		core.StepReview:    {Model: "model-review", Effort: "high"},
	}
	if err := dbh.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	login, err := auth.New(auth.Config{OwnerToken: ownerToken, CookieKey: bytes.Repeat([]byte{7}, 32)}, dbh, nil)
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, db: dbh, pool: pool, gh: newFakeGitHub(), clock: &fakeClock{t: time.Now()},
		push: &fakePush{sent: map[string][]api.PushMessage{}, gone: map[string]bool{}}}
	cfgSrv := Config{
		PublicURL: "https://argus.example/",
		Tick:      time.Hour, Lease: 90 * time.Second, MaxWallTime: 45 * time.Minute, CIGrace: 10 * time.Minute,
		PushPublicKey: "vapid-public", Version: "1.2.3",
	}
	if tweak != nil {
		tweak(&cfgSrv)
	}
	e.srv = New(cfgSrv, Deps{DB: dbh, Push: e.push, Auth: login, Now: e.clock.Now,
		// The fake stands in for GitHub in every workspace. The profile gives the identity, as
		// in production.
		GitHubFor:    func(context.Context, string) (GitHub, error) { return e.gh, nil },
		InspectToken: func(_ context.Context, token string) (github.TokenInfo, error) { return e.inspect(token) },
		// The fakes of Sign in with GitHub. A test sets freshenFn and accountEmails.
		Freshen: func(ctx context.Context, id string) error {
			e.inspectMu.Lock()
			fn := e.freshenFn
			e.freshens++
			e.inspectMu.Unlock()
			if fn != nil {
				return fn(ctx, id)
			}
			return nil
		},
		CheckAllowlist: func(context.Context) error {
			e.inspectMu.Lock()
			defer e.inspectMu.Unlock()
			e.allowlistChecks++
			return e.checkErr
		},
		AccountEmails: func(_ context.Context, token string) ([]ghoauth.Email, error) {
			e.inspectMu.Lock()
			defer e.inspectMu.Unlock()
			e.emailTokens = append(e.emailTokens, token)
			return e.accountEmails, e.accountEmailsErr
		},
		AccountSigningKeys: func(_ context.Context, _ string) ([]ghoauth.SigningKey, error) {
			e.inspectMu.Lock()
			defer e.inspectMu.Unlock()
			return append([]ghoauth.SigningKey(nil), e.accountKeys...), e.accountKeysErr
		},
		AddSigningKey: func(_ context.Context, _, title, key string) error {
			e.inspectMu.Lock()
			defer e.inspectMu.Unlock()
			if e.addKeyErr != nil {
				return e.addKeyErr
			}
			e.keyAdded = append(e.keyAdded, keyAddition{Title: title, Key: key})
			e.accountKeys = append(e.accountKeys, ghoauth.SigningKey{ID: int64(len(e.accountKeys) + 1), Key: key, Title: title})
			return nil
		},
		Log: slog.New(slog.NewTextHandler(&e.logs, nil))})
	ts := httptest.NewServer(e.srv.Handler())
	// The pool closes after the server and its background deliveries are done.
	t.Cleanup(func() {
		ts.Close()
		e.srv.Wait()
	})
	e.url = ts.URL

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	e.owner = &http.Client{Jar: jar}
	e.anon = &http.Client{}
	if status := e.call(e.owner, http.MethodPost, "/auth/token", api.TokenLogin{Token: ownerToken}, nil, nil); status != http.StatusNoContent {
		t.Fatalf("token login = %d", status)
	}
	// The owner has an own workspace. The setup is complete: the identity and a token.
	list, err := dbh.Workspaces(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("workspaces after the login = %+v, %v", list, err)
	}
	e.store = dbh.Workspace(list[0].ID)
	if err := e.store.SetProfile(ctx, testIdentity.Name, testIdentity.Email); err != nil {
		t.Fatal(err)
	}
	if err := e.store.SaveToken(ctx, "ghp_fake_owner_token", store.TokenRecord{Kind: "classic", GitHubLogin: "octocat", GitHubID: 1, Scopes: []string{"repo"}}); err != nil {
		t.Fatal(err)
	}
	return e
}

// inspect is the fake of the token check at GitHub. It records the tokens it saw.
func (e *env) inspect(token string) (github.TokenInfo, error) {
	e.inspectMu.Lock()
	defer e.inspectMu.Unlock()
	e.inspected = append(e.inspected, token)
	if e.inspectErr != nil {
		return github.TokenInfo{}, e.inspectErr
	}
	if e.inspectInfo.Login != "" {
		return e.inspectInfo, nil
	}
	return github.TokenInfo{Login: "octocat", ID: 1, Kind: github.KindOfToken(token), Repositories: 4}, nil
}

// call sends one request and decodes a 2xx JSON answer into out. It returns the status.
func (e *env) call(c *http.Client, method, path string, body, out any, edit func(*http.Request, []byte)) int {
	e.t.Helper()
	var raw []byte
	if body != nil {
		var err error
		if raw, err = json.Marshal(body); err != nil {
			e.t.Fatal(err)
		}
	}
	req, err := http.NewRequest(method, e.url+path, bytes.NewReader(raw))
	if err != nil {
		e.t.Fatal(err)
	}
	if edit != nil {
		edit(req, raw)
	}
	resp, err := c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatal(err)
	}
	if out != nil && resp.StatusCode < 300 {
		if err := json.Unmarshal(data, out); err != nil {
			e.t.Fatalf("%s %s: answer %q is not JSON: %v", method, path, data, err)
		}
	}
	if resp.StatusCode >= 400 && (strings.HasPrefix(path, "/api/") || strings.HasPrefix(path, "/runner/")) {
		// The text is always there. An error the web app translates adds a "msg" object.
		var problem struct {
			Error string          `json:"error"`
			Msg   *map[string]any `json:"msg"`
		}
		if err := json.Unmarshal(data, &problem); err != nil || problem.Error == "" ||
			(problem.Msg != nil && (*problem.Msg)["key"] == nil) {
			e.t.Fatalf("%s %s: error %d has the body %q, want {\"error\": ...} with an optional msg", method, path, resp.StatusCode, data)
		}
	}
	return resp.StatusCode
}

// api calls the owner API as the logged in owner, with the CSRF header.
func (e *env) api(method, path string, body, out any) int {
	e.t.Helper()
	return e.call(e.owner, method, path, body, out, func(r *http.Request, _ []byte) { r.Header.Set("X-Argus-CSRF", "1") })
}

// must is api with a required status.
func (e *env) must(want int, method, path string, body, out any) {
	e.t.Helper()
	if got := e.api(method, path, body, out); got != want {
		e.t.Fatalf("%s %s = %d, want %d", method, path, got, want)
	}
}

// runner calls the runner protocol signed by the device. The clock moves one second
// first, as a signature is only good once and its time has a resolution of a second.
func (e *env) runner(d device, path string, body, out any) int {
	e.t.Helper()
	e.clock.Add(time.Second)
	return e.call(e.anon, http.MethodPost, path, body, out, func(r *http.Request, raw []byte) {
		api.Sign(r, d.id, d.key, raw, e.clock.Now())
	})
}

// enrol registers a device with a fresh enrolment token.
func (e *env) enrol(name string) device {
	e.t.Helper()
	var token api.EnrolmentToken
	e.must(http.StatusOK, http.MethodPost, "/api/v1/enrolment-tokens", nil, &token)
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		e.t.Fatal(err)
	}
	var resp api.EnrolResponse
	if status := e.call(e.anon, http.MethodPost, "/runner/v1/enrol",
		api.EnrolRequest{Token: token.Token, Name: name, PublicKey: pub, Inventory: api.Inventory{Protocol: api.ProtocolVersion, OS: "darwin"}}, &resp, nil); status != http.StatusOK {
		e.t.Fatalf("enrol = %d", status)
	}
	return device{id: resp.DeviceID, key: key}
}

// repo creates the repository acme/app on first use and returns it.
func (e *env) repo() api.Repository {
	e.t.Helper()
	var repos []api.Repository
	e.must(http.StatusOK, http.MethodGet, "/api/v1/repositories", nil, &repos)
	if len(repos) == 0 {
		repos = make([]api.Repository, 1)
		// A repository of GitHub has a tree, an empty one at the least.
		e.gh.repoTree("acme/app")
		e.must(http.StatusOK, http.MethodPost, "/api/v1/repositories", api.NewRepository{Name: "acme/app"}, &repos[0])
	}
	return repos[0]
}

// newItem creates the repository acme/app on first use and a ready slice planned on
// internal/foo. It skips the plan step.
func (e *env) newItem(title string) api.WorkItem {
	e.t.Helper()
	var item api.WorkItem
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items", api.NewWorkItem{RepositoryID: e.repo().ID, Title: title,
		Body: "Make Add return a named sum.", ReadySlice: true, CommitType: "feat", PlannedPaths: []string{"internal/foo"}}, &item)
	return item
}

// newIdea creates a work item that starts with the plan step.
func (e *env) newIdea(title, idea string) api.WorkItem {
	e.t.Helper()
	var item api.WorkItem
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items", api.NewWorkItem{RepositoryID: e.repo().ID, Title: title,
		Body: idea}, &item)
	return item
}

// job polls and fails the test when no job comes back.
func (e *env) job(d device) api.Job {
	e.t.Helper()
	var resp api.PollResponse
	if status := e.runner(d, "/runner/v1/poll", api.PollRequest{Inventory: api.Inventory{Protocol: api.ProtocolVersion, OS: "darwin", CPUCores: 8}}, &resp); status != http.StatusOK {
		e.t.Fatalf("poll = %d", status)
	}
	if resp.Job == nil {
		e.t.Fatal("poll returned no job")
	}
	return *resp.Job
}

// currentPoll is a poll of a runner that speaks the protocol of this build.
var currentPoll = api.PollRequest{Inventory: api.Inventory{Protocol: api.ProtocolVersion}}

// noJob polls and fails the test when a job comes back.
func (e *env) noJob(d device) {
	e.t.Helper()
	var resp api.PollResponse
	if status := e.runner(d, "/runner/v1/poll", currentPoll, &resp); status != http.StatusOK {
		e.t.Fatalf("poll = %d", status)
	}
	// A decision that made work due shortens the wait for a while, see handoff.go.
	if resp.Job != nil || (resp.WaitSeconds != pollWaitSeconds && resp.WaitSeconds != hotPollWaitSeconds) {
		e.t.Fatalf("poll = %+v, want no job and a wait", resp)
	}
}

// finish ends the run of a job and requires 204.
func (e *env) finish(d device, j api.Job, req api.FinishRequest) {
	e.t.Helper()
	if status := e.runner(d, "/runner/v1/runs/"+j.RunID+"/finish", req, nil); status != http.StatusNoContent {
		e.t.Fatalf("finish = %d", status)
	}
}

// implemented plays a session that pushed sha to the branch of the job.
func (e *env) implemented(d device, j api.Job, sha string) {
	e.t.Helper()
	e.gh.pushed(j.Branch, sha)
	e.finish(d, j, api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: sha, SessionID: "sess-" + sha,
		// The runner reports a push that created the branch.
		BranchCreated: j.CreateBranch,
		Usage:         api.Usage{InputTokens: 100, OutputTokens: 50, EstimatedCostUSD: 0.5, WallSeconds: 60, CostKind: api.CostReported},
		ContextTokens: 40000, Result: api.RunResult{Summary: "done"}})
}

func (e *env) detail(id string) api.WorkItemDetail {
	e.t.Helper()
	var d api.WorkItemDetail
	e.must(http.StatusOK, http.MethodGet, "/api/v1/work-items/"+id, nil, &d)
	return d
}

// state requires the phase and the next step of a work item and returns its detail.
func (e *env) state(id, phase, next string) api.WorkItemDetail {
	e.t.Helper()
	d := e.detail(id)
	if d.Phase != phase || d.NextStep != next {
		e.t.Fatalf("work item is %s/%s, want %s/%s (card reason %q, audit %+v)", d.Phase, d.NextStep, phase, next, d.CardReason, d.Audit)
	}
	return d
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

func (e *env) tick() { e.srv.Tick(context.Background()) }

// ticks runs n passes of the loop. A green CI result counts on its second pass.
func (e *env) ticks(n int) {
	for range n {
		e.tick()
	}
}

// toReview drives a new item to a review job on commit sha: implement, green CI, pre-checks.
func (e *env) toReview(d device, title, sha string) (api.WorkItem, api.Job) {
	e.t.Helper()
	item := e.newItem(title)
	e.implemented(d, e.job(d), sha)
	e.gh.setCI(sha, github.CIResult{State: github.CIGreen})
	e.ticks(2)
	e.state(item.ID, "ready", "review")
	return item, e.job(d)
}

var errBoom = errors.New("boom")
