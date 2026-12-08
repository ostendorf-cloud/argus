package ghoauth

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ostendorf-cloud/argus/internal/secretbox"
	"github.com/ostendorf-cloud/argus/internal/store"
)

const envURL = "ARGUS_TEST_DATABASE_URL"

// newTestDB connects to the disposable test database, wipes it, migrates and gives the vault a
// fake key. The tests need PostgreSQL like those of package store.
func newTestDB(t *testing.T) *store.DB {
	t.Helper()
	url := os.Getenv(envURL)
	if url == "" {
		if os.Getenv("CI") != "" {
			t.Fatalf("%s is not set in CI, the PostgreSQL tests must run", envURL)
		}
		t.Skipf("%s is not set, skipping the PostgreSQL tests", envURL)
	}
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(cfg.ConnConfig.Database, "_test") {
		t.Fatalf("%s names database %q, the tests drop the schema and need a name ending in _test", envURL, cfg.ConnConfig.Database)
	}
	ctx := context.Background()
	// Package store wipes the database of the URL while its tests run, and the packages run
	// side by side. These tests use a database of their own on the same server.
	admin, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	own := cfg.ConnConfig.Database + "_ghoauth"
	var exists bool
	if err := admin.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)`, own).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if !exists {
		// A second package may create it at the same moment: that error is fine.
		_, _ = admin.Exec(ctx, `CREATE DATABASE "`+own+`"`)
	}
	admin.Close()
	cfg.ConnConfig.Database = own
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, `DROP SCHEMA public CASCADE; CREATE SCHEMA public`); err != nil {
		t.Fatal(err)
	}
	d := store.NewDB(pool)
	box, err := secretbox.New(bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	d.SetVault(box)
	if err := d.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	return d
}

// env is a database, a fake GitHub and a token keeper with a clock the test moves.
type env struct {
	t    *testing.T
	d    *store.DB
	f    *fakeGitHub
	tok  *Tokens
	now  time.Time
	user store.User
	acc  Account
	// access is the token of the last sign-in.
	access string
}

// newEnv signs the account 77 in with an expiring token that has the given lifetime left.
func newEnv(t *testing.T, users, orgs []int64, left time.Duration, expiring bool) *env {
	t.Helper()
	d := newTestDB(t)
	f := newFakeGitHub(t)
	e := &env{t: t, d: d, f: f, now: time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC), acc: Account{ID: 77, Login: "ann", Name: "Ann"}}
	f.refreshAcc = e.acc
	e.tok = NewTokens(f.client(users, orgs), d, nil)
	e.tok.SetClock(func() time.Time { return e.now })

	access, refresh := f.grantTokens(e.acc)
	tok := store.OAuthToken{Access: access}
	if expiring {
		end := e.now.Add(left)
		refreshEnd := e.now.Add(100 * 24 * time.Hour)
		tok = store.OAuthToken{Access: access, Refresh: refresh, ExpiresAt: &end, RefreshExpiresAt: &refreshEnd}
	}
	u, err := d.LoginGitHub(context.Background(), store.GitHubLogin{
		Identity: store.Identity{Kind: store.UserGitHub, Subject: "77", DisplayName: "Ann"},
		Token:    tok,
		Rec:      store.TokenRecord{Kind: store.TokenOAuth, GitHubLogin: "ann", GitHubID: 77},
		Name:     "Ann", Emails: []string{"ann@example.com"}, DefaultEmail: "ann@example.com",
	}, e.now)
	if err != nil {
		t.Fatal(err)
	}
	e.user, e.access = u, access
	return e
}

func (e *env) ws() *store.Store { return e.d.Workspace(e.user.WorkspaceID) }

func (e *env) refreshCalls() int {
	e.f.mu.Lock()
	defer e.f.mu.Unlock()
	return e.f.refreshCalls
}

func (e *env) state() string {
	w, err := e.d.GetWorkspace(context.Background(), e.user.WorkspaceID)
	if err != nil {
		e.t.Fatal(err)
	}
	return w.State
}

func TestFreshRefreshesOnceForManyCallers(t *testing.T) {
	e := newEnv(t, []int64{77}, nil, 5*time.Minute, true)
	ctx := context.Background()
	before, _ := e.ws().OAuthState(ctx)

	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := e.tok.Fresh(ctx, e.user.WorkspaceID); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if got := e.refreshCalls(); got != 1 {
		t.Fatalf("%d refresh calls, want 1", got)
	}
	after, _ := e.ws().OAuthState(ctx)
	if after.Version == before.Version {
		t.Error("the refresh did not bump the version")
	}
	if after.ExpiresAt == nil || !after.ExpiresAt.Equal(e.now.Add(28800*time.Second)) {
		t.Errorf("expires at %v", after.ExpiresAt)
	}
	token, err := e.ws().Token(ctx)
	if err != nil || token == e.access || !strings.HasPrefix(token, "gho_") {
		t.Errorf("token after the refresh = %q, %v", token, err)
	}
	// The next call finds plenty of life and does nothing.
	if err := e.tok.Fresh(ctx, e.user.WorkspaceID); err != nil || e.refreshCalls() != 1 {
		t.Errorf("second Fresh: %v, %d calls", err, e.refreshCalls())
	}
	// A rejection of the replaced token, with its old version, does not set reauth.
	changed, err := e.d.MarkTokenRejected(ctx, e.user.WorkspaceID, before.Version, "old")
	if err != nil || changed || e.state() != store.WorkspaceActive {
		t.Errorf("a 401 for a replaced token: changed %v, %v, state %s", changed, err, e.state())
	}
	// The window is 10 minutes: 11 minutes of life left is no reason to refresh.
	e.now = e.now.Add(28800*time.Second - 11*time.Minute)
	if err := e.tok.Fresh(ctx, e.user.WorkspaceID); err != nil || e.refreshCalls() != 1 {
		t.Errorf("Fresh with 11 minutes left: %v, %d calls", err, e.refreshCalls())
	}
	e.now = e.now.Add(2 * time.Minute)
	if err := e.tok.Fresh(ctx, e.user.WorkspaceID); err != nil || e.refreshCalls() != 2 {
		t.Errorf("Fresh with 9 minutes left: %v, %d calls", err, e.refreshCalls())
	}
}

func TestFreshNeverRefreshesATokenThatDoesNotExpire(t *testing.T) {
	e := newEnv(t, []int64{77}, nil, 0, false)
	ctx := context.Background()
	e.now = e.now.Add(1000 * 24 * time.Hour)
	if err := e.tok.Fresh(ctx, e.user.WorkspaceID); err != nil || e.refreshCalls() != 0 {
		t.Fatalf("Fresh: %v, %d calls", err, e.refreshCalls())
	}
	// A workspace with a personal access token, and one without a token, are left alone too.
	other, err := e.d.LoginUser(ctx, store.Identity{Kind: store.UserOIDC, Issuer: "i", Subject: "s"}, e.now)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.tok.Fresh(ctx, other.WorkspaceID); err != nil {
		t.Fatalf("Fresh for a user without a token: %v", err)
	}
	if err := e.d.Workspace(other.WorkspaceID).SaveToken(ctx, "ghp_fake", store.TokenRecord{Kind: "classic", GitHubLogin: "x", GitHubID: 1}); err != nil {
		t.Fatal(err)
	}
	if err := e.tok.Fresh(ctx, other.WorkspaceID); err != nil || e.refreshCalls() != 0 {
		t.Fatalf("Fresh for a PAT: %v, %d calls", err, e.refreshCalls())
	}
}

func TestFreshKeepsTheOldTokenOnATemporaryFailure(t *testing.T) {
	e := newEnv(t, []int64{77}, nil, 5*time.Minute, true)
	ctx := context.Background()
	e.f.refresh = func(call int) (int, string) {
		if call == 1 {
			return 503, `{"error":"unavailable"}`
		}
		return 0, "" // not reached: see below
	}
	before, _ := e.ws().OAuthState(ctx)
	err := e.tok.Fresh(ctx, e.user.WorkspaceID)
	if !errors.Is(err, ErrTemporary) {
		t.Fatalf("err = %v, want a temporary failure", err)
	}
	after, _ := e.ws().OAuthState(ctx)
	if after.Version != before.Version || e.state() != store.WorkspaceActive {
		t.Fatalf("a temporary failure changed the token or the state: %s", e.state())
	}
	if token, _ := e.ws().Token(ctx); token != e.access {
		t.Fatal("the old token is gone")
	}
	// The next call retries and succeeds.
	e.f.mu.Lock()
	e.f.refresh = nil
	e.f.mu.Unlock()
	e.now = e.now.Add(retryAfter)
	if err := e.tok.Fresh(ctx, e.user.WorkspaceID); err != nil || e.refreshCalls() != 2 {
		t.Fatalf("retry: %v, %d calls", err, e.refreshCalls())
	}
	if token, _ := e.ws().Token(ctx); token == e.access {
		t.Fatal("the token was not replaced")
	}
}

func TestFreshMarksAPermanentFailureForANewSignIn(t *testing.T) {
	for name, answer := range map[string]struct {
		status int
		body   string
	}{
		"bad refresh token, status 200": {200, `{"error":"bad_refresh_token","error_description":"expired"}`},
		"error with a client status":    {400, `{"error":"bad_refresh_token"}`},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, []int64{77}, nil, 5*time.Minute, true)
			ctx := context.Background()
			e.f.refresh = func(int) (int, string) { return answer.status, answer.body }
			if err := e.tok.Fresh(ctx, e.user.WorkspaceID); !errors.Is(err, ErrRejected) {
				t.Fatalf("err = %v", err)
			}
			if e.state() != store.WorkspaceReauth {
				t.Fatalf("state = %s, want reauth", e.state())
			}
			// Signing in again repairs it.
			if _, err := e.d.LoginGitHub(ctx, store.GitHubLogin{
				Identity: store.Identity{Kind: store.UserGitHub, Subject: "77", DisplayName: "Ann"},
				Token:    store.OAuthToken{Access: "gho_fake_new"},
				Rec:      store.TokenRecord{Kind: store.TokenOAuth, GitHubLogin: "ann", GitHubID: 77},
				Name:     "Ann", Emails: []string{"ann@example.com"}, DefaultEmail: "ann@example.com",
			}, e.now); err != nil {
				t.Fatal(err)
			}
			if e.state() != store.WorkspaceActive {
				t.Fatalf("state after a new sign-in = %s", e.state())
			}
		})
	}
}

func TestFreshWithAnExpiredRefreshTokenCallsNothing(t *testing.T) {
	e := newEnv(t, []int64{77}, nil, 5*time.Minute, true)
	e.now = e.now.Add(200 * 24 * time.Hour)
	if err := e.tok.Fresh(context.Background(), e.user.WorkspaceID); !errors.Is(err, ErrRejected) {
		t.Fatalf("err = %v", err)
	}
	if e.refreshCalls() != 0 || e.state() != store.WorkspaceReauth {
		t.Fatalf("%d calls, state %s", e.refreshCalls(), e.state())
	}
}

func TestFreshRemovesAUserWhoLeftTheOrganisation(t *testing.T) {
	// The user is not on the user list. The organisation 500 admits the user until it does not.
	e := newEnv(t, nil, []int64{500}, 5*time.Minute, true)
	ctx := context.Background()
	e.f.orgs = []int64{500}
	if err := e.tok.Fresh(ctx, e.user.WorkspaceID); err != nil {
		t.Fatalf("a member was refused: %v", err)
	}
	// Left the organisation: the next refresh removes the user and the token.
	e.f.mu.Lock()
	e.f.orgs = []int64{501}
	e.f.mu.Unlock()
	e.now = e.now.Add(28800*time.Second - time.Minute)
	if err := e.tok.Fresh(ctx, e.user.WorkspaceID); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("err = %v", err)
	}
	if _, err := e.ws().Token(ctx); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the token of a removed user: %v", err)
	}
	if e.state() != store.WorkspaceSuspended {
		t.Fatalf("state = %s", e.state())
	}
	if _, err := e.d.GetUser(ctx, e.user.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the user is not removed: %v", err)
	}
}

func TestFreshKeepsTheNewTokenWhenTheAllowlistCannotBeChecked(t *testing.T) {
	e := newEnv(t, nil, []int64{500}, 5*time.Minute, true)
	ctx := context.Background()
	e.f.mu.Lock()
	e.f.apiStatus = 503
	e.f.mu.Unlock()
	if err := e.tok.Fresh(ctx, e.user.WorkspaceID); err != nil {
		t.Fatalf("err = %v", err)
	}
	if token, _ := e.ws().Token(ctx); token == e.access {
		t.Fatal("the new token was dropped, and the old one is dead at GitHub")
	}
}

func TestEnforceAllowlistAtStart(t *testing.T) {
	ctx := context.Background()
	// Only organisation members stay when no user list names them.
	e := newEnv(t, []int64{1}, nil, 5*time.Minute, true)
	removed, err := e.tok.EnforceAllowlist(ctx)
	if err != nil || removed != 1 {
		t.Fatalf("removed %d, %v", removed, err)
	}
	if e.state() != store.WorkspaceSuspended {
		t.Fatalf("state = %s", e.state())
	}

	// On the user list: stays.
	e = newEnv(t, []int64{77}, nil, 5*time.Minute, true)
	if removed, err := e.tok.EnforceAllowlist(ctx); err != nil || removed != 0 {
		t.Fatalf("listed user: removed %d, %v", removed, err)
	}

	// Outside the user list but in a listed organisation: stays. Left it: removed.
	e = newEnv(t, nil, []int64{500}, 5*time.Minute, true)
	e.f.orgs = []int64{500}
	if removed, err := e.tok.EnforceAllowlist(ctx); err != nil || removed != 0 {
		t.Fatalf("organisation member: removed %d, %v", removed, err)
	}
	e.f.mu.Lock()
	e.f.orgs = nil
	e.f.mu.Unlock()
	if removed, err := e.tok.EnforceAllowlist(ctx); err != nil || removed != 1 {
		t.Fatalf("left the organisation: removed %d, %v", removed, err)
	}

	// A check that fails keeps the user until the next refresh.
	e = newEnv(t, nil, []int64{500}, 5*time.Minute, true)
	e.f.mu.Lock()
	e.f.apiStatus = 503
	e.f.mu.Unlock()
	if removed, err := e.tok.EnforceAllowlist(ctx); err != nil || removed != 0 {
		t.Fatalf("GitHub down: removed %d, %v", removed, err)
	}
}

func TestAnExpiredTokenWithAFailedRefreshIsNotUsedAndTheWorkspaceStaysActive(t *testing.T) {
	e := newEnv(t, []int64{77}, nil, -time.Minute, true)
	ctx := context.Background()
	e.f.refresh = func(int) (int, string) { return 503, `{"error":"unavailable"}` }

	err := e.tok.Fresh(ctx, e.user.WorkspaceID)
	if !errors.Is(err, ErrExpired) || !errors.Is(err, ErrTemporary) || errors.Is(err, ErrRejected) {
		t.Fatalf("err = %v, want an expired and temporary failure", err)
	}
	if e.state() != store.WorkspaceActive {
		t.Fatalf("state = %s, want active", e.state())
	}
	// No hot loop: the next passes within a minute make no call to GitHub, and still refuse.
	for range 5 {
		if err := e.tok.Fresh(ctx, e.user.WorkspaceID); !errors.Is(err, ErrExpired) {
			t.Fatalf("err = %v", err)
		}
	}
	if got := e.refreshCalls(); got != 1 {
		t.Fatalf("%d refresh calls within a minute, want 1", got)
	}
	e.now = e.now.Add(retryAfter)
	if err := e.tok.Fresh(ctx, e.user.WorkspaceID); !errors.Is(err, ErrExpired) || e.refreshCalls() != 2 {
		t.Fatalf("after a minute: %v, %d calls", err, e.refreshCalls())
	}

	// GitHub is back: the next try recovers without a sign-in.
	e.f.mu.Lock()
	e.f.refresh = nil
	e.f.mu.Unlock()
	e.now = e.now.Add(retryAfter)
	if err := e.tok.Fresh(ctx, e.user.WorkspaceID); err != nil || e.refreshCalls() != 3 {
		t.Fatalf("recovery: %v, %d calls", err, e.refreshCalls())
	}
	if token, _ := e.ws().Token(ctx); token == e.access {
		t.Fatal("the token was not replaced")
	}
	if e.state() != store.WorkspaceActive {
		t.Fatalf("state = %s", e.state())
	}
	// And the failure is forgotten: a later due token is refreshed at once.
	e.now = e.now.Add(28800*time.Second - time.Minute)
	if err := e.tok.Fresh(ctx, e.user.WorkspaceID); err != nil || e.refreshCalls() != 4 {
		t.Fatalf("next refresh: %v, %d calls", err, e.refreshCalls())
	}
}

func TestAFailedRefreshOfATokenThatIsNotYetExpiredIsNotExpired(t *testing.T) {
	e := newEnv(t, []int64{77}, nil, 5*time.Minute, true)
	e.f.refresh = func(int) (int, string) { return 502, `{}` }
	err := e.tok.Fresh(context.Background(), e.user.WorkspaceID)
	if !errors.Is(err, ErrTemporary) || errors.Is(err, ErrExpired) {
		t.Fatalf("err = %v", err)
	}
}

func TestCheckDueChecksEveryUserOnTheFirstPassAndThenOncePerDay(t *testing.T) {
	ctx := context.Background()
	// A user outside the user list who belongs to a listed organization, with a token that
	// never expires: only the periodic check can see that the user left.
	e := newEnv(t, nil, []int64{500}, 0, false)
	e.f.orgs = []int64{500}

	if removed, err := e.tok.CheckDue(ctx); err != nil || removed != 0 {
		t.Fatalf("first pass: removed %d, %v", removed, err)
	}
	if e.f.orgCalls != 1 {
		t.Fatalf("%d org calls on the first pass, want 1", e.f.orgCalls)
	}
	// The user leaves the organization. Passes within the day do not look.
	e.f.mu.Lock()
	e.f.orgs = nil
	e.f.mu.Unlock()
	for range 3 {
		e.now = e.now.Add(2 * time.Minute)
		if removed, err := e.tok.CheckDue(ctx); err != nil || removed != 0 {
			t.Fatalf("pass within the day: removed %d, %v", removed, err)
		}
	}
	if e.f.orgCalls != 1 || e.state() != store.WorkspaceActive {
		t.Fatalf("%d org calls, state %s", e.f.orgCalls, e.state())
	}
	// After 24 hours the check runs and removes the user.
	e.now = e.now.Add(CheckEvery)
	if removed, err := e.tok.CheckDue(ctx); err != nil || removed != 1 {
		t.Fatalf("after a day: removed %d, %v", removed, err)
	}
	if e.state() != store.WorkspaceSuspended {
		t.Fatalf("state = %s", e.state())
	}
	if _, err := e.ws().Token(ctx); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the token of a removed user: %v", err)
	}
}

func TestCheckDueKeepsAUserWhenTheCheckCannotRunAndTriesAgainLater(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, nil, []int64{500}, 0, false)
	e.f.mu.Lock()
	e.f.apiStatus = 503
	e.f.mu.Unlock()

	if removed, err := e.tok.CheckDue(ctx); err != nil || removed != 0 {
		t.Fatalf("GitHub down: removed %d, %v", removed, err)
	}
	// No hot loop: passes within the minute do not scan.
	for range 5 {
		if _, err := e.tok.CheckDue(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if e.f.orgCalls != 1 {
		t.Fatalf("%d org calls within a minute, want 1", e.f.orgCalls)
	}
	// GitHub is back, the user left: the next scan removes the user, without waiting a day.
	e.f.mu.Lock()
	e.f.apiStatus = 0
	e.f.orgs = nil
	e.f.mu.Unlock()
	e.now = e.now.Add(scanEvery)
	if removed, err := e.tok.CheckDue(ctx); err != nil || removed != 1 {
		t.Fatalf("retry: removed %d, %v", removed, err)
	}
}

// session gives the user of the env a session and reports whether it still counts.
func (e *env) session() func() bool {
	e.t.Helper()
	hash := []byte("session-hash-of-the-test")
	if err := e.d.CreateSession(context.Background(), e.user.ID, hash, e.now.Add(time.Hour)); err != nil {
		e.t.Fatal(err)
	}
	return func() bool {
		_, err := e.d.SessionUser(context.Background(), hash, e.now)
		return err == nil
	}
}

func TestADeadTokenIsNoProofOfMembership(t *testing.T) {
	ctx := context.Background()
	// Allowed only through an organization: the sessions end and the workspace waits for a
	// sign-in, which runs the whole check. The user and the data stay.
	e := newEnv(t, nil, []int64{500}, 0, false)
	e.f.orgs = []int64{500}
	alive := e.session()
	delete(e.f.accounts, e.access)
	if removed, err := e.tok.CheckDue(ctx); err != nil || removed != 0 {
		t.Fatalf("removed %d, %v", removed, err)
	}
	if alive() {
		t.Fatal("a user who is allowed only through an organization kept the session with a dead token")
	}
	if e.state() != store.WorkspaceReauth {
		t.Fatalf("state = %s, want reauth", e.state())
	}
	if _, err := e.d.GetUser(ctx, e.user.ID); err != nil {
		t.Fatalf("the user is gone: %v", err)
	}
	if _, err := e.ws().Token(ctx); err != nil {
		t.Fatalf("the data went with the sessions: %v", err)
	}

	// On the user list: the list proves the right, so the session stays, but the workspace
	// waits for a sign-in.
	e = newEnv(t, []int64{77}, nil, 0, false)
	alive = e.session()
	delete(e.f.accounts, e.access)
	if removed, err := e.tok.CheckDue(ctx); err != nil || removed != 0 {
		t.Fatalf("removed %d, %v", removed, err)
	}
	if !alive() {
		t.Fatal("a user on the user list lost the session")
	}
	if e.state() != store.WorkspaceReauth {
		t.Fatalf("state = %s, want reauth", e.state())
	}

	// A token that works changes nothing.
	e = newEnv(t, []int64{77}, nil, 0, false)
	alive = e.session()
	if _, err := e.tok.CheckDue(ctx); err != nil || !alive() || e.state() != store.WorkspaceActive {
		t.Fatalf("a working token: %v, alive %v, state %s", err, alive(), e.state())
	}
}

func TestTheCheckRefreshesADueTokenFirstAndNeverUsesAnExpiredOne(t *testing.T) {
	ctx := context.Background()
	// Due: the token is refreshed, then the new one asks GitHub.
	e := newEnv(t, nil, []int64{500}, 5*time.Minute, true)
	e.f.orgs = []int64{500}
	if removed, err := e.tok.CheckDue(ctx); err != nil || removed != 0 {
		t.Fatalf("removed %d, %v", removed, err)
	}
	// The org calls are the check after the refresh and the check of the user.
	if e.refreshCalls() != 1 || e.f.orgCalls != 2 {
		t.Fatalf("%d refreshes, %d org calls", e.refreshCalls(), e.f.orgCalls)
	}
	if token, _ := e.ws().Token(ctx); token == e.access {
		t.Fatal("the check used the old token")
	}

	// Expired and the refresh fails: no call with the token, the user stays with the session,
	// the workspace stays active, and the check is tried again a minute later.
	e = newEnv(t, nil, []int64{500}, -time.Minute, true)
	alive := e.session()
	e.f.refresh = func(int) (int, string) { return 503, `{}` }
	e.f.orgs = nil // the user left the organization
	if removed, err := e.tok.CheckDue(ctx); err != nil || removed != 0 {
		t.Fatalf("removed %d, %v", removed, err)
	}
	if e.f.orgCalls != 0 {
		t.Fatalf("%d calls with an expired token", e.f.orgCalls)
	}
	if !alive() || e.state() != store.WorkspaceActive {
		t.Fatalf("alive %v, state %s: an expired token was taken for a dead one", alive(), e.state())
	}
	// GitHub answers again: the token is refreshed, the check runs and finds the user gone.
	e.f.mu.Lock()
	e.f.refresh = nil
	e.f.mu.Unlock()
	e.now = e.now.Add(scanEvery)
	if removed, err := e.tok.CheckDue(ctx); err != nil || removed != 1 {
		t.Fatalf("after the retry: removed %d, %v", removed, err)
	}
}

func TestCheckDueRemovesAUserOutsideTheUserListAtOnce(t *testing.T) {
	e := newEnv(t, []int64{1}, nil, 5*time.Minute, true)
	if removed, err := e.tok.CheckDue(context.Background()); err != nil || removed != 1 {
		t.Fatalf("removed %d, %v", removed, err)
	}
}
