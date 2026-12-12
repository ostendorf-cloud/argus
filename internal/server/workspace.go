package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/ostendorf-cloud/argus/internal/auth"
	"github.com/ostendorf-cloud/argus/internal/ghoauth"
	"github.com/ostendorf-cloud/argus/internal/github"
	"github.com/ostendorf-cloud/argus/internal/logging"
	"github.com/ostendorf-cloud/argus/internal/store"
)

// ErrNoGitHubToken is what a GitHubFor hook returns for a workspace whose user stored no token.
var ErrNoGitHubToken = errors.New("the workspace has no GitHub token")

// wsCtx is the server bound to one workspace. Everything that reads or writes the state of a
// workspace is a method of wsCtx, so it can only reach the store, the GitHub client and the
// git identity of that workspace. The Server itself holds none of them. The embedded Server
// gives the shared parts: the configuration, the clock, the log and the loop memory.
type wsCtx struct {
	*Server
	*wsMemory
	id    string
	store *store.Store
	// reqLog carries the request id in a request, so every line of a handler of the workspace
	// names its request. It is nil on a hand-built context. Read it through logger().
	reqLog *slog.Logger
	// log shadows the log of the server on purpose. Its type has no methods, so a direct use
	// such as s.log.Warn does not compile. Every log call goes through logger().
	log noDirectLog //nolint:unused // the field exists to stop a direct use
	// gh is the GitHub client of the user of the workspace. Every call that GitHub answers
	// with 401 moves the workspace to the state reauth, see guardedGitHub.
	gh    GitHub
	guard *guardedGitHub
	// state is the state of the workspace when the context was made.
	state string
	// woken marks the context of a pass that a wake started, see handoff.go.
	woken bool
	// tokenVersion is the version of the stored token when the client was made. A 401 for a
	// token that was replaced since then does not count.
	tokenVersion string
	// expired is set when the access token is past its end and the refresh failed. No call may
	// use the token then, whether it goes through gh or not.
	expired error
}

// noDirectLog is the type of the shadowing field log of wsCtx. It has no methods.
type noDirectLog struct{} //nolint:unused // only the field above uses it

// logger is the log of the context: the one with the request id, or the log of the server when
// the context was built without one. Code that may run on a hand-built context uses it.
func (c *wsCtx) logger() *slog.Logger {
	if c.reqLog != nil {
		return c.reqLog
	}
	if c.Server != nil && c.Server.log != nil {
		return c.Server.log
	}
	return slog.Default()
}

// wsKey is the context key of the wsCtx of a request.
type wsKey struct{}

// bind makes the context of a workspace. It asks the hooks for the GitHub client and the identity.
func (s *Server) bind(ctx context.Context, w store.Workspace) (*wsCtx, error) {
	var inner GitHub
	// A token that is about to expire is refreshed first, so the version below and the client
	// are those of the fresh token. A refresh that fails for good changes the state of the
	// workspace, so it is read again. A temporary failure keeps the old token.
	var expired error
	if s.freshen != nil {
		if err := s.freshen(ctx, w.ID); err != nil {
			if errors.Is(err, ghoauth.ErrExpired) {
				// The access token is past its end and could not be renewed. No call may use it.
				// The workspace stays active and the next pass tries again.
				expired = err
				s.log.Warn("the token of a workspace is expired and the refresh failed", "workspace", w.ID, "error", err)
			} else if errors.Is(err, ghoauth.ErrRejected) || errors.Is(err, ghoauth.ErrNotAllowed) {
				reloaded, gerr := s.db.GetWorkspace(ctx, w.ID)
				if gerr != nil {
					return nil, fmt.Errorf("workspace %s: %w", w.ID, gerr)
				}
				w = reloaded
			} else {
				s.log.Warn("refresh the token of a workspace", "workspace", w.ID, "error", err)
			}
		}
	}
	// The version is read before the client is made. A token stored in between makes the
	// client newer than its version, and a rejection is then ignored, which is the safe side.
	version, err := s.db.Workspace(w.ID).TokenVersion(ctx)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, fmt.Errorf("token version of workspace %s: %w", w.ID, err)
	}
	gh, err := s.githubFor(ctx, w.ID)
	switch {
	case expired != nil:
		// The client of the expired token is never made, so nothing can call GitHub with it.
		inner = unavailableGitHub{err: expired}
	case errors.Is(err, ErrNoGitHubToken):
		// The user has not stored a token yet. The workspace works for the profile and the
		// setup, and every call to GitHub fails with ErrNoGitHubToken.
		inner = missingGitHub{}
	case err != nil:
		return nil, fmt.Errorf("github client of workspace %s: %w", w.ID, err)
	default:
		inner = gh
	}
	c := &wsCtx{Server: s, wsMemory: s.memoryOf(w.ID), id: w.ID, store: s.db.Workspace(w.ID), state: w.State, reqLog: s.log}
	if id := logging.RequestID(ctx); id != "" {
		c.reqLog = s.log.With("request_id", id)
	}
	c.tokenVersion = version
	c.expired = expired
	c.guard = &guardedGitHub{GitHub: inner, onRejected: c.tokenRejected}
	c.gh = c.guard
	return c, nil
}

