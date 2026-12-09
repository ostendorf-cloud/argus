package ghoauth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeGitHub is the token endpoint and the few API routes of GitHub. Every value in it is fake.
type fakeGitHub struct {
	t   *testing.T
	srv *httptest.Server

	mu sync.Mutex
	// codes are the codes the token endpoint accepts once.
	codes map[string]codeSpec
	// verifier of the last exchange, and the form of the last request.
	lastForm map[string]string
	// tokenCalls counts the posts to the token endpoint by grant.
	exchangeCalls, refreshCalls int
	// refresh decides the answer to a refresh. Nil gives a good answer.
	refresh func(call int) (status int, body string)
	// refreshAcc is the account a good refresh answers for.
	refreshAcc Account
	// accounts maps an access token to the account it belongs to.
	accounts map[string]Account
	// orgs are the organisation ids GET /user/orgs lists, emails the answer of GET /user/emails.
	// Tests change them to play a user who left an organisation.
	orgs   []int64
	emails []Email
	// orgCalls counts the calls of GET /user/orgs.
	orgCalls int
	// keyScopes are the scopes of the token for the signing key routes. A route without the scope
	// answers 404 like GitHub. keys are the signing keys of the account, keyRefusal the text of
	// a 422 for the next POST, keyPosts the bodies of the POSTs it took.
	keyScopes  []string
	keys       []SigningKey
	keyRefusal string
	keyPosts   []map[string]string
	// apiStatus overrides the status of the API routes when not zero.
	apiStatus int
	// next is a counter for new tokens.
	next int
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	t.Helper()
	f := &fakeGitHub{t: t, codes: map[string]codeSpec{}, accounts: map[string]Account{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /login/oauth/access_token", f.tokenEndpoint)
	mux.HandleFunc("GET /user", f.userRoute)
	mux.HandleFunc("GET /user/emails", f.emailsRoute)
	mux.HandleFunc("GET /user/orgs", f.orgsRoute)
	mux.HandleFunc("GET /user/ssh_signing_keys", f.listKeysRoute)
	mux.HandleFunc("POST /user/ssh_signing_keys", f.addKeyRoute)
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeGitHub) client(users, orgs []int64) *Client {
	f.t.Helper()
	c, err := New(Config{ClientID: "Iv-fake-id", ClientSecret: "fake-client-secret", AllowedUsers: users, AllowedOrgs: orgs,
		WebBase: f.srv.URL, APIBase: f.srv.URL}, f.srv.Client())
	if err != nil {
		f.t.Fatal(err)
	}
	return c
}

// grantTokens makes a fresh pair of fake tokens and remembers the account behind them.
func (f *fakeGitHub) grantTokens(acc Account) (access, refresh string) {
	f.next++
	access = "gho_fake_access_" + string(rune('a'+f.next))
	refresh = "ghr_fake_refresh_" + string(rune('a'+f.next))
	f.accounts[access] = acc
	return access, refresh
}

func (f *fakeGitHub) tokenEndpoint(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastForm = map[string]string{}
	for k := range r.PostForm {
		f.lastForm[k] = r.PostForm.Get(k)
	}
	w.Header().Set("Content-Type", "application/json")
	if r.PostForm.Get("client_secret") != "fake-client-secret" || r.PostForm.Get("client_id") != "Iv-fake-id" {
		_, _ = w.Write([]byte(`{"error":"incorrect_client_credentials"}`))
		return
	}
	if r.PostForm.Get("grant_type") == "refresh_token" {
		f.refreshCalls++
		if f.refresh != nil {
			status, body := f.refresh(f.refreshCalls)
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
			return
		}
		access, refresh := f.grantTokens(f.refreshAcc)
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": access, "refresh_token": refresh, "expires_in": 28800,
			"refresh_token_expires_in": 15724800, "scope": "repo,user:email", "token_type": "bearer"})
		return
	}
	f.exchangeCalls++
	code := r.PostForm.Get("code")
	spec, ok := f.codes[code]
	if !ok {
		// A used or unknown code. GitHub answers 200 with an error.
		_, _ = w.Write([]byte(`{"error":"bad_verification_code"}`))
		return
	}
	delete(f.codes, code)
	access, refresh := f.grantTokens(spec.acc)
	if !spec.expiring {
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": access, "scope": "repo,user:email", "token_type": "bearer"})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"access_token": access, "refresh_token": refresh, "expires_in": 28800,
		"refresh_token_expires_in": 15724800, "scope": "repo,user:email", "token_type": "bearer"})
}

// addCode makes a code the token endpoint accepts once, for the account.
func (f *fakeGitHub) addCode(code string, acc Account, expiring bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.codes[code] = codeSpec{acc: acc, expiring: expiring}
}

type codeSpec struct {
	acc      Account
	expiring bool
}

func (f *fakeGitHub) bearer(r *http.Request) string {
	return strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
}

func (f *fakeGitHub) userRoute(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	acc, ok := f.accounts[f.bearer(r)]
	if f.apiStatus != 0 {
		w.WriteHeader(f.apiStatus)
		return
	}
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"id": acc.ID, "login": acc.Login, "name": acc.Name})
}

func (f *fakeGitHub) emailsRoute(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.accounts[f.bearer(r)]; !ok {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	_ = json.NewEncoder(w).Encode(f.emails)
}

func (f *fakeGitHub) orgsRoute(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.orgCalls++
	if f.apiStatus != 0 {
		w.WriteHeader(f.apiStatus)
		return
	}
	if _, ok := f.accounts[f.bearer(r)]; !ok {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	var out []map[string]any
	for _, id := range f.orgs {
		out = append(out, map[string]any{"id": id})
	}
	_ = json.NewEncoder(w).Encode(out)
}
