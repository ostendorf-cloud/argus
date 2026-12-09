package auth

import (
	"context"
	"crypto/subtle"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ostendorf-cloud/argus/internal/ghoauth"
	"github.com/ostendorf-cloud/argus/internal/store"
)

// githubCallTimeout bounds the calls to GitHub of one callback together.
const githubCallTimeout = 30 * time.Second

// LocalPath returns next when it is a path of this app, else "/". A path of the app starts
// with one slash. A second slash or a backslash would make the browser read it as another
// host, and a control character has no place in a redirect.
func LocalPath(next string) string {
	if len(next) == 0 || len(next) > 512 || next[0] != '/' {
		return "/"
	}
	if len(next) > 1 && (next[1] == '/' || next[1] == '\\') {
		return "/"
	}
	for _, c := range next {
		if c < 0x20 || c == 0x7f || c == '\\' {
			return "/"
		}
	}
	u, err := url.Parse(next)
	if err != nil || u.Scheme != "" || u.Host != "" {
		return "/"
	}
	return next
}

// handleGitHubLogin starts the authorization code flow with state and a PKCE challenge, both
// kept in the flow cookie.
func (a *Auth) handleGitHubLogin(w http.ResponseWriter, r *http.Request) {
	if a.gh == nil {
		writeText(w, http.StatusNotFound, "Sign in with GitHub is not configured.\n")
		return
	}
	flow := loginFlow{
		State:    randomString(),
		Verifier: randomString(),
		Exp:      a.now().Add(flowLifetime).Unix(),
		Next:     LocalPath(r.URL.Query().Get("next")),
	}
	http.SetCookie(w, &http.Cookie{
		Name:     flowCookie,
		Value:    seal(a.flowKey, flow),
		Path:     "/auth",
		MaxAge:   int(flowLifetime / time.Second),
		HttpOnly: true,
		Secure:   a.secure,
		// Lax, not Strict: the callback is a navigation that comes from GitHub.
		SameSite: http.SameSiteLaxMode,
	})
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, a.gh.AuthorizeURL(a.ghRedirectURI, flow.State, flow.Verifier, a.gh.LoginScopes()), http.StatusFound)
}

// extraScopes are the scopes a signed in user may add through a second authorization. The
// login asks for none of them.
var extraScopes = []string{"admin:repo_hook"}

// handleGitHubScope is the second authorization: the same flow as the login, with state and a
// PKCE challenge, that asks for one more scope. It needs a session of a user who signed in with
// GitHub. The callback checks that the same account comes back, stores the new token with its
// scopes and goes to the local path in next.
func (a *Auth) handleGitHubScope(w http.ResponseWriter, r *http.Request) {
	if a.gh == nil {
		writeText(w, http.StatusNotFound, "Sign in with GitHub is not configured.\n")
		return
	}
	user, err := a.sessionUser(r)
	if err != nil || user.Kind != store.UserGitHub {
		writeText(w, http.StatusUnauthorized, "Sign in with GitHub first.\n")
		return
	}
	scope := r.URL.Query().Get("scope")
	if !slices.Contains(extraScopes, scope) {
		writeText(w, http.StatusBadRequest, "That scope cannot be requested.\n")
		return
	}
	flow := loginFlow{
		State:    randomString(),
		Verifier: randomString(),
		Exp:      a.now().Add(flowLifetime).Unix(),
		Next:     LocalPath(r.URL.Query().Get("next")),
		Subject:  user.Subject,
		Scope:    scope,
	}
	http.SetCookie(w, &http.Cookie{
		Name:     flowCookie,
		Value:    seal(a.flowKey, flow),
		Path:     "/auth",
		MaxAge:   int(flowLifetime / time.Second),
		HttpOnly: true,
		Secure:   a.secure,
		SameSite: http.SameSiteLaxMode,
	})
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, a.gh.AuthorizeURL(a.ghRedirectURI, flow.State, flow.Verifier, a.gh.LoginScopes(scope)), http.StatusFound)
}