// tokenRejected moves an active workspace to the state reauth: GitHub does not accept the
// token of the user any more. The loop and the job hand-out skip the workspace from then on,
// and the web app shows a notice with a link to the profile. Storing a working token sets it
// active again.
func (s *wsCtx) tokenRejected() {
	ctx := context.Background()
	changed, err := s.db.MarkTokenRejected(ctx, s.id, s.tokenVersion, "GitHub rejects the token of the user")
	if err != nil {
		s.logger().Error("mark the workspace for a new token", "workspace", s.id, "error", err)
		return
	}
	if changed {
		s.logger().Warn("GitHub rejects the token of a user, the workspace waits for a new one", "workspace", s.id)
	}
}

// guardedGitHub wraps a GitHub client. A call that fails with github.ErrUnauthorized calls
// onRejected once and is remembered in rejected.
type guardedGitHub struct {
	GitHub
	onRejected func()
	rejected   atomic.Bool
}

// check passes the error on and notes a rejected token.
func (g *guardedGitHub) check(err error) error {
	if errors.Is(err, github.ErrUnauthorized) && g.rejected.CompareAndSwap(false, true) {
		g.onRejected()
	}
	return err
}

func (g *guardedGitHub) RepoToken(ctx context.Context, repo string, write bool) (github.Token, error) {
	t, err := g.GitHub.RepoToken(ctx, repo, write)
	return t, g.check(err)
}

func (g *guardedGitHub) FindPR(ctx context.Context, repo, branch string) (github.PR, bool, error) {
	pr, ok, err := g.GitHub.FindPR(ctx, repo, branch)
	return pr, ok, g.check(err)
}

func (g *guardedGitHub) FindForkPR(ctx context.Context, repo, fork, branch string) (github.PR, bool, error) {
	pr, ok, err := g.GitHub.FindForkPR(ctx, repo, fork, branch)
	return pr, ok, g.check(err)
}

func (g *guardedGitHub) CompareDiff(ctx context.Context, repo, base, head string) (string, error) {
	d, err := g.GitHub.CompareDiff(ctx, repo, base, head)
	return d, g.check(err)
}

func (g *guardedGitHub) CompareCommits(ctx context.Context, repo, base, head string) ([]github.Commit, error) {
	c, err := g.GitHub.CompareCommits(ctx, repo, base, head)
	return c, g.check(err)
}

func (g *guardedGitHub) CompareStatus(ctx context.Context, repo, base, head string) (string, error) {
	s, err := g.GitHub.CompareStatus(ctx, repo, base, head)
	return s, g.check(err)
}

func (g *guardedGitHub) HasMergedPR(ctx context.Context, repo, headRepo, branch string) (bool, error) {
	ok, err := g.GitHub.HasMergedPR(ctx, repo, headRepo, branch)
	return ok, g.check(err)
}

func (g *guardedGitHub) CreateDraftPR(ctx context.Context, repo, head, base, title, body string) (github.PR, error) {
	pr, err := g.GitHub.CreateDraftPR(ctx, repo, head, base, title, body)
	return pr, g.check(err)
}

