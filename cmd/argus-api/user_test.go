package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ostendorf-cloud/argus/internal/store"
)

// fakeHooks records the hooks it was asked to delete. A repository in failing gets an error.
type fakeHooks struct {
	token   string
	deleted []string
	failing map[string]bool
}

func (f *fakeHooks) DeleteHook(_ context.Context, repo string, _ int64) error {
	if f.failing[repo] {
		return errors.New("forbidden")
	}
	f.deleted = append(f.deleted, repo)
	return nil
}

// userEnv is a fresh test database with the user commands wired to it.
type userEnv struct {
	db    *store.DB
	hooks *fakeHooks
	out   *bytes.Buffer
	in    *strings.Reader
}

func newUserEnv(t *testing.T, input string) *userEnv {
	t.Helper()
	url := os.Getenv("ARGUS_TEST_DATABASE_URL")
	if url == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("ARGUS_TEST_DATABASE_URL is not set in CI")
		}
		t.Skip("ARGUS_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(pool.Config().ConnConfig.Database, "_test") {
		t.Fatal("the test database name must end in _test")
	}
	if _, err := pool.Exec(ctx, `DROP SCHEMA public CASCADE; CREATE SCHEMA public`); err != nil {
		t.Fatal(err)
	}
	pool.Close()
	db, err := store.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	var errs []error
	db.SetVault(vaultFromEnv(env(base(nil)), &errs))
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	return &userEnv{db: db, hooks: &fakeHooks{failing: map[string]bool{}}, out: &bytes.Buffer{}, in: strings.NewReader(input)}
}

func (e *userEnv) run(t *testing.T, args ...string) error {
	t.Helper()
	e.out.Reset()
	deps := userDeps{
		open: func(context.Context) (userStore, func(), error) { return e.db, func() {}, nil },
		github: func(token string) (hookDeleter, error) {
			e.hooks.token = token
			return e.hooks, nil
		},
		in: e.in, out: e.out, now: time.Now,
	}
	cmd := newUserCommand(deps)
	cmd.SetArgs(args)
	cmd.SetOut(e.out)
	cmd.SetErr(e.out)
	return cmd.ExecuteContext(context.Background())
}

