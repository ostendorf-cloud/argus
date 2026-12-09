package auth

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/ostendorf-cloud/argus/internal/store"
)

const (
	// keysRefetchInterval limits how often an unknown key id triggers a new fetch of the key set.
	keysRefetchInterval = time.Minute
	// clockSkew is the tolerated clock difference to the issuer.
	clockSkew = time.Minute
	// maxResponseBytes bounds a response of the issuer.
	maxResponseBytes = 1 << 20
)

// provider is the part of the OIDC discovery document the login needs.
type provider struct {
	Issuer                string   `json:"issuer"`
	AuthorizationEndpoint string   `json:"authorization_endpoint"`
	TokenEndpoint         string   `json:"token_endpoint"`
	JWKSURI               string   `json:"jwks_uri"`
	UserinfoEndpoint      string   `json:"userinfo_endpoint"`
	AuthMethods           []string `json:"token_endpoint_auth_methods_supported"`
}

// loginFlow is the payload of the login cookie.
type loginFlow struct {
	State    string `json:"state"`
	Nonce    string `json:"nonce"`
	Verifier string `json:"verifier"`
	Exp      int64  `json:"exp"`
	// Next is the local path to go to after the login. Only Sign in with GitHub uses it.
	Next string `json:"next,omitempty"`
	// Subject is set by the second authorization: the GitHub account id of the signed in user.
	// The callback refuses an authorization of another account.
	Subject string `json:"subject,omitempty"`
	// Scope is the scope the second authorization asks for. The callback tells the page when
	// the user did not grant it.
	Scope string `json:"scope,omitempty"`
}

// idClaims are the claims of the ID token the login reads.
type idClaims struct {
	Issuer   string   `json:"iss"`
	Subject  string   `json:"sub"`
	Audience audience `json:"aud"`
	Party    string   `json:"azp"`
	Expires  float64  `json:"exp"`
	IssuedAt float64  `json:"iat"`
	Nonce    string   `json:"nonce"`
	Email    string   `json:"email"`
	// EmailVerified counts only as the JSON value true.
	EmailVerified any    `json:"email_verified"`
	Name          string `json:"name"`
	Username      string `json:"preferred_username"`
	// raw holds every claim, for the groups claim whose name is configured.
	raw map[string]json.RawMessage
}

// audience is the "aud" claim: one string or a list of strings.
type audience []string

// UnmarshalJSON accepts both forms of the claim.
func (a *audience) UnmarshalJSON(data []byte) error {
	var one string
	if err := json.Unmarshal(data, &one); err == nil {
		*a = audience{one}
		return nil
	}
	var many []string
	if err := json.Unmarshal(data, &many); err != nil {
		return errors.New("the aud claim is neither a string nor a list of strings")
	}
	*a = many
	return nil
}

// handleLogin starts the authorization code flow and sends the browser to the issuer.
func (a *Auth) handleLogin(w http.ResponseWriter, r *http.Request) {
	if a.cfg.OIDCIssuer == "" {
		writeText(w, http.StatusNotFound, "OIDC login is not configured.\n")
		return
	}
	p, err := a.discover(r.Context())
	if err != nil {
		slog.Error("auth: OIDC discovery failed", "error", err)
		writeText(w, http.StatusBadGateway, "The login provider is not reachable. Try again later.\n")
		return
	}
	target, err := url.Parse(p.AuthorizationEndpoint)
	if err != nil {
		slog.Error("auth: the authorization endpoint is not a URL")
		writeText(w, http.StatusBadGateway, "The login provider is not reachable. Try again later.\n")
		return
	}
	flow := loginFlow{
		State:    randomString(),
		Nonce:    randomString(),
		Verifier: randomString(),
		Exp:      a.now().Add(flowLifetime).Unix(),
	}
	http.SetCookie(w, &http.Cookie{
		Name:     flowCookie,
		Value:    seal(a.flowKey, flow),
		Path:     "/auth",
		MaxAge:   int(flowLifetime / time.Second),
		HttpOnly: true,
		Secure:   a.secure,
		// Lax, not Strict: the callback is a navigation that comes from the issuer.
		SameSite: http.SameSiteLaxMode,
	})
	challenge := sha256.Sum256([]byte(flow.Verifier))
	q := target.Query()
	q.Set("response_type", "code")
	q.Set("client_id", a.cfg.OIDCClientID)
	q.Set("redirect_uri", a.redirectURI)
	q.Set("scope", "openid profile email")
	q.Set("state", flow.State)
	q.Set("nonce", flow.Nonce)
	q.Set("code_challenge", base64.RawURLEncoding.EncodeToString(challenge[:]))
	q.Set("code_challenge_method", "S256")
	target.RawQuery = q.Encode()
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, target.String(), http.StatusFound)
}

