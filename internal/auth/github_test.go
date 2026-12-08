package auth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/ghoauth"
	"github.com/ostendorf-cloud/argus/internal/store"
)

const (
	ghClientID     = "Iv-fake-client-id"
	ghClientSecret = "fake-client-secret-value"
)

// fakeGitHub plays github.com and api.github.com for one sign-in at a time. Every value is fake.
type fakeGitHub struct {
	t   *testing.T
	srv *httptest.Server

	mu sync.Mutex
	// accounts maps a code to the account that signs in with it. A used code is deleted.
	accounts map[string]ghAccount
	// tokens maps an access token to its account.
	tokens map[string]ghAccount
	// challenge and verifier: what the authorization and the exchange carried.
	challenge, redirect string
	verifiers           []string
	exchanges           int
	// orgs are the organisation ids GET /user/orgs lists.
	orgs []int64
}

type ghAccount struct {
	ID     int64
	Login  string
	Name   string
	Emails []ghoauth.Email
	// Scopes are the scopes the user grants. Nil means everything the login asks for.
	Scopes []string
	// NoScopeInAnswer leaves the scope out of the token answer, NoScopeInHeader out of the
	// header of GET /user.
	NoScopeInAnswer, NoScopeInHeader bool
}

// grantedScopes returns what the user granted.
func (a ghAccount) grantedScopes() []string {
	if a.Scopes != nil {
		return a.Scopes
	}
	return []string{"repo", "user:email", "write:ssh_signing_key", "read:org"}
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	t.Helper()
	f := &fakeGitHub{t: t, accounts: map[string]ghAccount{}, tokens: map[string]ghAccount{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /login/oauth/access_token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.mu.Lock()
		defer f.mu.Unlock()
		f.exchanges++
		f.verifiers = append(f.verifiers, r.PostForm.Get("code_verifier"))
		f.redirect = r.PostForm.Get("redirect_uri")
		acc, ok := f.accounts[r.PostForm.Get("code")]
		if r.PostForm.Get("client_secret") != ghClientSecret || !ok {
			_, _ = w.Write([]byte(`{"error":"bad_verification_code"}`))
			return
		}
		delete(f.accounts, r.PostForm.Get("code"))
		token := "gho_fake_" + acc.Login
		f.tokens[token] = acc
		answer := map[string]any{"access_token": token, "refresh_token": "ghr_fake_" + acc.Login,
			"expires_in": 28800, "refresh_token_expires_in": 15724800}
		if !acc.NoScopeInAnswer {
			answer["scope"] = strings.Join(acc.grantedScopes(), ",")
		}
		_ = json.NewEncoder(w).Encode(answer)
	})
	account := func(w http.ResponseWriter, r *http.Request) (ghAccount, bool) {
		f.mu.Lock()
		defer f.mu.Unlock()
		acc, ok := f.tokens[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
		if !ok {
			w.WriteHeader(http.StatusUnauthorized)
		}
		return acc, ok
	}
	mux.HandleFunc("GET /user", func(w http.ResponseWriter, r *http.Request) {
		if acc, ok := account(w, r); ok {
			if !acc.NoScopeInHeader {
				w.Header().Set("X-OAuth-Scopes", strings.Join(acc.grantedScopes(), ", "))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": acc.ID, "login": acc.Login, "name": acc.Name})
		}
	})
	mux.HandleFunc("GET /user/emails", func(w http.ResponseWriter, r *http.Request) {
		if acc, ok := account(w, r); ok {
			_ = json.NewEncoder(w).Encode(acc.Emails)
		}
	})
	mux.HandleFunc("GET /user/orgs", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := account(w, r); !ok {
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		var out []map[string]any
		for _, id := range f.orgs {
			out = append(out, map[string]any{"id": id})
		}
		_ = json.NewEncoder(w).Encode(out)
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeGitHub) client(users, orgs []int64) *ghoauth.Client {
	f.t.Helper()
	c, err := ghoauth.New(ghoauth.Config{ClientID: ghClientID, ClientSecret: ghClientSecret, AllowedUsers: users, AllowedOrgs: orgs,
		WebBase: f.srv.URL, APIBase: f.srv.URL}, f.srv.Client())
	if err != nil {
		f.t.Fatal(err)
	}
	return c
}

// addAccount lets code sign in as acc.
func (f *fakeGitHub) addAccount(code string, acc ghAccount) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.accounts[code] = acc
}

var alice = ghAccount{ID: 1001, Login: "alice", Name: "Alice A", Emails: []ghoauth.Email{
	{Email: "1001+alice@users.noreply.github.com", Verified: true},
	{Email: "alice@example.com", Primary: true, Verified: true},
	{Email: "unverified@example.com"},
}}

func githubConfig(f *fakeGitHub, users, orgs []int64) Config {
	return Config{PublicURL: testPublicURL, GitHub: f.client(users, orgs), CookieKey: testCookieKey}
}

// ghLoginStart opens /auth/github/login and returns the state, the flow cookie and the
// authorization URL. It plays the browser: the challenge goes to the fake.
func (e *env) ghLoginStart(f *fakeGitHub, next string) (state string, flow *http.Cookie, authURL *url.URL) {
	e.t.Helper()
	target := "/auth/github/login"
	if next != "" {
		target += "?next=" + url.QueryEscape(next)
	}
	rec := e.do(http.MethodGet, target, "", nil)
	if rec.Code != http.StatusFound {
		e.t.Fatalf("login: status %d, body %s", rec.Code, rec.Body)
	}
	u, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		e.t.Fatal(err)
	}
	flow = cookieOf(rec, flowCookie)
	if flow == nil {
		e.t.Fatal("login set no flow cookie")
	}
	f.mu.Lock()
	f.challenge = u.Query().Get("code_challenge")
	f.mu.Unlock()
	return u.Query().Get("state"), flow, u
}

func (e *env) ghCallback(state, code string, flow *http.Cookie) *httptest.ResponseRecorder {
	e.t.Helper()
	target := "/auth/github/callback?code=" + url.QueryEscape(code) + "&state=" + url.QueryEscape(state)
	if flow == nil {
		return e.do(http.MethodGet, target, "", nil)
	}
	return e.do(http.MethodGet, target, "", nil, flow)
}

func newGitHubEnv(t *testing.T, users, orgs []int64) (*env, *fakeGitHub) {
	t.Helper()
	f := newFakeGitHub(t)
	return newEnv(t, githubConfig(f, users, orgs), nil), f
}

func TestGitHubLoginFlow(t *testing.T) {
	e, f := newGitHubEnv(t, []int64{alice.ID}, nil)
	f.addAccount("good-code", alice)
	state, flow, authURL := e.ghLoginStart(f, "")

	// The authorization request: scopes, callback URL, state, PKCE.
	q := authURL.Query()
	if authURL.Host != strings.TrimPrefix(f.srv.URL, "http://") || authURL.Path != "/login/oauth/authorize" {
		t.Errorf("authorization URL = %s", authURL)
	}
	if q.Get("client_id") != ghClientID || q.Get("redirect_uri") != testPublicURL+"/auth/github/callback" ||
		q.Get("scope") != "repo user:email write:ssh_signing_key" || q.Get("code_challenge_method") != "S256" || len(q.Get("state")) < 40 {
		t.Errorf("query = %v", q)
	}
	if strings.Contains(authURL.String(), ghClientSecret) {
		t.Error("the client secret is in the authorization URL")
	}
	if !flow.HttpOnly && flow.Value == "" {
		t.Error("the flow cookie is empty")
	}

	rec := e.ghCallback(state, "good-code", flow)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/" {
		t.Fatalf("callback: status %d, location %q, body %s", rec.Code, rec.Header().Get("Location"), rec.Body)
	}
	// The code was exchanged with the verifier that belongs to the challenge, at the callback URL.
	sum := sha256.Sum256([]byte(f.verifiers[0]))
	if base64.RawURLEncoding.EncodeToString(sum[:]) != f.challenge {
		t.Error("the verifier of the exchange does not match the challenge")
	}
	if f.redirect != testPublicURL+"/auth/github/callback" {
		t.Errorf("redirect_uri of the exchange = %q", f.redirect)
	}
	// The flow cookie is dropped, the session cookie is set and carries only a random id.
	if c := cookieOf(rec, flowCookie); c == nil || c.MaxAge >= 0 {
		t.Error("the flow cookie lives on")
	}
	session := cookieOf(rec, sessionCookie)
	if session == nil || !session.HttpOnly || !session.Secure || len(session.Value) != 43 {
		t.Fatalf("session cookie = %+v", session)
	}

	// The user is the numeric id. Name and email come from the account, the token from the login.
	if e.users.count() != 1 || len(e.users.githubLogins) != 1 {
		t.Fatalf("%d users, %d logins", e.users.count(), len(e.users.githubLogins))
	}
	in := e.users.githubLogins[0]
	if in.Identity.Kind != store.UserGitHub || in.Identity.Subject != "1001" || in.Name != "Alice A" || in.Identity.DisplayName != "Alice A" {
		t.Errorf("identity = %+v", in)
	}
	if in.DefaultEmail != "1001+alice@users.noreply.github.com" || !slices.Equal(in.Emails, []string{"1001+alice@users.noreply.github.com", "alice@example.com"}) {
		t.Errorf("emails = %v, default %q", in.Emails, in.DefaultEmail)
	}
	if in.Token.Access != "gho_fake_alice" || in.Token.Refresh != "ghr_fake_alice" || in.Token.ExpiresAt == nil || in.Token.RefreshExpiresAt == nil {
		t.Errorf("token = %+v", in.Token)
	}
	if in.Rec.Kind != store.TokenOAuth || in.Rec.GitHubLogin != "alice" || in.Rec.GitHubID != 1001 || !slices.Contains(in.Rec.Scopes, "repo") {
		t.Errorf("record = %+v", in.Rec)
	}

	// The session works.
	if rec := e.do(http.MethodGet, "/api/v1/me", "", nil, session); rec.Code != http.StatusOK {
		t.Errorf("me with the session: %d", rec.Code)
	}
	// The config shows the one way.
	var cfg api.AuthConfig
	if err := json.Unmarshal(e.do(http.MethodGet, "/auth/config", "", nil).Body.Bytes(), &cfg); err != nil || cfg != (api.AuthConfig{GitHub: true}) {
		t.Errorf("config = %+v, %v", cfg, err)
	}
	// The OIDC and token routes do not exist.
	if rec := e.do(http.MethodGet, "/auth/login", "", nil); rec.Code != http.StatusNotFound {
		t.Errorf("/auth/login: %d", rec.Code)
	}
}

func TestGitHubCallbackNeedsAValidFlow(t *testing.T) {
	e, f := newGitHubEnv(t, []int64{alice.ID}, nil)
	f.addAccount("c1", alice)
	state, flow, _ := e.ghLoginStart(f, "")

	cases := []struct {
		name string
		rec  *httptest.ResponseRecorder
	}{
		{"wrong state", e.ghCallback("another-state", "c1", flow)},
		{"empty state", e.ghCallback("", "c1", flow)},
		{"no cookie", e.ghCallback(state, "c1", nil)},
		{"a tampered cookie", e.ghCallback(state, "c1", &http.Cookie{Name: flowCookie, Value: flow.Value[:len(flow.Value)-2] + "xx"})},
		{"a cookie of nothing", e.ghCallback(state, "c1", &http.Cookie{Name: flowCookie, Value: "x"})},
	}
	for _, c := range cases {
		if c.rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d", c.name, c.rec.Code)
		}
		if cookieOf(c.rec, sessionCookie) != nil {
			t.Errorf("%s: a session was created", c.name)
		}
	}
	if e.users.count() != 0 || f.exchanges != 0 {
		t.Fatalf("a failed callback made %d users and %d exchanges", e.users.count(), f.exchanges)
	}

	// The flow of another login: the state of one and the cookie of the other do not meet.
	otherState, otherFlow, _ := e.ghLoginStart(f, "")
	if rec := e.ghCallback(state, "c1", otherFlow); rec.Code != http.StatusBadRequest {
		t.Errorf("state and cookie of two flows: %d", rec.Code)
	}
	_ = otherState

	// A cookie that is too old.
	e.auth.now = func() time.Time { return time.Now().Add(flowLifetime + time.Minute) }
	if rec := e.ghCallback(state, "c1", flow); rec.Code != http.StatusBadRequest {
		t.Errorf("an expired flow: %d", rec.Code)
	}
	e.auth.now = time.Now

	// A missing code and an error of GitHub give no session either.
	if rec := e.do(http.MethodGet, "/auth/github/callback?state="+url.QueryEscape(state), "", nil, flow); rec.Code != http.StatusBadRequest || cookieOf(rec, sessionCookie) != nil {
		t.Errorf("no code: %d", rec.Code)
	}
	if rec := e.do(http.MethodGet, "/auth/github/callback?error=access_denied&state="+url.QueryEscape(state), "", nil, flow); rec.Code != http.StatusBadRequest || cookieOf(rec, sessionCookie) != nil {
		t.Errorf("error: %d", rec.Code)
	}

	// The right pair still works once, so the refusals above were about the flow.
	if rec := e.ghCallback(state, "c1", flow); rec.Code != http.StatusSeeOther {
		t.Errorf("the right flow: %d, %s", rec.Code, rec.Body)
	}
}

