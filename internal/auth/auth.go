// Package auth is the login of the Argus server. An installation has exactly one way to sign
// in: OIDC, or the owner token while OIDC is not configured. A login makes or finds a user
// with an own workspace and a session row in the database. The cookie holds only the random
// id of the session. It uses only the standard library.
//
// Routes, see package api: GET /auth/config, POST /auth/logout, and the routes of the way:
// GET /auth/login and GET /auth/callback for OIDC, POST /auth/token for the owner token.
package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/ghoauth"
	"github.com/ostendorf-cloud/argus/internal/store"
)

const (
	// sessionCookie carries the signed session.
	sessionCookie = "argus_session"
	// flowCookie carries state, nonce and PKCE verifier between login and callback.
	flowCookie = "argus_login"

	sessionLifetime = 30 * 24 * time.Hour
	flowLifetime    = 10 * time.Minute

	// csrfHeader must be "1" on every owner API request that is not GET or HEAD.
	csrfHeader = "X-Argus-CSRF"

	// tokenFailureLimit wrong tokens within tokenFailureWindow lock the token login until
	// the window ends.
	tokenFailureLimit  = 10
	tokenFailureWindow = time.Minute

	// defaultTimeout bounds a request to the issuer when New gets no client.
	defaultTimeout = 10 * time.Second
)

// DefaultGroupsClaim is the claim that lists the groups of an account when the configuration
// names none.
const DefaultGroupsClaim = "groups"

// Config configures the login. An installation has exactly one way to sign in, see chooseWay:
// OIDC when OIDCIssuer is set, else the owner token.
type Config struct {
	// PublicURL is the external root of the server, for example https://argus.ostendorf.cloud.
	// The OIDC redirect URI is PublicURL + "/auth/callback". An https URL makes the cookie Secure.
	PublicURL string
	// OIDCIssuer selects OIDC when set, for example https://keycloak.example/realms/main. The
	// provider decides who may sign in.
	OIDCIssuer       string
	OIDCClientID     string
	OIDCClientSecret string
	// OIDCRequiredGroup, when set, lets only accounts sign in whose ID token lists the group in
	// the claim OIDCGroupsClaim (default "groups").
	OIDCRequiredGroup string
	OIDCGroupsClaim   string
	// GitHub selects Sign in with GitHub when set. It cannot be combined with OIDC. The users
	// store must implement GitHubUsers then.
	GitHub *ghoauth.Client
	// OwnerToken is the owner token login. It is active only while neither OIDC nor GitHub is
	// configured and ignored otherwise. It must have at least 32 characters.
	OwnerToken string
	// CookieKey signs the login flow cookie, at least 32 random bytes.
	CookieKey []byte
}

// User is the logged in user.
type User struct {
	// ID is the id of the user in the database.
	ID string
	// Kind is the way the user signed in: store.UserOIDC or store.UserOwner.
	Kind string
	// Subject is the stable name of the user at the login way, for logs.
	Subject string
	// Name is the display name.
	Name string
	// WorkspaceID is the own workspace of the user.
	WorkspaceID string
}

// Users is what the login needs from the database. *store.DB implements it.
type Users interface {
	LoginUser(ctx context.Context, in store.Identity, now time.Time) (store.User, error)
	CreateSession(ctx context.Context, userID string, idHash []byte, expires time.Time) error
	SessionUser(ctx context.Context, idHash []byte, now time.Time) (store.User, error)
	DeleteSession(ctx context.Context, idHash []byte) error
}

// GitHubUsers is what Sign in with GitHub needs from the database besides Users.
// *store.DB implements it.
type GitHubUsers interface {
	LoginGitHub(ctx context.Context, in store.GitHubLogin, now time.Time) (store.User, error)
}

// loginWay is one way to sign in. An installation has exactly one. A new way is one more type
// here and one more case in chooseWay.
type loginWay interface {
	// name is the short name of the way, as GET /auth/config reports it.
	name() string
	// register adds the routes of the way.
	register(a *Auth, mux *http.ServeMux)
	// describe fills the answer of GET /auth/config.
	describe(c *api.AuthConfig)
}

type oidcWay struct{}

func (oidcWay) name() string { return "oidc" }
func (oidcWay) register(a *Auth, mux *http.ServeMux) {
	mux.HandleFunc("GET /auth/login", a.handleLogin)
	mux.HandleFunc("GET /auth/callback", a.handleCallback)
}
func (oidcWay) describe(c *api.AuthConfig) { c.OIDC = true }

type ownerTokenWay struct{}

func (ownerTokenWay) name() string { return "owner token" }
func (ownerTokenWay) register(a *Auth, mux *http.ServeMux) {
	mux.HandleFunc("POST /auth/token", a.handleToken)
}
func (ownerTokenWay) describe(c *api.AuthConfig) { c.Token = true }

