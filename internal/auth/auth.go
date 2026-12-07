// Package auth is the owner login of the Argus server: OIDC against Keycloak, an optional
// static token for development, and a signed session cookie. It uses only the standard library.
//
// Routes, see package api: GET /auth/config, GET /auth/login, GET /auth/callback,
// POST /auth/token, POST /auth/logout.
package auth

import (
	"context"
	"errors"
	"net/http"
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

// User is the logged in owner.
type User struct {
	Subject string
	Name    string
	Email   string
}

// Auth holds the login state.
type Auth struct{}

// New checks the configuration. It does not contact the issuer: discovery happens on the
// first login, so the server starts while Keycloak is down.
func New(cfg Config, hc *http.Client) (*Auth, error) {
	return nil, errors.New("auth: not implemented")
}

// Register adds the /auth/ routes to mux.
func (a *Auth) Register(mux *http.ServeMux) {}

// Require wraps the owner API. It answers 401 with {"error": ...} without a valid session,
// and 403 for a request that is not GET or HEAD and lacks the header "X-Argus-CSRF: 1".
// It puts the user into the request context.
func (a *Auth) Require(next http.Handler) http.Handler { return next }

// UserFrom returns the user Require stored.
func UserFrom(ctx context.Context) (User, bool) { return User{}, false }
