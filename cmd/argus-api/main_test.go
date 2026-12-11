package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/core"
)

func env(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

// A fake key: 32 bytes of 'a' in base64. Never a real one.
const (
	fakeKey    = "YWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWE="
	fakeKeyOld = "YmJiYmJiYmJiYmJiYmJiYmJiYmJiYmJiYmJiYmJiYmI="
	ownerToken = "owner-token-with-at-least-32-characters"
)

// base is the smallest good environment: the owner token login and a vault key.
func base(extra map[string]string) map[string]string {
	m := map[string]string{
		"ARGUS_DATABASE_URL": "postgres://localhost/argus",
		"ARGUS_PUBLIC_URL":   "https://argus.example/",
		"ARGUS_TOKEN_KEY":    fakeKey,
		"ARGUS_OWNER_TOKEN":  ownerToken,
	}
	for k, v := range extra {
		m[k] = v
	}
	return m
}

func TestLoadConfigDefaults(t *testing.T) {
	c, err := loadConfig(env(base(nil)))
	if err != nil {
		t.Fatal(err)
	}
	if c.listen != ":8080" || c.pushSubject != "https://argus.example" || c.auth.PublicURL != "https://argus.example" ||
		c.server.PublicURL != "https://argus.example" || c.vault == nil || c.auth.OwnerToken != ownerToken {
		t.Fatalf("config = %+v", c)
	}
	s := c.server
	if s.Tick != 15*time.Second || s.Lease != 90*time.Second || s.MaxWallTime != 45*time.Minute || s.CIGrace != 10*time.Minute {
		t.Fatalf("server config = %+v", s)
	}
	for step, want := range core.DefaultStepSettings() {
		if c.stepSeed[step] != want {
			t.Fatalf("seed of %s = %+v, want the default %+v", step, c.stepSeed[step], want)
		}
	}
}

func TestWebhooksAreOffUntilAURLIsSet(t *testing.T) {
	c, err := loadConfig(env(base(nil)))
	if err != nil || c.server.WebhookURL != "" || c.server.HookedPoll != 10*time.Minute {
		t.Fatalf("default: %+v, %v", c.server, err)
	}
	// The public URL is no stand-in: only the variable of the webhooks turns them on.
	c, err = loadConfig(env(base(map[string]string{"ARGUS_WEBHOOK_URL": "https://hooks.example/", "ARGUS_WEBHOOK_POLL": "20m"})))
	if err != nil || c.server.WebhookURL != "https://hooks.example" || c.server.HookedPoll != 20*time.Minute {
		t.Fatalf("set: %+v, %v", c.server, err)
	}
	for _, bad := range []string{"hooks.example", "ftp://hooks.example", "https://", "http://hooks.example", "http://10.0.0.5:8080",
		"http://localhost.example"} {
		if _, err := loadConfig(env(base(map[string]string{"ARGUS_WEBHOOK_URL": bad}))); err == nil || !strings.Contains(err.Error(), "ARGUS_WEBHOOK_URL") {
			t.Errorf("%q: error = %v", bad, err)
		}
	}
	// Plain http is for a local test address only.
	for _, ok := range []string{"http://localhost:8080", "http://127.0.0.1:9000/", "http://[::1]:8080"} {
		if _, err := loadConfig(env(base(map[string]string{"ARGUS_WEBHOOK_URL": ok}))); err != nil {
			t.Errorf("%q: error = %v", ok, err)
		}
	}
}

func TestLoadConfigReadsEverything(t *testing.T) {
	c, err := loadConfig(env(base(map[string]string{
		"ARGUS_LISTEN": "127.0.0.1:9000", "ARGUS_PUSH_SUBJECT": "mailto:owner@example.com",
		"ARGUS_TOKEN_KEY_OLD": fakeKeyOld,
		"ARGUS_OIDC_ISSUER":   "https://id.example/realms/main", "ARGUS_OIDC_CLIENT_ID": "argus", "ARGUS_OIDC_CLIENT_SECRET": "s",
		"ARGUS_OIDC_REQUIRED_GROUP": "argus-users", "ARGUS_OIDC_GROUPS_CLAIM": "roles",
		"ARGUS_MODEL_IMPLEMENT": "a", "ARGUS_MODEL_REVIEW": "b",
		"ARGUS_TICK": "5s", "ARGUS_LEASE": "2m", "ARGUS_MAX_WALL_TIME": "1h", "ARGUS_CI_GRACE": "30s",
	})))
	if err != nil {
		t.Fatal(err)
	}
	a := c.auth
	if c.listen != "127.0.0.1:9000" || c.pushSubject != "mailto:owner@example.com" || a.OIDCIssuer != "https://id.example/realms/main" ||
		a.OIDCClientID != "argus" || a.OIDCClientSecret != "s" || a.OIDCRequiredGroup != "argus-users" || a.OIDCGroupsClaim != "roles" {
		t.Fatalf("config = %+v", a)
	}
	s := c.server
	if s.Tick != 5*time.Second || s.Lease != 2*time.Minute || s.MaxWallTime != time.Hour || s.CIGrace != 30*time.Second {
		t.Fatalf("server config = %+v", s)
	}
	seed := c.stepSeed
	def := core.DefaultStepSettings()
	if seed[core.StepImplement].Model != "a" || seed[core.StepRework].Model != "a" || seed[core.StepReview].Model != "b" ||
		seed[core.StepPlan] != def[core.StepPlan] || seed[core.StepImplement].Effort != def[core.StepImplement].Effort {
		t.Fatalf("seed = %+v", seed)
	}
}

func TestLoadConfigRejectsABadSeedModel(t *testing.T) {
	_, err := loadConfig(env(base(map[string]string{"ARGUS_MODEL_PLAN": "opus --dangerous"})))
	if err == nil || !strings.Contains(err.Error(), "ARGUS_MODEL_PLAN") {
		t.Fatalf("err = %v, want one that names ARGUS_MODEL_PLAN", err)
	}
}

func TestHTTPClientsBoundRedirectsAndTime(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("a request with Authorization %q reached another host", r.Header.Get("Authorization"))
	}))
	defer other.Close()
	mux := http.NewServeMux()
	mux.HandleFunc("/away", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL, http.StatusFound) })
	mux.HandleFunc("/moved", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/here", http.StatusMovedPermanently)
	})
	mux.HandleFunc("/here", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	srv := httptest.NewServer(mux)
	defer srv.Close()

	get := func(c *http.Client, path string) (int, error) {
		req, err := http.NewRequest(http.MethodGet, srv.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer secret")
		resp, err := c.Do(req)
		if err != nil {
			return 0, err
		}
		defer func() { _ = resp.Body.Close() }()
		return resp.StatusCode, nil
	}

	gh := githubHTTPClient()
	if status, err := get(gh, "/moved"); err != nil || status != http.StatusNoContent {
		t.Errorf("GitHub client, redirect on the same host: %d, %v", status, err)
	}
	if _, err := get(gh, "/away"); err == nil || !strings.Contains(err.Error(), "redirect refused") {
		t.Errorf("GitHub client, redirect to another host: err = %v, want a refusal", err)
	}
	push := pushHTTPClient()
	// The push client connects to public addresses only, so the loopback test server is out
	// of reach. Its redirect behaviour is tested in the webpush package.
	for _, path := range []string{"/moved", "/away"} {
		if _, err := get(push, path); err == nil || !strings.Contains(err.Error(), "non public address") {
			t.Errorf("push client on %s: err = %v, want a refusal of the address", path, err)
		}
	}
	if gh.Timeout != 30*time.Second || push.Timeout <= 0 {
		t.Errorf("timeouts: GitHub %s, push %s", gh.Timeout, push.Timeout)
	}
}

func TestLoadConfigNamesEveryProblem(t *testing.T) {
	_, err := loadConfig(env(map[string]string{"ARGUS_TICK": "soon", "ARGUS_LEASE": "-1s"}))
	if err == nil {
		t.Fatal("want an error")
	}
	for _, name := range []string{"ARGUS_DATABASE_URL", "ARGUS_PUBLIC_URL", "ARGUS_TICK", "ARGUS_LEASE", "ARGUS_TOKEN_KEY is not set", "no way to sign in"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("error %q does not name %s", err, name)
		}
	}
}

