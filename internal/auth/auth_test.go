package auth

import (
	"bytes"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
)

const (
	testPublicURL = "https://argus.example"
	testClientID  = "argus"
	testSecret    = "client secret/with+odd chars"
	testToken     = "0123456789abcdef0123456789abcdef-owner"
	ownerSub      = "8c2f1c0e-owner"
	ownerEmail    = "owner@example.com"
)

var testCookieKey = bytes.Repeat([]byte{7}, 32)

var b64 = base64.RawURLEncoding

// testKeys are generated once, RSA key generation is slow under the race detector.
var testKeys = sync.OnceValue(func() [2]*rsa.PrivateKey {
	var keys [2]*rsa.PrivateKey
	for i := range keys {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			panic(err)
		}
		keys[i] = key
	}
	return keys
})

// fakeProvider is an OIDC provider with discovery, key set and token endpoint. The test
// plays the browser and the authorization endpoint itself.
type fakeProvider struct {
	t   *testing.T
	srv *httptest.Server

	mu sync.Mutex
	// key signs the ID tokens, kid names it in the key set.
	key *rsa.PrivateKey
	kid string
	// issuer overrides the issuer of the discovery document.
	issuer string
	// authMethods is token_endpoint_auth_methods_supported.
	authMethods []string
	// clientAuth is how the token endpoint expects the client: basic, post or none.
	clientAuth string
	// nonce and challenge are what the authorization request carried.
	nonce     string
	challenge string
	// mutate changes the claims of the next ID token.
	mutate func(claims map[string]any)
	// token replaces the ID token entirely when set.
	token func(claims map[string]any) string

	// userinfo, when set, makes the provider list a userinfo endpoint. It returns the claims of
	// the answer. userinfoAuth is the Authorization header the endpoint saw last.
	userinfo     func() map[string]any
	userinfoAuth string

	keyFetches     int
	tokenRequests  int
	discoveryCalls int
}

func (p *fakeProvider) userinfoEndpoint(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.userinfoAuth = r.Header.Get("Authorization")
	if p.userinfo == nil || p.userinfoAuth != "Bearer at" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	_ = json.NewEncoder(w).Encode(p.userinfo())
}

func newFakeProvider(t *testing.T) *fakeProvider {
	t.Helper()
	p := &fakeProvider{t: t, key: testKeys()[0], kid: "key-1", clientAuth: "basic"}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", p.discovery)
	mux.HandleFunc("GET /keys", p.keySet)
	mux.HandleFunc("POST /token", p.tokenEndpoint)
	mux.HandleFunc("GET /userinfo", p.userinfoEndpoint)
	p.srv = httptest.NewServer(mux)
	t.Cleanup(p.srv.Close)
	return p
}

func (p *fakeProvider) discovery(w http.ResponseWriter, _ *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.discoveryCalls++
	issuer := p.issuer
	if issuer == "" {
		issuer = p.srv.URL
	}
	doc := map[string]any{
		"issuer":                 issuer,
		"authorization_endpoint": p.srv.URL + "/authorize?kc_idp_hint=x",
		"token_endpoint":         p.srv.URL + "/token",
		"jwks_uri":               p.srv.URL + "/keys",
	}
	if p.authMethods != nil {
		doc["token_endpoint_auth_methods_supported"] = p.authMethods
	}
	if p.userinfo != nil {
		doc["userinfo_endpoint"] = p.srv.URL + "/userinfo"
	}
	_ = json.NewEncoder(w).Encode(doc)
}

func (p *fakeProvider) keySet(w http.ResponseWriter, _ *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.keyFetches++
	_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{
		{"kty": "EC", "kid": "ec-key", "crv": "P-256"},
		{
			"kty": "RSA", "use": "sig", "alg": "RS256", "kid": p.kid,
			"n": b64.EncodeToString(p.key.N.Bytes()),
			"e": b64.EncodeToString(big.NewInt(int64(p.key.E)).Bytes()),
		},
	}})
}

func (p *fakeProvider) tokenEndpoint(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tokenRequests++
	fail := func(code string) {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": code, "error_description": "secret detail"})
	}
	if err := r.ParseForm(); err != nil {
		fail("invalid_request")
		return
	}
	user, pass, hasBasic := r.BasicAuth()
	switch p.clientAuth {
	case "basic":
		if !hasBasic || user != url.QueryEscape(testClientID) || pass != url.QueryEscape(testSecret) || r.PostForm.Has("client_secret") {
			fail("invalid_client")
			return
		}
	case "post":
		if hasBasic || r.PostForm.Get("client_id") != testClientID || r.PostForm.Get("client_secret") != testSecret {
			fail("invalid_client")
			return
		}
	case "none":
		if hasBasic || r.PostForm.Get("client_id") != testClientID || r.PostForm.Has("client_secret") {
			fail("invalid_client")
			return
		}
	}
	challenge := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	if r.PostForm.Get("grant_type") != "authorization_code" ||
		r.PostForm.Get("code") != "good-code" ||
		r.PostForm.Get("redirect_uri") != testPublicURL+"/auth/callback" ||
		b64.EncodeToString(challenge[:]) != p.challenge {
		fail("invalid_grant")
		return
	}
	now := time.Now()
	claims := map[string]any{
		"iss":            p.srv.URL,
		"sub":            ownerSub,
		"aud":            testClientID,
		"exp":            now.Add(5 * time.Minute).Unix(),
		"iat":            now.Unix(),
		"nonce":          p.nonce,
		"email":          ownerEmail,
		"email_verified": true,
		"name":           "Olivia Owner",
	}
	if p.mutate != nil {
		p.mutate(claims)
	}
	token := ""
	if p.token != nil {
		token = p.token(claims)
	} else {
		token = signRS256(p.t, p.key, map[string]any{"alg": "RS256", "typ": "JWT", "kid": p.kid}, claims)
	}
	_ = json.NewEncoder(w).Encode(map[string]string{"id_token": token, "access_token": "at", "token_type": "Bearer"})
}

