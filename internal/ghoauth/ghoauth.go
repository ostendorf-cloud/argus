// Package ghoauth is the GitHub side of Sign in with GitHub: the calls of the OAuth app (code
// exchange, refresh) and the few API calls the login needs (the account, its verified email
// addresses, its organisations), the allowlist, and the refresh of the stored token.
//
// It uses an OAuth app, not a GitHub App. It uses only the standard library.
package ghoauth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	defaultWebBase = "https://github.com"
	defaultAPIBase = "https://api.github.com"
	userAgent      = "argus"
	// maxBody bounds a response that is read.
	maxBody = 1 << 20
	// maxPages bounds the pages of the organisation list.
	maxPages = 10
	// defaultTimeout bounds a call when New gets no client.
	defaultTimeout = 15 * time.Second
	// noreplySuffix ends the private address GitHub keeps for every account.
	noreplySuffix = "@users.noreply.github.com"
)

// Scopes the login always asks for.
var baseScopes = []string{"repo", "user:email", "write:ssh_signing_key"}

// ScopeReadOrg lets the login read the organisations of the user. It is asked for only when
// an organisation allowlist is set, because GET /user/orgs needs it (or the scope user).
const ScopeReadOrg = "read:org"

var (
	// ErrBadToken means GitHub answered 401 for the token of a call.
	ErrBadToken = errors.New("ghoauth: GitHub does not accept the token")
	// ErrTemporary marks a failure that is worth a retry later: a network error, a status of
	// 500 or above, an answer that is no JSON.
	ErrTemporary = errors.New("ghoauth: temporary failure")
)

// OAuthError is an error answer of GitHub to a token request, for example bad_refresh_token.
// It is permanent: the same request fails again.
type OAuthError struct{ Code string }

func (e *OAuthError) Error() string { return "ghoauth: GitHub refused the request: " + e.Code }

// Config configures the login with GitHub.
type Config struct {
	ClientID     string
	ClientSecret string
	// AllowedUsers and AllowedOrgs hold numeric GitHub ids. Both empty lets nobody in.
	AllowedUsers []int64
	AllowedOrgs  []int64
	// WebBase and APIBase default to github.com and api.github.com. Tests point them at a fake.
	WebBase string
	APIBase string
}

// Client talks to GitHub for the login. It is safe for concurrent use.
type Client struct {
	cfg Config
	hc  *http.Client
}

// New checks the configuration and returns a client. hc nil means a client with a timeout.
func New(cfg Config, hc *http.Client) (*Client, error) {
	if cfg.ClientID == "" || cfg.ClientSecret == "" {
		return nil, errors.New("ghoauth: the client id and the client secret are needed")
	}
	if cfg.WebBase == "" {
		cfg.WebBase = defaultWebBase
	}
	if cfg.APIBase == "" {
		cfg.APIBase = defaultAPIBase
	}
	cfg.WebBase, cfg.APIBase = strings.TrimRight(cfg.WebBase, "/"), strings.TrimRight(cfg.APIBase, "/")
	for _, b := range []string{cfg.WebBase, cfg.APIBase} {
		if u, err := url.Parse(b); err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return nil, errors.New("ghoauth: a base URL is not an http or https URL")
		}
	}
	if hc == nil {
		hc = &http.Client{Timeout: defaultTimeout}
	}
	return &Client{cfg: cfg, hc: hc}, nil
}

// Config returns the configuration, for logs and tests. The client secret is part of it, so a
// caller must not log the value.
func (c *Client) Config() Config { return c.cfg }

// LoginScopes lists the scopes the sign-in asks for. Later authorizations add scopes through
// extra, for example admin:repo_hook for the webhook of a repository.
func (c *Client) LoginScopes(extra ...string) []string {
	scopes := slices.Clone(baseScopes)
	if len(c.cfg.AllowedOrgs) > 0 {
		scopes = append(scopes, ScopeReadOrg)
	}
	for _, s := range extra {
		if !slices.Contains(scopes, s) {
			scopes = append(scopes, s)
		}
	}
	return scopes
}