// handleCallback finishes the flow: it checks the state, exchanges the code, verifies the
// ID token and gives a session to the owner only. It never logs the request URL, which
// carries the code.
func (a *Auth) handleCallback(w http.ResponseWriter, r *http.Request) {
	if a.cfg.OIDCIssuer == "" {
		writeText(w, http.StatusNotFound, "OIDC login is not configured.\n")
		return
	}
	var flow loginFlow
	valid := false
	if c, err := r.Cookie(flowCookie); err == nil {
		valid = unseal(a.flowKey, c.Value, &flow) && flow.State != "" && a.now().Unix() < flow.Exp
	}
	// The cookie is good for one callback.
	a.clearCookie(w, flowCookie, "/auth")
	q := r.URL.Query()
	if !valid || subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(flow.State)) != 1 {
		writeText(w, http.StatusBadRequest, "The login has expired or was not started here. Open /auth/login to start again.\n")
		return
	}
	if code := q.Get("error"); code != "" {
		slog.Warn("auth: the login provider refused the login", "error", clip(code, 100))
		writeText(w, http.StatusBadRequest, "The login provider refused the login: "+clip(code, 100)+"\n")
		return
	}
	code := q.Get("code")
	if code == "" {
		writeText(w, http.StatusBadRequest, "The login provider sent no code.\n")
		return
	}
	p, err := a.discover(r.Context())
	if err != nil {
		slog.Error("auth: OIDC discovery failed", "error", err)
		writeText(w, http.StatusBadGateway, "The login provider is not reachable. Try again later.\n")
		return
	}
	raw, access, err := a.exchange(r.Context(), p, code, flow.Verifier)
	if err != nil {
		slog.Error("auth: the code exchange failed", "error", err)
		writeText(w, http.StatusBadGateway, "The login provider did not accept the code. Try again.\n")
		return
	}
	claims, err := a.verifyIDToken(r.Context(), p, raw, flow.Nonce)
	if err != nil {
		slog.Error("auth: the ID token is not valid", "error", err)
		writeText(w, http.StatusUnauthorized, "The login failed: the ID token is not valid.\n")
		return
	}
	// The provider decides who may sign in. The one check of Argus is the optional group.
	// Some providers leave the groups out of the ID token and give them at the userinfo
	// endpoint. It is asked only when the ID token does not list the group.
	if group := a.cfg.OIDCRequiredGroup; group != "" && !inGroup(claims.groups(a.groupsClaim()), group) &&
		!inGroup(a.userinfoGroups(r.Context(), p, access, claims.Subject), group) {
		slog.Warn("auth: login of an account outside the required group", "sub", claims.Subject)
		writeText(w, http.StatusForbidden,
			"This account may not sign in to this Argus instance.\n\n"+
				"The login provider did not report the group \""+group+"\" for it.\n"+
				"Ask the administrator of the provider to add the account to that group, then sign in again.\n")
		return
	}
	name := claims.Name
	if name == "" {
		name = claims.Username
	}
	if name == "" {
		name = claims.Email
	}
	if name == "" {
		name = claims.Subject
	}
	// The user is the pair of issuer and subject. The email is a claim of the provider and
	// never identifies anyone.
	if !a.startSession(w, r, store.Identity{Kind: store.UserOIDC, Issuer: a.cfg.OIDCIssuer, Subject: claims.Subject, DisplayName: name}) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// groupsClaim is the name of the claim that lists the groups of the account.
func (a *Auth) groupsClaim() string {
	if a.cfg.OIDCGroupsClaim != "" {
		return a.cfg.OIDCGroupsClaim
	}
	return DefaultGroupsClaim
}

// groups returns the strings of a claim of the ID token. A claim can be one string or a list.
func (c idClaims) groups(name string) []string { return claimStrings(c.raw, name) }

// userinfoGroups reads the groups claim from the userinfo endpoint with the access token of the
// login. It returns nil when the provider has no such endpoint, when the call fails and when the
// answer belongs to another subject than the ID token: the answer of the endpoint counts only
// for the account of the ID token. The token never reaches a log.
func (a *Auth) userinfoGroups(ctx context.Context, p *provider, access, subject string) []string {
	if p.UserinfoEndpoint == "" || access == "" {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.UserinfoEndpoint, nil)
	if err != nil {
		slog.Error("auth: the userinfo endpoint is not a URL")
		return nil
	}
	req.Header.Set("Authorization", "Bearer "+access)
	req.Header.Set("Accept", "application/json")
	resp, err := a.hc.Do(req)
	if err != nil {
		slog.Error("auth: the userinfo call failed", "error", clip(err.Error(), 200))
		return nil
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		slog.Error("auth: the userinfo endpoint refused the call", "status", resp.StatusCode)
		return nil
	}
	var claims map[string]json.RawMessage
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(&claims); err != nil {
		slog.Error("auth: the userinfo endpoint did not answer with JSON")
		return nil
	}
	var sub string
	if json.Unmarshal(claims["sub"], &sub) != nil || subtle.ConstantTimeCompare([]byte(sub), []byte(subject)) != 1 {
		slog.Error("auth: the userinfo answer belongs to another subject")
		return nil
	}
	return claimStrings(claims, a.groupsClaim())
}