func jwtInput(t *testing.T, header, claims map[string]any) string {
	t.Helper()
	h, err := json.Marshal(header)
	if err != nil {
		t.Fatal(err)
	}
	c, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	return b64.EncodeToString(h) + "." + b64.EncodeToString(c)
}

func signRS256(t *testing.T, key *rsa.PrivateKey, header, claims map[string]any) string {
	t.Helper()
	input := jwtInput(t, header, claims)
	digest := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return input + "." + b64.EncodeToString(sig)
}

// env is an Auth behind a mux, with a route that needs the owner.
type env struct {
	t     *testing.T
	auth  *Auth
	mux   *http.ServeMux
	p     *fakeProvider
	users *memUsers
}

func oidcConfig(p *fakeProvider) Config {
	return Config{
		PublicURL:        testPublicURL,
		OIDCIssuer:       p.srv.URL,
		OIDCClientID:     testClientID,
		OIDCClientSecret: testSecret,
		CookieKey:        testCookieKey,
	}
}

func newEnv(t *testing.T, cfg Config, p *fakeProvider) *env {
	t.Helper()
	var hc *http.Client
	if p != nil {
		hc = p.srv.Client()
	}
	users := newMemUsers()
	a, err := New(cfg, users, hc)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	mux := http.NewServeMux()
	a.Register(mux)
	mux.Handle("/api/v1/me", a.Require(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, ok := UserFrom(r.Context())
		if !ok {
			t.Error("Require stored no user")
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"id": user.ID, "kind": user.Kind, "subject": user.Subject,
			"name": user.Name, "workspace": user.WorkspaceID})
	})))
	return &env{t: t, auth: a, mux: mux, p: p, users: users}
}

// do sends one request with the given cookies.
func (e *env) do(method, target, body string, header map[string]string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	for k, v := range header {
		req.Header.Set(k, v)
	}
	for _, c := range cookies {
		req.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value})
	}
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	return rec
}

func cookieOf(rec *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// startLogin opens /auth/login, plays the authorization endpoint and returns the state
// and the login cookie.
func (e *env) startLogin() (string, *http.Cookie) {
	e.t.Helper()
	rec := e.do(http.MethodGet, "/auth/login", "", nil)
	if rec.Code != http.StatusFound {
		e.t.Fatalf("login: status %d, body %s", rec.Code, rec.Body)
	}
	target, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		e.t.Fatal(err)
	}
	q := target.Query()
	e.p.mu.Lock()
	e.p.nonce = q.Get("nonce")
	e.p.challenge = q.Get("code_challenge")
	e.p.mu.Unlock()
	c := cookieOf(rec, flowCookie)
	if c == nil {
		e.t.Fatal("login set no cookie")
	}
	return q.Get("state"), c
}

// login runs the whole flow and returns the response of the callback.
func (e *env) login() *httptest.ResponseRecorder {
	e.t.Helper()
	state, c := e.startLogin()
	return e.do(http.MethodGet, "/auth/callback?code=good-code&state="+url.QueryEscape(state), "", nil, c)
}

func TestNewValidates(t *testing.T) {
	good := Config{
		PublicURL:    testPublicURL,
		OIDCIssuer:   "https://keycloak.example/realms/main",
		OIDCClientID: testClientID,
		OwnerToken:   testToken,
		CookieKey:    testCookieKey,
	}
	cases := []struct {
		name   string
		change func(*Config)
		ok     bool
	}{
		{"oidc with an owner token next to it", func(*Config) {}, true},
		{"token only", func(c *Config) { *c = Config{OwnerToken: testToken, CookieKey: testCookieKey} }, true},
		{"oidc only", func(c *Config) { c.OwnerToken = "" }, true},
		{"oidc with a group", func(c *Config) { c.OIDCRequiredGroup = "argus"; c.OIDCGroupsClaim = "roles" }, true},
		{"a group without oidc", func(c *Config) {
			*c = Config{OwnerToken: testToken, CookieKey: testCookieKey, OIDCRequiredGroup: "argus"}
		}, false},
		{"no login way", func(c *Config) { c.OIDCIssuer = ""; c.OwnerToken = "" }, false},
		// A short token is dead next to OIDC, so it is not checked there.
		{"short token without oidc", func(c *Config) { c.OIDCIssuer = ""; c.OwnerToken = strings.Repeat("a", 31) }, false},
		{"short cookie key", func(c *Config) { c.CookieKey = make([]byte, 31) }, false},
		{"no cookie key", func(c *Config) { c.CookieKey = nil }, false},
		{"oidc without client id", func(c *Config) { c.OIDCClientID = "" }, false},
		{"oidc without public url", func(c *Config) { c.PublicURL = "" }, false},
		{"public url without scheme", func(c *Config) { c.PublicURL = "argus.example" }, false},
		{"issuer without scheme", func(c *Config) { c.OIDCIssuer = "keycloak.example" }, false},
	}
	for _, c := range cases {
		cfg := good
		c.change(&cfg)
		a, err := New(cfg, newMemUsers(), nil)
		if (err == nil) != c.ok {
			t.Errorf("%s: error %v, want ok %t", c.name, err, c.ok)
		}
		if (a == nil) != (err != nil) {
			t.Errorf("%s: Auth and error do not match", c.name)
		}
	}
	if _, err := New(good, nil, nil); err == nil {
		t.Error("New accepted a missing user store")
	}
}

