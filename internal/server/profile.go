package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"unicode"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/auth"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/ghoauth"
	"github.com/ostendorf-cloud/argus/internal/github"
	"github.com/ostendorf-cloud/argus/internal/sshkey"
	"github.com/ostendorf-cloud/argus/internal/store"
)

// maxTokenLength bounds a token we take. A fine-grained token is about 100 characters.
const maxTokenLength = 255

// requireSetup refuses a request while the profile lacks the author name, the email or the
// token. It answers the request and returns false then. Devices do not need the setup, so the
// device routes do not call it.
func (s *wsCtx) requireSetup(w http.ResponseWriter, r *http.Request) bool {
	ok, err := s.store.SetupComplete(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return false
	}
	if !ok {
		writeErrorMsg(w, http.StatusConflict,
			"finish the setup first: the profile needs the author name, the email and a GitHub token",
			core.NewMsg("err.setupIncomplete"))
		return false
	}
	return true
}

// profile reads the profile and the token record of the workspace.
func (s *wsCtx) profile(ctx context.Context) (api.Profile, error) {
	p, err := s.store.Profile(ctx)
	if err != nil {
		return api.Profile{}, err
	}
	out := api.Profile{GitName: p.GitName, GitEmail: p.GitEmail, Confirmed: p.Confirmed, Profiles: []api.IdentityProfile{}}
	list, err := s.store.ListProfiles(ctx)
	if err != nil {
		return api.Profile{}, err
	}
	used, err := s.store.RepositoryProfiles(ctx)
	if err != nil {
		return api.Profile{}, err
	}
	counts := map[string]int{}
	for _, u := range used {
		counts[u.ID]++
	}
	for _, ip := range list {
		out.Profiles = append(out.Profiles, api.IdentityProfile{ID: ip.ID, Label: ip.Label, GitName: ip.GitName, GitEmail: ip.GitEmail,
			SigningKey: ip.SigningKey, Fingerprint: sshkey.Fingerprint(ip.SigningKey), Default: ip.Default, Confirmed: ip.Confirmed,
			Repositories: counts[ip.ID]})
	}
	rec, err := s.store.TokenRecord(ctx)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return api.Profile{}, err
	default:
		scopes := rec.Scopes
		if scopes == nil {
			scopes = []string{}
		}
		out.Token = &api.GitHubToken{Kind: rec.Kind, Login: rec.GitHubLogin, Scopes: scopes,
			Repositories: rec.Repositories, RepositoriesTruncated: rec.Truncated, VerifiedAt: rec.VerifiedAt}
	}
	return out, nil
}

func (s *wsCtx) writeProfile(w http.ResponseWriter, r *http.Request) {
	p, err := s.profile(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *wsCtx) getProfile(w http.ResponseWriter, r *http.Request) { s.writeProfile(w, r) }

// putProfile stores the author name and email. Both must pass the rules of a commit identity.
func (s *wsCtx) putProfile(w http.ResponseWriter, r *http.Request) {
	var req api.ProfileUpdate
	if !decode(w, r, &req) {
		return
	}
	id := api.GitIdentity{Name: strings.TrimSpace(req.GitName), Email: strings.TrimSpace(req.GitEmail)}
	if isGitHubUser(r) {
		// Name and email are not free text: the name is the account's, the email is one of
		// its verified addresses.
		var ok bool
		if id, ok = s.githubIdentity(w, r, id); !ok {
			return
		}
	}
	if err := ValidGitIdentity(id); err != nil {
		writeErrorMsg(w, http.StatusBadRequest, err.Error(), core.NewMsg("err.identityInvalid", "reason", err.Error()))
		return
	}
	if err := s.store.SetProfile(r.Context(), id.Name, id.Email); err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeProfile(w, r)
}

// isGitHubUser reports whether the user of the request signed in with GitHub.
func isGitHubUser(r *http.Request) bool {
	u, ok := auth.UserFrom(r.Context())
	return ok && u.Kind == store.UserGitHub
}

// accountToken opens the stored token of the user for a call to the account API. It answers the
// request and returns false when no token can be used.
func (s *wsCtx) accountToken(w http.ResponseWriter, r *http.Request) (string, bool) {
	// The same rule as for every call to GitHub: a token past its end that could not be
	// refreshed is never sent. The context was bound after the refresh, so a token that is
	// read here is the fresh one.
	if s.expired != nil {
		s.log.Warn("the account cannot be asked, the token is expired", "workspace", s.id, "error", s.expired)
		writeErrorMsg(w, http.StatusBadGateway, "GitHub did not answer, try again", core.NewMsg("err.githubUnreachable"))
		return "", false
	}
	token, err := s.store.Token(r.Context())
	if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrOpen) {
		writeErrorMsg(w, http.StatusConflict, "sign in with GitHub again", core.NewMsg("err.signInAgain"))
		return "", false
	}
	if err != nil {
		s.fail(w, r, err)
		return "", false
	}
	return token, true
}

// verifiedEmails asks GitHub for the verified addresses of the account of the stored token. It
// answers the request and returns false on a failure.
func (s *wsCtx) verifiedEmails(w http.ResponseWriter, r *http.Request) ([]ghoauth.Email, bool) {
	if s.emails == nil {
		writeErrorMsg(w, http.StatusConflict, "Sign in with GitHub is not configured", core.NewMsg("err.notGitHubUser"))
		return nil, false
	}
	token, ok := s.accountToken(w, r)
	if !ok {
		return nil, false
	}
	list, err := s.emails(r.Context(), token)
	switch {
	case errors.Is(err, ghoauth.ErrBadToken):
		writeErrorMsg(w, http.StatusConflict, "sign in with GitHub again", core.NewMsg("err.signInAgain"))
		return nil, false
	case err != nil:
		s.log.Warn("list the email addresses of a GitHub account failed", "workspace", s.id, "error", err)
		writeErrorMsg(w, http.StatusBadGateway, "GitHub did not answer, try again", core.NewMsg("err.githubUnreachable"))
		return nil, false
	}
	return list, true
}

