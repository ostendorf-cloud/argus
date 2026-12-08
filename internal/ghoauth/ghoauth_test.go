package ghoauth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestParseIDList(t *testing.T) {
	good := map[string][]int64{
		"":                              nil,
		"  ":                            nil,
		"1":                             {1},
		"70595012:some-name, 9919":      {70595012, 9919},
		"5:a,5:b,6":                     {5, 6},
		"7,,8,":                         {7, 8},
		" 12 : label with spaces , 13 ": {12, 13},
	}
	for in, want := range good {
		got, err := ParseIDList(in)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("ParseIDList(%q) = %v, %v, want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"abc", "1,x", "-4", "0", ":label", "1.5", "99999999999999999999"} {
		if got, err := ParseIDList(in); err == nil {
			t.Errorf("ParseIDList(%q) = %v, want an error", in, got)
		}
	}
}

func TestLoginScopes(t *testing.T) {
	f := newFakeGitHub(t)
	users := f.client([]int64{1}, nil)
	if got := users.LoginScopes(); !slices.Equal(got, []string{"repo", "user:email", "write:ssh_signing_key"}) {
		t.Errorf("scopes = %v", got)
	}
	// The scope read:org is asked for only with an organisation allowlist.
	orgs := f.client(nil, []int64{9})
	if got := orgs.LoginScopes(); !slices.Contains(got, "read:org") {
		t.Errorf("scopes with orgs = %v", got)
	}
	// A later authorization adds a scope, once.
	if got := users.LoginScopes("admin:repo_hook", "repo"); !slices.Equal(got, []string{"repo", "user:email", "write:ssh_signing_key", "admin:repo_hook"}) {
		t.Errorf("scopes with an extra one = %v", got)
	}
	// The call must not change the base list.
	if got := users.LoginScopes(); len(got) != 3 {
		t.Errorf("the base list changed: %v", got)
	}
}

func TestAuthorizeURLCarriesStateAndPKCE(t *testing.T) {
	f := newFakeGitHub(t)
	c := f.client([]int64{1}, nil)
	u, err := url.Parse(c.AuthorizeURL("https://argus.example/auth/github/callback", "the-state", "the-verifier", c.LoginScopes()))
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if u.Path != "/login/oauth/authorize" || q.Get("client_id") != "Iv-fake-id" || q.Get("state") != "the-state" ||
		q.Get("redirect_uri") != "https://argus.example/auth/github/callback" || q.Get("code_challenge_method") != "S256" ||
		q.Get("code_challenge") != Challenge("the-verifier") || q.Get("scope") != "repo user:email write:ssh_signing_key" {
		t.Errorf("url = %s", u)
	}
	// RFC 7636 appendix B: the challenge of a known verifier.
	if got := Challenge("dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"); got != "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM" {
		t.Errorf("challenge = %s", got)
	}
	if strings.Contains(u.String(), "fake-client-secret") {
		t.Error("the secret is in the authorize URL")
	}
}

func TestExchangeAnswers(t *testing.T) {
	f := newFakeGitHub(t)
	c := f.client([]int64{1}, nil)
	ctx := context.Background()
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

	f.addCode("code-1", Account{ID: 1, Login: "a"}, true)
	g, err := c.Exchange(ctx, "code-1", "https://argus.example/cb", "verifier-1", now)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(g.Access, "gho_") || g.Refresh == "" || g.ExpiresAt == nil || !g.ExpiresAt.Equal(now.Add(28800*time.Second)) ||
		g.RefreshExpiresAt == nil || !g.RefreshExpiresAt.Equal(now.Add(15724800*time.Second)) || !slices.Equal(g.Scopes, []string{"repo", "user:email"}) {
		t.Fatalf("grant = %+v", g)
	}
	f.mu.Lock()
	form := f.lastForm
	f.mu.Unlock()
	if form["code_verifier"] != "verifier-1" || form["redirect_uri"] != "https://argus.example/cb" || form["code"] != "code-1" {
		t.Errorf("form = %v", form)
	}

	// The same code a second time: GitHub answers with an error, the client says permanent.
	_, err = c.Exchange(ctx, "code-1", "https://argus.example/cb", "verifier-1", now)
	var oe *OAuthError
	if !errors.As(err, &oe) || oe.Code != "bad_verification_code" || errors.Is(err, ErrTemporary) {
		t.Errorf("replayed code: %v", err)
	}
	if err != nil && strings.Contains(err.Error(), "fake-client-secret") {
		t.Error("the secret is in the error")
	}

	// An OAuth app without expiring tokens: no refresh token, no end.
	f.addCode("code-2", Account{ID: 1, Login: "a"}, false)
	g, err = c.Exchange(ctx, "code-2", "https://argus.example/cb", "v", now)
	if err != nil || g.Refresh != "" || g.ExpiresAt != nil || g.RefreshExpiresAt != nil || g.Access == "" {
		t.Errorf("non-expiring grant = %+v, %v", g, err)
	}
}

func TestTokenEndpointFailuresAreTemporaryOrPermanent(t *testing.T) {
	ctx := context.Background()
	serve := func(status int, body string) *Client {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}))
		t.Cleanup(srv.Close)
		c, err := New(Config{ClientID: "i", ClientSecret: "s", WebBase: srv.URL, APIBase: srv.URL}, srv.Client())
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	cases := []struct {
		name      string
		status    int
		body      string
		temporary bool
	}{
		{"5xx", 502, `{"error":"x"}`, true},
		{"not JSON", 200, `<html>`, true},
		{"oauth error with 200", 200, `{"error":"bad_refresh_token"}`, false},
		{"oauth error with 400", 400, `{"error":"bad_refresh_token"}`, false},
		{"no token in a good answer", 200, `{"token_type":"bearer"}`, false},
	}
	for _, c := range cases {
		_, err := serve(c.status, c.body).Refresh(ctx, "ghr_fake", time.Now())
		if err == nil || errors.Is(err, ErrTemporary) != c.temporary {
			t.Errorf("%s: err = %v, temporary %v", c.name, err, c.temporary)
		}
	}
	// A network error is temporary.
	dead := httptest.NewServer(http.NotFoundHandler())
	base := dead.URL
	dead.Close()
	c, _ := New(Config{ClientID: "i", ClientSecret: "s", WebBase: base, APIBase: base}, nil)
	if _, err := c.Refresh(ctx, "ghr_fake", time.Now()); !errors.Is(err, ErrTemporary) {
		t.Errorf("network error: %v", err)
	}
}