type githubWay struct{}

func (githubWay) name() string { return "github" }
func (githubWay) register(a *Auth, mux *http.ServeMux) {
	mux.HandleFunc("GET /auth/github/login", a.handleGitHubLogin)
	mux.HandleFunc("GET /auth/github/callback", a.handleGitHubCallback)
	mux.HandleFunc("GET /auth/github/scope", a.handleGitHubScope)
}
func (githubWay) describe(c *api.AuthConfig) { c.GitHub = true }

// chooseWay picks the one login way of the installation. ignoredToken is true when an owner
// token is configured next to OIDC or GitHub: the token is then dead and the caller says so in
// the log. OIDC and GitHub together are an error.
func chooseWay(cfg Config) (way loginWay, ignoredToken bool, err error) {
	switch {
	case cfg.OIDCIssuer != "" && cfg.GitHub != nil:
		return nil, false, errors.New("auth: OIDC and Sign in with GitHub are both configured, an installation has exactly one way to sign in")
	case cfg.GitHub != nil:
		return githubWay{}, cfg.OwnerToken != "", nil
	case cfg.OIDCIssuer != "":
		return oidcWay{}, cfg.OwnerToken != "", nil
	case cfg.OwnerToken != "":
		return ownerTokenWay{}, false, nil
	}
	return nil, false, errors.New("auth: no way to sign in is configured, set Sign in with GitHub, the OIDC issuer or an owner token")
}

// Auth holds the login state.
type Auth struct {
	cfg         Config
	users       Users
	way         loginWay
	ignoredTok  bool
	hc          *http.Client
	secure      bool
	redirectURI string
	// gh and ghUsers are set with Sign in with GitHub. ghRedirectURI is its callback.
	gh            *ghoauth.Client
	ghUsers       GitHubUsers
	ghRedirectURI string
	// flowKey is derived from CookieKey.
	flowKey []byte
	// now is the clock. Tests replace it.
	now func() time.Time

	// oidcMu guards the cached discovery document and key set.
	oidcMu      sync.Mutex
	provider    *provider
	keys        map[string]*rsa.PublicKey
	keysFetched time.Time

	// tokenMu guards the failure counter of the token login.
	tokenMu       sync.Mutex
	failures      int
	failuresSince time.Time
}

// New checks the configuration. It does not contact the issuer: discovery happens on the
// first login, so the server starts while Keycloak is down.
func New(cfg Config, users Users, hc *http.Client) (*Auth, error) {
	way, ignored, err := chooseWay(cfg)
	if err != nil {
		return nil, err
	}
	if users == nil {
		return nil, errors.New("auth: no user store")
	}
	if len(cfg.CookieKey) < 32 {
		return nil, errors.New("auth: the cookie key needs at least 32 bytes")
	}
	if _, owner := way.(ownerTokenWay); owner && len(cfg.OwnerToken) < 32 {
		return nil, errors.New("auth: the owner token needs at least 32 characters")
	}
	cfg.PublicURL = strings.TrimRight(cfg.PublicURL, "/")
	if cfg.PublicURL != "" {
		u, err := url.Parse(cfg.PublicURL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return nil, errors.New("auth: the public URL is not an http or https URL")
		}
	}
	if cfg.OIDCIssuer != "" {
		u, err := url.Parse(cfg.OIDCIssuer)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return nil, errors.New("auth: the OIDC issuer is not an http or https URL")
		}
		if cfg.OIDCClientID == "" {
			return nil, errors.New("auth: OIDC needs a client id")
		}
		if cfg.PublicURL == "" {
			return nil, errors.New("auth: OIDC needs the public URL")
		}
	} else if cfg.OIDCRequiredGroup != "" || cfg.OIDCGroupsClaim != "" {
		return nil, errors.New("auth: a required group and a groups claim need OIDC")
	}
	var ghUsers GitHubUsers
	if cfg.GitHub != nil {
		if cfg.PublicURL == "" {
			return nil, errors.New("auth: Sign in with GitHub needs the public URL, it names the callback")
		}
		var ok bool
		if ghUsers, ok = users.(GitHubUsers); !ok {
			return nil, errors.New("auth: the user store cannot log in GitHub users")
		}
	}
	if hc == nil {
		hc = &http.Client{Timeout: defaultTimeout}
	}
	return &Auth{
		cfg:           cfg,
		users:         users,
		way:           way,
		ignoredTok:    ignored,
		hc:            hc,
		secure:        strings.HasPrefix(cfg.PublicURL, "https://"),
		redirectURI:   cfg.PublicURL + "/auth/callback",
		gh:            cfg.GitHub,
		ghUsers:       ghUsers,
		ghRedirectURI: cfg.PublicURL + GitHubCallbackPath,
		flowKey:       deriveKey(cfg.CookieKey, "argus login cookie"),
		now:           time.Now,
	}, nil
}