func TestOneLoginWayPerInstallation(t *testing.T) {
	p := newFakeProvider(t)
	both := oidcConfig(p)
	both.OwnerToken = testToken
	e := newEnv(t, both, p)
	if e.auth.Way() != "oidc" || !e.auth.OwnerTokenIgnored() {
		t.Fatalf("way %q, token ignored %v", e.auth.Way(), e.auth.OwnerTokenIgnored())
	}
	// The owner token is dead: the route does not exist and no session comes of it.
	rec := e.do(http.MethodPost, "/auth/token", `{"token":"`+testToken+`"}`, nil)
	if rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("owner token with OIDC configured: status %d", rec.Code)
	}
	if cookieOf(rec, sessionCookie) != nil || e.users.count() != 0 {
		t.Error("the owner token gave a session while OIDC is configured")
	}
	// Without OIDC the owner token is the way, and the OIDC routes are not there.
	only := newEnv(t, Config{OwnerToken: testToken, CookieKey: testCookieKey}, nil)
	if only.auth.Way() != "owner token" || only.auth.OwnerTokenIgnored() {
		t.Fatalf("way %q, token ignored %v", only.auth.Way(), only.auth.OwnerTokenIgnored())
	}
	if rec := only.do(http.MethodGet, "/auth/login", "", nil); rec.Code != http.StatusNotFound {
		t.Errorf("OIDC login route without OIDC: status %d", rec.Code)
	}
	if rec := only.do(http.MethodPost, "/auth/token", `{"token":"`+testToken+`"}`, nil); rec.Code != http.StatusNoContent {
		t.Errorf("owner token login: status %d", rec.Code)
	}
}

func TestAuthConfig(t *testing.T) {
	p := newFakeProvider(t)
	both := oidcConfig(p)
	both.OwnerToken = testToken
	cases := []struct {
		cfg  Config
		want api.AuthConfig
	}{
		// One way only: with OIDC the owner token is ignored.
		{both, api.AuthConfig{OIDC: true}},
		{oidcConfig(p), api.AuthConfig{OIDC: true}},
		{Config{OwnerToken: testToken, CookieKey: testCookieKey}, api.AuthConfig{Token: true}},
	}
	for _, c := range cases {
		rec := newEnv(t, c.cfg, p).do(http.MethodGet, "/auth/config", "", nil)
		var got api.AuthConfig
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if rec.Code != http.StatusOK || got != c.want {
			t.Errorf("status %d, config %+v, want %+v", rec.Code, got, c.want)
		}
	}
	if p.discoveryCalls != 0 {
		t.Error("the config route contacted the issuer")
	}
}

func TestOIDCLogin(t *testing.T) {
	p := newFakeProvider(t)
	e := newEnv(t, oidcConfig(p), p)

	// The redirect to the provider.
	rec := e.do(http.MethodGet, "/auth/login", "", nil)
	if rec.Code != http.StatusFound {
		t.Fatalf("login: status %d", rec.Code)
	}
	target, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	q := target.Query()
	if got := target.Scheme + "://" + target.Host + target.Path; got != p.srv.URL+"/authorize" {
		t.Errorf("redirect to %s", got)
	}
	for key, want := range map[string]string{
		"response_type":         "code",
		"client_id":             testClientID,
		"redirect_uri":          testPublicURL + "/auth/callback",
		"code_challenge_method": "S256",
		"kc_idp_hint":           "x",
	} {
		if q.Get(key) != want {
			t.Errorf("%s is %q, want %q", key, q.Get(key), want)
		}
	}
	if !strings.Contains(" "+q.Get("scope")+" ", " openid ") {
		t.Errorf("scope %q lacks openid", q.Get("scope"))
	}
	for _, key := range []string{"state", "nonce", "code_challenge"} {
		if len(q.Get(key)) < 43 {
			t.Errorf("%s is too short: %q", key, q.Get(key))
		}
	}
	flow := cookieOf(rec, flowCookie)
	if flow == nil {
		t.Fatal("no login cookie")
	}
	if !flow.HttpOnly || !flow.Secure || flow.SameSite != http.SameSiteLaxMode || flow.MaxAge != 600 {
		t.Errorf("login cookie attributes: %+v", flow)
	}
	// The verifier stays in the cookie, only its hash goes to the provider.
	var stored loginFlow
	if !unseal(e.auth.flowKey, flow.Value, &stored) {
		t.Fatal("the login cookie does not verify")
	}
	sum := sha256.Sum256([]byte(stored.Verifier))
	if b64.EncodeToString(sum[:]) != q.Get("code_challenge") {
		t.Error("the challenge is not the S256 hash of the verifier")
	}
	if strings.Contains(target.RawQuery, stored.Verifier) {
		t.Error("the verifier went to the provider")
	}

	// The callback.
	rec = e.login()
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/" {
		t.Fatalf("callback: status %d, location %q, body %s", rec.Code, rec.Header().Get("Location"), rec.Body)
	}
	if c := cookieOf(rec, flowCookie); c == nil || c.MaxAge >= 0 {
		t.Errorf("the callback did not clear the login cookie: %+v", c)
	}
	sess := cookieOf(rec, sessionCookie)
	if sess == nil {
		t.Fatal("no session cookie")
	}
	if sess.Name != "argus_session" || !sess.HttpOnly || !sess.Secure || sess.SameSite != http.SameSiteLaxMode ||
		sess.Path != "/" || sess.MaxAge != 30*24*3600 {
		t.Errorf("session cookie attributes: %+v", sess)
	}

	// The cookie holds only a random id. The database has its hash and nothing else.
	if raw, err := b64.DecodeString(sess.Value); err != nil || len(raw) != 32 {
		t.Errorf("session value %q is not 32 random bytes", sess.Value)
	}
	if strings.Contains(sess.Value, ownerSub) || strings.Contains(sess.Value, ".") {
		t.Errorf("session value %q carries claims", sess.Value)
	}
	e.users.mu.Lock()
	rows := len(e.users.sessions)
	_, hashStored := e.users.sessions[hex.EncodeToString(hashSession(sess.Value))]
	_, storedClear := e.users.sessions[hex.EncodeToString([]byte(sess.Value))]
	e.users.mu.Unlock()
	if rows != 1 || !hashStored || storedClear {
		t.Errorf("session rows %d, hash stored %v, clear id stored %v", rows, hashStored, storedClear)
	}

	// The session opens the owner API. The user is found by issuer and subject.
	rec = e.do(http.MethodGet, "/api/v1/me", "", nil, sess)
	var me map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &me); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK || me["kind"] != "oidc" || me["subject"] != ownerSub || me["name"] != "Olivia Owner" || me["workspace"] == "" {
		t.Errorf("me: status %d, %+v", rec.Code, me)
	}
	if u := e.users.users["oidc|"+p.srv.URL+"|"+ownerSub]; u == nil {
		t.Errorf("no user for issuer and subject: %+v", e.users.users)
	}

	// Discovery and key set are cached over logins. The same account is the same user.
	if rec := e.login(); rec.Code != http.StatusSeeOther {
		t.Fatalf("second login: status %d", rec.Code)
	}
	if e.users.count() != 1 {
		t.Errorf("a second login made %d users", e.users.count())
	}
	if p.discoveryCalls != 1 || p.keyFetches != 1 {
		t.Errorf("%d discovery calls and %d key fetches, want one each", p.discoveryCalls, p.keyFetches)
	}
}