func (g *guardedGitHub) GetPR(ctx context.Context, repo string, number int) (github.PR, error) {
	pr, err := g.GitHub.GetPR(ctx, repo, number)
	return pr, g.check(err)
}

func (g *guardedGitHub) Diff(ctx context.Context, repo string, number int) (string, error) {
	d, err := g.GitHub.Diff(ctx, repo, number)
	return d, g.check(err)
}

func (g *guardedGitHub) CI(ctx context.Context, repo, sha string) (github.CIResult, error) {
	r, err := g.GitHub.CI(ctx, repo, sha)
	return r, g.check(err)
}

func (g *guardedGitHub) RerunFailed(ctx context.Context, repo, sha string) error {
	return g.check(g.GitHub.RerunFailed(ctx, repo, sha))
}

func (g *guardedGitHub) MarkReady(ctx context.Context, repo string, number int) error {
	return g.check(g.GitHub.MarkReady(ctx, repo, number))
}

func (g *guardedGitHub) Commits(ctx context.Context, repo string, number int) ([]github.Commit, error) {
	c, err := g.GitHub.Commits(ctx, repo, number)
	return c, g.check(err)
}

func (g *guardedGitHub) Merge(ctx context.Context, repo string, number int, sha, title, message string) error {
	return g.check(g.GitHub.Merge(ctx, repo, number, sha, title, message))
}

func (g *guardedGitHub) ListRepositories(ctx context.Context) (github.RepoList, error) {
	l, err := g.GitHub.ListRepositories(ctx)
	return l, g.check(err)
}

func (g *guardedGitHub) ClosePR(ctx context.Context, repo string, number int) error {
	return g.check(g.GitHub.ClosePR(ctx, repo, number))
}

func (g *guardedGitHub) CommentPR(ctx context.Context, repo string, number int, body string) error {
	return g.check(g.GitHub.CommentPR(ctx, repo, number, body))
}

func (g *guardedGitHub) DeleteBranch(ctx context.Context, repo, branch string) error {
	return g.check(g.GitHub.DeleteBranch(ctx, repo, branch))
}

func (g *guardedGitHub) BranchExists(ctx context.Context, repo, branch string) (bool, error) {
	ok, err := g.GitHub.BranchExists(ctx, repo, branch)
	return ok, g.check(err)
}

func (g *guardedGitHub) Repo(ctx context.Context, repo string) (github.RepoInfo, error) {
	i, err := g.GitHub.Repo(ctx, repo)
	return i, g.check(err)
}

func (g *guardedGitHub) Tags(ctx context.Context, repo, etag string) (github.TagList, error) {
	l, err := g.GitHub.Tags(ctx, repo, etag)
	return l, g.check(err)
}

func (g *guardedGitHub) BranchHead(ctx context.Context, repo, branch string) (string, error) {
	h, err := g.GitHub.BranchHead(ctx, repo, branch)
	return h, g.check(err)
}

func (g *guardedGitHub) Tarball(ctx context.Context, repo, sha string, limit int64) (io.ReadCloser, error) {
	rc, err := g.GitHub.Tarball(ctx, repo, sha, limit)
	return rc, g.check(err)
}

func (g *guardedGitHub) Tree(ctx context.Context, repo, ref, etag string) (github.TreeResult, error) {
	t, err := g.GitHub.Tree(ctx, repo, ref, etag)
	return t, g.check(err)
}

func (g *guardedGitHub) Blob(ctx context.Context, repo, sha string, limit int64) ([]byte, error) {
	b, err := g.GitHub.Blob(ctx, repo, sha, limit)
	return b, g.check(err)
}

func (g *guardedGitHub) CreateHook(ctx context.Context, repo, hookURL, secret string) (int64, error) {
	id, err := g.GitHub.CreateHook(ctx, repo, hookURL, secret)
	return id, g.check(err)
}

func (g *guardedGitHub) DeleteHook(ctx context.Context, repo string, hookID int64) error {
	return g.check(g.GitHub.DeleteHook(ctx, repo, hookID))
}

func (g *guardedGitHub) ListIssues(ctx context.Context, repo, label string, since time.Time, page, perPage int) ([]github.Issue, error) {
	list, err := g.GitHub.ListIssues(ctx, repo, label, since, page, perPage)
	return list, g.check(err)
}

