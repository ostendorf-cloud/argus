package server

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/ghoauth"
	"github.com/ostendorf-cloud/argus/internal/github"
	"github.com/ostendorf-cloud/argus/internal/store"
)

var (
	ghNoreply = ghoauth.Email{Email: "4242+grace@users.noreply.github.com", Verified: true}
	ghPrimary = ghoauth.Email{Email: "grace@example.com", Primary: true, Verified: true}
)

// newGitHubMember signs the account 4242 in as the login does and gives the user a session.
func (e *env) newGitHubMember() *member {
	return e.newGitHubMemberWith("repo", "user:email")
}

// newGitHubMemberWith is newGitHubMember for a login that was granted the given scopes.
func (e *env) newGitHubMemberWith(scopes ...string) *member {
	e.t.Helper()
	ctx := context.Background()
	exp := time.Now().Add(8 * time.Hour)
	u, err := e.db.LoginGitHub(ctx, store.GitHubLogin{
		Identity: store.Identity{Kind: store.UserGitHub, Subject: "4242", DisplayName: "Grace H"},
		Token:    store.OAuthToken{Access: "gho_fake_login_token", Refresh: "ghr_fake_login_refresh", ExpiresAt: &exp},
		Rec:      store.TokenRecord{Kind: store.TokenOAuth, GitHubLogin: "grace", GitHubID: 4242, Scopes: scopes},
		Name:     "Grace H", Emails: []string{ghNoreply.Email, ghPrimary.Email}, DefaultEmail: ghNoreply.Email,
	}, time.Now())
	if err != nil {
		e.t.Fatal(err)
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		e.t.Fatal(err)
	}
	id := base64.RawURLEncoding.EncodeToString(raw)
	sum := sha256.Sum256([]byte(id))
	if err := e.db.CreateSession(ctx, u.ID, sum[:], time.Now().Add(time.Hour)); err != nil {
		e.t.Fatal(err)
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		e.t.Fatal(err)
	}
	base, _ := url.Parse(e.url)
	jar.SetCookies(base, []*http.Cookie{{Name: "argus_session", Value: id, Path: "/"}})
	e.inspectMu.Lock()
	e.accountEmails = []ghoauth.Email{ghNoreply, ghPrimary}
	e.inspectMu.Unlock()
	return &member{e: e, user: u, c: &http.Client{Jar: jar}, st: e.db.Workspace(u.WorkspaceID)}
}

func TestAGitHubUserHasIdentityAndTokenAndConfirmsTheEmail(t *testing.T) {
	e := newEnv(t)
	m := e.newGitHubMember()

	var me api.Me
	m.must(http.StatusOK, http.MethodGet, "/api/v1/me", nil, &me)
	if me.Kind != "github" || me.Subject != "4242" || me.SetupComplete {
		t.Fatalf("me = %+v, want a GitHub user whose setup waits for the confirmation", me)
	}
	// The identity comes from the account and the token from the login.
	var p api.Profile
	m.must(http.StatusOK, http.MethodGet, "/api/v1/profile", nil, &p)
	if p.GitName != "Grace H" || p.GitEmail != ghNoreply.Email || p.Confirmed || p.Token == nil || p.Token.Kind != "oauth" || p.Token.Login != "grace" {
		t.Fatalf("profile = %+v", p)
	}
	// The confirmation step saves the shown email.
	m.must(http.StatusOK, http.MethodPut, "/api/v1/profile", api.ProfileUpdate{GitEmail: ghNoreply.Email}, &p)
	if !p.Confirmed || p.GitName != "Grace H" {
		t.Fatalf("profile after the confirmation = %+v", p)
	}
	m.must(http.StatusOK, http.MethodGet, "/api/v1/me", nil, &me)
	if !me.SetupComplete {
		t.Fatalf("me = %+v", me)
	}
}