func TestOIDCClientAuthentication(t *testing.T) {
	cases := []struct {
		name    string
		methods []string
		expect  string
		secret  string
	}{
		{"basic by default", nil, "basic", testSecret},
		{"basic when listed", []string{"client_secret_post", "client_secret_basic"}, "basic", testSecret},
		{"post when basic is not listed", []string{"private_key_jwt", "client_secret_post"}, "post", testSecret},
		{"public client", []string{"client_secret_basic"}, "none", ""},
	}
	for _, c := range cases {
		p := newFakeProvider(t)
		p.authMethods = c.methods
		p.clientAuth = c.expect
		cfg := oidcConfig(p)
		cfg.OIDCClientSecret = c.secret
		if rec := newEnv(t, cfg, p).login(); rec.Code != http.StatusSeeOther {
			t.Errorf("%s: status %d, body %s", c.name, rec.Code, rec.Body)
		}
	}
}

// The provider decides who may sign in. Two accounts are two users, and the email never
// joins them: the same email under another subject is another user.
func TestOIDCEveryAccountOfTheProviderIsAUser(t *testing.T) {
	p := newFakeProvider(t)
	e := newEnv(t, oidcConfig(p), p)
	for _, sub := range []string{"sub-1", "sub-2", "sub-3"} {
		p.mutate = func(c map[string]any) { c["sub"] = sub } // the same email on every account
		if rec := e.login(); rec.Code != http.StatusSeeOther || cookieOf(rec, sessionCookie) == nil {
			t.Fatalf("%s: status %d", sub, rec.Code)
		}
	}
	if e.users.count() != 3 {
		t.Errorf("%d users, want 3", e.users.count())
	}
	workspaces := map[string]bool{}
	for _, u := range e.users.users {
		workspaces[u.WorkspaceID] = true
	}
	if len(workspaces) != 3 {
		t.Errorf("the users share workspaces: %v", workspaces)
	}
}