// Challenge is the S256 code challenge of a verifier.
func Challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// AuthorizeURL is where the browser goes to sign in. GitHub documents code_challenge with
// the method S256 for OAuth apps.
func (c *Client) AuthorizeURL(redirectURI, state, verifier string, scopes []string) string {
	q := url.Values{}
	q.Set("client_id", c.cfg.ClientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("scope", strings.Join(scopes, " "))
	q.Set("state", state)
	q.Set("code_challenge", Challenge(verifier))
	q.Set("code_challenge_method", "S256")
	return c.cfg.WebBase + "/login/oauth/authorize?" + q.Encode()
}

// Grant is the answer of the token endpoint.
type Grant struct {
	Access string
	// Refresh is empty when the OAuth app has no expiring tokens.
	Refresh string
	// ExpiresAt is nil when the token does not expire.
	ExpiresAt        *time.Time
	RefreshExpiresAt *time.Time
	Scopes           []string
}

// Exchange trades the code of the callback for a token.
func (c *Client) Exchange(ctx context.Context, code, redirectURI, verifier string, now time.Time) (Grant, error) {
	form := url.Values{}
	form.Set("client_id", c.cfg.ClientID)
	form.Set("client_secret", c.cfg.ClientSecret)
	form.Set("code", code)
	form.Set("redirect_uri", redirectURI)
	form.Set("code_verifier", verifier)
	return c.token(ctx, form, now)
}

// Refresh trades a refresh token for a new access token. GitHub ends the old access token and
// the old refresh token with it.
func (c *Client) Refresh(ctx context.Context, refresh string, now time.Time) (Grant, error) {
	form := url.Values{}
	form.Set("client_id", c.cfg.ClientID)
	form.Set("client_secret", c.cfg.ClientSecret)
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", refresh)
	return c.token(ctx, form, now)
}

// token posts to the token endpoint. GitHub answers an error with status 200 and an "error"
// field, so the body decides. Errors never hold the request, the secret or the response body.
func (c *Client) token(ctx context.Context, form url.Values, now time.Time) (Grant, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.WebBase+"/login/oauth/access_token", strings.NewReader(form.Encode()))
	if err != nil {
		return Grant{}, errors.New("ghoauth: not a URL")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.hc.Do(req)
	if err != nil {
		// The error of the http package names the URL, which holds no secret: the form is the body.
		return Grant{}, fmt.Errorf("%w: token endpoint: %w", ErrTemporary, err)
	}
	defer func() { _ = resp.Body.Close() }()
	var body struct {
		Access           string `json:"access_token"`
		Scope            string `json:"scope"`
		ExpiresIn        int64  `json:"expires_in"`
		Refresh          string `json:"refresh_token"`
		RefreshExpiresIn int64  `json:"refresh_token_expires_in"`
		Error            string `json:"error"`
	}
	decodeErr := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&body)
	switch {
	case resp.StatusCode >= 500:
		return Grant{}, fmt.Errorf("%w: token endpoint: status %d", ErrTemporary, resp.StatusCode)
	case decodeErr != nil:
		return Grant{}, fmt.Errorf("%w: token endpoint: status %d and no JSON", ErrTemporary, resp.StatusCode)
	case body.Error != "":
		return Grant{}, &OAuthError{Code: clip(body.Error, 60)}
	case resp.StatusCode != http.StatusOK || body.Access == "":
		return Grant{}, &OAuthError{Code: fmt.Sprintf("status %d without a token", resp.StatusCode)}
	}
	g := Grant{Access: body.Access, Refresh: body.Refresh}
	if body.Refresh != "" && body.ExpiresIn > 0 {
		// A token without a refresh token does not expire, whatever the answer says.
		t := now.Add(time.Duration(body.ExpiresIn) * time.Second)
		g.ExpiresAt = &t
		if body.RefreshExpiresIn > 0 {
			r := now.Add(time.Duration(body.RefreshExpiresIn) * time.Second)
			g.RefreshExpiresAt = &r
		}
	} else {
		g.Refresh = ""
	}
	g.Scopes = splitScopes(body.Scope)
	return g, nil
}

// Account is the GitHub account of a token.
type Account struct {
	ID    int64
	Login string
	// Name is the profile name, empty when the account has none.
	Name string
	// Scopes are the scopes the token has, from the header X-OAuth-Scopes. Empty when the header
	// is missing.
	Scopes []string
}

// CommitName is the name of the commits: the profile name, else the login.
func (a Account) CommitName() string {
	if n := strings.TrimSpace(a.Name); n != "" {
		return n
	}
	return a.Login
}

// Account asks GET /user.
func (c *Client) Account(ctx context.Context, token string) (Account, error) {
	var u struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
		Name  string `json:"name"`
	}
	header, err := c.get(ctx, token, "/user", &u)
	if err != nil {
		return Account{}, err
	}
	if u.ID <= 0 || u.Login == "" {
		return Account{}, errors.New("ghoauth: GET /user: no account in the response")
	}
	return Account{ID: u.ID, Login: u.Login, Name: u.Name, Scopes: splitScopes(header.Get("X-OAuth-Scopes"))}, nil
}

// splitScopes reads a list of scopes separated by commas or spaces.
func splitScopes(text string) []string {
	return strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == ' ' })
}

// ScopeSigningKey is the scope for registering a signing key. It is optional at the login.
const ScopeSigningKey = "write:ssh_signing_key"

// RequiredScopes are the scopes a sign-in must have been granted: repo and user:email, and
// read:org when an organization allowlist is set. The scope write:ssh_signing_key is optional.
func (c *Client) RequiredScopes() []string {
	required := []string{"repo", "user:email"}
	if len(c.cfg.AllowedOrgs) > 0 {
		required = append(required, ScopeReadOrg)
	}
	return required
}

// implied lists scopes that include another one, as GitHub documents them.
var implied = map[string][]string{
	"user:email": {"user"},
	ScopeReadOrg: {"write:org", "admin:org"},
}

