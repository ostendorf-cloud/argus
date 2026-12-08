package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/auth"
	"github.com/ostendorf-cloud/argus/internal/store"
)

// wsCtx is the server bound to one workspace. Everything that reads or writes the state of a
// workspace is a method of wsCtx, so it can only reach the store, the GitHub client and the
// git identity of that workspace. The Server itself holds none of them. The embedded Server
// gives the shared parts: the configuration, the clock, the log and the loop memory.
type wsCtx struct {
	*Server
	*wsMemory
	id       string
	store    *store.Store
	gh       GitHub
	identity api.GitIdentity
	// state is the state of the workspace when the context was made.
	state string
}

// wsKey is the context key of the wsCtx of a request.
type wsKey struct{}

// bind makes the context of a workspace. It asks the hooks for the GitHub client and the identity.
func (s *Server) bind(ctx context.Context, w store.Workspace) (*wsCtx, error) {
	gh, err := s.githubFor(ctx, w.ID)
	if err != nil {
		return nil, fmt.Errorf("github client of workspace %s: %w", w.ID, err)
	}
	identity, err := s.identityFor(ctx, w.ID)
	if err != nil {
		return nil, fmt.Errorf("git identity of workspace %s: %w", w.ID, err)
	}
	return &wsCtx{Server: s, wsMemory: s.memoryOf(w.ID), id: w.ID, store: s.db.Workspace(w.ID), gh: gh, identity: identity, state: w.State}, nil
}

// wsOf loads the workspace and makes its context. An unknown workspace gets store.ErrNotFound.
func (s *Server) wsOf(ctx context.Context, workspaceID string) (*wsCtx, error) {
	w, err := s.db.GetWorkspace(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	return s.bind(ctx, w)
}

// inWorkspace gives every owner request the context of the workspace of its user. It runs
// behind the login, which stores the user. The handlers read the context with ws.
func (s *Server) inWorkspace(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, ok := auth.UserFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "not logged in")
			return
		}
		// A user without a workspace gets none. There is no fallback to the default workspace.
		if u.WorkspaceID == "" {
			writeError(w, http.StatusForbidden, "the user has no workspace")
			return
		}
		ws, err := s.wsOf(r.Context(), u.WorkspaceID)
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusForbidden, "the workspace of the user does not exist")
			return
		}
		if err != nil {
			s.fail(w, r, err)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), wsKey{}, ws)))
	})
}

// ws returns the context inWorkspace stored. A route outside inWorkspace has none, and the
// call panics: no handler may run without a workspace.
func ws(r *http.Request) *wsCtx {
	c, ok := r.Context().Value(wsKey{}).(*wsCtx)
	if !ok {
		panic("server: the request has no workspace")
	}
	return c
}

// ownerHandler is a handler that runs in one workspace.
type ownerHandler func(s *wsCtx, w http.ResponseWriter, r *http.Request)

// route registers h for pattern. The handler gets the workspace of the request.
func route(mux *http.ServeMux, pattern string, h ownerHandler) {
	mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) { h(ws(r), w, r) })
}
