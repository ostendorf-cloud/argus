package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/db"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/secretbox"
)

func login(t *testing.T, d *DB, kind, issuer, subject string) User {
	t.Helper()
	u, err := d.LoginUser(context.Background(), Identity{Kind: kind, Issuer: issuer, Subject: subject, DisplayName: "Name " + subject}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestLoginUserCreatesAnOwnWorkspaceOnce(t *testing.T) {
	d := newTestDB(t)
	d.StepSeed = map[core.StepType]core.StepSetting{core.StepPlan: {Model: "seeded-model", Effort: "low"}}
	ctx := context.Background()

	a := login(t, d, UserOIDC, "https://issuer.example", "sub-1")
	if a.ID == "" || a.WorkspaceID == "" || a.WorkspaceID == DefaultWorkspaceID {
		t.Fatalf("user = %+v", a)
	}
	again := login(t, d, UserOIDC, "https://issuer.example", "sub-1")
	if again.ID != a.ID || again.WorkspaceID != a.WorkspaceID {
		t.Fatalf("a second login made another user: %+v and %+v", a, again)
	}
	// The same subject at another issuer, and the owner, are other users with other workspaces.
	other := login(t, d, UserOIDC, "https://other.example", "sub-1")
	owner := login(t, d, UserOwner, "", "sub-1")
	seen := map[string]bool{a.WorkspaceID: true}
	for _, u := range []User{other, owner} {
		if u.ID == a.ID || seen[u.WorkspaceID] {
			t.Fatalf("user %+v shares a user or a workspace", u)
		}
		seen[u.WorkspaceID] = true
	}
	// The workspace has its settings, the seed and an empty profile.
	steps, err := d.Workspace(a.WorkspaceID).StepSettings(ctx)
	if err != nil || steps[core.StepPlan].Model != "seeded-model" {
		t.Fatalf("steps = %+v, err = %v", steps, err)
	}
	p, err := d.Workspace(a.WorkspaceID).Profile(ctx)
	if err != nil || p.GitName != "" || p.GitEmail != "" {
		t.Fatalf("profile = %+v, err = %v", p, err)
	}
	if ok, err := d.Workspace(a.WorkspaceID).SetupComplete(ctx); err != nil || ok {
		t.Fatalf("a new user has a complete setup: %v, %v", ok, err)
	}
	if _, err := d.LoginUser(ctx, Identity{Kind: "x", Subject: "s"}, time.Now()); err == nil {
		t.Fatal("an unknown kind logged in")
	}
	if _, err := d.LoginUser(ctx, Identity{Kind: UserOIDC}, time.Now()); err == nil {
		t.Fatal("an empty subject logged in")
	}
}

func TestLoginUserRaceMakesOneUser(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	ids := make(chan string, 8)
	for range 8 {
		go func() {
			u, err := d.LoginUser(ctx, Identity{Kind: UserOIDC, Issuer: "i", Subject: "s"}, time.Now())
			if err != nil {
				ids <- "error: " + err.Error()
				return
			}
			ids <- u.ID
		}()
	}
	first := <-ids
	for range 7 {
		if got := <-ids; got != first {
			t.Fatalf("two users for one identity: %q and %q", first, got)
		}
	}
	var n int
	if err := d.pool.QueryRow(ctx, `SELECT count(*) FROM app_user`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("users = %d, err = %v", n, err)
	}
}

func TestSessionsAndRemovedUsers(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	now := time.Now()
	u := login(t, d, UserOIDC, "i", "s")
	hash := []byte("hash-of-session-1")
	if err := d.CreateSession(ctx, u.ID, hash, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, err := d.SessionUser(ctx, hash, now)
	if err != nil || got.ID != u.ID || got.WorkspaceID != u.WorkspaceID {
		t.Fatalf("SessionUser = %+v, %v", got, err)
	}
	if _, err := d.SessionUser(ctx, []byte("unknown"), now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown session: %v", err)
	}
	if _, err := d.SessionUser(ctx, hash, now.Add(2*time.Hour)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired session: %v", err)
	}
	if n, err := d.PurgeSessions(ctx, now.Add(2*time.Hour)); err != nil || n != 1 {
		t.Fatalf("PurgeSessions = %d, %v", n, err)
	}

	// Logout deletes the row.
	if err := d.CreateSession(ctx, u.ID, hash, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := d.DeleteSession(ctx, hash); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SessionUser(ctx, hash, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted session: %v", err)
	}

	// A removed user loses access at once, and the workspace is suspended.
	if err := d.CreateSession(ctx, u.ID, hash, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := d.RemoveUser(ctx, u.ID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SessionUser(ctx, hash, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("session of a removed user: %v", err)
	}
	if _, err := d.LoginUser(ctx, Identity{Kind: UserOIDC, Issuer: "i", Subject: "s"}, now); !errors.Is(err, ErrUserRemoved) {
		t.Fatalf("login of a removed user: %v", err)
	}
	if _, err := d.GetUser(ctx, u.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetUser of a removed user: %v", err)
	}
	w, err := d.GetWorkspace(ctx, u.WorkspaceID)
	if err != nil || w.State != WorkspaceSuspended {
		t.Fatalf("workspace = %+v, %v", w, err)
	}
	if err := d.RemoveUser(ctx, u.ID, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second removal: %v", err)
	}
}

func rec() TokenRecord {
	return TokenRecord{Kind: "classic", GitHubLogin: "octocat", GitHubID: 1, Scopes: []string{"repo"}, Repositories: 2}
}

func TestTokenVaultRoundTripAndTamper(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	a := login(t, d, UserOIDC, "i", "a")
	b := login(t, d, UserOIDC, "i", "b")
	sa, sb := d.Workspace(a.WorkspaceID), d.Workspace(b.WorkspaceID)

	if _, err := sa.Token(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Token without a token: %v", err)
	}
	if err := sa.SaveToken(ctx, "ghp_fake_a", rec()); err != nil {
		t.Fatal(err)
	}
	if err := sb.SaveToken(ctx, "ghp_fake_b", rec()); err != nil {
		t.Fatal(err)
	}
	if got, err := sa.Token(ctx); err != nil || got != "ghp_fake_a" {
		t.Fatalf("Token = %q, %v", got, err)
	}
	var raw []byte
	if err := d.pool.QueryRow(ctx, `SELECT sealed FROM user_token WHERE user_id = $1`, a.ID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if string(raw) == "ghp_fake_a" || len(raw) < 30 {
		t.Fatal("the token is stored in clear")
	}

	// A flipped byte does not open.
	raw[len(raw)-1] ^= 1
	if _, err := d.pool.Exec(ctx, `UPDATE user_token SET sealed = $2 WHERE user_id = $1`, a.ID, raw); err != nil {
		t.Fatal(err)
	}
	if _, err := sa.Token(ctx); !errors.Is(err, secretbox.ErrOpen) {
		t.Fatalf("a changed token opened: %v", err)
	}

	// The sealed value of one user copied to the row of another does not open.
	if _, err := d.pool.Exec(ctx, `UPDATE user_token SET sealed = (SELECT sealed FROM user_token WHERE user_id = $1) WHERE user_id = $2`, b.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := sa.Token(ctx); !errors.Is(err, secretbox.ErrOpen) {
		t.Fatalf("a moved token opened: %v", err)
	}

	// Replace, record, delete.
	if err := sa.SaveToken(ctx, "ghp_fake_a2", TokenRecord{Kind: "fine_grained", GitHubLogin: "octocat", GitHubID: 1}); err != nil {
		t.Fatal(err)
	}
	r, err := sa.TokenRecord(ctx)
	if err != nil || r.Kind != "fine_grained" || len(r.Scopes) != 0 || r.VerifiedAt.IsZero() {
		t.Fatalf("record = %+v, %v", r, err)
	}
	if err := sa.DeleteToken(ctx); err != nil {
		t.Fatal(err)
	}
	if err := sa.DeleteToken(ctx); err != nil {
		t.Fatalf("a second delete: %v", err)
	}
	if _, err := sa.TokenRecord(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("record after delete: %v", err)
	}
	// The other user keeps the token.
	if got, err := sb.Token(ctx); err != nil || got != "ghp_fake_b" {
		t.Fatalf("token of b = %q, %v", got, err)
	}
}

func TestTokenVaultWrongKeyAndRotation(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	u := login(t, d, UserOIDC, "i", "a")
	if err := d.Workspace(u.WorkspaceID).SaveToken(ctx, "ghp_fake_a", rec()); err != nil {
		t.Fatal(err)
	}

	// Another key cannot open it.
	d.SetVault(testBox(t, 9))
	if _, err := d.Workspace(u.WorkspaceID).Token(ctx); !errors.Is(err, secretbox.ErrOpen) {
		t.Fatalf("wrong key: %v", err)
	}
	if rotated, unreadable, err := d.RotateTokens(ctx); err != nil || rotated != 0 || unreadable != 1 {
		t.Fatalf("RotateTokens with the key lost = %d, %d, %v", rotated, unreadable, err)
	}

	// New key as current, the previous one as old key: the token opens and is sealed again.
	d.SetVault(testBox(t, 2, 1))
	if got, err := d.Workspace(u.WorkspaceID).Token(ctx); err != nil || got != "ghp_fake_a" {
		t.Fatalf("Token under the old key = %q, %v", got, err)
	}
	if rotated, unreadable, err := d.RotateTokens(ctx); err != nil || rotated != 1 || unreadable != 0 {
		t.Fatalf("RotateTokens = %d, %d, %v", rotated, unreadable, err)
	}
	if rotated, _, err := d.RotateTokens(ctx); err != nil || rotated != 0 {
		t.Fatalf("a second rotation changed %d rows, %v", rotated, err)
	}
	// Without the old key it still opens.
	d.SetVault(testBox(t, 2))
	if got, err := d.Workspace(u.WorkspaceID).Token(ctx); err != nil || got != "ghp_fake_a" {
		t.Fatalf("Token after the old key is gone = %q, %v", got, err)
	}
}

func TestVaultOffRefusesTheToken(t *testing.T) {
	d := newTestDB(t)
	u := login(t, d, UserOIDC, "i", "a")
	d.SetVault(nil)
	ctx := context.Background()
	if err := d.Workspace(u.WorkspaceID).SaveToken(ctx, "x", rec()); !errors.Is(err, ErrNoVault) {
		t.Fatalf("SaveToken: %v", err)
	}
	if _, err := d.Workspace(u.WorkspaceID).Token(ctx); !errors.Is(err, ErrNoVault) {
		t.Fatalf("Token: %v", err)
	}
}

func TestSetupCompleteNeedsNameEmailAndToken(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	u := login(t, d, UserOIDC, "i", "a")
	s := d.Workspace(u.WorkspaceID)
	check := func(want bool, step string) {
		t.Helper()
		if got, err := s.SetupComplete(ctx); err != nil || got != want {
			t.Fatalf("%s: SetupComplete = %v, %v, want %v", step, got, err, want)
		}
	}
	check(false, "new")
	if err := s.SetProfile(ctx, "Ada Owner", "ada@example.com"); err != nil {
		t.Fatal(err)
	}
	check(false, "profile only")
	if err := s.SaveToken(ctx, "ghp_fake", rec()); err != nil {
		t.Fatal(err)
	}
	check(true, "profile and token")
	if err := s.SetProfile(ctx, "Ada Owner", ""); err != nil {
		t.Fatal(err)
	}
	check(false, "email removed")
	if err := s.SetProfile(ctx, "Ada Owner", "ada@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteToken(ctx); err != nil {
		t.Fatal(err)
	}
	check(false, "token removed")
	// A workspace without a user is never complete and has no profile.
	if err := d.CreateWorkspace(ctx, "loose", "loose", nil); err != nil {
		t.Fatal(err)
	}
	if ok, err := d.Workspace("loose").SetupComplete(ctx); err != nil || ok {
		t.Fatalf("workspace without a user: %v, %v", ok, err)
	}
	if _, err := d.Workspace("loose").Profile(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("profile of a workspace without a user: %v", err)
	}
	if err := d.Workspace("loose").SetProfile(ctx, "a", "b@example.com"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("SetProfile of a workspace without a user: %v", err)
	}
}

// ---- migration 0014 ------------------------------------------------------------------

func migrateAll(t *testing.T, d *DB) {
	t.Helper()
	migs, err := loadMigrations(db.Migrations, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.applyMigrations(context.Background(), migs); err != nil {
		t.Fatalf("migrations: %v", err)
	}
}

func TestUsersMigrationOnAnEmptyDatabase(t *testing.T) {
	d, _ := newTestDBBefore(t, "0014")
	migrateAll(t, d)
	ctx := context.Background()
	list, err := d.Workspaces(ctx)
	if err != nil || len(list) != 0 {
		t.Fatalf("workspaces = %+v, %v", list, err)
	}
	// The database works for a first user.
	d.SetVault(testBox(t, 1))
	u := login(t, d, UserOwner, "", "owner")
	if err := d.Workspace(u.WorkspaceID).SetProfile(ctx, "Ada", "ada@example.com"); err != nil {
		t.Fatal(err)
	}
}

func TestUsersMigrationDeletesAFilledDatabaseAndKeepsTheServerSecrets(t *testing.T) {
	d, _ := newTestDBBefore(t, "0013")
	ctx := context.Background()
	fillBefore0013(t, d, DefaultWorkspaceID, "a")
	fillBefore0013(t, d, "other", "b")
	for _, q := range []string{
		`INSERT INTO server_secret (workspace_id, name, value) VALUES ('default', 'cookie_key', convert_to('cookie-secret', 'UTF8'))`,
	} {
		if _, err := d.pool.Exec(ctx, q); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
	}
	for table, n := range rowCounts(t, d) {
		if n == 0 && table != "step_definition" {
			t.Errorf("the fixture left %s empty", table)
		}
	}

	migrateAll(t, d)

	for table, n := range rowCounts(t, d) {
		if n != 0 && table != "server_secret" {
			t.Errorf("%s has %d rows after the migration, want none", table, n)
		}
	}
	got, err := d.Secret(ctx, "cookie_key", func() ([]byte, error) { return nil, errors.New("must not create") })
	if err != nil || string(got) != "cookie-secret" {
		t.Fatalf("the server secret = %q, %v", got, err)
	}
	// The audit log is append only again.
	if _, err := d.pool.Exec(ctx, `TRUNCATE audit_log`); err == nil {
		t.Fatal("audit_log can be truncated after the migration")
	}
	// The database takes a first user.
	d.SetVault(testBox(t, 1))
	u := login(t, d, UserOwner, "", "owner")
	if _, err := d.Workspace(u.WorkspaceID).Profile(ctx); err != nil {
		t.Fatal(err)
	}
}