// claimStrings returns the strings of one claim. A claim can be one string or a list.
func claimStrings(claims map[string]json.RawMessage, name string) []string {
	raw, ok := claims[name]
	if !ok {
		return nil
	}
	var list []string
	if json.Unmarshal(raw, &list) == nil {
		return list
	}
	var one string
	if json.Unmarshal(raw, &one) == nil && one != "" {
		return []string{one}
	}
	return nil
}

// inGroup reports whether the group is in the list. A leading slash does not matter, so the
// path form of Keycloak, "/admins", matches "admins".
func inGroup(list []string, group string) bool {
	want := strings.TrimPrefix(group, "/")
	return slices.ContainsFunc(list, func(g string) bool { return strings.TrimPrefix(g, "/") == want })
}

// discover returns the discovery document. It fetches it on first use and caches a good one.
func (a *Auth) discover(ctx context.Context) (*provider, error) {
	a.oidcMu.Lock()
	defer a.oidcMu.Unlock()
	if a.provider != nil {
		return a.provider, nil
	}
	var p provider
	if err := a.getJSON(ctx, strings.TrimSuffix(a.cfg.OIDCIssuer, "/")+"/.well-known/openid-configuration", &p); err != nil {
		return nil, fmt.Errorf("discovery: %w", err)
	}
	if p.Issuer != a.cfg.OIDCIssuer {
		return nil, fmt.Errorf("discovery: the document names the issuer %q, configured is %q", p.Issuer, a.cfg.OIDCIssuer)
	}
	if p.AuthorizationEndpoint == "" || p.TokenEndpoint == "" || p.JWKSURI == "" {
		return nil, errors.New("discovery: the document lacks an endpoint")
	}
	a.provider = &p
	return a.provider, nil
}

// exchange trades the code for the ID token and the access token at the token endpoint.
func (a *Auth) exchange(ctx context.Context, p *provider, code, verifier string) (idToken, accessToken string, err error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", a.redirectURI)
	form.Set("code_verifier", verifier)
	// client_secret_basic is the default of the specification when the document lists nothing.
	basic := a.cfg.OIDCClientSecret != "" &&
		(len(p.AuthMethods) == 0 || slices.Contains(p.AuthMethods, "client_secret_basic") || !slices.Contains(p.AuthMethods, "client_secret_post"))
	switch {
	case a.cfg.OIDCClientSecret == "":
		form.Set("client_id", a.cfg.OIDCClientID)
	case !basic:
		form.Set("client_id", a.cfg.OIDCClientID)
		form.Set("client_secret", a.cfg.OIDCClientSecret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", "", errors.New("token endpoint: not a URL")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if basic {
		// RFC 6749 section 2.3.1: both parts are form encoded before the basic encoding.
		req.SetBasicAuth(url.QueryEscape(a.cfg.OIDCClientID), url.QueryEscape(a.cfg.OIDCClientSecret))
	}
	resp, err := a.hc.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("token endpoint: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var body struct {
		IDToken     string `json:"id_token"`
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	decodeErr := json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(&body)
	if resp.StatusCode != http.StatusOK {
		// Only the error code of RFC 6749 goes into the text, never the body.
		return "", "", fmt.Errorf("token endpoint: status %d, error %q", resp.StatusCode, clip(body.Error, 100))
	}
	if decodeErr != nil {
		return "", "", errors.New("token endpoint: the response is not JSON")
	}
	if body.IDToken == "" {
		return "", "", errors.New("token endpoint: the response has no id_token")
	}
	return body.IDToken, body.AccessToken, nil
}

// verifyIDToken checks signature and claims of an ID token. Its errors describe the
// failure without quoting the token.
func (a *Auth) verifyIDToken(ctx context.Context, p *provider, raw, nonce string) (idClaims, error) {
	var claims idClaims
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return claims, errors.New("the token does not have three parts")
	}
	var header struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := decodeSegment(parts[0], &header); err != nil {
		return claims, fmt.Errorf("token header: %w", err)
	}
	if header.Alg != "RS256" {
		return claims, fmt.Errorf("the token is signed with %q, only RS256 is accepted", clip(header.Alg, 20))
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return claims, errors.New("the token signature is not base64url")
	}
	key, err := a.key(ctx, p, header.Kid)
	if err != nil {
		return claims, err
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], sig); err != nil {
		return claims, errors.New("the token signature does not verify")
	}
	if err := decodeSegment(parts[1], &claims); err != nil {
		return claims, fmt.Errorf("token claims: %w", err)
	}
	if err := decodeSegment(parts[1], &claims.raw); err != nil {
		return claims, fmt.Errorf("token claims: %w", err)
	}

	now := a.now()
	switch {
	case claims.Issuer != a.cfg.OIDCIssuer:
		return claims, fmt.Errorf("the token is from the issuer %q", clip(claims.Issuer, 200))
	case !slices.Contains(claims.Audience, a.cfg.OIDCClientID):
		return claims, errors.New("the token is for another audience")
	case len(claims.Audience) > 1 && claims.Party == "":
		return claims, errors.New("the token has several audiences and no azp claim")
	case claims.Party != "" && claims.Party != a.cfg.OIDCClientID:
		return claims, errors.New("the token is for another authorized party")
	case claims.Expires == 0:
		return claims, errors.New("the token has no exp claim")
	case !now.Before(unixTime(claims.Expires)):
		return claims, errors.New("the token is expired")
	case claims.IssuedAt == 0:
		return claims, errors.New("the token has no iat claim")
	case unixTime(claims.IssuedAt).After(now.Add(clockSkew)):
		return claims, errors.New("the token is issued in the future")
	case nonce == "" || subtle.ConstantTimeCompare([]byte(claims.Nonce), []byte(nonce)) != 1:
		return claims, errors.New("the token carries another nonce")
	case claims.Subject == "":
		return claims, errors.New("the token has no sub claim")
	}
	return claims, nil
}

