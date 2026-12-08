package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"unicode"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/github"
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
	out := api.Profile{GitName: p.GitName, GitEmail: p.GitEmail}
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