func TestAGitHubUserCanPickOnlyAVerifiedAddressOfTheAccount(t *testing.T) {
	e := newEnv(t)
	m := e.newGitHubMember()

	var list api.ProfileEmails
	m.must(http.StatusOK, http.MethodGet, "/api/v1/profile/emails", nil, &list)
	if len(list.Emails) != 2 || !list.Emails[0].Noreply || !list.Emails[1].Primary || list.Emails[1].Noreply {
		t.Fatalf("emails = %+v", list)
	}
	// The call used the token of the login.
	e.inspectMu.Lock()
	used := e.emailTokens
	e.inspectMu.Unlock()
	if len(used) == 0 || used[len(used)-1] != "gho_fake_login_token" {
		t.Fatalf("the list was fetched with %v", used)
	}

	var p api.Profile
	// Case does not matter, the stored address is the one of the list.
	m.must(http.StatusOK, http.MethodPut, "/api/v1/profile", api.ProfileUpdate{GitEmail: "GRACE@example.com"}, &p)
	if p.GitEmail != "grace@example.com" {
		t.Fatalf("email = %q", p.GitEmail)
	}
	for name, bad := range map[string]api.ProfileUpdate{
		"an address that is not in the list": {GitEmail: "someone@example.com"},
		"an empty address":                   {},
		"an injected trailer":                {GitEmail: "grace@example.com\nSigned-off-by: X <x@y.z>"},
	} {
		if status := m.api(http.MethodPut, "/api/v1/profile", bad, nil); status != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", name, status)
		}
	}
	m.must(http.StatusOK, http.MethodGet, "/api/v1/profile", nil, &p)
	if p.GitEmail != "grace@example.com" || p.GitName != "Grace H" {
		t.Fatalf("a refused update changed the profile: %+v", p)
	}
	// The name is free text, like the name of every other profile. Only the email is bound.
	m.must(http.StatusOK, http.MethodPut, "/api/v1/profile", api.ProfileUpdate{GitName: "Grace Hopper", GitEmail: ghNoreply.Email}, &p)
	if p.GitName != "Grace Hopper" {
		t.Fatalf("the free name was not stored: %+v", p)
	}
	if status := m.api(http.MethodPut, "/api/v1/profile", api.ProfileUpdate{GitName: "Grace\nSigned-off-by: X <x@y.z>", GitEmail: ghNoreply.Email}, nil); status != http.StatusBadRequest {
		t.Errorf("a name with a line break: status %d", status)
	}
	// An empty name keeps the stored one.
	m.must(http.StatusOK, http.MethodPut, "/api/v1/profile", api.ProfileUpdate{GitEmail: ghNoreply.Email}, &p)
	if p.GitName != "Grace Hopper" {
		t.Fatalf("an empty name changed the stored one: %+v", p)
	}

	// GitHub fails: the choice is refused, not guessed.
	e.inspectMu.Lock()
	e.accountEmailsErr = fmt.Errorf("%w: down", ghoauth.ErrTemporary)
	e.inspectMu.Unlock()
	if status := m.api(http.MethodPut, "/api/v1/profile", api.ProfileUpdate{GitEmail: ghPrimary.Email}, nil); status != http.StatusBadGateway {
		t.Errorf("GitHub down: status %d", status)
	}
	// A token GitHub does not accept: sign in again.
	e.inspectMu.Lock()
	e.accountEmailsErr = ghoauth.ErrBadToken
	e.inspectMu.Unlock()
	if status := m.api(http.MethodGet, "/api/v1/profile/emails", nil, nil); status != http.StatusConflict {
		t.Errorf("rejected token: status %d", status)
	}
}

func TestAGitHubUserHasNoPATAndOthersHaveNoEmailPicker(t *testing.T) {
	e := newEnv(t)
	m := e.newGitHubMember()
	m.must(http.StatusConflict, http.MethodPut, "/api/v1/profile/token", api.TokenUpload{Token: "ghp_fake_value"}, nil)
	m.must(http.StatusConflict, http.MethodDelete, "/api/v1/profile/token", nil, nil)
	var p api.Profile
	m.must(http.StatusOK, http.MethodGet, "/api/v1/profile", nil, &p)
	if p.Token == nil || p.Token.Kind != "oauth" {
		t.Fatalf("the login token went away: %+v", p.Token)
	}
	// An OIDC or owner user has free text and no list of addresses.
	o := e.newMember("plain")
	o.must(http.StatusConflict, http.MethodGet, "/api/v1/profile/emails", nil, nil)
	e.must(http.StatusConflict, http.MethodGet, "/api/v1/profile/emails", nil, nil)
	o.must(http.StatusOK, http.MethodPut, "/api/v1/profile", api.ProfileUpdate{GitName: "Free Text", GitEmail: "free@example.com"}, nil)
}

// storedTokenGitHub hands out the token of the vault as git token, like the client does.
type storedTokenGitHub struct {
	*fakeGitHub
	token string
}

func (g storedTokenGitHub) RepoToken(context.Context, string, bool) (github.Token, error) {
	return github.Token{Value: g.token, ExpiresAt: time.Now().Add(time.Hour)}, nil
}

// dueOAuth turns the token of the owner workspace into an OAuth token with the lifetime left.
func (e *env) dueOAuth(left time.Duration) {
	e.t.Helper()
	_, err := e.pool.Exec(context.Background(), `UPDATE user_token SET kind = 'oauth', expires_at = $1, refresh_expires_at = $2
		WHERE user_id = (SELECT user_id FROM user_workspace WHERE workspace_id = $3)`,
		time.Now().Add(left), time.Now().Add(24*time.Hour), e.store.WorkspaceID())
	if err != nil {
		e.t.Fatal(err)
	}
	e.srv.githubFor = func(ctx context.Context, id string) (GitHub, error) {
		tok, err := e.db.Workspace(id).Token(ctx)
		if err != nil {
			return nil, ErrNoGitHubToken
		}
		return storedTokenGitHub{fakeGitHub: e.gh, token: tok}, nil
	}
}