func TestGitHubCodeCannotBeReplayed(t *testing.T) {
	e, f := newGitHubEnv(t, []int64{alice.ID}, nil)
	f.addAccount("once", alice)
	state, flow, _ := e.ghLoginStart(f, "")
	if rec := e.ghCallback(state, "once", flow); rec.Code != http.StatusSeeOther {
		t.Fatalf("first use: %d", rec.Code)
	}
	sessions := e.users.sessionCount()
	// An attacker who kept the cookie and the URL sends them again. GitHub no longer accepts the code.
	rec := e.ghCallback(state, "once", flow)
	if rec.Code != http.StatusBadGateway || cookieOf(rec, sessionCookie) != nil || e.users.sessionCount() != sessions {
		t.Errorf("replay: status %d, sessions %d", rec.Code, e.users.sessionCount())
	}
}

func TestGitHubRedirectAcceptsOnlyLocalPaths(t *testing.T) {
	good := map[string]string{
		"":                       "/",
		"/":                      "/",
		"/de-DE/inbox":           "/de-DE/inbox",
		"/en-US/work?state=open": "/en-US/work?state=open",
	}
	bad := []string{
		"//evil.example", "//evil.example/path", "/\\evil.example", "https://evil.example", "http://evil.example/x",
		"javascript:alert(1)", "evil.example", "/ok\r\nSet-Cookie: x=y", "/a\x00b", "\\\\evil", "/" + strings.Repeat("a", 600),
	}
	for in, want := range good {
		if got := LocalPath(in); got != want {
			t.Errorf("LocalPath(%q) = %q, want %q", in, got, want)
		}
	}
	for _, in := range bad {
		if got := LocalPath(in); got != "/" {
			t.Errorf("LocalPath(%q) = %q, want /", in, got)
		}
	}
	// End to end: the target travels in the signed flow cookie.
	e, f := newGitHubEnv(t, []int64{alice.ID}, nil)
	for next, want := range map[string]string{"/de-DE/inbox": "/de-DE/inbox", "//evil.example": "/", "https://evil.example": "/"} {
		f.addAccount("c-"+next, alice)
		state, flow, _ := e.ghLoginStart(f, next)
		rec := e.ghCallback(state, "c-"+next, flow)
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != want {
			t.Errorf("next %q: status %d, location %q, want %q", next, rec.Code, rec.Header().Get("Location"), want)
		}
	}
}