// githubIdentity checks the identity a GitHub user asks for. The name stays the one of the
// account, the email must be a verified address of it. It answers the request and returns
// false when the identity is refused.
func (s *wsCtx) githubIdentity(w http.ResponseWriter, r *http.Request, want api.GitIdentity) (api.GitIdentity, bool) {
	p, err := s.store.Profile(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return api.GitIdentity{}, false
	}
	if want.Name != "" && want.Name != p.GitName {
		writeErrorMsg(w, http.StatusBadRequest, "the name comes from the GitHub account", core.NewMsg("err.identityFixed"))
		return api.GitIdentity{}, false
	}
	list, ok := s.verifiedEmails(w, r)
	if !ok {
		return api.GitIdentity{}, false
	}
	for _, e := range list {
		if strings.EqualFold(e.Email, want.Email) {
			return api.GitIdentity{Name: p.GitName, Email: e.Email}, true
		}
	}
	writeErrorMsg(w, http.StatusBadRequest, "that address is not a verified address of the GitHub account", core.NewMsg("err.emailNotVerified"))
	return api.GitIdentity{}, false
}

// getEmails lists the verified addresses the user can pick for the commits.
func (s *wsCtx) getEmails(w http.ResponseWriter, r *http.Request) {
	if !isGitHubUser(r) {
		writeErrorMsg(w, http.StatusConflict, "only a user who signed in with GitHub has addresses to pick", core.NewMsg("err.notGitHubUser"))
		return
	}
	list, ok := s.verifiedEmails(w, r)
	if !ok {
		return
	}
	out := api.ProfileEmails{Emails: mapSlice(list, func(e ghoauth.Email) api.ProfileEmail {
		return api.ProfileEmail{Email: e.Email, Primary: e.Primary, Noreply: e.Noreply()}
	})}
	writeJSON(w, http.StatusOK, out)
}

// validTokenText checks the form of a token before it goes anywhere: printable ASCII without
// spaces, of a sane length.
func validTokenText(t string) bool {
	if t == "" || len(t) > maxTokenLength {
		return false
	}
	for _, c := range t {
		if c > unicode.MaxASCII || !unicode.IsPrint(c) || unicode.IsSpace(c) {
			return false
		}
	}
	return true
}

// putToken checks a personal access token at GitHub and stores it. GitHub is asked first: a
// token it rejects is not stored. It never returns the token.
func (s *wsCtx) putToken(w http.ResponseWriter, r *http.Request) {
	if isGitHubUser(r) {
		writeErrorMsg(w, http.StatusConflict, "the token of a GitHub user comes from the login", core.NewMsg("err.tokenFromLogin"))
		return
	}
	var req api.TokenUpload
	if !decode(w, r, &req) {
		return
	}
	token := strings.TrimSpace(req.Token)
	if !validTokenText(token) {
		writeErrorMsg(w, http.StatusBadRequest, "that is not a GitHub token", core.NewMsg("err.tokenInvalid"))
		return
	}
	info, err := s.inspect(r.Context(), token)
	switch {
	case errors.Is(err, github.ErrUnauthorized):
		writeErrorMsg(w, http.StatusUnprocessableEntity, "GitHub does not accept this token", core.NewMsg("err.tokenRejected"))
		return
	case err != nil:
		// The error text can hold a response of GitHub, never the token.
		s.log.Warn("inspect a token at GitHub failed", "workspace", s.id, "error", err)
		writeErrorMsg(w, http.StatusBadGateway, "GitHub did not answer, try again", core.NewMsg("err.githubUnreachable"))
		return
	}
	rec := store.TokenRecord{Kind: info.Kind, GitHubLogin: info.Login, GitHubID: info.ID, Scopes: info.Scopes,
		Repositories: info.Repositories, Truncated: info.Truncated}
	if err := s.store.SaveToken(r.Context(), token, rec); err != nil {
		s.fail(w, r, err)
		return
	}
	// A working token ends the state reauth. A suspended workspace stays suspended.
	if _, err := s.db.SetWorkspaceStateIf(r.Context(), s.id, store.WorkspaceReauth, store.WorkspaceActive, ""); err != nil {
		s.fail(w, r, err)
		return
	}
	s.reachable.clear()
	s.writeProfile(w, r)
}

// deleteToken removes the stored token. The workspace waits for a new one then: the loop and
// the job hand-out skip it, as for a token GitHub rejects.
func (s *wsCtx) deleteToken(w http.ResponseWriter, r *http.Request) {
	if isGitHubUser(r) {
		writeErrorMsg(w, http.StatusConflict, "the token of a GitHub user comes from the login", core.NewMsg("err.tokenFromLogin"))
		return
	}
	if err := s.store.DeleteToken(r.Context()); err != nil {
		s.fail(w, r, err)
		return
	}
	if _, err := s.db.SetWorkspaceStateIf(r.Context(), s.id, store.WorkspaceActive, store.WorkspaceReauth, "the token was removed"); err != nil {
		s.fail(w, r, err)
		return
	}
	s.reachable.clear()
	s.writeProfile(w, r)
}