func TestLoadConfigDefaultLocale(t *testing.T) {
	load := func(locale string) (config, error) {
		return loadConfig(env(base(map[string]string{"ARGUS_DEFAULT_LOCALE": locale})))
	}
	for locale, want := range map[string]string{"": "en-US", "de-DE": "de-DE", "pt-BR": "pt-BR"} {
		if c, err := load(locale); err != nil || c.server.DefaultLocale != want {
			t.Errorf("locale %q: got %q, err = %v, want %q", locale, c.server.DefaultLocale, err, want)
		}
	}
	// An invalid value stops the start. A bare language gets the hint to add the region.
	for _, locale := range []string{"de", "de_DE", "de-de", "german"} {
		if _, err := load(locale); err == nil || !strings.Contains(err.Error(), "ARGUS_DEFAULT_LOCALE") {
			t.Errorf("locale %q: error = %v, want one that names the variable", locale, err)
		}
	}
	if _, err := load("de"); err == nil || !strings.Contains(err.Error(), `"de-DE"`) {
		t.Errorf("bare language: error = %v, want the hint to write de-DE", err)
	}
}

func TestLoadConfigTokenKey(t *testing.T) {
	without := base(nil)
	delete(without, "ARGUS_TOKEN_KEY")
	_, err := loadConfig(env(without))
	if err == nil || !strings.Contains(err.Error(), "ARGUS_TOKEN_KEY is not set") || !strings.Contains(err.Error(), "openssl rand -base64 32") {
		t.Fatalf("a missing key: %v, want the name and how to create one", err)
	}
	for name, key := range map[string]string{"short": "YWJj", "not base64": "!!!not base64!!!", "text": "a password of some sort"} {
		_, err := loadConfig(env(base(map[string]string{"ARGUS_TOKEN_KEY": key})))
		if err == nil || !strings.Contains(err.Error(), "ARGUS_TOKEN_KEY") {
			t.Errorf("%s: %v", name, err)
		}
		if err != nil && strings.Contains(err.Error(), key) {
			t.Errorf("%s: the error holds the key: %v", name, err)
		}
	}
	// The old key is optional, must be a key and must differ from the current one.
	if _, err := loadConfig(env(base(map[string]string{"ARGUS_TOKEN_KEY_OLD": fakeKeyOld}))); err != nil {
		t.Errorf("old key: %v", err)
	}
	if _, err := loadConfig(env(base(map[string]string{"ARGUS_TOKEN_KEY_OLD": "short"}))); err == nil || !strings.Contains(err.Error(), "ARGUS_TOKEN_KEY_OLD") {
		t.Errorf("a bad old key: %v", err)
	}
	if _, err := loadConfig(env(base(map[string]string{"ARGUS_TOKEN_KEY_OLD": fakeKey}))); err == nil {
		t.Error("the old key equal to the current key passed")
	}
}