// GitHubCallbackPath is the path of the callback of Sign in with GitHub. The callback URL of
// the OAuth app is the public URL followed by this path.
const GitHubCallbackPath = "/auth/github/callback"

// Way names the one way to sign in.
func (a *Auth) Way() string { return a.way.name() }

// OwnerTokenIgnored reports that an owner token is configured next to OIDC or Sign in with
// GitHub. The token does nothing then, and the server says so once at start.
func (a *Auth) OwnerTokenIgnored() bool { return a.ignoredTok }

// Register adds the /auth/ routes to mux: the routes of the one way, the config and the logout.
func (a *Auth) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /auth/config", a.handleConfig)
	a.way.register(a, mux)
	mux.HandleFunc("POST /auth/logout", a.handleLogout)
}

// Require wraps the owner API. It answers 401 with {"error": ...} without a valid session,
// and 403 for a request that is not GET or HEAD and lacks the header "X-Argus-CSRF: 1".
// It puts the user into the request context.
func (a *Auth) Require(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, err := a.sessionUser(r)
		if errors.Is(err, errNoSession) {
			writeError(w, http.StatusUnauthorized, "not logged in")
			return
		}
		if err != nil {
			// The database failed. The user is not logged out for that.
			slog.Error("auth: read the session", "error", err)
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get(csrfHeader) != "1" {
			writeError(w, http.StatusForbidden, "the header "+csrfHeader+" is missing")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userKey{}, user)))
	})
}

// userKey is the context key of the user.
type userKey struct{}

// WithUser returns a context that holds the user, as Require does. Tests of handlers behind the
// login use it.
func WithUser(ctx context.Context, user User) context.Context {
	return context.WithValue(ctx, userKey{}, user)
}

// UserFrom returns the user Require stored.
func UserFrom(ctx context.Context) (User, bool) {
	user, ok := ctx.Value(userKey{}).(User)
	return user, ok
}

// ---- handlers -----------------------------------------------------------------------

func (a *Auth) handleConfig(w http.ResponseWriter, _ *http.Request) {
	var c api.AuthConfig
	a.way.describe(&c)
	writeJSON(w, http.StatusOK, c)
}

// handleToken is the token login. A wrong token counts against a limit that is shared by
// all clients: Argus has one owner, and a client address behind a proxy proves nothing.
func (a *Auth) handleToken(w http.ResponseWriter, r *http.Request) {
	if wait := a.tokenLocked(); wait > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait/time.Second)+1))
		writeError(w, http.StatusTooManyRequests, "too many wrong tokens, try again later")
		return
	}
	var body api.TokenLogin
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "the body is not valid JSON")
		return
	}
	// Hashing first makes the comparison independent of the token lengths.
	got := sha256.Sum256([]byte(body.Token))
	want := sha256.Sum256([]byte(a.cfg.OwnerToken))
	if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
		a.tokenFailed()
		slog.Warn("auth: token login with a wrong token")
		writeError(w, http.StatusUnauthorized, "wrong token")
		return
	}
	// The owner token login is one fixed user with one workspace.
	if !a.startSession(w, r, store.Identity{Kind: store.UserOwner, Subject: ownerSubject, DisplayName: "Owner"}) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ownerSubject is the fixed subject of the user of the owner token login.
const ownerSubject = "owner"

// tokenLocked returns how long the token login stays locked, zero when it is open.
func (a *Auth) tokenLocked() time.Duration {
	a.tokenMu.Lock()
	defer a.tokenMu.Unlock()
	wait := a.failuresSince.Add(tokenFailureWindow).Sub(a.now())
	if wait <= 0 {
		a.failures = 0
		return 0
	}
	if a.failures < tokenFailureLimit {
		return 0
	}
	return wait
}

// tokenFailed counts one wrong token. The first one of a window starts the window.
func (a *Auth) tokenFailed() {
	a.tokenMu.Lock()
	defer a.tokenMu.Unlock()
	if a.failures == 0 {
		a.failuresSince = a.now()
	}
	a.failures++
}