func TestOIDCRequiredGroup(t *testing.T) {
	p := newFakeProvider(t)
	cfg := oidcConfig(p)
	cfg.OIDCRequiredGroup = "argus-users"
	e := newEnv(t, cfg, p)
	for name, tc := range map[string]struct {
		claim any
		ok    bool
	}{
		"in the list":              {[]string{"other", "argus-users"}, true},
		"as one string":            {"argus-users", true},
		"as a Keycloak path":       {[]string{"/argus-users"}, true},
		"not in the list":          {[]string{"other"}, false},
		"a sub group is no member": {[]string{"/argus-users/sub"}, false},
		"empty list":               {[]string{}, false},
		"a number":                 {42, false},
		"no claim":                 {nil, false},
	} {
		p.mutate = func(c map[string]any) {
			if tc.claim != nil {
				c["groups"] = tc.claim
			}
		}
		rec := e.login()
		if tc.ok {
			if rec.Code != http.StatusSeeOther || cookieOf(rec, sessionCookie) == nil {
				t.Errorf("%s: status %d", name, rec.Code)
			}
			continue
		}
		if rec.Code != http.StatusForbidden || cookieOf(rec, sessionCookie) != nil {
			t.Errorf("%s: status %d, want 403 and no session", name, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") || !strings.Contains(rec.Body.String(), "argus-users") {
			t.Errorf("%s: the refusal page is unclear: %q %q", name, ct, rec.Body)
		}
	}
	// A refused account has no user row. The accounts that passed are one user.
	if e.users.count() != 1 {
		t.Errorf("%d users, want 1: a refusal made a user", e.users.count())
	}
}

func TestOIDCGroupFromTheUserinfoEndpoint(t *testing.T) {
	for name, tc := range map[string]struct {
		idGroups  any
		info      map[string]any
		wantLogin bool
	}{
		"only the userinfo lists it":    {nil, map[string]any{"sub": ownerSub, "groups": []string{"argus-users"}}, true},
		"as a Keycloak path":            {nil, map[string]any{"sub": ownerSub, "groups": []string{"/argus-users"}}, true},
		"the ID token lists it":         {[]string{"argus-users"}, map[string]any{"sub": ownerSub}, true},
		"neither lists it":              {[]string{"other"}, map[string]any{"sub": ownerSub, "groups": []string{"other"}}, false},
		"the answer is for another sub": {nil, map[string]any{"sub": "someone-else", "groups": []string{"argus-users"}}, false},
		"the answer has no sub":         {nil, map[string]any{"groups": []string{"argus-users"}}, false},
	} {
		p := newFakeProvider(t)
		p.userinfo = func() map[string]any { return tc.info }
		cfg := oidcConfig(p)
		cfg.OIDCRequiredGroup = "argus-users"
		e := newEnv(t, cfg, p)
		p.mutate = func(c map[string]any) {
			if tc.idGroups != nil {
				c["groups"] = tc.idGroups
			}
		}
		rec := e.login()
		if got := rec.Code == http.StatusSeeOther && cookieOf(rec, sessionCookie) != nil; got != tc.wantLogin {
			t.Errorf("%s: login = %v (status %d), want %v", name, got, rec.Code, tc.wantLogin)
		}
		p.mu.Lock()
		asked := p.userinfoAuth != ""
		p.mu.Unlock()
		if tc.idGroups != nil && tc.wantLogin && asked {
			t.Errorf("%s: the userinfo endpoint was asked although the ID token had the group", name)
		}
	}

	// A failing endpoint is a refusal, not a login.
	p := newFakeProvider(t)
	p.userinfo = func() map[string]any { return nil }
	cfg := oidcConfig(p)
	cfg.OIDCRequiredGroup = "argus-users"
	e := newEnv(t, cfg, p)
	p.userinfo = nil
	if rec := e.login(); rec.Code != http.StatusForbidden || cookieOf(rec, sessionCookie) != nil {
		t.Errorf("a failing userinfo endpoint: status %d", rec.Code)
	}
}

func TestOIDCGroupsClaimName(t *testing.T) {
	p := newFakeProvider(t)
	cfg := oidcConfig(p)
	cfg.OIDCRequiredGroup = "argus"
	cfg.OIDCGroupsClaim = "roles"
	e := newEnv(t, cfg, p)
	p.mutate = func(c map[string]any) { c["groups"] = []string{"argus"} }
	if rec := e.login(); rec.Code != http.StatusForbidden {
		t.Errorf("the default claim was read although another is configured: %d", rec.Code)
	}
	p.mutate = func(c map[string]any) { c["roles"] = []string{"argus"} }
	if rec := e.login(); rec.Code != http.StatusSeeOther {
		t.Errorf("the configured claim was not read: %d", rec.Code)
	}
}

func TestOIDCWithoutAGroupRequirementNeedsNoClaim(t *testing.T) {
	p := newFakeProvider(t)
	e := newEnv(t, oidcConfig(p), p)
	if rec := e.login(); rec.Code != http.StatusSeeOther {
		t.Errorf("status %d", rec.Code)
	}
}

func TestARemovedUserCannotSignIn(t *testing.T) {
	p := newFakeProvider(t)
	e := newEnv(t, oidcConfig(p), p)
	rec := e.login()
	sess := cookieOf(rec, sessionCookie)
	if sess == nil {
		t.Fatal("no session")
	}
	e.users.remove("user-1")
	if rec := e.do(http.MethodGet, "/api/v1/me", "", nil, sess); rec.Code != http.StatusUnauthorized {
		t.Errorf("the session of a removed user: status %d", rec.Code)
	}
	rec = e.login()
	if rec.Code != http.StatusForbidden || cookieOf(rec, sessionCookie) != nil {
		t.Errorf("login of a removed user: status %d", rec.Code)
	}
}

func TestALoginThatFailsInTheDatabaseGivesNoSession(t *testing.T) {
	p := newFakeProvider(t)
	e := newEnv(t, oidcConfig(p), p)
	e.users.failLogin = errors.New("database is down")
	rec := e.login()
	if rec.Code != http.StatusInternalServerError || cookieOf(rec, sessionCookie) != nil {
		t.Errorf("status %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "database is down") {
		t.Error("the page shows the database error")
	}
}

func TestOIDCRejectsToken(t *testing.T) {
	other := testKeys()[1]
	cases := []struct {
		name   string
		mutate func(claims map[string]any)
		token  func(p *fakeProvider, claims map[string]any) string
	}{
		{name: "wrong nonce", mutate: func(c map[string]any) { c["nonce"] = "another-nonce" }},
		{name: "no nonce", mutate: func(c map[string]any) { delete(c, "nonce") }},
		{name: "wrong audience", mutate: func(c map[string]any) { c["aud"] = "another-client" }},
		{name: "wrong audience list", mutate: func(c map[string]any) { c["aud"] = []string{"a", "b"} }},
		{name: "several audiences without azp", mutate: func(c map[string]any) { c["aud"] = []string{testClientID, "b"} }},
		{name: "several audiences, azp of another client", mutate: func(c map[string]any) {
			c["aud"] = []string{testClientID, "b"}
			c["azp"] = "b"
		}},
		{name: "expired", mutate: func(c map[string]any) {
			c["exp"] = time.Now().Add(-time.Hour).Unix()
			c["iat"] = time.Now().Add(-2 * time.Hour).Unix()
		}},
		{name: "no exp", mutate: func(c map[string]any) { delete(c, "exp") }},
		{name: "issued in the future", mutate: func(c map[string]any) {
			c["iat"] = time.Now().Add(time.Hour).Unix()
			c["exp"] = time.Now().Add(2 * time.Hour).Unix()
		}},
		{name: "wrong issuer", mutate: func(c map[string]any) { c["iss"] = "https://evil.example" }},
		{name: "no sub", mutate: func(c map[string]any) { delete(c, "sub") }},
		{name: "signed with another key", token: func(p *fakeProvider, c map[string]any) string {
			return signRS256(p.t, other, map[string]any{"alg": "RS256", "kid": p.kid}, c)
		}},
		{name: "unknown key id", token: func(p *fakeProvider, c map[string]any) string {
			return signRS256(p.t, p.key, map[string]any{"alg": "RS256", "kid": "nobody"}, c)
		}},
		{name: "alg none", token: func(p *fakeProvider, c map[string]any) string {
			return jwtInput(p.t, map[string]any{"alg": "none", "kid": p.kid}, c) + "."
		}},
		{name: "alg HS256 with the public key as secret", token: func(p *fakeProvider, c map[string]any) string {
			input := jwtInput(p.t, map[string]any{"alg": "HS256", "kid": p.kid}, c)
			mac := hmac.New(sha256.New, p.key.N.Bytes())
			mac.Write([]byte(input))
			return input + "." + b64.EncodeToString(mac.Sum(nil))
		}},
		{name: "changed claims", token: func(p *fakeProvider, c map[string]any) string {
			parts := strings.Split(signRS256(p.t, p.key, map[string]any{"alg": "RS256", "kid": p.kid}, c), ".")
			c["sub"] = "someone-else"
			forged := strings.Split(jwtInput(p.t, map[string]any{"alg": "RS256", "kid": p.kid}, c), ".")
			return parts[0] + "." + forged[1] + "." + parts[2]
		}},
		{name: "not a token", token: func(*fakeProvider, map[string]any) string { return "garbage" }},
	}
	for _, c := range cases {
		p := newFakeProvider(t)
		e := newEnv(t, oidcConfig(p), p)
		p.mutate = c.mutate
		if c.token != nil {
			p.token = func(claims map[string]any) string { return c.token(p, claims) }
		}
		rec := e.login()
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s: status %d, want 401, body %s", c.name, rec.Code, rec.Body)
		}
		if cookieOf(rec, sessionCookie) != nil {
			t.Errorf("%s: got a session", c.name)
		}
		if p.tokenRequests != 1 {
			t.Errorf("%s: %d token requests", c.name, p.tokenRequests)
		}
	}
}

func TestOIDCAcceptsSeveralAudiencesWithAzp(t *testing.T) {
	p := newFakeProvider(t)
	e := newEnv(t, oidcConfig(p), p)
	p.mutate = func(c map[string]any) {
		c["aud"] = []string{"account", testClientID}
		c["azp"] = testClientID
	}
	if rec := e.login(); rec.Code != http.StatusSeeOther {
		t.Errorf("status %d, body %s", rec.Code, rec.Body)
	}
}

func TestOIDCCallbackChecksTheFlow(t *testing.T) {
	p := newFakeProvider(t)
	e := newEnv(t, oidcConfig(p), p)

	state, c := e.startLogin()
	callback := func(query string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		rec := e.do(http.MethodGet, "/auth/callback?"+query, "", nil, cookies...)
		if cookieOf(rec, sessionCookie) != nil {
			t.Errorf("%s: got a session", query)
		}
		return rec
	}
	good := "code=good-code&state=" + url.QueryEscape(state)

	if rec := callback(good); rec.Code != http.StatusBadRequest {
		t.Errorf("no login cookie: status %d", rec.Code)
	}
	if rec := callback("code=good-code&state=another", c); rec.Code != http.StatusBadRequest {
		t.Errorf("wrong state: status %d", rec.Code)
	}
	if rec := callback("code=good-code", c); rec.Code != http.StatusBadRequest {
		t.Errorf("no state: status %d", rec.Code)
	}
	tampered := &http.Cookie{Name: c.Name, Value: "x" + c.Value}
	if rec := callback(good, tampered); rec.Code != http.StatusBadRequest {
		t.Errorf("tampered login cookie: status %d", rec.Code)
	}
	// A login cookie signed with another key does not pass.
	swapped := &http.Cookie{Name: flowCookie, Value: seal(deriveKey(testCookieKey, "other purpose"), loginFlow{State: state, Exp: time.Now().Add(time.Minute).Unix()})}
	if rec := callback(good, swapped); rec.Code != http.StatusBadRequest {
		t.Errorf("login cookie signed with another key: status %d", rec.Code)
	}
	if rec := e.do(http.MethodGet, "/api/v1/me", "", nil, &http.Cookie{Name: sessionCookie, Value: c.Value}); rec.Code != http.StatusUnauthorized {
		t.Errorf("login cookie as session: status %d", rec.Code)
	}
	if rec := callback("error=access_denied&state="+url.QueryEscape(state), c); rec.Code != http.StatusBadRequest ||
		!strings.Contains(rec.Body.String(), "access_denied") {
		t.Errorf("provider error: status %d, body %s", rec.Code, rec.Body)
	}
	if rec := callback("state="+url.QueryEscape(state), c); rec.Code != http.StatusBadRequest {
		t.Errorf("no code: status %d", rec.Code)
	}
	if p.tokenRequests != 0 {
		t.Errorf("%d token requests before a valid callback", p.tokenRequests)
	}
	if rec := callback("code=bad-code&state="+url.QueryEscape(state), c); rec.Code != http.StatusBadGateway ||
		strings.Contains(rec.Body.String(), "secret detail") {
		t.Errorf("code the provider refuses: status %d, body %s", rec.Code, rec.Body)
	}

	// The login cookie expires after ten minutes.
	e.auth.now = func() time.Time { return time.Now().Add(11 * time.Minute) }
	if rec := callback(good, c); rec.Code != http.StatusBadRequest {
		t.Errorf("expired login cookie: status %d", rec.Code)
	}
	e.auth.now = time.Now
	if rec := e.do(http.MethodGet, "/auth/callback?"+good, "", nil, c); rec.Code != http.StatusSeeOther {
		t.Errorf("valid callback: status %d", rec.Code)
	}
}

func TestOIDCDiscovery(t *testing.T) {
	p := newFakeProvider(t)
	p.issuer = "https://another.example"
	e := newEnv(t, oidcConfig(p), p)
	rec := e.do(http.MethodGet, "/auth/login", "", nil)
	if rec.Code != http.StatusBadGateway || rec.Header().Get("Location") != "" {
		t.Errorf("issuer mismatch: status %d", rec.Code)
	}
	// A failed discovery is not cached.
	p.mu.Lock()
	p.issuer = ""
	p.mu.Unlock()
	if rec := e.login(); rec.Code != http.StatusSeeOther {
		t.Errorf("after the provider recovered: status %d", rec.Code)
	}

	// Without OIDC the routes do not exist.
	tokenOnly := newEnv(t, Config{OwnerToken: testToken, CookieKey: testCookieKey}, nil)
	for _, path := range []string{"/auth/login", "/auth/callback?code=x&state=y"} {
		if rec := tokenOnly.do(http.MethodGet, path, "", nil); rec.Code != http.StatusNotFound {
			t.Errorf("%s without OIDC: status %d", path, rec.Code)
		}
	}
}

func TestOIDCKeyRotation(t *testing.T) {
	p := newFakeProvider(t)
	e := newEnv(t, oidcConfig(p), p)
	now := time.Now()
	e.auth.now = func() time.Time { return now }
	if rec := e.login(); rec.Code != http.StatusSeeOther {
		t.Fatalf("first login: status %d", rec.Code)
	}

	p.mu.Lock()
	p.key, p.kid = testKeys()[1], "key-2"
	p.mu.Unlock()

	// Right after a fetch an unknown key id does not trigger another one.
	if rec := e.login(); rec.Code != http.StatusUnauthorized {
		t.Errorf("unknown key id within the limit: status %d", rec.Code)
	}
	if p.keyFetches != 1 {
		t.Errorf("%d key fetches, want 1", p.keyFetches)
	}
	now = now.Add(keysRefetchInterval)
	if rec := e.login(); rec.Code != http.StatusSeeOther {
		t.Errorf("after the limit: status %d, body %s", rec.Code, rec.Body)
	}
	if rec := e.login(); rec.Code != http.StatusSeeOther {
		t.Errorf("with the cached new key: status %d", rec.Code)
	}
	if p.keyFetches != 2 {
		t.Errorf("%d key fetches, want 2", p.keyFetches)
	}
}

func TestRequire(t *testing.T) {
	e := newEnv(t, Config{PublicURL: testPublicURL, OwnerToken: testToken, CookieKey: testCookieKey}, nil)
	rec := e.do(http.MethodPost, "/auth/token", `{"token":"`+testToken+`"}`, nil)
	sess := cookieOf(rec, sessionCookie)
	if rec.Code != http.StatusNoContent || sess == nil {
		t.Fatalf("token login: status %d", rec.Code)
	}
	csrf := map[string]string{"X-Argus-CSRF": "1"}

	// No session: 401 with the error body, whatever the method and header.
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		rec := e.do(method, "/api/v1/me", "", csrf)
		var body map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("%s without session: body %q", method, rec.Body)
		}
		if rec.Code != http.StatusUnauthorized || body["error"] == "" {
			t.Errorf("%s without session: status %d, body %v", method, rec.Code, body)
		}
	}

	// Cookies that name no session row.
	last := "A"
	if strings.HasSuffix(sess.Value, "A") {
		last = "B"
	}
	for name, value := range map[string]string{
		"changed id":    sess.Value[:len(sess.Value)-1] + last,
		"hash as id":    hex.EncodeToString(hashSession(sess.Value)),
		"old signed":    b64.EncodeToString([]byte(`{"sub":"owner","exp":99999999999}`)) + ".c2ln",
		"empty":         "",
		"garbage":       "!!!.???",
		"another start": sess.Value + "x",
	} {
		rec := e.do(http.MethodGet, "/api/v1/me", "", nil, &http.Cookie{Name: sessionCookie, Value: value})
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s: status %d, want 401", name, rec.Code)
		}
	}

	// The CSRF rule: only GET and HEAD pass without the header.
	for _, c := range []struct {
		method string
		header map[string]string
		want   int
	}{
		{http.MethodGet, nil, http.StatusOK},
		{http.MethodHead, nil, http.StatusOK},
		{http.MethodPost, nil, http.StatusForbidden},
		{http.MethodPut, nil, http.StatusForbidden},
		{http.MethodPatch, nil, http.StatusForbidden},
		{http.MethodDelete, nil, http.StatusForbidden},
		{http.MethodPost, map[string]string{"X-Argus-CSRF": "0"}, http.StatusForbidden},
		{http.MethodPost, csrf, http.StatusOK},
		{http.MethodDelete, csrf, http.StatusOK},
	} {
		rec := e.do(c.method, "/api/v1/me", "", c.header, sess)
		if rec.Code != c.want {
			t.Errorf("%s with header %v: status %d, want %d", c.method, c.header, rec.Code, c.want)
		}
		if c.want == http.StatusForbidden && !strings.Contains(rec.Body.String(), `"error"`) {
			t.Errorf("%s: 403 without the error body: %s", c.method, rec.Body)
		}
	}

	// A removed user loses access at once.
	e.users.remove("user-1")
	if rec := e.do(http.MethodGet, "/api/v1/me", "", nil, sess); rec.Code != http.StatusUnauthorized {
		t.Errorf("removed user: status %d", rec.Code)
	}
	e.users.mu.Lock()
	delete(e.users.removed, "user-1")
	e.users.mu.Unlock()

	// The session ends after 30 days.
	e.auth.now = func() time.Time { return time.Now().Add(30*24*time.Hour + time.Minute) }
	if rec := e.do(http.MethodGet, "/api/v1/me", "", nil, sess); rec.Code != http.StatusUnauthorized {
		t.Errorf("expired session: status %d", rec.Code)
	}
	e.auth.now = time.Now

	// A failing database is no logout: the answer is a 500.
	e.users.mu.Lock()
	e.users.sessionErr = errors.New("database is down")
	e.users.mu.Unlock()
	if rec := e.do(http.MethodGet, "/api/v1/me", "", nil, sess); rec.Code != http.StatusInternalServerError {
		t.Errorf("database error: status %d", rec.Code)
	}

	if _, ok := UserFrom(t.Context()); ok {
		t.Error("UserFrom found a user in an empty context")
	}
}

