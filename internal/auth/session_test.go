package auth

import (
	"net/http"
	"testing"
	"time"
)

// A session cookie is only as good as the owner the server is configured for now.
func TestSessionIsBoundToTheConfiguredOwner(t *testing.T) {
	base := Config{PublicURL: testPublicURL, OIDCIssuer: "https://id.example/realms/main", OIDCClientID: testClientID,
		CookieKey: testCookieKey}
	exp := time.Now().Add(time.Hour).Unix()
	for _, tc := range []struct {
		name         string
		ownerSubject string
		ownerEmail   string
		cookie       session
		want         int
	}{
		{"the owner subject", "sub-1", "", session{Sub: "sub-1", Exp: exp}, http.StatusOK},
		{"another subject", "sub-1", "", session{Sub: "sub-2", Exp: exp}, http.StatusUnauthorized},
		{"another subject with the owner email", "sub-1", "owner@example.com",
			session{Sub: "sub-2", Email: "Owner@example.com", Exp: exp}, http.StatusOK},
		{"another subject with another email", "sub-1", "owner@example.com",
			session{Sub: "sub-2", Email: "other@example.com", Exp: exp}, http.StatusUnauthorized},
		{"owner by email only", "", "owner@example.com",
			session{Sub: "sub-2", Email: "owner@example.com", Exp: exp}, http.StatusOK},
		{"owner by email only, another email", "", "owner@example.com",
			session{Sub: "sub-2", Email: "other@example.com", Exp: exp}, http.StatusUnauthorized},
	} {
		cfg := base
		cfg.OwnerSubject, cfg.OwnerEmail = tc.ownerSubject, tc.ownerEmail
		e := newEnv(t, cfg, nil)
		cookie := &http.Cookie{Name: sessionCookie, Value: seal(e.auth.sessionKey, tc.cookie)}
		if rec := e.do(http.MethodGet, "/api/v1/me", "", nil, cookie); rec.Code != tc.want {
			t.Errorf("%s: status %d, want %d", tc.name, rec.Code, tc.want)
		}
	}
}