func TestGitHubAllowlistByUserID(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	e, f := newGitHubEnv(t, []int64{alice.ID}, nil)
	bob := ghAccount{ID: 2002, Login: "bob", Name: "Bob", Emails: alice.Emails}
	f.addAccount("bob-code", bob)
	state, flow, _ := e.ghLoginStart(f, "")
	rec := e.ghCallback(state, "bob-code", flow)
	if rec.Code != http.StatusForbidden || cookieOf(rec, sessionCookie) != nil || e.users.count() != 0 {
		t.Fatalf("a user outside the list: status %d, users %d", rec.Code, e.users.count())
	}
	// The page names the login and the numeric id, so the administrator can copy the id.
	body := rec.Body.String()
	if !strings.Contains(body, "bob") || !strings.Contains(body, "2002") || !strings.Contains(body, "ARGUS_GITHUB_ALLOWED_USERS") {
		t.Errorf("page = %q", body)
	}
	if !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain") {
		t.Errorf("content type = %q", rec.Header().Get("Content-Type"))
	}
	// The log has the same facts and no secret, code or token.
	text := logs.String()
	if !strings.Contains(text, "github_id=2002") || !strings.Contains(text, "github_login=bob") {
		t.Errorf("log = %s", text)
	}
	for _, secret := range []string{ghClientSecret, "bob-code", "gho_fake_bob", "ghr_fake_bob", state} {
		if strings.Contains(text, secret) {
			t.Errorf("the log holds %q", secret)
		}
	}
	// The listed user signs in.
	f.addAccount("alice-code", alice)
	state, flow, _ = e.ghLoginStart(f, "")
	if rec := e.ghCallback(state, "alice-code", flow); rec.Code != http.StatusSeeOther {
		t.Errorf("the listed user: %d", rec.Code)
	}
}

