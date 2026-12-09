package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// TokenOAuth is the kind of the token a user gets by signing in with GitHub.
const TokenOAuth = "oauth"

// refreshAAD binds a sealed refresh token to its row and field.
func refreshAAD(userID string) string { return "argus/user_token/sealed_refresh/" + userID }

// OAuthToken is the token of Sign in with GitHub with its lifetime.
type OAuthToken struct {
	Access string
	// Refresh is empty for a token that does not expire.
	Refresh string
	// ExpiresAt is nil for a token that never expires. Such a token is never refreshed.
	ExpiresAt *time.Time
	// RefreshExpiresAt is nil when the refresh token has no known end.
	RefreshExpiresAt *time.Time
}

// GitHubLogin is everything one sign-in with GitHub stores, in one transaction.
type GitHubLogin struct {
	// Identity has the kind UserGitHub and the numeric id of the account as subject.
	Identity Identity
	Token    OAuthToken
	// Rec is what GitHub reported about the token. Its Kind is set to TokenOAuth.
	Rec TokenRecord
	// Name is the commit name from the account.
	Name string
	// Emails are the verified addresses of the account. DefaultEmail is the one to use when the
	// stored one is not among them.
	Emails       []string
	DefaultEmail string
}

// LoginGitHub finds or creates the user of a GitHub account with an own workspace, stores the
// sealed token, takes the name and the email from the account and records the login. A removed
// user comes back: the caller checked the allowlist, which is the only authority for a GitHub
// user. A workspace that waits for a new token is active again.
//
// The stored email stays when it is still a verified address of the account, otherwise it
// becomes DefaultEmail and the profile needs a new confirmation.
func (d *DB) LoginGitHub(ctx context.Context, in GitHubLogin, now time.Time) (User, error) {
	if d.box == nil {
		return User{}, ErrNoVault
	}
	if in.Identity.Kind != UserGitHub || in.Identity.Subject == "" || in.Token.Access == "" {
		return User{}, errors.New("login github: the login needs a GitHub identity and a token")
	}
	hook := func(ctx context.Context, tx pgx.Tx, u User, wasRemoved bool) error {
		sealed, err := d.box.Seal(tokenAAD(u.ID), []byte(in.Token.Access))
		if err != nil {
			return fmt.Errorf("seal token: %w", err)
		}
		var sealedRefresh []byte
		if in.Token.Refresh != "" {
			if sealedRefresh, err = d.box.Seal(refreshAAD(u.ID), []byte(in.Token.Refresh)); err != nil {
				return fmt.Errorf("seal refresh token: %w", err)
			}
		}
		scopes := in.Rec.Scopes
		if scopes == nil {
			scopes = []string{}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO user_token (user_id, sealed, kind, github_login, github_id, scopes, repositories, truncated,
				verified_at, sealed_refresh, expires_at, refresh_expires_at)
			VALUES ($1, $2, 'oauth', $3, $4, $5, 0, false, now(), $6, $7, $8)
			ON CONFLICT (user_id) DO UPDATE SET sealed = EXCLUDED.sealed, kind = 'oauth',
				github_login = EXCLUDED.github_login, github_id = EXCLUDED.github_id, scopes = EXCLUDED.scopes,
				repositories = 0, truncated = false, verified_at = now(), sealed_refresh = EXCLUDED.sealed_refresh,
				expires_at = EXCLUDED.expires_at, refresh_expires_at = EXCLUDED.refresh_expires_at,
				version = gen_random_uuid()::text`,
			u.ID, sealed, in.Rec.GitHubLogin, in.Rec.GitHubID, scopes, sealedRefresh, in.Token.ExpiresAt, in.Token.RefreshExpiresAt); err != nil {
			return fmt.Errorf("save token: %w", err)
		}

		var email string
		if err := tx.QueryRow(ctx, `SELECT git_email FROM profile WHERE user_id = $1 AND is_default FOR UPDATE`, u.ID).Scan(&email); err != nil {
			return fmt.Errorf("read profile: %w", err)
		}
		keep := false
		for _, e := range in.Emails {
			if strings.EqualFold(e, email) {
				keep = email != ""
			}
		}
		// The name of the account fills the default profile only while it has no name. A name
		// the user set is never overwritten by a sign-in.
		if keep {
			_, err = tx.Exec(ctx, `UPDATE profile SET git_name = CASE WHEN git_name = '' THEN $2 ELSE git_name END, updated_at = now()
				WHERE user_id = $1 AND is_default`, u.ID, in.Name)
		} else {
			_, err = tx.Exec(ctx, `UPDATE profile SET git_name = CASE WHEN git_name = '' THEN $2 ELSE git_name END,
				git_email = $3, confirmed_at = NULL, updated_at = now() WHERE user_id = $1 AND is_default`,
				u.ID, in.Name, in.DefaultEmail)
		}
		if err != nil {
			return fmt.Errorf("set profile: %w", err)
		}
		// A new token ends the state reauth. A suspended workspace comes back only for a user
		// who was removed: the suspension was the removal.
		_, err = tx.Exec(ctx, `UPDATE workspace SET state = 'active', state_reason = ''
			WHERE id = $1 AND (state = 'reauth' OR (state = 'suspended' AND $2))`, u.WorkspaceID, wasRemoved)
		return err
	}
	for range 3 {
		u, err := d.loginOnce(ctx, in.Identity, now, hook)
		if errors.Is(err, ErrExists) {
			continue
		}
		if err != nil {
			return User{}, fmt.Errorf("login github: %w", err)
		}
		return u, nil
	}
	return User{}, errors.New("login github: the user keeps changing")
}

// OAuthState is what a refresh decides on.
type OAuthState struct {
	// ExpiresAt is nil for a token that never expires.
	ExpiresAt        *time.Time
	RefreshExpiresAt *time.Time
	HasRefresh       bool
	Version          string
	GitHubID         int64
}

// OAuthState returns the lifetime of the stored OAuth token of the workspace. A workspace
// without a token, or with a personal access token, gets ErrNotFound.
func (s *Store) OAuthState(ctx context.Context) (OAuthState, error) {
	var st OAuthState
	err := s.pool.QueryRow(ctx, `SELECT t.expires_at, t.refresh_expires_at, t.sealed_refresh IS NOT NULL, t.version, t.github_id
		FROM user_token t JOIN user_workspace w ON w.user_id = t.user_id
		WHERE w.workspace_id = $1 AND t.kind = 'oauth'`, s.workspaceID).
		Scan(&st.ExpiresAt, &st.RefreshExpiresAt, &st.HasRefresh, &st.Version, &st.GitHubID)
	if err != nil {
		return OAuthState{}, fmt.Errorf("get oauth state: %w", notFound(err))
	}
	return st, nil
}

// RefreshOAuth runs f on the stored OAuth token while it holds a lock on the row, after it
// read the token again. Two callers never run f at the same time for one user, and the second
// one sees the token the first one stored. f returns the new token, or nil to change nothing.
// A new token gets a new version. An error of f rolls everything back and is returned. A
// workspace without an OAuth token gets ErrNotFound.
func (s *Store) RefreshOAuth(ctx context.Context, f func(cur OAuthToken, githubID int64) (*OAuthToken, error)) error {
	if s.box == nil {
		return ErrNoVault
	}
	return s.inTx(ctx, func(tx pgx.Tx) error {
		var userID string
		var sealed, sealedRefresh []byte
		var cur OAuthToken
		var githubID int64
		err := tx.QueryRow(ctx, `SELECT t.user_id, t.sealed, t.sealed_refresh, t.expires_at, t.refresh_expires_at, t.github_id
			FROM user_token t JOIN user_workspace w ON w.user_id = t.user_id
			WHERE w.workspace_id = $1 AND t.kind = 'oauth' FOR UPDATE OF t`, s.workspaceID).
			Scan(&userID, &sealed, &sealedRefresh, &cur.ExpiresAt, &cur.RefreshExpiresAt, &githubID)
		if err != nil {
			return fmt.Errorf("refresh oauth: %w", notFound(err))
		}
		plain, err := s.box.Open(tokenAAD(userID), sealed)
		if err != nil {
			return fmt.Errorf("open token: %w", err)
		}
		cur.Access = string(plain)
		if sealedRefresh != nil {
			plain, err := s.box.Open(refreshAAD(userID), sealedRefresh)
			if err != nil {
				return fmt.Errorf("open refresh token: %w", err)
			}
			cur.Refresh = string(plain)
		}
		fresh, err := f(cur, githubID)
		if err != nil || fresh == nil {
			return err
		}
		newSealed, err := s.box.Seal(tokenAAD(userID), []byte(fresh.Access))
		if err != nil {
			return fmt.Errorf("seal token: %w", err)
		}
		var newRefresh []byte
		if fresh.Refresh != "" {
			if newRefresh, err = s.box.Seal(refreshAAD(userID), []byte(fresh.Refresh)); err != nil {
				return fmt.Errorf("seal refresh token: %w", err)
			}
		}
		_, err = tx.Exec(ctx, `UPDATE user_token SET sealed = $2, sealed_refresh = $3, expires_at = $4, refresh_expires_at = $5,
			verified_at = now(), version = gen_random_uuid()::text WHERE user_id = $1`,
			userID, newSealed, newRefresh, fresh.ExpiresAt, fresh.RefreshExpiresAt)
		return err
	})
}

// GitHubUser names a user who signed in with GitHub.
type GitHubUser struct {
	UserID      string
	WorkspaceID string
	GitHubID    int64
}

// GitHubUsers lists the users who signed in with GitHub and are not removed.
func (d *DB) GitHubUsers(ctx context.Context) ([]GitHubUser, error) {
	rows, err := d.pool.Query(ctx, `SELECT u.id, w.workspace_id, u.subject::bigint
		FROM app_user u JOIN user_workspace w ON w.user_id = u.id
		WHERE u.kind = 'github' AND u.removed_at IS NULL AND u.subject ~ '^[0-9]+$' ORDER BY u.created_at, u.id`)
	out, err := collect(rows, err, func(row pgx.Row) (GitHubUser, error) {
		var u GitHubUser
		err := row.Scan(&u.UserID, &u.WorkspaceID, &u.GitHubID)
		return u, err
	})
	if err != nil {
		return nil, fmt.Errorf("list github users: %w", err)
	}
	return out, nil
}

// rotateRefreshTokens seals the refresh tokens that are not sealed under the current key again.
func (d *DB) rotateRefreshTokens(ctx context.Context) (rotated, unreadable int, err error) {
	rows, err := d.pool.Query(ctx, `SELECT user_id, sealed_refresh FROM user_token WHERE sealed_refresh IS NOT NULL`)
	if err != nil {
		return 0, 0, fmt.Errorf("rotate refresh tokens: %w", err)
	}
	type row struct {
		id     string
		sealed []byte
	}
	var all []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.sealed); err != nil {
			rows.Close()
			return 0, 0, err
		}
		all = append(all, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, 0, err
	}
	for _, r := range all {
		plain, err := d.box.Open(refreshAAD(r.id), r.sealed)
		if err != nil {
			unreadable++
			continue
		}
		if !d.box.NeedsRotation(r.sealed) {
			continue
		}
		fresh, err := d.box.Seal(refreshAAD(r.id), plain)
		if err != nil {
			return rotated, unreadable, err
		}
		if _, err := d.pool.Exec(ctx, `UPDATE user_token SET sealed_refresh = $2 WHERE user_id = $1 AND sealed_refresh = $3`, r.id, fresh, r.sealed); err != nil {
			return rotated, unreadable, fmt.Errorf("rotate refresh tokens: %w", err)
		}
		rotated++
	}
	return rotated, unreadable, nil
}