func TestLoadConfigLoginWay(t *testing.T) {
	oidc := map[string]string{"ARGUS_OIDC_ISSUER": "https://id.example", "ARGUS_OIDC_CLIENT_ID": "argus"}
	without := func(m map[string]string, names ...string) map[string]string {
		for _, n := range names {
			delete(m, n)
		}
		return m
	}
	cases := map[string]struct {
		env  map[string]string
		want string // empty means good
	}{
		"owner token only":    {base(nil), ""},
		"oidc only":           {without(base(oidc), "ARGUS_OWNER_TOKEN"), ""},
		"oidc and token":      {base(oidc), ""},
		"oidc with group":     {without(base(map[string]string{"ARGUS_OIDC_ISSUER": "https://id.example", "ARGUS_OIDC_CLIENT_ID": "a", "ARGUS_OIDC_REQUIRED_GROUP": "g"}), "ARGUS_OWNER_TOKEN"), ""},
		"no way":              {without(base(nil), "ARGUS_OWNER_TOKEN"), "no way to sign in"},
		"short owner token":   {base(map[string]string{"ARGUS_OWNER_TOKEN": "short"}), "ARGUS_OWNER_TOKEN"},
		"oidc without client": {without(base(map[string]string{"ARGUS_OIDC_ISSUER": "https://id.example"}), "ARGUS_OWNER_TOKEN"), "ARGUS_OIDC_CLIENT_ID"},
		"group without oidc":  {base(map[string]string{"ARGUS_OIDC_REQUIRED_GROUP": "g"}), "ARGUS_OIDC_REQUIRED_GROUP"},
		"claim without oidc":  {base(map[string]string{"ARGUS_OIDC_GROUPS_CLAIM": "roles"}), "ARGUS_OIDC_GROUPS_CLAIM"},
	}
	for name, tc := range cases {
		_, err := loadConfig(env(tc.env))
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s: %v", name, err)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("%s: error = %v, want one that names %q", name, err, tc.want)
		}
	}
	// A token next to OIDC is no error here: the start logs that it is ignored.
	c, err := loadConfig(env(base(oidc)))
	if err != nil || c.auth.OwnerToken == "" || c.auth.OIDCIssuer == "" {
		t.Fatalf("config = %+v, err = %v", c.auth, err)
	}
}