func TestGitHubAllowlistByOrganisation(t *testing.T) {
	e, f := newGitHubEnv(t, nil, []int64{9001})
	f.orgs = []int64{12, 9001}
	f.addAccount("member", alice)
	state, flow, authURL := e.ghLoginStart(f, "")
	// Reading the organisations needs read:org, which is asked for because the list is set.
	if scope := authURL.Query().Get("scope"); !strings.Contains(" "+scope+" ", " read:org ") {
		t.Errorf("scope = %q", scope)
	}
	if rec := e.ghCallback(state, "member", flow); rec.Code != http.StatusSeeOther {
		t.Fatalf("member: %d, %s", rec.Code, rec.Body)
	}
	f.mu.Lock()
	f.orgs = []int64{12}
	f.mu.Unlock()
	f.addAccount("outsider", ghAccount{ID: 3003, Login: "carl", Emails: alice.Emails})
	state, flow, _ = e.ghLoginStart(f, "")
	rec := e.ghCallback(state, "outsider", flow)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "3003") || !strings.Contains(rec.Body.String(), "ARGUS_GITHUB_ALLOWED_ORGS") {
		t.Errorf("outsider: %d, %s", rec.Code, rec.Body)
	}
	if e.users.count() != 1 {
		t.Errorf("%d users", e.users.count())
	}
}