func TestAllowedByUserIDAndByOrganisation(t *testing.T) {
	f := newFakeGitHub(t)
	ctx := context.Background()
	f.accounts["gho_fake_t"] = Account{ID: 5, Login: "x"}
	f.orgs = []int64{300, 400}

	// On the user list: no call is needed, even for a token GitHub does not know.
	c := f.client([]int64{5}, nil)
	if ok, err := c.Allowed(ctx, "gho_unknown", 5); err != nil || !ok {
		t.Errorf("listed user: %v, %v", ok, err)
	}
	// Not on the list and no organisation list: nobody.
	if ok, err := c.Allowed(ctx, "gho_fake_t", 6); err != nil || ok {
		t.Errorf("unlisted user: %v, %v", ok, err)
	}
	// An organisation of the list.
	c = f.client([]int64{1}, []int64{400, 999})
	if ok, err := c.Allowed(ctx, "gho_fake_t", 6); err != nil || !ok {
		t.Errorf("member of a listed organisation: %v, %v", ok, err)
	}
	// An organisation that is not on the list.
	c = f.client(nil, []int64{999})
	if ok, err := c.Allowed(ctx, "gho_fake_t", 6); err != nil || ok {
		t.Errorf("member of another organisation: %v, %v", ok, err)
	}
	// Both lists empty: nobody, and no call.
	c = f.client(nil, nil)
	if ok, err := c.Allowed(ctx, "gho_fake_t", 5); err != nil || ok {
		t.Errorf("empty lists: %v, %v", ok, err)
	}
	// The organisation list cannot be read: an error, not a refusal.
	c = f.client(nil, []int64{400})
	f.mu.Lock()
	f.apiStatus = 503
	f.mu.Unlock()
	if _, err := c.Allowed(ctx, "gho_fake_t", 6); !errors.Is(err, ErrTemporary) {
		t.Errorf("GitHub down: %v", err)
	}
	f.mu.Lock()
	f.apiStatus = 0
	f.mu.Unlock()
	if _, err := c.Allowed(ctx, "gho_unknown", 6); !errors.Is(err, ErrBadToken) {
		t.Errorf("bad token: %v", err)
	}
}

func TestEmailsAndTheDefault(t *testing.T) {
	f := newFakeGitHub(t)
	ctx := context.Background()
	f.accounts["gho_fake_t"] = Account{ID: 5, Login: "x"}
	f.emails = []Email{
		{Email: "unverified@example.com", Verified: false},
		{Email: "me@example.com", Primary: true, Verified: true},
		{Email: "5+me@users.noreply.github.com", Verified: true},
	}
	c := f.client([]int64{5}, nil)
	list, err := c.Emails(ctx, "gho_fake_t")
	if err != nil || len(list) != 2 {
		t.Fatalf("emails = %v, %v", list, err)
	}
	// The noreply address is the default, not the primary one.
	if got := DefaultEmail(list); got != "5+me@users.noreply.github.com" {
		t.Errorf("default = %q", got)
	}
	// Without a noreply address the primary one is the default.
	if got := DefaultEmail(list[:1]); got != "me@example.com" {
		t.Errorf("default without noreply = %q", got)
	}
	if DefaultEmail(nil) != "" {
		t.Error("an empty list has a default")
	}
	if got := (Account{Login: "login", Name: "  "}).CommitName(); got != "login" {
		t.Errorf("name without a profile name = %q", got)
	}
	if got := (Account{Login: "login", Name: "A Name"}).CommitName(); got != "A Name" {
		t.Errorf("name = %q", got)
	}
}
