package auth

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
)

// signedInAlice signs alice in and returns her session cookie.
func signedInAlice(t *testing.T, e *env, f *fakeGitHub) *http.Cookie {
	t.Helper()
	f.addAccount("first-code", alice)
	state, flow, _ := e.ghLoginStart(f, "")
	rec := e.ghCallback(state, "first-code", flow)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("login: %d %s", rec.Code, rec.Body)
	}
	return cookieOf(rec, sessionCookie)
}

// scopeStart opens the second authorization with a session.
func (e *env) scopeStart(f *fakeGitHub, session *http.Cookie, query string) (*http.Cookie, *url.URL, int) {
	e.t.Helper()
	var cookies []*http.Cookie
	if session != nil {
		cookies = append(cookies, session)
	}
	rec := e.do(http.MethodGet, "/auth/github/scope?"+query, "", nil, cookies...)
	if rec.Code != http.StatusFound {
		return nil, nil, rec.Code
	}
	u, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		e.t.Fatal(err)
	}
	f.mu.Lock()
	f.challenge = u.Query().Get("code_challenge")
	f.mu.Unlock()
	return cookieOf(rec, flowCookie), u, rec.Code
}

func TestTheSecondAuthorizationAddsOneScopeAndComesBack(t *testing.T) {
	e, f := newGitHubEnv(t, []int64{alice.ID}, nil)
	session := signedInAlice(t, e, f)

	flow, u, code := e.scopeStart(f, session, "scope="+url.QueryEscape("admin:repo_hook")+"&next="+url.QueryEscape("/en-US/repositories?webhook=r1"))
	if code != http.StatusFound || flow == nil {
		t.Fatalf("scope start: %d", code)
	}
	q := u.Query()
	// The same flow as the login: state, PKCE, the callback of the login, and the login scopes plus one.
	if u.Path != "/login/oauth/authorize" || q.Get("redirect_uri") != testPublicURL+"/auth/github/callback" ||
		q.Get("code_challenge_method") != "S256" || len(q.Get("state")) < 40 ||
		q.Get("scope") != "repo user:email write:ssh_signing_key admin:repo_hook" {
		t.Fatalf("authorization URL = %s", u)
	}

	// The user grants the scope: the account answers with it.
	again := alice
	again.Scopes = []string{"repo", "user:email", "write:ssh_signing_key", "admin:repo_hook"}
	f.addAccount("second-code", again)
	rec := e.ghCallback(q.Get("state"), "second-code", flow)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/en-US/repositories?webhook=r1" {
		t.Fatalf("callback: %d, location %q, body %s", rec.Code, rec.Header().Get("Location"), rec.Body)
	}
	sum := sha256.Sum256([]byte(f.verifiers[len(f.verifiers)-1]))
	if base64.RawURLEncoding.EncodeToString(sum[:]) != f.challenge {
		t.Error("the verifier of the exchange does not match the challenge")
	}
	// The user is the same, and the stored token carries the new scope.
	if e.users.count() != 1 || len(e.users.githubLogins) != 2 {
		t.Fatalf("%d users, %d logins", e.users.count(), len(e.users.githubLogins))
	}
	last := e.users.githubLogins[1]
	if last.Identity.Subject != "1001" || !slices.Contains(last.Rec.Scopes, "admin:repo_hook") {
		t.Errorf("stored login = %+v", last)
	}
}

func TestADeniedSecondAuthorizationComesBackWithAMark(t *testing.T) {
	e, f := newGitHubEnv(t, []int64{alice.ID}, nil)
	session := signedInAlice(t, e, f)
	query := "scope=" + url.QueryEscape("admin:repo_hook") + "&next=" + url.QueryEscape("/en-US/repositories?webhook=r1")

	// The user allows the login but not the new scope.
	flow, u, code := e.scopeStart(f, session, query)
	if code != http.StatusFound {
		t.Fatal(code)
	}
	plain := alice
	plain.Scopes = []string{"repo", "user:email", "write:ssh_signing_key"}
	f.addAccount("no-scope-code", plain)
	rec := e.ghCallback(u.Query().Get("state"), "no-scope-code", flow)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/en-US/repositories?scope_denied=1&webhook=r1" {
		t.Fatalf("callback without the scope: %d, location %q", rec.Code, rec.Header().Get("Location"))
	}

	// The user denies the whole request on the consent page of GitHub.
	flow, u, code = e.scopeStart(f, session, query)
	if code != http.StatusFound {
		t.Fatal(code)
	}
	target := "/auth/github/callback?error=access_denied&state=" + url.QueryEscape(u.Query().Get("state"))
	rec = e.do(http.MethodGet, target, "", nil, flow)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/en-US/repositories?scope_denied=1&webhook=r1" {
		t.Fatalf("callback after a denial: %d, location %q, body %s", rec.Code, rec.Header().Get("Location"), rec.Body)
	}

	// A plain login that GitHub refuses stays an error page.
	state, loginFlow, _ := e.ghLoginStart(f, "")
	rec = e.do(http.MethodGet, "/auth/github/callback?error=access_denied&state="+url.QueryEscape(state), "", nil, loginFlow)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("a denied login = %d", rec.Code)
	}
}