func TestGitHubWithBothListsEmptyLetsNobodyIn(t *testing.T) {
	e, f := newGitHubEnv(t, nil, nil)
	f.addAccount("c", alice)
	state, flow, _ := e.ghLoginStart(f, "")
	if rec := e.ghCallback(state, "c", flow); rec.Code != http.StatusForbidden || e.users.count() != 0 {
		t.Errorf("status %d, users %d", rec.Code, e.users.count())
	}
}

func TestGitHubSameEmailOnTwoIDsGivesTwoUsers(t *testing.T) {
	e, f := newGitHubEnv(t, []int64{1, 2}, nil)
	mail := []ghoauth.Email{{Email: "shared@example.com", Primary: true, Verified: true}}
	f.addAccount("c1", ghAccount{ID: 1, Login: "one", Emails: mail})
	f.addAccount("c2", ghAccount{ID: 2, Login: "two", Emails: mail})
	for _, code := range []string{"c1", "c2"} {
		state, flow, _ := e.ghLoginStart(f, "")
		if rec := e.ghCallback(state, code, flow); rec.Code != http.StatusSeeOther {
			t.Fatalf("%s: %d, %s", code, rec.Code, rec.Body)
		}
	}
	if e.users.count() != 2 {
		t.Fatalf("%d users for one email on two ids, want 2", e.users.count())
	}
	// The login of the first account changes: still the same user by id.
	f.addAccount("c3", ghAccount{ID: 1, Login: "one-renamed", Name: "One", Emails: mail})
	state, flow, _ := e.ghLoginStart(f, "")
	if rec := e.ghCallback(state, "c3", flow); rec.Code != http.StatusSeeOther {
		t.Fatal(rec.Code)
	}
	if e.users.count() != 2 {
		t.Fatalf("a renamed account made a third user: %d", e.users.count())
	}
}

