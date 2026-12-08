package ghoauth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/ostendorf-cloud/argus/internal/store"
)

const (
	// RefreshWindow is how much lifetime must remain on a token before it is used. With less,
	// the token is refreshed first.
	RefreshWindow = 10 * time.Minute
	// refreshTimeout bounds the calls of one refresh, which run while a row lock is held.
	refreshTimeout = 10 * time.Second

	reasonRejected = "GitHub rejects the login token of the user, sign in again"
)

var (
	// ErrRejected means GitHub refused the refresh for good, or the refresh token ran out. The
	// workspace waits for a new sign-in.
	ErrRejected = errors.New("ghoauth: the token cannot be refreshed")
	// ErrNotAllowed means the user is not on the allowlist any more and was removed.
	ErrNotAllowed = errors.New("ghoauth: the user is not on the allowlist any more")
)

// Tokens keeps the OAuth tokens of the users fresh and enforces the allowlist.
type Tokens struct {
	client *Client
	db     *store.DB
	log    *slog.Logger
	// now is the clock. Tests replace it.
	now func() time.Time

	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

// NewTokens returns the token keeper. log nil means slog.Default.
func NewTokens(c *Client, db *store.DB, log *slog.Logger) *Tokens {
	if log == nil {
		log = slog.Default()
	}
	return &Tokens{client: c, db: db, log: log, now: time.Now, locks: map[string]*sync.Mutex{}}
}

// SetClock replaces the clock. Tests use it.
func (t *Tokens) SetClock(now func() time.Time) { t.now = now }

// lockOf returns the lock of one workspace, which holds one user.
func (t *Tokens) lockOf(workspaceID string) *sync.Mutex {
	t.mu.Lock()
	defer t.mu.Unlock()
	l, ok := t.locks[workspaceID]
	if !ok {
		l = &sync.Mutex{}
		t.locks[workspaceID] = l
	}
	return l
}

// due reports whether a token with this end needs a refresh.
func due(expires *time.Time, now time.Time) bool {
	return expires != nil && expires.Sub(now) < RefreshWindow
}

// Fresh refreshes the OAuth token of the workspace when less than RefreshWindow of its life
// remains. A workspace without an OAuth token, and a token that does not expire, are left
// alone. Only one refresh runs at a time for one user: this process takes a lock, the
// database a row lock, and the token is read again after both, so concurrent callers make
// one call to GitHub.
//
// A network error or a status of 500 or above returns an error that wraps ErrTemporary. The
// old token stays and works until it expires. A refusal of GitHub and an expired refresh token
// return ErrRejected and put the workspace in the state reauth. A user who is not on the
// allowlist any more is removed and gets ErrNotAllowed.
func (t *Tokens) Fresh(ctx context.Context, workspaceID string) error {
	ws := t.db.Workspace(workspaceID)
	st, err := ws.OAuthState(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if !due(st.ExpiresAt, t.now()) {
		return nil
	}
	l := t.lockOf(workspaceID)
	l.Lock()
	defer l.Unlock()

	var rejected, denied bool
	err = ws.RefreshOAuth(ctx, func(cur store.OAuthToken, githubID int64) (*store.OAuthToken, error) {
		now := t.now()
		// Read again under the lock: another caller may have refreshed already.
		if !due(cur.ExpiresAt, now) {
			return nil, nil
		}
		if cur.Refresh == "" || (cur.RefreshExpiresAt != nil && !now.Before(*cur.RefreshExpiresAt)) {
			rejected = true
			return nil, ErrRejected
		}
		cctx, cancel := context.WithTimeout(ctx, refreshTimeout)
		defer cancel()
		g, err := t.client.Refresh(cctx, cur.Refresh, now)
		var oe *OAuthError
		if errors.As(err, &oe) {
			rejected = true
			return nil, fmt.Errorf("%w: %w", ErrRejected, err)
		}
		if err != nil {
			return nil, err
		}
		// The allowlist is checked after every refresh. An error of this check is not a
		// refusal: the new token is kept, the old one is gone, and the next refresh checks again.
		ok, aerr := t.client.Allowed(cctx, g.Access, githubID)
		if aerr == nil && !ok {
			denied = true
			return nil, ErrNotAllowed
		}
		if aerr != nil {
			t.log.Warn("the allowlist could not be checked after a refresh", "workspace", workspaceID, "error", aerr)
		}
		refresh, refreshEnds := g.Refresh, g.RefreshExpiresAt
		if refresh == "" {
			refresh, refreshEnds = cur.Refresh, cur.RefreshExpiresAt
		}
		return &store.OAuthToken{Access: g.Access, Refresh: refresh, ExpiresAt: g.ExpiresAt, RefreshExpiresAt: refreshEnds}, nil
	})
	switch {
	case err == nil:
		return nil
	case denied:
		if rerr := t.db.RemoveUserOfWorkspace(ctx, workspaceID, t.now()); rerr != nil {
			return fmt.Errorf("remove a user who left the allowlist: %w", rerr)
		}
		t.log.Warn("a user is not on the allowlist any more and was removed", "workspace", workspaceID)
		return ErrNotAllowed
	case rejected:
		if _, merr := t.db.MarkTokenRejected(ctx, workspaceID, st.Version, reasonRejected); merr != nil {
			t.log.Error("mark the workspace for a new sign-in", "workspace", workspaceID, "error", merr)
		}
		t.log.Warn("the token of a user cannot be refreshed, the user signs in again", "workspace", workspaceID, "error", err)
		return ErrRejected
	}
	return err
}

// EnforceAllowlist runs at start. It removes every GitHub user who is not on the allowlist. A
// user outside the user list stays when an organisation list exists and the stored token says
// the user belongs to one. A user whose token cannot be checked stays until the next refresh.
// It returns the number of removed users.
func (t *Tokens) EnforceAllowlist(ctx context.Context) (int, error) {
	users, err := t.db.GitHubUsers(ctx)
	if err != nil {
		return 0, err
	}
	removed := 0
	for _, u := range users {
		if t.client.UserListed(u.GitHubID) {
			continue
		}
		if t.client.OrgListed() {
			token, err := t.db.Workspace(u.WorkspaceID).Token(ctx)
			if err != nil {
				t.log.Warn("the allowlist cannot be checked for a user, no readable token", "workspace", u.WorkspaceID)
				continue
			}
			ok, err := t.client.Allowed(ctx, token, u.GitHubID)
			if err != nil {
				t.log.Warn("the allowlist cannot be checked for a user", "workspace", u.WorkspaceID, "error", err)
				continue
			}
			if ok {
				continue
			}
		}
		if err := t.db.RemoveUser(ctx, u.UserID, t.now()); err != nil {
			return removed, err
		}
		removed++
		t.log.Warn("a user is not on the allowlist, the user was removed", "workspace", u.WorkspaceID)
	}
	return removed, nil
}