func TestTheTokenRouteHandsOutAFreshTokenAfterTheRefresh(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	dev := e.enrol("mac")
	e.newItem("Pushes")
	job := e.job(dev)
	path := "/runner/v1/runs/" + job.RunID + "/token"
	e.dueOAuth(2 * time.Minute)

	refreshes := 0
	e.inspectMu.Lock()
	e.freshenFn = func(ctx context.Context, id string) error {
		return e.db.Workspace(id).RefreshOAuth(ctx, func(cur store.OAuthToken, _ int64) (*store.OAuthToken, error) {
			if time.Until(*cur.ExpiresAt) >= ghoauth.RefreshWindow {
				return nil, nil
			}
			refreshes++
			later := time.Now().Add(8 * time.Hour)
			return &store.OAuthToken{Access: fmt.Sprintf("gho_fake_refreshed_%d", refreshes), Refresh: "ghr_fake_next", ExpiresAt: &later}, nil
		})
	}
	e.inspectMu.Unlock()

	before, _ := e.store.OAuthState(ctx)
	var token api.GitToken
	if status := e.runner(dev, path, nil, &token); status != http.StatusOK || token.Token != "gho_fake_refreshed_1" {
		t.Fatalf("status %d, token %q, want the refreshed token", status, token.Token)
	}
	after, _ := e.store.OAuthState(ctx)
	if after.Version == before.Version {
		t.Error("the refresh did not bump the version")
	}
	// The second request finds a token with a long life and refreshes nothing.
	if status := e.runner(dev, path, nil, &token); status != http.StatusOK || token.Token != "gho_fake_refreshed_1" || refreshes != 1 {
		t.Fatalf("second request: status %d, token %q, %d refreshes", status, token.Token, refreshes)
	}
}

func TestAFailedRefreshKeepsTheOldTokenOrAsksForANewSignIn(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	dev := e.enrol("mac")
	e.newItem("Pushes")
	job := e.job(dev)
	path := "/runner/v1/runs/" + job.RunID + "/token"
	e.dueOAuth(2 * time.Minute)

	// A temporary failure: the old token still goes out.
	e.inspectMu.Lock()
	e.freshenFn = func(context.Context, string) error { return fmt.Errorf("%w: GitHub is down", ghoauth.ErrTemporary) }
	e.inspectMu.Unlock()
	var token api.GitToken
	if status := e.runner(dev, path, nil, &token); status != http.StatusOK || token.Token != "ghp_fake_owner_token" {
		t.Fatalf("temporary failure: status %d, token %q", status, token.Token)
	}
	if w, _ := e.db.GetWorkspace(ctx, e.store.WorkspaceID()); w.State != store.WorkspaceActive {
		t.Fatalf("a temporary failure set the state %s", w.State)
	}

	// A refusal for good: the workspace waits for a new sign-in and no token goes out.
	e.inspectMu.Lock()
	e.freshenFn = func(ctx context.Context, id string) error {
		if _, err := e.db.MarkTokenRejected(ctx, id, "", "refresh refused"); err != nil {
			return err
		}
		return ghoauth.ErrRejected
	}
	e.inspectMu.Unlock()
	token = api.GitToken{}
	if status := e.runner(dev, path, nil, &token); status != http.StatusConflict || token.Token != "" {
		t.Fatalf("permanent failure: status %d, token %q", status, token.Token)
	}
	var me api.Me
	e.must(http.StatusOK, http.MethodGet, "/api/v1/me", nil, &me)
	if me.AccountState != "reauth" {
		t.Fatalf("me = %+v", me)
	}
}