// addUser makes a user of the login way with a workspace that holds a repository, a device, a
// session, a webhook at GitHub and a token.
func (e *userEnv) addUser(t *testing.T, kind, subject string) store.User {
	t.Helper()
	ctx := context.Background()
	var u store.User
	var err error
	if kind == store.UserGitHub {
		u, err = e.db.LoginGitHub(ctx, store.GitHubLogin{
			Identity: store.Identity{Kind: kind, Subject: subject, DisplayName: "octo"},
			Token:    store.OAuthToken{Access: "gho_fake_" + subject},
			Rec:      store.TokenRecord{GitHubLogin: "octo", GitHubID: 1}, Name: "Octo",
			Emails: []string{"o@example.com"}, DefaultEmail: "o@example.com",
		}, time.Now())
	} else {
		u, err = e.db.LoginUser(ctx, store.Identity{Kind: kind, Issuer: "iss", Subject: subject, DisplayName: "Name " + subject}, time.Now())
		if err == nil {
			err = e.db.Workspace(u.WorkspaceID).SaveToken(ctx, "ghp_fake_"+subject, store.TokenRecord{Kind: "classic", GitHubLogin: "octo", GitHubID: 1})
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	s := e.db.Workspace(u.WorkspaceID)
	for _, name := range []string{"org/one-" + subject, "org/two-" + subject} {
		repo, err := s.CreateRepository(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.CreateWebhook(ctx, repo); err != nil {
			t.Fatal(err)
		}
		if err := s.SetWebhookCreated(ctx, repo, 77); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.CreateDevice(ctx, store.NewDevice{Name: "mac", PublicKey: []byte("k-" + subject), Slots: 1}); err != nil {
		t.Fatal(err)
	}
	if err := e.db.CreateSession(ctx, u.ID, []byte("s-"+subject), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	return u
}

func TestUserListTableAndJSON(t *testing.T) {
	e := newUserEnv(t, "")
	oidc := e.addUser(t, store.UserOIDC, "a")
	e.addUser(t, store.UserGitHub, "7")
	e.addUser(t, store.UserOwner, "owner")

	if err := e.run(t, "list"); err != nil {
		t.Fatal(err)
	}
	table := e.out.String()
	for _, want := range []string{"ID", "LOGIN WAY", oidc.ID, "oidc", "github", "owner", "Name a"} {
		if !strings.Contains(table, want) {
			t.Fatalf("table lacks %q:\n%s", want, table)
		}
	}
	if err := e.run(t, "list", "--json"); err != nil {
		t.Fatal(err)
	}
	var rows []userJSON
	if err := json.Unmarshal(e.out.Bytes(), &rows); err != nil || len(rows) != 3 {
		t.Fatalf("json = %v, %s", err, e.out.String())
	}
	if rows[0].ID != oidc.ID || rows[0].LoginWay != "oidc" || rows[0].Devices != 1 || rows[0].Repositories != 2 || rows[0].LastLoginAt == nil {
		t.Fatalf("row = %+v", rows[0])
	}
	// No secret in either form.
	for _, secret := range []string{"ghp_fake", "gho_fake", "removed:"} {
		if strings.Contains(table+e.out.String(), secret) {
			t.Fatalf("the list shows %q", secret)
		}
	}
}

func TestUserRemoveForEveryLoginWay(t *testing.T) {
	for _, kind := range []string{store.UserOIDC, store.UserOwner, store.UserGitHub} {
		for _, purge := range []bool{false, true} {
			t.Run(kind+map[bool]string{false: " keep", true: " purge"}[purge], func(t *testing.T) {
				e := newUserEnv(t, "")
				u := e.addUser(t, kind, "x")
				e.hooks.failing["org/two-x"] = true
				args := []string{"remove", u.ID, "--yes"}
				if purge {
					args = append(args, "--purge")
				}
				if err := e.run(t, args...); err != nil {
					t.Fatalf("%v\n%s", err, e.out.String())
				}
				out := e.out.String()
				if !strings.Contains(out, "sessions to end:           1") || !strings.Contains(out, "webhooks at GitHub:        2 to delete") {
					t.Fatalf("the plan is not printed:\n%s", out)
				}
				if len(e.hooks.deleted) != 1 || e.hooks.deleted[0] != "org/one-x" {
					t.Fatalf("deleted = %v", e.hooks.deleted)
				}
				if !strings.Contains(out, "https://github.com/org/two-x/settings/hooks/77") || strings.Contains(out, "org/one-x  hook id") {
					t.Fatalf("the hook list is wrong:\n%s", out)
				}
				if !strings.HasPrefix(e.hooks.token, "ghp_fake_") && !strings.HasPrefix(e.hooks.token, "gho_fake_") {
					t.Fatalf("the hooks were not removed with the token of the user")
				}
				for _, secret := range []string{"ghp_fake", "gho_fake"} {
					if strings.Contains(out, secret) {
						t.Fatalf("the output shows a token:\n%s", out)
					}
				}
				if _, err := e.db.SessionUser(context.Background(), []byte("s-x"), time.Now()); !errors.Is(err, store.ErrNotFound) {
					t.Fatalf("the session lives: %v", err)
				}
				if _, err := e.db.UserGitHubToken(context.Background(), u.ID); !errors.Is(err, store.ErrNotFound) {
					t.Fatalf("the token is not deleted: %v", err)
				}

				// A second run on the same id.
				err := e.run(t, args...)
				if purge {
					if err == nil || !strings.Contains(err.Error(), "no user with the id") {
						t.Fatalf("second purge: %v", err)
					}
				} else if err != nil || !strings.Contains(e.out.String(), "already removed") {
					t.Fatalf("second run: %v\n%s", err, e.out.String())
				}
			})
		}
	}
}

func TestUserRemoveAsksForTheIDAndRefusesAMismatch(t *testing.T) {
	e := newUserEnv(t, "wrong\n")
	u := e.addUser(t, store.UserOIDC, "a")
	err := e.run(t, "remove", u.ID)
	if err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("err = %v", err)
	}
	if _, err := e.db.GetUser(context.Background(), u.ID); err != nil {
		t.Fatalf("the user changed: %v", err)
	}
	if _, err := e.db.SessionUser(context.Background(), []byte("s-a"), time.Now()); err != nil {
		t.Fatalf("the session ended: %v", err)
	}

	e.in.Reset(u.ID + "\n")
	if err := e.run(t, "remove", u.ID, "--skip-github"); err != nil {
		t.Fatalf("%v\n%s", err, e.out.String())
	}
	if len(e.hooks.deleted) != 0 || e.hooks.token != "" {
		t.Fatal("--skip-github called GitHub")
	}
	out := e.out.String()
	if !strings.Contains(out, "org/one-a  hook id 77") || !strings.Contains(out, "org/two-a  hook id 77") {
		t.Fatalf("hooks to remove by hand are not listed:\n%s", out)
	}
}

func TestUserRemoveOfAnUnknownID(t *testing.T) {
	e := newUserEnv(t, "")
	const id = "0b9e1c52-8f3a-4d6e-9a41-2c7d5e8f1a30"
	err := e.run(t, "remove", id, "--yes")
	if err == nil || !strings.Contains(err.Error(), "no user with the id "+id) {
		t.Fatalf("err = %v", err)
	}
}

func TestUserRemoveRefusesAnIDOfTheWrongForm(t *testing.T) {
	e := newUserEnv(t, "")
	for _, id := range []string{"no-such-id", "0B9E1C52-8F3A-4D6E-9A41-2C7D5E8F1A30", "x' OR '1'='1", " "} {
		err := e.run(t, "remove", id, "--yes")
		if err == nil || !strings.Contains(err.Error(), "is not a user id") {
			t.Fatalf("id %q: %v", id, err)
		}
	}
}

func TestUserCommandsNeverMigrateAndRefuseADifferentSchema(t *testing.T) {
	e := newUserEnv(t, "")
	url := os.Getenv("ARGUS_TEST_DATABASE_URL")
	pool, err := pgxpool.New(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	deps := realUserDeps(env(map[string]string{"ARGUS_DATABASE_URL": url}), strings.NewReader(""), e.out)
	ctx := context.Background()

	if _, closeDB, err := deps.open(ctx); err != nil {
		t.Fatalf("a matching schema: %v", err)
	} else {
		closeDB()
	}
	// Newer: the database has a version this binary does not know.
	if _, err := pool.Exec(ctx, `INSERT INTO schema_migrations (version) VALUES ('9999_future')`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := deps.open(ctx); !errors.Is(err, store.ErrSchemaMismatch) || !strings.Contains(err.Error(), "9999_future") {
		t.Fatalf("newer schema: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM schema_migrations WHERE version = '9999_future'`); err != nil {
		t.Fatal(err)
	}
	// Older: the newest migration of this binary is missing. The command must not apply it.
	var last string
	if err := pool.QueryRow(ctx, `SELECT max(version) FROM schema_migrations`).Scan(&last); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM schema_migrations WHERE version = $1`, last); err != nil {
		t.Fatal(err)
	}
	if _, _, err := deps.open(ctx); !errors.Is(err, store.ErrSchemaMismatch) {
		t.Fatalf("older schema: %v", err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM schema_migrations WHERE version = $1`, last).Scan(&n); err != nil || n != 0 {
		t.Fatalf("the command migrated: %d, %v", n, err)
	}
}

func TestUserRemoveWithoutAUsableTokenListsAllHooks(t *testing.T) {
	e := newUserEnv(t, "")
	u := e.addUser(t, store.UserOIDC, "a")
	e.db.SetVault(nil)
	if err := e.run(t, "remove", u.ID, "--yes"); err != nil {
		t.Fatalf("%v\n%s", err, e.out.String())
	}
	out := e.out.String()
	if !strings.Contains(out, "No usable GitHub token") || !strings.Contains(out, "org/one-a") || !strings.Contains(out, "org/two-a") {
		t.Fatalf("output:\n%s", out)
	}
}
