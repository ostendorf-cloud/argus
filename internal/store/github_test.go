package store

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ghLogin is a sign-in of the GitHub account with the id, with fake tokens.
func ghLogin(id, login string) GitHubLogin {
	exp := time.Now().Add(8 * time.Hour)
	refreshExp := time.Now().Add(180 * 24 * time.Hour)
	return GitHubLogin{
		Identity: Identity{Kind: UserGitHub, Subject: id, DisplayName: "Name of " + login},
		Token:    OAuthToken{Access: "gho_fake_access_" + id, Refresh: "ghr_fake_refresh_" + id, ExpiresAt: &exp, RefreshExpiresAt: &refreshExp},
		Rec:      TokenRecord{Kind: TokenOAuth, GitHubLogin: login, GitHubID: 1, Scopes: []string{"repo", "user:email"}},
		Name:     "Name of " + login,
		Emails:   []string{"7+" + login + "@users.noreply.github.com", login + "@example.com"},
		// The noreply address is the default.
		DefaultEmail: "7+" + login + "@users.noreply.github.com",
	}
}

func loginGH(t *testing.T, d *DB, in GitHubLogin) User {
	t.Helper()
	u, err := d.LoginGitHub(context.Background(), in, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestLoginGitHubMakesAUserByIDWithIdentityAndToken(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	in := ghLogin("101", "alice")
	u := loginGH(t, d, in)
	if u.Kind != UserGitHub || u.Subject != "101" || u.WorkspaceID == "" {
		t.Fatalf("user = %+v", u)
	}
	ws := d.Workspace(u.WorkspaceID)
	p, err := ws.Profile(ctx)
	if err != nil || p.GitName != "Name of alice" || p.GitEmail != in.DefaultEmail || p.Confirmed {
		t.Fatalf("profile = %+v, %v", p, err)
	}
	if got, err := ws.Token(ctx); err != nil || got != in.Token.Access {
		t.Fatalf("token = %q, %v", got, err)
	}
	rec, err := ws.TokenRecord(ctx)
	if err != nil || rec.Kind != TokenOAuth || rec.GitHubLogin != "alice" {
		t.Fatalf("record = %+v, %v", rec, err)
	}
	st, err := ws.OAuthState(ctx)
	if err != nil || st.ExpiresAt == nil || !st.HasRefresh || st.RefreshExpiresAt == nil {
		t.Fatalf("state = %+v, %v", st, err)
	}
	// The identity is complete, but the user confirms the email once.
	if ok, err := ws.SetupComplete(ctx); err != nil || ok {
		t.Fatalf("setup complete before the confirmation: %v, %v", ok, err)
	}
	if err := ws.SetProfile(ctx, p.GitName, p.GitEmail); err != nil {
		t.Fatal(err)
	}
	if ok, err := ws.SetupComplete(ctx); err != nil || !ok {
		t.Fatalf("setup after the confirmation: %v, %v", ok, err)
	}
}

func TestLoginGitHubSameEmailOnTwoIDsGivesTwoUsers(t *testing.T) {
	d := newTestDB(t)
	a := ghLogin("201", "alice")
	b := ghLogin("202", "bob")
	// Both accounts list the same address.
	a.Emails = []string{"shared@example.com"}
	a.DefaultEmail = "shared@example.com"
	b.Emails = []string{"shared@example.com"}
	b.DefaultEmail = "shared@example.com"
	ua, ub := loginGH(t, d, a), loginGH(t, d, b)
	if ua.ID == ub.ID || ua.WorkspaceID == ub.WorkspaceID {
		t.Fatalf("one email made one user: %+v and %+v", ua, ub)
	}
	// The same id signs in as the same user, whatever the login says now.
	renamed := ghLogin("201", "alice-renamed")
	again := loginGH(t, d, renamed)
	if again.ID != ua.ID || again.DisplayName != "Name of alice-renamed" {
		t.Fatalf("again = %+v", again)
	}
	rec, err := d.Workspace(ua.WorkspaceID).TokenRecord(context.Background())
	if err != nil || rec.GitHubLogin != "alice-renamed" {
		t.Fatalf("the login was not refreshed: %+v, %v", rec, err)
	}
}

func TestLoginGitHubKeepsAChosenEmailWhileItIsVerified(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	in := ghLogin("301", "carol")
	u := loginGH(t, d, in)
	ws := d.Workspace(u.WorkspaceID)
	if err := ws.SetProfile(ctx, "Name of carol", "carol@example.com"); err != nil {
		t.Fatal(err)
	}
	// Still verified: the choice and the confirmation stay.
	loginGH(t, d, in)
	p, _ := ws.Profile(ctx)
	if p.GitEmail != "carol@example.com" || !p.Confirmed {
		t.Fatalf("the choice was lost: %+v", p)
	}
	// Not in the list any more: back to the default, to be confirmed again.
	gone := in
	gone.Emails = []string{in.DefaultEmail}
	loginGH(t, d, gone)
	p, _ = ws.Profile(ctx)
	if p.GitEmail != in.DefaultEmail || p.Confirmed {
		t.Fatalf("a removed address stayed: %+v", p)
	}
}

func TestLoginGitHubFillsTheNameOnlyWhileItIsEmpty(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	in := ghLogin("311", "erin")
	u := loginGH(t, d, in)
	ws := d.Workspace(u.WorkspaceID)
	p, _ := ws.Profile(ctx)
	if p.GitName != "Name of erin" {
		t.Fatalf("the first sign-in did not fill the name: %+v", p)
	}
	// The user sets an own name. Later sign-ins, also with a new account name and with a lost
	// address, leave it alone.
	if err := ws.SetProfile(ctx, "Erin Own", p.GitEmail); err != nil {
		t.Fatal(err)
	}
	in.Name = "Renamed at GitHub"
	loginGH(t, d, in)
	gone := in
	gone.Emails = []string{"other@example.com"}
	gone.DefaultEmail = "other@example.com"
	loginGH(t, d, gone)
	if p, _ = ws.Profile(ctx); p.GitName != "Erin Own" {
		t.Fatalf("a sign-in overwrote the name: %+v", p)
	}
}

func TestLoginGitHubReactivatesARemovedUserAndAReauthWorkspace(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	in := ghLogin("401", "dave")
	u := loginGH(t, d, in)
	if err := d.CreateSession(ctx, u.ID, []byte("hash-1"), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := d.RemoveUser(ctx, u.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	// The cookie of a removed user is refused, the token is gone, the workspace is suspended.
	if _, err := d.SessionUser(ctx, []byte("hash-1"), time.Now()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("session of a removed user: %v", err)
	}
	ws := d.Workspace(u.WorkspaceID)
	if _, err := ws.Token(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("token of a removed user: %v", err)
	}
	if w, _ := d.GetWorkspace(ctx, u.WorkspaceID); w.State != WorkspaceSuspended {
		t.Fatalf("state = %s", w.State)
	}
	// The user is listed again after a new sign-in, and the data is kept.
	back := loginGH(t, d, in)
	if back.ID != u.ID || back.WorkspaceID != u.WorkspaceID {
		t.Fatalf("a new user was made: %+v", back)
	}
	if w, _ := d.GetWorkspace(ctx, u.WorkspaceID); w.State != WorkspaceActive {
		t.Fatalf("state after the return = %s", w.State)
	}
	if got, err := ws.Token(ctx); err != nil || got != in.Token.Access {
		t.Fatalf("token = %q, %v", got, err)
	}
	// A sign-in repairs the state reauth.
	if _, err := d.MarkTokenRejected(ctx, u.WorkspaceID, "", "rejected"); err != nil {
		t.Fatal(err)
	}
	loginGH(t, d, in)
	if w, _ := d.GetWorkspace(ctx, u.WorkspaceID); w.State != WorkspaceActive {
		t.Fatalf("state after a new sign-in = %s", w.State)
	}
	// A suspension that is no removal stays.
	if err := d.SetWorkspaceState(ctx, u.WorkspaceID, WorkspaceSuspended, "by hand"); err != nil {
		t.Fatal(err)
	}
	loginGH(t, d, in)
	if w, _ := d.GetWorkspace(ctx, u.WorkspaceID); w.State != WorkspaceSuspended {
		t.Fatalf("a manual suspension was lifted: %s", w.State)
	}
}

func TestOAuthTokenWithoutRefreshTokenDoesNotExpire(t *testing.T) {
	d := newTestDB(t)
	in := ghLogin("501", "erin")
	in.Token = OAuthToken{Access: "gho_fake_plain"}
	u := loginGH(t, d, in)
	st, err := d.Workspace(u.WorkspaceID).OAuthState(context.Background())
	if err != nil || st.ExpiresAt != nil || st.HasRefresh {
		t.Fatalf("state = %+v, %v", st, err)
	}
}

func TestRefreshOAuthSerialisesRereadsAndBumpsTheVersion(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	in := ghLogin("601", "frank")
	soon := time.Now().Add(2 * time.Minute)
	in.Token.ExpiresAt = &soon
	u := loginGH(t, d, in)
	ws := d.Workspace(u.WorkspaceID)
	before, _ := ws.OAuthState(ctx)

	// 20 callers see a token that is due. The row lock lets one of them refresh, the others
	// read the new expiry and leave.
	var calls atomic.Int32
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := d.Workspace(u.WorkspaceID).RefreshOAuth(ctx, func(cur OAuthToken, _ int64) (*OAuthToken, error) {
				if time.Until(*cur.ExpiresAt) > 10*time.Minute {
					return nil, nil
				}
				calls.Add(1)
				time.Sleep(20 * time.Millisecond)
				later := time.Now().Add(8 * time.Hour)
				return &OAuthToken{Access: "gho_fake_new", Refresh: "ghr_fake_new", ExpiresAt: &later}, nil
			})
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("%d refreshes, want 1", calls.Load())
	}
	after, _ := ws.OAuthState(ctx)
	if after.Version == before.Version {
		t.Fatal("the version did not change")
	}
	if got, _ := ws.Token(ctx); got != "gho_fake_new" {
		t.Fatalf("token = %q", got)
	}

	// An error of the function rolls back and changes nothing.
	boom := errors.New("boom")
	err := ws.RefreshOAuth(ctx, func(OAuthToken, int64) (*OAuthToken, error) { return &OAuthToken{Access: "lost"}, boom })
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if got, _ := ws.Token(ctx); got != "gho_fake_new" {
		t.Fatalf("token after an error = %q", got)
	}
	again, _ := ws.OAuthState(ctx)
	if again.Version != after.Version {
		t.Fatal("an error changed the version")
	}
}

func TestOAuthRefreshTokenIsBoundToItsRowAndRotates(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	a := loginGH(t, d, ghLogin("701", "gina"))
	b := loginGH(t, d, ghLogin("702", "hank"))
	// A refresh token copied into another row does not open there.
	if _, err := d.pool.Exec(ctx, `UPDATE user_token SET sealed_refresh = (SELECT sealed_refresh FROM user_token WHERE user_id = $1) WHERE user_id = $2`, a.ID, b.ID); err != nil {
		t.Fatal(err)
	}
	err := d.Workspace(b.WorkspaceID).RefreshOAuth(ctx, func(OAuthToken, int64) (*OAuthToken, error) { return nil, nil })
	if !errors.Is(err, ErrOpen) {
		t.Fatalf("a copied refresh token opened: %v", err)
	}
	// Rotation seals the refresh token again.
	d.SetVault(testBox(t, 2, 1))
	rotated, unreadable, err := d.RotateTokens(ctx)
	if err != nil || unreadable != 1 || rotated < 2 {
		// a: access and refresh, b: access, its refresh token is the copy and does not open.
		t.Fatalf("RotateTokens = %d, %d, %v", rotated, unreadable, err)
	}
	d.SetVault(testBox(t, 2))
	var seen string
	err = d.Workspace(a.WorkspaceID).RefreshOAuth(ctx, func(cur OAuthToken, _ int64) (*OAuthToken, error) {
		seen = cur.Refresh
		return nil, nil
	})
	if err != nil || seen != "ghr_fake_refresh_701" {
		t.Fatalf("refresh token after the rotation = %q, %v", seen, err)
	}
}

func TestGitHubUsersListsOnlyActiveGitHubUsers(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	a := loginGH(t, d, ghLogin("801", "ida"))
	b := loginGH(t, d, ghLogin("802", "jan"))
	login(t, d, UserOIDC, "i", "803")
	if err := d.RemoveUser(ctx, b.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	users, err := d.GitHubUsers(ctx)
	if err != nil || len(users) != 1 || users[0].UserID != a.ID || users[0].GitHubID != 801 {
		t.Fatalf("users = %+v, %v", users, err)
	}
	if err := d.RemoveUserOfWorkspace(ctx, a.WorkspaceID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if users, _ = d.GitHubUsers(ctx); len(users) != 0 {
		t.Fatalf("users after the removal = %+v", users)
	}
}

func TestPATUserKeepsNoOAuthColumns(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	u := loginGH(t, d, ghLogin("901", "kim"))
	// The row of a GitHub user can be replaced by a personal access token: the columns of the
	// login are cleared.
	if err := d.Workspace(u.WorkspaceID).SaveToken(ctx, "ghp_fake_pat", TokenRecord{Kind: "classic", GitHubLogin: "kim", GitHubID: 901}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Workspace(u.WorkspaceID).OAuthState(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("state of a PAT: %v", err)
	}
	var refresh []byte
	var expires *time.Time
	if err := d.pool.QueryRow(ctx, `SELECT sealed_refresh, expires_at FROM user_token WHERE user_id = $1`, u.ID).Scan(&refresh, &expires); err != nil {
		t.Fatal(err)
	}
	if refresh != nil || expires != nil {
		t.Fatalf("columns kept: %v %v", refresh, expires)
	}
}