func TestTheSecondAuthorizationNeedsASessionAndAKnownScope(t *testing.T) {
	e, f := newGitHubEnv(t, []int64{alice.ID}, nil)
	query := "scope=" + url.QueryEscape("admin:repo_hook")
	if _, _, code := e.scopeStart(f, nil, query); code != http.StatusUnauthorized {
		t.Errorf("without a session: %d", code)
	}
	session := signedInAlice(t, e, f)
	for _, bad := range []string{"", "scope=repo", "scope=" + url.QueryEscape("delete_repo"), "scope=" + url.QueryEscape("admin:repo_hook admin:org")} {
		if _, _, code := e.scopeStart(f, session, bad); code != http.StatusBadRequest {
			t.Errorf("%q: %d", bad, code)
		}
	}
	// The next path is local only.
	flow, _, code := e.scopeStart(f, session, query+"&next="+url.QueryEscape("https://evil.example/"))
	if code != http.StatusFound {
		t.Fatal(code)
	}
	granting := alice
	granting.Scopes = []string{"repo", "user:email", "write:ssh_signing_key", "admin:repo_hook"}
	f.addAccount("c", granting)
	state := f.lastState(t, e, session, query+"&next="+url.QueryEscape("//evil.example"))
	rec := e.ghCallback(state.state, "c", state.flow)
	if rec.Header().Get("Location") != "/" {
		t.Errorf("redirect to %q", rec.Header().Get("Location"))
	}
	_ = flow
}

// scopeFlow is a started second authorization.
type scopeFlow struct {
	state string
	flow  *http.Cookie
}

// lastState starts the second authorization again and returns its state and cookie.
func (f *fakeGitHub) lastState(t *testing.T, e *env, session *http.Cookie, query string) scopeFlow {
	t.Helper()
	flow, u, code := e.scopeStart(f, session, query)
	if code != http.StatusFound {
		t.Fatalf("scope start: %d", code)
	}
	return scopeFlow{state: u.Query().Get("state"), flow: flow}
}

func TestTheSecondAuthorizationRefusesAnotherAccount(t *testing.T) {
	e, f := newGitHubEnv(t, []int64{alice.ID, 2002}, nil)
	session := signedInAlice(t, e, f)
	flow, u, code := e.scopeStart(f, session, "scope="+url.QueryEscape("admin:repo_hook"))
	if code != http.StatusFound {
		t.Fatal(code)
	}
	// The browser of GitHub is signed in as bob.
	bob := ghAccount{ID: 2002, Login: "bob", Name: "Bob", Emails: alice.Emails}
	f.addAccount("bobs-code", bob)
	rec := e.ghCallback(u.Query().Get("state"), "bobs-code", flow)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "another account") {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body)
	}
	if cookieOf(rec, sessionCookie) != nil || e.users.count() != 1 || len(e.users.githubLogins) != 1 {
		t.Errorf("a wrong account changed something: users %d, logins %d", e.users.count(), len(e.users.githubLogins))
	}
}

func TestTheSecondAuthorizationExistsOnlyWithGitHub(t *testing.T) {
	e := newEnv(t, Config{OwnerToken: strings.Repeat("t", 40), CookieKey: testCookieKey}, nil)
	rec := e.do(http.MethodGet, "/auth/github/scope?scope=admin%3Arepo_hook", "", nil)
	if rec.Code != http.StatusNotFound {
		t.Errorf("status %d", rec.Code)
	}
}