func (g *guardedGitHub) GetIssue(ctx context.Context, repo string, number int) (github.Issue, error) {
	i, err := g.GitHub.GetIssue(ctx, repo, number)
	return i, g.check(err)
}

// missingGitHub is the GitHub client of a workspace without a token.
type missingGitHub struct{}

func (missingGitHub) RepoToken(context.Context, string, bool) (github.Token, error) {
	return github.Token{}, ErrNoGitHubToken
}
func (missingGitHub) FindPR(context.Context, string, string) (github.PR, bool, error) {
	return github.PR{}, false, ErrNoGitHubToken
}
func (missingGitHub) FindForkPR(context.Context, string, string, string) (github.PR, bool, error) {
	return github.PR{}, false, ErrNoGitHubToken
}
func (missingGitHub) CompareDiff(context.Context, string, string, string) (string, error) {
	return "", ErrNoGitHubToken
}
func (missingGitHub) CompareCommits(context.Context, string, string, string) ([]github.Commit, error) {
	return nil, ErrNoGitHubToken
}
func (missingGitHub) CompareStatus(context.Context, string, string, string) (string, error) {
	return "", ErrNoGitHubToken
}
func (missingGitHub) HasMergedPR(context.Context, string, string, string) (bool, error) {
	return false, ErrNoGitHubToken
}
func (missingGitHub) CreateDraftPR(context.Context, string, string, string, string, string) (github.PR, error) {
	return github.PR{}, ErrNoGitHubToken
}
func (missingGitHub) GetPR(context.Context, string, int) (github.PR, error) {
	return github.PR{}, ErrNoGitHubToken
}
func (missingGitHub) Diff(context.Context, string, int) (string, error) { return "", ErrNoGitHubToken }
func (missingGitHub) CI(context.Context, string, string) (github.CIResult, error) {
	return github.CIResult{}, ErrNoGitHubToken
}
func (missingGitHub) RerunFailed(context.Context, string, string) error { return ErrNoGitHubToken }
func (missingGitHub) MarkReady(context.Context, string, int) error      { return ErrNoGitHubToken }
func (missingGitHub) Commits(context.Context, string, int) ([]github.Commit, error) {
	return nil, ErrNoGitHubToken
}
func (missingGitHub) Merge(context.Context, string, int, string, string, string) error {
	return ErrNoGitHubToken
}
func (missingGitHub) ListRepositories(context.Context) (github.RepoList, error) {
	return github.RepoList{}, ErrNoGitHubToken
}
func (missingGitHub) ClosePR(context.Context, string, int) error           { return ErrNoGitHubToken }
func (missingGitHub) CommentPR(context.Context, string, int, string) error { return ErrNoGitHubToken }
func (missingGitHub) DeleteBranch(context.Context, string, string) error   { return ErrNoGitHubToken }
func (missingGitHub) BranchExists(context.Context, string, string) (bool, error) {
	return false, ErrNoGitHubToken
}

func (missingGitHub) Repo(context.Context, string) (github.RepoInfo, error) {
	return github.RepoInfo{}, ErrNoGitHubToken
}
func (missingGitHub) Tags(context.Context, string, string) (github.TagList, error) {
	return github.TagList{}, ErrNoGitHubToken
}
func (missingGitHub) BranchHead(context.Context, string, string) (string, error) {
	return "", ErrNoGitHubToken
}
func (missingGitHub) Tarball(context.Context, string, string, int64) (io.ReadCloser, error) {
	return nil, ErrNoGitHubToken
}
func (missingGitHub) Tree(context.Context, string, string, string) (github.TreeResult, error) {
	return github.TreeResult{}, ErrNoGitHubToken
}
func (missingGitHub) Blob(context.Context, string, string, int64) ([]byte, error) {
	return nil, ErrNoGitHubToken
}
func (missingGitHub) CreateHook(context.Context, string, string, string) (int64, error) {
	return 0, ErrNoGitHubToken
}
func (missingGitHub) DeleteHook(context.Context, string, int64) error { return ErrNoGitHubToken }
func (missingGitHub) ListIssues(context.Context, string, string, time.Time, int, int) ([]github.Issue, error) {
	return nil, ErrNoGitHubToken
}
func (missingGitHub) GetIssue(context.Context, string, int) (github.Issue, error) {
	return github.Issue{}, ErrNoGitHubToken
}