func TestAnExpiredTokenThatCannotBeRefreshedMakesNoCallAndKeepsTheWorkspaceActive(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.dueOAuth(-time.Minute)
	expiredErr := fmt.Errorf("%w: %w", ghoauth.ErrExpired, fmt.Errorf("%w: GitHub is down", ghoauth.ErrTemporary))
	e.inspectMu.Lock()
	e.freshenFn = func(context.Context, string) error { return expiredErr }
	e.inspectMu.Unlock()

	// An API call that needs GitHub fails as a temporary failure, and GitHub is not called.
	e.must(http.StatusBadGateway, http.MethodGet, "/api/v1/github/repositories", nil, nil)
	e.must(http.StatusBadGateway, http.MethodGet, "/api/v1/github/repositories?refresh=1", nil, nil)
	e.tick()
	e.gh.mu.Lock()
	calls := e.gh.listCalls
	e.gh.mu.Unlock()
	if calls != 0 {
		t.Fatalf("%d calls reached GitHub with an expired token", calls)
	}
	if w, _ := e.db.GetWorkspace(ctx, e.store.WorkspaceID()); w.State != store.WorkspaceActive {
		t.Fatalf("state = %s, want active", w.State)
	}
	// The pages that need no GitHub still work.
	var me api.Me
	e.must(http.StatusOK, http.MethodGet, "/api/v1/me", nil, &me)
	if me.AccountState != "active" {
		t.Fatalf("me = %+v", me)
	}

	// A later success recovers without a sign-in.
	e.inspectMu.Lock()
	e.freshenFn = nil
	e.inspectMu.Unlock()
	e.must(http.StatusOK, http.MethodGet, "/api/v1/github/repositories", nil, nil)
}

func TestTheEmailListNeverSendsAnExpiredToken(t *testing.T) {
	e := newEnv(t)
	m := e.newGitHubMember()
	emailCalls := func() int {
		e.inspectMu.Lock()
		defer e.inspectMu.Unlock()
		return len(e.emailTokens)
	}
	expiredErr := fmt.Errorf("%w: %w", ghoauth.ErrExpired, fmt.Errorf("%w: GitHub is down", ghoauth.ErrTemporary))
	e.inspectMu.Lock()
	e.freshenFn = func(context.Context, string) error { return expiredErr }
	e.inspectMu.Unlock()

	m.must(http.StatusBadGateway, http.MethodGet, "/api/v1/profile/emails", nil, nil)
	if status := m.api(http.MethodPut, "/api/v1/profile", api.ProfileUpdate{GitEmail: ghPrimary.Email}, nil); status != http.StatusBadGateway {
		t.Fatalf("PUT profile: status %d", status)
	}
	if got := emailCalls(); got != 0 {
		t.Fatalf("%d calls to GitHub with an expired token", got)
	}
	var me api.Me
	m.must(http.StatusOK, http.MethodGet, "/api/v1/me", nil, &me)
	if me.AccountState != "active" {
		t.Fatalf("me = %+v", me)
	}

	// The refresh works again: the token is sent, and it is the one of the vault.
	e.inspectMu.Lock()
	e.freshenFn = nil
	e.inspectMu.Unlock()
	m.must(http.StatusOK, http.MethodGet, "/api/v1/profile/emails", nil, nil)
	if got := emailCalls(); got != 1 {
		t.Fatalf("%d calls after the recovery, want 1", got)
	}
}

func TestARequestWithoutAProvenSignatureTriggersNoRefresh(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	_, strangerKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	before := e.freshenCount()

	// Unsigned, signed with another key, and unknown: all refused, no refresh.
	e.call(e.anon, http.MethodPost, "/runner/v1/poll", nil, nil, func(r *http.Request, _ []byte) {
		r.Header.Set(api.HeaderDevice, dev.id)
	})
	status := e.call(e.anon, http.MethodPost, "/runner/v1/poll", nil, nil, func(r *http.Request, raw []byte) {
		api.Sign(r, dev.id, strangerKey, raw, e.clock.Now())
	})
	if status != http.StatusUnauthorized {
		t.Fatalf("a wrong signature: status %d", status)
	}
	e.call(e.anon, http.MethodPost, "/runner/v1/poll", nil, nil, func(r *http.Request, raw []byte) {
		api.Sign(r, "no-such-device", strangerKey, raw, e.clock.Now())
	})
	if got := e.freshenCount(); got != before {
		t.Fatalf("%d refreshes for requests without a proven signature", got-before)
	}

	// A good signature binds the workspace and may refresh.
	e.runner(dev, "/runner/v1/poll", api.PollRequest{Inventory: api.Inventory{Protocol: api.ProtocolVersion, OS: "darwin"}}, nil)
	if got := e.freshenCount(); got != before+1 {
		t.Fatalf("a signed request made %d refresh checks, want 1", got-before)
	}
}

func TestTheLoopChecksTheAllowlistOnEveryPass(t *testing.T) {
	e := newEnv(t)
	e.tick()
	e.tick()
	e.inspectMu.Lock()
	n := e.allowlistChecks
	e.checkErr = fmt.Errorf("list users: boom")
	e.inspectMu.Unlock()
	if n != 2 {
		t.Fatalf("%d checks in 2 passes", n)
	}
	// A failed check is logged and the pass goes on.
	e.tick()
	e.inspectMu.Lock()
	n = e.allowlistChecks
	e.inspectMu.Unlock()
	if n != 3 {
		t.Fatalf("%d checks after 3 passes", n)
	}
}