// handleLogout deletes the session row, so the cookie is dead at once everywhere, and drops
// the cookie.
func (a *Auth) handleLogout(w http.ResponseWriter, r *http.Request) {
	failed := false
	if c, err := r.Cookie(sessionCookie); err == nil {
		if err := a.users.DeleteSession(r.Context(), hashSession(c.Value)); err != nil {
			slog.Error("auth: delete the session", "error", err)
			failed = true
		}
	}
	// The cookie goes in any case. A failed delete leaves a row that expires by itself, and the
	// answer says so, so the browser does not think the session is gone for good.
	a.clearCookie(w, sessionCookie, "/")
	if failed {
		writeError(w, http.StatusInternalServerError, "the session could not be ended, try again")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- sessions -----------------------------------------------------------------------

// errNoSession means the request has no valid session.
var errNoSession = errors.New("no session")

// hashSession is what the database stores of a session id.
func hashSession(id string) []byte {
	sum := sha256.Sum256([]byte(id))
	return sum[:]
}

// startSession logs the identity in: it finds or creates the user, stores a session row and
// sets the cookie, which holds only the random id. On a failure it answers the request and
// returns false.
func (a *Auth) startSession(w http.ResponseWriter, r *http.Request, in store.Identity) bool {
	user, err := a.users.LoginUser(r.Context(), in, a.now())
	return a.sessionFor(w, r, user, err)
}

// sessionFor finishes a login whose user row is made: it answers a failure of the login, or
// stores the session and sets the cookie.
func (a *Auth) sessionFor(w http.ResponseWriter, r *http.Request, user store.User, err error) bool {
	if errors.Is(err, store.ErrUserRemoved) {
		slog.Warn("auth: login of a removed user", "kind", user.Kind)
		writeText(w, http.StatusForbidden, "This account was removed from this Argus instance.\n")
		return false
	}
	if err != nil {
		slog.Error("auth: login failed", "error", err)
		writeText(w, http.StatusInternalServerError, "The login failed. Try again later.\n")
		return false
	}
	id := randomString()
	expires := a.now().Add(sessionLifetime)
	if err := a.users.CreateSession(r.Context(), user.ID, hashSession(id), expires); err != nil {
		slog.Error("auth: create the session", "error", err)
		writeText(w, http.StatusInternalServerError, "The login failed. Try again later.\n")
		return false
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    id,
		Path:     "/",
		Expires:  expires,
		MaxAge:   int(sessionLifetime / time.Second),
		HttpOnly: true,
		Secure:   a.secure,
		SameSite: http.SameSiteLaxMode,
	})
	return true
}

// sessionUser reads the user of the session cookie from the database. A missing, unknown,
// expired or deleted session, and a removed user, give errNoSession.
func (a *Auth) sessionUser(r *http.Request) (User, error) {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return User{}, errNoSession
	}
	u, err := a.users.SessionUser(r.Context(), hashSession(c.Value), a.now())
	if errors.Is(err, store.ErrNotFound) {
		return User{}, errNoSession
	}
	if err != nil {
		return User{}, err
	}
	return User{ID: u.ID, Kind: u.Kind, Subject: u.Subject, Name: u.DisplayName, WorkspaceID: u.WorkspaceID}, nil
}

// clearCookie makes the browser drop a cookie.
func (a *Auth) clearCookie(w http.ResponseWriter, name, path string) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    "",
		Path:     path,
		Expires:  time.Unix(1, 0),
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   a.secure,
		SameSite: http.SameSiteLaxMode,
	})
}

// deriveKey gives each cookie kind its own key.
func deriveKey(key []byte, purpose string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(purpose))
	return mac.Sum(nil)
}

// seal encodes v as base64url(JSON) + "." + base64url(HMAC-SHA256 over the first part).
func seal(key []byte, v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		// The payloads are plain structs of strings and numbers.
		panic("auth: encode a cookie: " + err.Error())
	}
	payload := base64.RawURLEncoding.EncodeToString(data)
	return payload + "." + base64.RawURLEncoding.EncodeToString(sign(key, payload))
}

// unseal checks the signature of a sealed value and decodes it into v.
func unseal(key []byte, value string, v any) bool {
	payload, sig, ok := strings.Cut(value, ".")
	if !ok {
		return false
	}
	// Strict: one signature has exactly one text form. Without it a changed last character
	// can decode to the same bytes.
	got, err := base64.RawURLEncoding.Strict().DecodeString(sig)
	if err != nil || !hmac.Equal(got, sign(key, payload)) {
		return false
	}
	data, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return false
	}
	return json.Unmarshal(data, v) == nil
}

func sign(key []byte, payload string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(payload))
	return mac.Sum(nil)
}

// randomString returns 32 random bytes as base64url, 43 characters.
func randomString() string {
	b := make([]byte, 32)
	// crypto/rand.Read never fails, it aborts the program instead.
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// ---- responses ----------------------------------------------------------------------

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeError answers in the error format of package api.
func writeError(w http.ResponseWriter, status int, text string) {
	writeJSON(w, status, map[string]string{"error": text})
}

// writeText answers a browser navigation with a plain text page.
func writeText(w http.ResponseWriter, status int, text string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(text))
}