func TestTokenLogin(t *testing.T) {
	e := newEnv(t, Config{OwnerToken: testToken, CookieKey: testCookieKey}, nil)

	rec := e.do(http.MethodPost, "/auth/token", `{"token":"`+testToken+`"}`, nil)
	sess := cookieOf(rec, sessionCookie)
	if rec.Code != http.StatusNoContent || sess == nil {
		t.Fatalf("right token: status %d", rec.Code)
	}
	// Without a public URL the cookie cannot be Secure.
	if sess.Secure || !sess.HttpOnly || sess.SameSite != http.SameSiteLaxMode {
		t.Errorf("session cookie attributes: %+v", sess)
	}
	rec = e.do(http.MethodGet, "/api/v1/me", "", nil, sess)
	var me map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &me); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK || me["kind"] != "owner" || me["subject"] != "owner" || me["workspace"] == "" {
		t.Errorf("me: status %d, %+v", rec.Code, me)
	}
	// The owner is one fixed user: a second login is the same user with the same workspace.
	rec = e.do(http.MethodPost, "/auth/token", `{"token":"`+testToken+`"}`, nil)
	if e.users.count() != 1 || rec.Code != http.StatusNoContent {
		t.Errorf("second login: status %d, %d users", rec.Code, e.users.count())
	}

	for name, body := range map[string]string{
		"wrong token":  `{"token":"` + strings.Repeat("x", len(testToken)) + `"}`,
		"prefix":       `{"token":"` + testToken[:len(testToken)-1] + `"}`,
		"longer":       `{"token":"` + testToken + `x"}`,
		"empty token":  `{"token":""}`,
		"empty object": `{}`,
	} {
		rec := e.do(http.MethodPost, "/auth/token", body, nil)
		if rec.Code != http.StatusUnauthorized || cookieOf(rec, sessionCookie) != nil {
			t.Errorf("%s: status %d", name, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), `"error"`) {
			t.Errorf("%s: no error body: %s", name, rec.Body)
		}
	}
	if rec := e.do(http.MethodPost, "/auth/token", `not json`, nil); rec.Code != http.StatusBadRequest {
		t.Errorf("no JSON: status %d", rec.Code)
	}
	if rec := e.do(http.MethodGet, "/auth/token", "", nil); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET: status %d", rec.Code)
	}

	// Token login is absent with OIDC.
	p := newFakeProvider(t)
	oidcOnly := newEnv(t, oidcConfig(p), p)
	rec = oidcOnly.do(http.MethodPost, "/auth/token", `{"token":""}`, nil)
	if rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed || cookieOf(rec, sessionCookie) != nil {
		t.Errorf("not configured: status %d", rec.Code)
	}
}