// unavailableGitHub is the GitHub client of a workspace whose access token is expired and could
// not be refreshed. Every call fails with the temporary error, and no call reaches GitHub. The
// error is no github.ErrUnauthorized, so the workspace stays active.
type unavailableGitHub struct{ err error }

func (u unavailableGitHub) RepoToken(context.Context, string, bool) (github.Token, error) {
	return github.Token{}, u.err
}
func (u unavailableGitHub) FindPR(context.Context, string, string) (github.PR, bool, error) {
	return github.PR{}, false, u.err
}
func (u unavailableGitHub) FindForkPR(context.Context, string, string, string) (github.PR, bool, error) {
	return github.PR{}, false, u.err
}
func (u unavailableGitHub) CompareDiff(context.Context, string, string, string) (string, error) {
	return "", u.err
}
func (u unavailableGitHub) CompareCommits(context.Context, string, string, string) ([]github.Commit, error) {
	return nil, u.err
}
func (u unavailableGitHub) CompareStatus(context.Context, string, string, string) (string, error) {
	return "", u.err
}
func (u unavailableGitHub) HasMergedPR(context.Context, string, string, string) (bool, error) {
	return false, u.err
}
func (u unavailableGitHub) CreateDraftPR(context.Context, string, string, string, string, string) (github.PR, error) {
	return github.PR{}, u.err
}
func (u unavailableGitHub) GetPR(context.Context, string, int) (github.PR, error) {
	return github.PR{}, u.err
}
func (u unavailableGitHub) Diff(context.Context, string, int) (string, error) { return "", u.err }
func (u unavailableGitHub) CI(context.Context, string, string) (github.CIResult, error) {
	return github.CIResult{}, u.err
}
func (u unavailableGitHub) RerunFailed(context.Context, string, string) error { return u.err }
func (u unavailableGitHub) MarkReady(context.Context, string, int) error      { return u.err }
func (u unavailableGitHub) Commits(context.Context, string, int) ([]github.Commit, error) {
	return nil, u.err
}
func (u unavailableGitHub) Merge(context.Context, string, int, string, string, string) error {
	return u.err
}
func (u unavailableGitHub) ListRepositories(context.Context) (github.RepoList, error) {
	return github.RepoList{}, u.err
}
func (u unavailableGitHub) ClosePR(context.Context, string, int) error           { return u.err }
func (u unavailableGitHub) CommentPR(context.Context, string, int, string) error { return u.err }
func (u unavailableGitHub) DeleteBranch(context.Context, string, string) error   { return u.err }
func (u unavailableGitHub) BranchExists(context.Context, string, string) (bool, error) {
	return false, u.err
}

func (u unavailableGitHub) Repo(context.Context, string) (github.RepoInfo, error) {
	return github.RepoInfo{}, u.err
}
func (u unavailableGitHub) Tags(context.Context, string, string) (github.TagList, error) {
	return github.TagList{}, u.err
}
func (u unavailableGitHub) BranchHead(context.Context, string, string) (string, error) {
	return "", u.err
}
func (u unavailableGitHub) Tarball(context.Context, string, string, int64) (io.ReadCloser, error) {
	return nil, u.err
}
func (u unavailableGitHub) Tree(context.Context, string, string, string) (github.TreeResult, error) {
	return github.TreeResult{}, u.err
}
func (u unavailableGitHub) Blob(context.Context, string, string, int64) ([]byte, error) {
	return nil, u.err
}
func (u unavailableGitHub) CreateHook(context.Context, string, string, string) (int64, error) {
	return 0, u.err
}
func (u unavailableGitHub) DeleteHook(context.Context, string, int64) error { return u.err }
func (u unavailableGitHub) ListIssues(context.Context, string, string, time.Time, int, int) ([]github.Issue, error) {
	return nil, u.err
}
func (u unavailableGitHub) GetIssue(context.Context, string, int) (github.Issue, error) {
	return github.Issue{}, u.err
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
		// A user without a workspace gets none. There is no fallback to another workspace.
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