// handleGitHubCallback finishes the flow: it checks the state, exchanges the code, asks GitHub
// who the account is, checks the allowlist and gives a session. It never logs the request URL,
// which carries the code, and never a token.
func (a *Auth) handleGitHubCallback(w http.ResponseWriter, r *http.Request) {
	if a.gh == nil {
		writeText(w, http.StatusNotFound, "Sign in with GitHub is not configured.\n")
		return
	}
	var flow loginFlow
	valid := false
	if c, err := r.Cookie(flowCookie); err == nil {
		valid = unseal(a.flowKey, c.Value, &flow) && flow.State != "" && flow.Verifier != "" && a.now().Unix() < flow.Exp
	}
	// The cookie is good for one callback.
	a.clearCookie(w, flowCookie, "/auth")
	q := r.URL.Query()
	if !valid || subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(flow.State)) != 1 {
		writeText(w, http.StatusBadRequest, "The login has expired or was not started here. Open /auth/github/login to start again.\n")
		return
	}
	if code := q.Get("error"); code != "" {
		slog.Warn("auth: GitHub refused the login", "error", clip(code, 100))
		// A user who denies the second authorization is already signed in. The page they came
		// from says that the scope was denied.
		if flow.Scope != "" && code == "access_denied" {
			w.Header().Set("Cache-Control", "no-store")
			http.Redirect(w, r, scopeDeniedPath(flow.Next), http.StatusSeeOther)
			return
		}
		writeText(w, http.StatusBadRequest, "GitHub refused the login: "+clip(code, 100)+"\n")
		return
	}
	code := q.Get("code")
	if code == "" {
		writeText(w, http.StatusBadRequest, "GitHub sent no code.\n")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), githubCallTimeout)
	defer cancel()
	now := a.now()
	grant, err := a.gh.Exchange(ctx, code, a.ghRedirectURI, flow.Verifier, now)
	if err != nil {
		slog.Error("auth: the code exchange with GitHub failed", "error", err)
		writeText(w, http.StatusBadGateway, "GitHub did not accept the code. Try again.\n")
		return
	}
	account, err := a.gh.Account(ctx, grant.Access)
	if err != nil {
		slog.Error("auth: GitHub gave no account", "error", err)
		writeText(w, http.StatusBadGateway, "GitHub did not say who you are. Try again later.\n")
		return
	}
	// A second authorization is for the user who started it. Another account on the browser of
	// GitHub must not replace the token of this user, nor sign in as someone else here.
	if flow.Subject != "" && flow.Subject != strconv.FormatInt(account.ID, 10) {
		slog.Warn("auth: the second authorization came back with another account", "github_id", account.ID)
		writeText(w, http.StatusForbidden, "GitHub signed in another account than the one in Argus. Sign in to GitHub with the same account and try again.\n")
		return
	}
	// The user may deny a scope on the consent page of GitHub. A sign-in without a required scope
	// would break later, so it ends here: no session and nothing stored. The answer of the token
	// endpoint names the scopes. The header of GET /user confirms them when the answer has none.
	granted := grant.Scopes
	if len(granted) == 0 {
		granted = account.Scopes
	}
	if missing := a.gh.MissingScopes(granted); len(missing) > 0 {
		slog.Warn("auth: login with missing scopes", "github_id", account.ID, "github_login", account.Login, "missing", missing)
		writeText(w, http.StatusForbidden,
			"The sign in did not grant what Argus needs.\n\n"+
				"Missing scopes: "+strings.Join(missing, ", ")+"\n\n"+
				"Sign in again and allow every permission GitHub asks for.\n")
		return
	}
	allowed, err := a.gh.Allowed(ctx, grant.Access, account.ID)
	if err != nil {
		slog.Error("auth: the allowlist could not be checked", "github_id", account.ID, "error", err)
		writeText(w, http.StatusBadGateway, "The allowlist could not be checked. Try again later.\n")
		return
	}
	if !allowed {
		slog.Warn("auth: login of an account that is not on the allowlist", "github_login", account.Login, "github_id", account.ID)
		writeText(w, http.StatusForbidden,
			"This GitHub account may not sign in to this Argus instance.\n\n"+
				"Login: "+account.Login+"\n"+
				"GitHub id: "+strconv.FormatInt(account.ID, 10)+"\n\n"+
				"Ask the administrator to add the id to ARGUS_GITHUB_ALLOWED_USERS,\n"+
				"or to add the account to an organisation listed in ARGUS_GITHUB_ALLOWED_ORGS.\n"+
				"Then sign in again.\n")
		return
	}
	emails, err := a.gh.Emails(ctx, grant.Access)
	if err != nil {
		slog.Error("auth: GitHub gave no email addresses", "github_id", account.ID, "error", err)
		writeText(w, http.StatusBadGateway, "GitHub did not list your email addresses. Try again later.\n")
		return
	}
	def := ghoauth.DefaultEmail(emails)
	if def == "" {
		slog.Warn("auth: login of an account without a verified email address", "github_id", account.ID)
		writeText(w, http.StatusForbidden, "This GitHub account has no verified email address. Verify one at GitHub, then sign in again.\n")
		return
	}
	addresses := make([]string, 0, len(emails))
	for _, e := range emails {
		addresses = append(addresses, e.Email)
	}
	// The user is the numeric id of the account. Login, name and email are refreshed here and
	// never identify anyone.
	user, err := a.ghUsers.LoginGitHub(ctx, store.GitHubLogin{
		Identity:     store.Identity{Kind: store.UserGitHub, Subject: strconv.FormatInt(account.ID, 10), DisplayName: account.CommitName()},
		Token:        store.OAuthToken{Access: grant.Access, Refresh: grant.Refresh, ExpiresAt: grant.ExpiresAt, RefreshExpiresAt: grant.RefreshExpiresAt},
		Rec:          store.TokenRecord{Kind: store.TokenOAuth, GitHubLogin: account.Login, GitHubID: account.ID, Scopes: granted},
		Name:         account.CommitName(),
		Emails:       addresses,
		DefaultEmail: def,
	}, now)
	if !a.sessionFor(w, r, user, err) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	next := LocalPath(flow.Next)
	if flow.Scope != "" && !slices.Contains(granted, flow.Scope) {
		// The login went through, the extra scope was not granted. The page says so.
		next = scopeDeniedPath(flow.Next)
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// scopeDeniedPath is the local path next with the query parameter scope_denied=1. The page
// reads it and tells the user that the scope was denied.
func scopeDeniedPath(next string) string {
	local := LocalPath(next)
	u, err := url.Parse(local)
	if err != nil {
		return local
	}
	q := u.Query()
	q.Set("scope_denied", "1")
	u.RawQuery = q.Encode()
	return u.String()
}