func TestTokenLoginRateLimit(t *testing.T) {
	e := newEnv(t, Config{OwnerToken: testToken, CookieKey: testCookieKey}, nil)
	now := time.Now()
	e.auth.now = func() time.Time { return now }
	right := `{"token":"` + testToken + `"}`
	wrong := `{"token":"wrong"}`

	for i := range tokenFailureLimit {
		if rec := e.do(http.MethodPost, "/auth/token", wrong, nil); rec.Code != http.StatusUnauthorized {
			t.Fatalf("wrong token %d: status %d", i, rec.Code)
		}
	}
	// Locked: even the right token waits, or the limit would not slow guessing.
	for _, body := range []string{wrong, right} {
		rec := e.do(http.MethodPost, "/auth/token", body, nil)
		if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" || cookieOf(rec, sessionCookie) != nil {
			t.Errorf("locked: status %d, Retry-After %q", rec.Code, rec.Header().Get("Retry-After"))
		}
	}
	now = now.Add(tokenFailureWindow)
	if rec := e.do(http.MethodPost, "/auth/token", right, nil); rec.Code != http.StatusNoContent {
		t.Errorf("after the window: status %d", rec.Code)
	}

	// Fewer failures than the limit do not lock.
	for range tokenFailureLimit - 1 {
		e.do(http.MethodPost, "/auth/token", wrong, nil)
	}
	if rec := e.do(http.MethodPost, "/auth/token", right, nil); rec.Code != http.StatusNoContent {
		t.Errorf("below the limit: status %d", rec.Code)
	}
}

