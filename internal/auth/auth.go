// Package auth is the owner login of the Argus server: OIDC against Keycloak, an optional
// static token for development, and a signed session cookie. It uses only the standard library.
//
// Routes, see package api: GET /auth/config, GET /auth/login, GET /auth/callback,
// POST /auth/token, POST /auth/logout.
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

// Config configures the login. At least one of OIDC and OwnerToken must be set.
type Config struct {
	// PublicURL is the external root of the server, for example https://argus.ostendorf.cloud.
	// The OIDC redirect URI is PublicURL + "/auth/callback". An https URL makes the cookie Secure.
	PublicURL string
	// OIDCIssuer enables OIDC when set, for example https://keycloak.example/realms/main.
	OIDCIssuer       string
	OIDCClientID     string
	OIDCClientSecret string
	// OwnerSubject is the "sub" claim of the single owner account. OwnerEmail is the
	// alternative: the "email" claim, accepted only with email_verified true.
	// With OIDC enabled, at least one of the two must be set. Nobody else gets a session.
	OwnerSubject string
	OwnerEmail   string
	// OwnerToken enables POST /auth/token when set. It must have at least 32 characters.
	OwnerToken string
	// CookieKey signs the session cookie, at least 32 random bytes.
	CookieKey []byte
}

// DefaultWorkspaceID is the workspace of every user for now. It is the id the store creates
// in its first migration.
const DefaultWorkspaceID = "default"

// User is the logged in owner.
type User struct {
	Subject string
	Name    string
	Email   string
	// WorkspaceID is the workspace the user works in. It is always the default workspace for now.
	WorkspaceID string
}

// Auth holds the login state.
type Auth struct {
	cfg         Config
	hc          *http.Client
	secure      bool
	redirectURI string
	// sessionKey and flowKey are derived from CookieKey, so one cookie never passes as the other.
	sessionKey []byte
	flowKey    []byte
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
func New(cfg Config, hc *http.Client) (*Auth, error) {
	if cfg.OIDCIssuer == "" && cfg.OwnerToken == "" {
		return nil, errors.New("auth: neither OIDC nor an owner token is configured")
	}
	if len(cfg.CookieKey) < 32 {
		return nil, errors.New("auth: the cookie key needs at least 32 bytes")
	}
	if cfg.OwnerToken != "" && len(cfg.OwnerToken) < 32 {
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
		if cfg.OwnerSubject == "" && cfg.OwnerEmail == "" {
			return nil, errors.New("auth: OIDC needs the owner subject or the owner email")
		}
	}
	if hc == nil {
		hc = &http.Client{Timeout: defaultTimeout}
	}
	return &Auth{
		cfg:         cfg,
		hc:          hc,
		secure:      strings.HasPrefix(cfg.PublicURL, "https://"),
		redirectURI: cfg.PublicURL + "/auth/callback",
		sessionKey:  deriveKey(cfg.CookieKey, "argus session cookie"),
		flowKey:     deriveKey(cfg.CookieKey, "argus login cookie"),
		now:         time.Now,
	}, nil
}

// Register adds the /auth/ routes to mux.
func (a *Auth) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /auth/config", a.handleConfig)
	mux.HandleFunc("GET /auth/login", a.handleLogin)
	mux.HandleFunc("GET /auth/callback", a.handleCallback)
	mux.HandleFunc("POST /auth/token", a.handleToken)
	mux.HandleFunc("POST /auth/logout", a.handleLogout)
}

// Require wraps the owner API. It answers 401 with {"error": ...} without a valid session,
// and 403 for a request that is not GET or HEAD and lacks the header "X-Argus-CSRF: 1".
// It puts the user into the request context.
func (a *Auth) Require(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, ok := a.sessionUser(r)
		if !ok {
			writeError(w, http.StatusUnauthorized, "not logged in")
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
	writeJSON(w, http.StatusOK, api.AuthConfig{OIDC: a.cfg.OIDCIssuer != "", Token: a.cfg.OwnerToken != ""})
}

// handleToken is the token login. A wrong token counts against a limit that is shared by
// all clients: Argus has one owner, and a client address behind a proxy proves nothing.
func (a *Auth) handleToken(w http.ResponseWriter, r *http.Request) {
	if a.cfg.OwnerToken == "" {
		writeError(w, http.StatusNotFound, "token login is not configured")
		return
	}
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
	subject := a.cfg.OwnerSubject
	if subject == "" {
		subject = "owner"
	}
	a.setSession(w, User{Subject: subject, Name: "Owner", Email: a.cfg.OwnerEmail})
	w.WriteHeader(http.StatusNoContent)
}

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

func (a *Auth) handleLogout(w http.ResponseWriter, _ *http.Request) {
	a.clearCookie(w, sessionCookie, "/")
	w.WriteHeader(http.StatusNoContent)
}

// ---- session cookie -----------------------------------------------------------------

// session is the payload of the session cookie.
type session struct {
	Sub   string `json:"sub"`
	Name  string `json:"name"`
	Email string `json:"email"`
	Exp   int64  `json:"exp"`
}

// setSession logs the user in.
func (a *Auth) setSession(w http.ResponseWriter, user User) {
	expires := a.now().Add(sessionLifetime)
	value := seal(a.sessionKey, session{Sub: user.Subject, Name: user.Name, Email: user.Email, Exp: expires.Unix()})
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    value,
		Path:     "/",
		Expires:  expires,
		MaxAge:   int(sessionLifetime / time.Second),
		HttpOnly: true,
		Secure:   a.secure,
		SameSite: http.SameSiteLaxMode,
	})
}

// sessionUser reads the session cookie. It fails on a missing, tampered or expired one.
func (a *Auth) sessionUser(r *http.Request) (User, bool) {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return User{}, false
	}
	var s session
	if !unseal(a.sessionKey, c.Value, &s) || s.Sub == "" || a.now().Unix() >= s.Exp {
		return User{}, false
	}
	// A cookie of an account that is no longer the configured owner ends here, for example
	// after the owner subject changed. An owner who logs in by email keeps another subject.
	if a.cfg.OIDCIssuer != "" {
		bySubject := a.cfg.OwnerSubject != "" && s.Sub == a.cfg.OwnerSubject
		byEmail := a.cfg.OwnerEmail != "" && strings.EqualFold(s.Email, a.cfg.OwnerEmail)
		if !bySubject && !byEmail {
			return User{}, false
		}
	}
	return User{Subject: s.Sub, Name: s.Name, Email: s.Email, WorkspaceID: DefaultWorkspaceID}, true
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