// key returns the RSA key with the id. An unknown id triggers one new fetch of the key
// set, at most once per keysRefetchInterval: issuers rotate keys.
func (a *Auth) key(ctx context.Context, p *provider, kid string) (*rsa.PublicKey, error) {
	a.oidcMu.Lock()
	defer a.oidcMu.Unlock()
	if a.keys == nil {
		if err := a.fetchKeys(ctx, p); err != nil {
			return nil, err
		}
	} else if _, known := a.keys[kid]; !known && a.now().Sub(a.keysFetched) >= keysRefetchInterval {
		if err := a.fetchKeys(ctx, p); err != nil {
			return nil, err
		}
	}
	if key, ok := a.keys[kid]; ok {
		return key, nil
	}
	return nil, fmt.Errorf("the issuer has no key with the id %q", clip(kid, 100))
}

// fetchKeys loads the RSA signing keys of the issuer. The caller holds oidcMu.
func (a *Auth) fetchKeys(ctx context.Context, p *provider) error {
	var set struct {
		Keys []struct {
			Kty string `json:"kty"`
			Use string `json:"use"`
			Kid string `json:"kid"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := a.getJSON(ctx, p.JWKSURI, &set); err != nil {
		return fmt.Errorf("key set: %w", err)
	}
	keys := map[string]*rsa.PublicKey{}
	for _, k := range set.Keys {
		if k.Kty != "RSA" || (k.Use != "" && k.Use != "sig") {
			continue
		}
		n, errN := base64.RawURLEncoding.DecodeString(strings.TrimRight(k.N, "="))
		e, errE := base64.RawURLEncoding.DecodeString(strings.TrimRight(k.E, "="))
		if errN != nil || errE != nil || len(e) == 0 || len(e) > 4 {
			continue
		}
		key := &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
		if key.N.BitLen() < 2048 || key.E < 3 || key.E%2 == 0 {
			continue
		}
		keys[k.Kid] = key
	}
	if len(keys) == 0 {
		return errors.New("key set: no usable RSA key")
	}
	a.keys = keys
	a.keysFetched = a.now()
	return nil
}

// getJSON fetches a JSON document of the issuer.
func (a *Auth) getJSON(ctx context.Context, target string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return errors.New("not a URL")
	}
	req.Header.Set("Accept", "application/json")
	resp, err := a.hc.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %d", target, resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(v); err != nil {
		return fmt.Errorf("%s did not answer with JSON", target)
	}
	return nil
}

// decodeSegment decodes one base64url JSON part of a token.
func decodeSegment(segment string, v any) error {
	data, err := base64.RawURLEncoding.DecodeString(segment)
	if err != nil {
		return errors.New("not base64url")
	}
	if err := json.Unmarshal(data, v); err != nil {
		return errors.New("not the expected JSON")
	}
	return nil
}

// unixTime converts a numeric date claim.
func unixTime(seconds float64) time.Time {
	return time.Unix(int64(seconds), 0)
}

// clip shortens a value from outside before it reaches a log line or a page.
func clip(s string, n int) string {
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}