func TestLogout(t *testing.T) {
	e := newEnv(t, Config{PublicURL: testPublicURL, OwnerToken: testToken, CookieKey: testCookieKey}, nil)
	login := e.do(http.MethodPost, "/auth/token", `{"token":"`+testToken+`"}`, nil)
	sess := cookieOf(login, sessionCookie)
	if sess == nil || e.users.sessionCount() != 1 {
		t.Fatalf("login: status %d, %d sessions", login.Code, e.users.sessionCount())
	}
	rec := e.do(http.MethodPost, "/auth/logout", "", nil, sess)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status %d", rec.Code)
	}
	c := cookieOf(rec, sessionCookie)
	if c == nil || c.Value != "" || c.MaxAge >= 0 || c.Path != "/" || !c.HttpOnly || !c.Secure {
		t.Errorf("logout cookie: %+v", c)
	}
	// The row is gone: the old cookie is worthless even when a client keeps it.
	if e.users.sessionCount() != 0 {
		t.Errorf("%d sessions after the logout", e.users.sessionCount())
	}
	if rec := e.do(http.MethodGet, "/api/v1/me", "", nil, sess); rec.Code != http.StatusUnauthorized {
		t.Errorf("the session after the logout: status %d", rec.Code)
	}
	// A logout whose delete fails says so and still clears the cookie.
	login = e.do(http.MethodPost, "/auth/token", `{"token":"`+testToken+`"}`, nil)
	sess = cookieOf(login, sessionCookie)
	e.users.deleteErr = errors.New("database is down")
	rec = e.do(http.MethodPost, "/auth/logout", "", nil, sess)
	if c := cookieOf(rec, sessionCookie); rec.Code != http.StatusInternalServerError || c == nil || c.MaxAge >= 0 {
		t.Errorf("failed logout: status %d, cookie %+v", rec.Code, c)
	}
	if strings.Contains(rec.Body.String(), "database is down") {
		t.Error("the answer shows the database error")
	}
	e.users.deleteErr = nil
	// A logout without a session is fine.
	if rec := e.do(http.MethodPost, "/auth/logout", "", nil); rec.Code != http.StatusNoContent {
		t.Errorf("logout without a session: status %d", rec.Code)
	}
	if rec := e.do(http.MethodGet, "/auth/logout", "", nil); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET: status %d", rec.Code)
	}
}