func TestGitHubAccountWithoutAVerifiedEmailIsRefused(t *testing.T) {
	e, f := newGitHubEnv(t, []int64{5}, nil)
	f.addAccount("c", ghAccount{ID: 5, Login: "noemail", Emails: []ghoauth.Email{{Email: "x@example.com"}}})
	state, flow, _ := e.ghLoginStart(f, "")
	rec := e.ghCallback(state, "c", flow)
	if rec.Code != http.StatusForbidden || e.users.count() != 0 || !strings.Contains(rec.Body.String(), "verified email") {
		t.Errorf("status %d, users %d, body %s", rec.Code, e.users.count(), rec.Body)
	}
}

func TestGitHubNameFallsBackToTheLogin(t *testing.T) {
	e, f := newGitHubEnv(t, []int64{5}, nil)
	f.addAccount("c", ghAccount{ID: 5, Login: "just-login", Emails: alice.Emails})
	state, flow, _ := e.ghLoginStart(f, "")
	if rec := e.ghCallback(state, "c", flow); rec.Code != http.StatusSeeOther {
		t.Fatal(rec.Code)
	}
	if got := e.users.githubLogins[0].Name; got != "just-login" {
		t.Errorf("name = %q", got)
	}
}

func TestGitHubRemovedUserCookieIsRefusedAndASignInBringsTheUserBack(t *testing.T) {
	e, f := newGitHubEnv(t, []int64{alice.ID}, nil)
	f.addAccount("c1", alice)
	state, flow, _ := e.ghLoginStart(f, "")
	rec := e.ghCallback(state, "c1", flow)
	session := cookieOf(rec, sessionCookie)
	if e.do(http.MethodGet, "/api/v1/me", "", nil, session).Code != http.StatusOK {
		t.Fatal("the session does not work")
	}
	e.users.remove("user-1")
	if rec := e.do(http.MethodGet, "/api/v1/me", "", nil, session); rec.Code != http.StatusUnauthorized {
		t.Errorf("the cookie of a removed user: %d", rec.Code)
	}
	// Back on the allowlist: the next sign-in reactivates.
	f.addAccount("c2", alice)
	state, flow, _ = e.ghLoginStart(f, "")
	rec = e.ghCallback(state, "c2", flow)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("sign in after the return: %d, %s", rec.Code, rec.Body)
	}
	if e.do(http.MethodGet, "/api/v1/me", "", nil, cookieOf(rec, sessionCookie)).Code != http.StatusOK {
		t.Error("the new session does not work")
	}
}