// The matrix of the login ways: which combinations start and which fail, with the variable the
// message names. Every secret is a fake value.
func TestLoadConfigSignInWithGitHub(t *testing.T) {
	gh := map[string]string{"ARGUS_GITHUB_CLIENT_ID": "Iv-fake-id", "ARGUS_GITHUB_CLIENT_SECRET": "fake-secret", "ARGUS_GITHUB_ALLOWED_USERS": "70595012:some-name"}
	oidc := map[string]string{"ARGUS_OIDC_ISSUER": "https://id.example", "ARGUS_OIDC_CLIENT_ID": "argus"}
	merge := func(parts ...map[string]string) map[string]string {
		out := map[string]string{}
		for _, p := range parts {
			for k, v := range p {
				out[k] = v
			}
		}
		return out
	}
	noToken := func(m map[string]string) map[string]string {
		delete(m, "ARGUS_OWNER_TOKEN")
		return m
	}
	cases := map[string]struct {
		env  map[string]string
		want string // empty means good
	}{
		"github alone":                      {noToken(base(gh)), ""},
		"github with an owner token":        {base(gh), ""},
		"github with a short owner token":   {base(merge(gh, map[string]string{"ARGUS_OWNER_TOKEN": "short"})), ""},
		"github with orgs only":             {noToken(base(merge(gh, map[string]string{"ARGUS_GITHUB_ALLOWED_USERS": "", "ARGUS_GITHUB_ALLOWED_ORGS": "123456"}))), ""},
		"github with both lists empty":      {noToken(base(merge(gh, map[string]string{"ARGUS_GITHUB_ALLOWED_USERS": ""}))), ""},
		"github and oidc":                   {noToken(base(merge(gh, oidc))), "ARGUS_GITHUB_CLIENT_ID (Sign in with GitHub) and ARGUS_OIDC_ISSUER (OIDC) are both set"},
		"github, oidc and a token":          {base(merge(gh, oidc)), "exactly one way to sign in"},
		"client id without a secret":        {noToken(base(map[string]string{"ARGUS_GITHUB_CLIENT_ID": "Iv-fake-id"})), "ARGUS_GITHUB_CLIENT_SECRET"},
		"secret without a client id":        {noToken(base(map[string]string{"ARGUS_GITHUB_CLIENT_SECRET": "fake-secret"})), "ARGUS_GITHUB_CLIENT_ID"},
		"allowlist without a client":        {base(map[string]string{"ARGUS_GITHUB_ALLOWED_USERS": "1"}), "need ARGUS_GITHUB_CLIENT_ID"},
		"org list without a client":         {base(map[string]string{"ARGUS_GITHUB_ALLOWED_ORGS": "1"}), "need ARGUS_GITHUB_CLIENT_ID"},
		"a login in the user list":          {noToken(base(merge(gh, map[string]string{"ARGUS_GITHUB_ALLOWED_USERS": "octocat"}))), "ARGUS_GITHUB_ALLOWED_USERS"},
		"a login in the org list":           {noToken(base(merge(gh, map[string]string{"ARGUS_GITHUB_ALLOWED_ORGS": "1,my-org"}))), "ARGUS_GITHUB_ALLOWED_ORGS"},
		"a negative id":                     {noToken(base(merge(gh, map[string]string{"ARGUS_GITHUB_ALLOWED_USERS": "-1"}))), "ARGUS_GITHUB_ALLOWED_USERS"},
		"no way at all":                     {noToken(base(nil)), "ARGUS_GITHUB_CLIENT_ID with ARGUS_GITHUB_CLIENT_SECRET"},
		"oidc keeps working without github": {noToken(base(oidc)), ""},
	}
	for name, tc := range cases {
		_, err := loadConfig(env(tc.env))
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s: %v", name, err)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("%s: error = %v, want one that names %q", name, err, tc.want)
		}
		if err != nil && strings.Contains(err.Error(), "fake-secret") {
			t.Errorf("%s: the error holds the client secret", name)
		}
	}

	// The lists are read as ids, labels are dropped.
	c, err := loadConfig(env(noToken(base(merge(gh, map[string]string{"ARGUS_GITHUB_ALLOWED_ORGS": "5:org-a, 6"})))))
	if err != nil || c.auth.GitHub == nil {
		t.Fatalf("config = %+v, err = %v", c.auth, err)
	}
	got := c.auth.GitHub.Config()
	if len(got.AllowedUsers) != 1 || got.AllowedUsers[0] != 70595012 || len(got.AllowedOrgs) != 2 || got.AllowedOrgs[1] != 6 {
		t.Errorf("lists = %v and %v", got.AllowedUsers, got.AllowedOrgs)
	}
	// Without the variables there is no GitHub login.
	if c, err := loadConfig(env(base(nil))); err != nil || c.auth.GitHub != nil {
		t.Errorf("without the variables: %v, %v", c.auth.GitHub, err)
	}
}

// A setting of an older version stops the start and says what replaces it. A token in the
// environment must not look as if it still worked.
func TestLoadConfigRefusesRemovedVariables(t *testing.T) {
	for name := range removedVariables {
		_, err := loadConfig(env(base(map[string]string{name: "x"})))
		if err == nil || !strings.Contains(err.Error(), name+" is not used any more") {
			t.Errorf("%s: error = %v", name, err)
		}
		if err != nil && strings.Contains(err.Error(), "ghp_") {
			t.Errorf("%s: the error holds a value", name)
		}
	}
	// Set but empty, as a compose file passes it, is fine.
	if _, err := loadConfig(env(base(map[string]string{"ARGUS_GITHUB_TOKEN": "", "ARGUS_GIT_AUTHOR_NAME": ""}))); err != nil {
		t.Errorf("empty removed variables: %v", err)
	}
	if len(removedVariables) != 8 {
		t.Errorf("%d removed variables listed, want the 8 of the App mode, the token, the author and the owner account", len(removedVariables))
	}
}