// MissingScopes returns the required scopes that the granted ones do not cover.
func (c *Client) MissingScopes(granted []string) []string {
	var missing []string
	for _, need := range c.RequiredScopes() {
		if slices.Contains(granted, need) || slices.ContainsFunc(implied[need], func(s string) bool { return slices.Contains(granted, s) }) {
			continue
		}
		missing = append(missing, need)
	}
	return missing
}

// Email is one address of the account.
type Email struct {
	Email    string `json:"email"`
	Primary  bool   `json:"primary"`
	Verified bool   `json:"verified"`
}

// Noreply reports whether the address is the private address of GitHub.
func (e Email) Noreply() bool { return strings.HasSuffix(strings.ToLower(e.Email), noreplySuffix) }

// Emails lists the verified addresses of the account, GET /user/emails. It needs the scope
// user:email.
func (c *Client) Emails(ctx context.Context, token string) ([]Email, error) {
	var all []Email
	if _, err := c.get(ctx, token, "/user/emails?per_page=100", &all); err != nil {
		return nil, err
	}
	var out []Email
	for _, e := range all {
		if e.Verified && e.Email != "" {
			out = append(out, e)
		}
	}
	return out, nil
}

// DefaultEmail picks the address a commit gets unless the user chooses: the noreply address
// when the list has one, else the primary address, else the first one. It is empty for an empty
// list.
func DefaultEmail(list []Email) string {
	for _, e := range list {
		if e.Noreply() {
			return e.Email
		}
	}
	for _, e := range list {
		if e.Primary {
			return e.Email
		}
	}
	if len(list) > 0 {
		return list[0].Email
	}
	return ""
}

// Orgs lists the ids of the organisations the user belongs to, GET /user/orgs. It needs the
// scope read:org or user, which the login asks for when an organisation allowlist is set.
func (c *Client) Orgs(ctx context.Context, token string) ([]int64, error) {
	var ids []int64
	for page := 1; page <= maxPages; page++ {
		var orgs []struct {
			ID int64 `json:"id"`
		}
		if _, err := c.get(ctx, token, "/user/orgs?per_page=100&page="+strconv.Itoa(page), &orgs); err != nil {
			return nil, err
		}
		for _, o := range orgs {
			ids = append(ids, o.ID)
		}
		if len(orgs) < 100 {
			break
		}
	}
	return ids, nil
}

// Allowed reports whether the account may sign in: its id is on the user list, or it belongs
// to an organisation on the organisation list. The organisations are asked only when the
// user list does not decide and an organisation list exists.
func (c *Client) Allowed(ctx context.Context, token string, accountID int64) (bool, error) {
	if slices.Contains(c.cfg.AllowedUsers, accountID) {
		return true, nil
	}
	if len(c.cfg.AllowedOrgs) == 0 {
		return false, nil
	}
	ids, err := c.Orgs(ctx, token)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(ids, func(id int64) bool { return slices.Contains(c.cfg.AllowedOrgs, id) }), nil
}

// UserListed reports whether the id is on the user list, which needs no call.
func (c *Client) UserListed(accountID int64) bool {
	return slices.Contains(c.cfg.AllowedUsers, accountID)
}

// OrgListed reports whether an organisation list exists.
func (c *Client) OrgListed() bool { return len(c.cfg.AllowedOrgs) > 0 }

// get performs a GET with the token and decodes the JSON answer. A 401 is ErrBadToken, a
// status of 500 or above and a network error are ErrTemporary.
func (c *Client) get(ctx context.Context, token, path string, out any) (http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.cfg.APIBase+path, nil)
	if err != nil {
		return nil, errors.New("ghoauth: not a URL")
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: GET %s: %w", ErrTemporary, strings.SplitN(path, "?", 2)[0], err)
	}
	defer func() { _ = resp.Body.Close() }()
	name := strings.SplitN(path, "?", 2)[0]
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return nil, ErrBadToken
	case resp.StatusCode >= 500:
		return nil, fmt.Errorf("%w: GET %s: status %d", ErrTemporary, name, resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("ghoauth: GET %s: status %d", name, resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(out); err != nil {
		return nil, fmt.Errorf("ghoauth: GET %s: the answer is not the expected JSON", name)
	}
	return resp.Header, nil
}

// ParseIDList reads a comma list of numeric GitHub ids. An optional ":label" after an id is
// ignored, so a human can read the list: "70595012:some-name,9919". An empty text is an empty
// list. The error names the entry that is wrong.
func ParseIDList(text string) ([]int64, error) {
	var out []int64
	for _, entry := range strings.Split(text, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		idText, _, _ := strings.Cut(entry, ":")
		id, err := strconv.ParseInt(strings.TrimSpace(idText), 10, 64)
		if err != nil || id <= 0 {
			return nil, fmt.Errorf("%q is not a numeric GitHub id", clip(entry, 40))
		}
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out, nil
}

// clip shortens a value from outside before it reaches a log line or a page.
func clip(s string, n int) string {
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}