func TestGitHubLoginFailuresGiveNoSession(t *testing.T) {
	e, f := newGitHubEnv(t, []int64{alice.ID}, nil)
	f.addAccount("c", alice)
	state, flow, _ := e.ghLoginStart(f, "")
	e.users.failLogin = context.DeadlineExceeded
	rec := e.ghCallback(state, "c", flow)
	if rec.Code != http.StatusInternalServerError || cookieOf(rec, sessionCookie) != nil || e.users.sessionCount() != 0 {
		t.Errorf("status %d, sessions %d", rec.Code, e.users.sessionCount())
	}
}

func TestGitHubConfigMatrix(t *testing.T) {
	f := newFakeGitHub(t)
	gh := f.client([]int64{1}, nil)
	p := newFakeProvider(t)
	cases := []struct {
		name string
		cfg  Config
		way  string
		err  bool
		// tokenIgnored is the expected OwnerTokenIgnored.
		tokenIgnored bool
	}{
		{"github", Config{PublicURL: testPublicURL, GitHub: gh, CookieKey: testCookieKey}, "github", false, false},
		{"github with an owner token", Config{PublicURL: testPublicURL, GitHub: gh, OwnerToken: testToken, CookieKey: testCookieKey}, "github", false, true},
		{"github with a short owner token", Config{PublicURL: testPublicURL, GitHub: gh, OwnerToken: "short", CookieKey: testCookieKey}, "github", false, true},
		{"github and oidc", Config{PublicURL: testPublicURL, GitHub: gh, OIDCIssuer: p.srv.URL, OIDCClientID: "x", CookieKey: testCookieKey}, "", true, false},
		{"github, oidc and a token", Config{PublicURL: testPublicURL, GitHub: gh, OIDCIssuer: p.srv.URL, OIDCClientID: "x", OwnerToken: testToken, CookieKey: testCookieKey}, "", true, false},
		{"github without a public url", Config{GitHub: gh, CookieKey: testCookieKey}, "", true, false},
		{"github with a group setting", Config{PublicURL: testPublicURL, GitHub: gh, OIDCRequiredGroup: "g", CookieKey: testCookieKey}, "", true, false},
		{"oidc", Config{PublicURL: testPublicURL, OIDCIssuer: p.srv.URL, OIDCClientID: "x", CookieKey: testCookieKey}, "oidc", false, false},
		{"owner token", Config{OwnerToken: testToken, CookieKey: testCookieKey}, "owner token", false, false},
		{"nothing", Config{CookieKey: testCookieKey}, "", true, false},
	}
	for _, c := range cases {
		a, err := New(c.cfg, newMemUsers(), nil)
		if (err != nil) != c.err {
			t.Errorf("%s: error %v, want error %v", c.name, err, c.err)
			continue
		}
		if err != nil {
			continue
		}
		if a.Way() != c.way || a.OwnerTokenIgnored() != c.tokenIgnored {
			t.Errorf("%s: way %q, token ignored %v", c.name, a.Way(), a.OwnerTokenIgnored())
		}
	}
	// With GitHub the owner token route is dead.
	e := newEnv(t, Config{PublicURL: testPublicURL, GitHub: gh, OwnerToken: testToken, CookieKey: testCookieKey}, nil)
	rec := e.do(http.MethodPost, "/auth/token", `{"token":"`+testToken+`"}`, nil)
	if rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed || cookieOf(rec, sessionCookie) != nil {
		t.Errorf("owner token next to GitHub: %d", rec.Code)
	}
	// A user store that cannot log GitHub users in is refused at the start.
	if _, err := New(Config{PublicURL: testPublicURL, GitHub: gh, CookieKey: testCookieKey}, plainUsers{newMemUsers()}, nil); err == nil {
		t.Error("New accepted a user store without GitHub logins")
	}
}

// plainUsers hides the method LoginGitHub of memUsers.
type plainUsers struct{ u *memUsers }

