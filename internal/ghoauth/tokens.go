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
	// failedAt is the time of the last temporary failure of a refresh, per workspace. While it
	// is less than retryAfter ago, Fresh does not call GitHub again.
	failedAt map[string]time.Time
	// checkedAt is the time of the last allowlist check of a user, lastScan the last pass over
	// all users.
	checkedAt map[string]time.Time
	lastScan  time.Time
}

const (
	// retryAfter is the pause after a refresh that failed temporarily. The loop calls Fresh on
	// every pass, so without it a GitHub outage would be a hot loop.
	retryAfter = time.Minute
	// CheckEvery is how often the allowlist is checked for each user.
	CheckEvery = 24 * time.Hour
	// scanEvery is how often the loop looks for users whose check is due or failed.
	scanEvery = time.Minute
)

// ErrExpired marks a temporary failure at a time when the access token is past its end. The
// token must not be used then. It wraps ErrTemporary too: the workspace stays active and the
// next attempt may succeed.
var ErrExpired = errors.New("ghoauth: the access token is expired and could not be refreshed")

// NewTokens returns the token keeper. log nil means slog.Default.
func NewTokens(c *Client, db *store.DB, log *slog.Logger) *Tokens {
	if log == nil {
		log = slog.Default()
	}
	return &Tokens{client: c, db: db, log: log, now: time.Now, locks: map[string]*sync.Mutex{},
		failedAt: map[string]time.Time{}, checkedAt: map[string]time.Time{}}
}

// temporary wraps the failure of a refresh. A token that is past its end gets ErrExpired too.
func (t *Tokens) temporary(expires *time.Time, err error) error {
	if expires != nil && !t.now().Before(*expires) {
		return fmt.Errorf("%w: %w", ErrExpired, err)
	}
	return err
}

// recentFailure returns the error of a refresh that failed less than retryAfter ago.
func (t *Tokens) recentFailure(workspaceID string, expires *time.Time) error {
	t.mu.Lock()
	at, ok := t.failedAt[workspaceID]
	t.mu.Unlock()
	if !ok || t.now().Sub(at) >= retryAfter {
		return nil
	}
	return t.temporary(expires, fmt.Errorf("%w: the last refresh failed, the next try is later", ErrTemporary))
}

func (t *Tokens) setFailed(workspaceID string, failed bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if failed {
		t.failedAt[workspaceID] = t.now()
		return
	}
	delete(t.failedAt, workspaceID)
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
	// A refresh that failed a moment ago is not tried again at once.
	if err := t.recentFailure(workspaceID, st.ExpiresAt); err != nil {
		return err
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
		t.setFailed(workspaceID, false)
		return nil
	case !denied && !rejected && errors.Is(err, ErrTemporary):
		t.setFailed(workspaceID, true)
		return t.temporary(st.ExpiresAt, err)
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
	removed, _, err := t.checkAll(ctx, true)
	return removed, err
}

// CheckDue is called by the loop on every pass. It checks the allowlist for every GitHub user
// whose last check is 24 hours old or missing, so the first pass after a start checks everyone.
// This also covers a token that does not expire and the time between two refreshes. A check
// that cannot run (GitHub down) keeps the user and is tried again on a later pass, at most
// once a minute. It returns the number of removed users.
func (t *Tokens) CheckDue(ctx context.Context) (int, error) {
	now := t.now()
	t.mu.Lock()
	if !t.lastScan.IsZero() && now.Sub(t.lastScan) < scanEvery {
		t.mu.Unlock()
		return 0, nil
	}
	t.lastScan = now
	t.mu.Unlock()
	removed, _, err := t.checkAll(ctx, false)
	return removed, err
}

// checkAll checks the users. With force every user is checked, else only those that are due.
func (t *Tokens) checkAll(ctx context.Context, force bool) (removed, checked int, err error) {
	users, err := t.db.GitHubUsers(ctx)
	if err != nil {
		return 0, 0, err
	}
	for _, u := range users {
		t.mu.Lock()
		at, seen := t.checkedAt[u.UserID]
		t.mu.Unlock()
		if !force && seen && t.now().Sub(at) < CheckEvery {
			continue
		}
		done, gone, err := t.checkUser(ctx, u)
		if err != nil {
			return removed, checked, err
		}
		if done {
			checked++
			t.mu.Lock()
			t.checkedAt[u.UserID] = t.now()
			t.mu.Unlock()
		}
		if gone {
			removed++
		}
	}
	return removed, checked, nil
}

// checkUser checks one user. done is false when the check could not run.
//
// The check uses a fresh token: a token that is due is refreshed first, and an expired one that
// cannot be refreshed right now means "cannot check, try later". A token that GitHub does not
// accept proves nothing. A user on the user list keeps access, the list proves it, and the
// workspace waits for a new sign-in. A user who is allowed only through an organization loses
// the sessions too, so the next sign-in runs the whole check. The data stays.
func (t *Tokens) checkUser(ctx context.Context, u store.GitHubUser) (done, gone bool, err error) {
	listed := t.client.UserListed(u.GitHubID)
	if err := t.Fresh(ctx, u.WorkspaceID); err != nil {
		switch {
		case errors.Is(err, ErrNotAllowed):
			return true, true, nil
		case errors.Is(err, ErrRejected):
			return true, false, t.deadToken(ctx, u, listed)
		}
		t.log.Warn("the allowlist cannot be checked for a user, the token cannot be refreshed", "workspace", u.WorkspaceID, "error", err)
		return false, false, nil
	}
	token, err := t.db.Workspace(u.WorkspaceID).Token(ctx)
	if err != nil {
		t.log.Warn("the allowlist cannot be checked for a user, no readable token", "workspace", u.WorkspaceID)
		return true, false, nil
	}
	if listed {
		// The list proves the right. The call only finds out whether the token still works.
		_, err := t.client.Account(ctx, token)
		if errors.Is(err, ErrBadToken) {
			return true, false, t.deadToken(ctx, u, true)
		}
		return true, false, nil
	}
	if t.client.OrgListed() {
		ok, err := t.client.Allowed(ctx, token, u.GitHubID)
		switch {
		case errors.Is(err, ErrBadToken):
			return true, false, t.deadToken(ctx, u, false)
		case err != nil:
			t.log.Warn("the allowlist cannot be checked for a user", "workspace", u.WorkspaceID, "error", err)
			return false, false, nil
		case ok:
			return true, false, nil
		}
	}
	if err := t.db.RemoveUser(ctx, u.UserID, t.now()); err != nil {
		return false, false, err
	}
	t.log.Warn("a user is not on the allowlist, the user was removed", "workspace", u.WorkspaceID)
	return true, true, nil
}

// deadToken handles a token GitHub does not accept. The workspace waits for a sign-in. Without
// the user list as proof the sessions end, so only a sign-in, which checks the list, gets back.
func (t *Tokens) deadToken(ctx context.Context, u store.GitHubUser, listed bool) error {
	if !listed {
		if _, err := t.db.DeleteUserSessions(ctx, u.UserID); err != nil {
			return err
		}
	}
	if _, err := t.db.MarkTokenRejected(ctx, u.WorkspaceID, "", reasonRejected); err != nil {
		return err
	}
	t.log.Warn("the token of a user does not work, the user signs in again", "workspace", u.WorkspaceID, "sessions_ended", !listed)
	return nil
}