func (p plainUsers) LoginUser(ctx context.Context, in store.Identity, now time.Time) (store.User, error) {
	return p.u.LoginUser(ctx, in, now)
}
func (p plainUsers) CreateSession(ctx context.Context, id string, h []byte, exp time.Time) error {
	return p.u.CreateSession(ctx, id, h, exp)
}
func (p plainUsers) SessionUser(ctx context.Context, h []byte, now time.Time) (store.User, error) {
	return p.u.SessionUser(ctx, h, now)
}
func (p plainUsers) DeleteSession(ctx context.Context, h []byte) error {
	return p.u.DeleteSession(ctx, h)
}

func TestGitHubSignInNeedsTheRequiredScopes(t *testing.T) {
	with := func(acc ghAccount, scopes []string, noAnswer, noHeader bool) ghAccount {
		acc.Scopes, acc.NoScopeInAnswer, acc.NoScopeInHeader = scopes, noAnswer, noHeader
		return acc
	}
	cases := []struct {
		name     string
		orgs     []int64
		acc      ghAccount
		ok       bool
		missing  []string
		wantSave []string
	}{
		{"everything granted", nil, alice, true, nil, nil},
		{"without the optional signing key", nil, with(alice, []string{"repo", "user:email"}, false, false), true, nil, []string{"repo", "user:email"}},
		{"the scope user covers user:email", nil, with(alice, []string{"repo", "user"}, false, false), true, nil, nil},
		{"no repo", nil, with(alice, []string{"user:email"}, false, false), false, []string{"repo"}, nil},
		{"no user:email", nil, with(alice, []string{"repo", "write:ssh_signing_key"}, false, false), false, []string{"user:email"}, nil},
		{"neither repo nor user:email", nil, with(alice, []string{"write:ssh_signing_key"}, false, false), false, []string{"repo", "user:email"}, nil},
		{"no read:org with an organization list", []int64{9001}, with(alice, []string{"repo", "user:email"}, false, false), false, []string{"read:org"}, nil},
		{"read:org is not needed without an organization list", nil, with(alice, []string{"repo", "user:email"}, false, false), true, nil, nil},
		{"admin:org covers read:org", []int64{9001}, with(alice, []string{"repo", "user:email", "admin:org"}, false, false), true, nil, nil},
		{"no scope in the answer, the header confirms", nil, with(alice, nil, true, false), true, nil, nil},
		{"no scope in the answer, the header lacks repo", nil, with(alice, []string{"user:email"}, true, false), false, []string{"repo"}, nil},
		{"no scope anywhere", nil, with(alice, nil, true, true), false, []string{"repo", "user:email"}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e, f := newGitHubEnv(t, []int64{alice.ID}, c.orgs)
			f.orgs = []int64{9001}
			f.addAccount("c", c.acc)
			state, flow, _ := e.ghLoginStart(f, "")
			rec := e.ghCallback(state, "c", flow)
			if c.ok {
				if rec.Code != http.StatusSeeOther || e.users.count() != 1 {
					t.Fatalf("status %d, users %d, body %s", rec.Code, e.users.count(), rec.Body)
				}
				if c.wantSave != nil && !slices.Equal(e.users.githubLogins[0].Rec.Scopes, c.wantSave) {
					t.Errorf("stored scopes = %v", e.users.githubLogins[0].Rec.Scopes)
				}
				return
			}
			// No session, no user, no token stored, and a page that names what is missing.
			if rec.Code != http.StatusForbidden || cookieOf(rec, sessionCookie) != nil || e.users.count() != 0 ||
				len(e.users.githubLogins) != 0 || e.users.sessionCount() != 0 {
				t.Fatalf("status %d, users %d, logins %d", rec.Code, e.users.count(), len(e.users.githubLogins))
			}
			if !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain") {
				t.Errorf("content type = %q", rec.Header().Get("Content-Type"))
			}
			for _, m := range c.missing {
				if !strings.Contains(rec.Body.String(), m) {
					t.Errorf("the page does not name %q: %s", m, rec.Body)
				}
			}
			if strings.Contains(rec.Body.String(), "gho_") {
				t.Error("the page holds a token")
			}
		})
	}
}
