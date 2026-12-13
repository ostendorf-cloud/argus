package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/core"
)

// loginWay signs a user in the way the kind names. The fake token never leaves the test.
func loginWay(t *testing.T, d *DB, kind, subject string) User {
	t.Helper()
	if kind != UserGitHub {
		return login(t, d, kind, "issuer", subject)
	}
	u, err := d.LoginGitHub(context.Background(), GitHubLogin{
		Identity:     Identity{Kind: UserGitHub, Subject: subject, DisplayName: "octo-" + subject},
		Token:        OAuthToken{Access: "gho_fake_" + subject},
		Rec:          rec(),
		Name:         "Octo " + subject,
		Emails:       []string{"octo@example.com"},
		DefaultEmail: "octo@example.com",
	}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// filled is a user with something in every table the removal has to reach.
type filled struct {
	user         User
	repo, device string
	hookID       int64
}

func fill(t *testing.T, d *DB, kind, subject string) filled {
	t.Helper()
	ctx := context.Background()
	u := loginWay(t, d, kind, subject)
	s := d.Workspace(u.WorkspaceID)
	if kind != UserGitHub {
		if err := s.SaveToken(ctx, "ghp_fake_"+subject, rec()); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetProfile(ctx, "Ada "+subject, "ada-"+subject+"@example.com"); err != nil {
		t.Fatal(err)
	}
	repo, err := s.CreateRepository(ctx, "org/repo-"+subject)
	if err != nil {
		t.Fatal(err)
	}
	dev, err := s.CreateDevice(ctx, NewDevice{Name: "mac", PublicKey: []byte("key-" + subject), Slots: 2, Repositories: []string{repo}})
	if err != nil {
		t.Fatal(err)
	}
	w, err := s.CreateWorkItem(ctx, core.WorkItem{RepositoryID: repo, Title: "first", Priority: core.PriorityHigh,
		Phase: core.PhaseReady, Next: core.StepImplement, PlannedPaths: []string{"internal/store"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.pool.Exec(ctx, `INSERT INTO audit_log (workspace_id, work_item_id, event, reason) VALUES ($1, $2, 'note', 'a row of the audit log')`,
		u.WorkspaceID, w.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateRun(ctx, w.ID, core.StepImplement, dev, "session", time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.CreateWebhook(ctx, repo); err != nil {
		t.Fatal(err)
	}
	if err := s.SetWebhookCreated(ctx, repo, 4242); err != nil {
		t.Fatal(err)
	}
	if err := s.SavePushSubscription(ctx, PushSubscription{Endpoint: "https://push.example/" + subject, P256dh: "p", Auth: "a"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateIntakeSource(ctx, IntakeSource{Kind: "api", Name: "src", RepositoryID: repo, Mode: "inbox",
		State: "active", Settings: json.RawMessage("{}")}, []byte("hash-"+subject), "hint"); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateEnrolmentToken(ctx, []byte("enrol-"+subject), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := d.CreateSession(ctx, u.ID, []byte("session-"+subject), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	return filled{user: u, repo: repo, device: dev, hookID: 4242}
}

func count(t *testing.T, d *DB, q string, args ...any) int {
	t.Helper()
	var n int
	if err := d.pool.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestRemovalOfAUserForEveryLoginWay(t *testing.T) {
	for _, kind := range []string{UserOIDC, UserOwner, UserGitHub} {
		for _, purge := range []bool{false, true} {
			name := kind + " keep"
			if purge {
				name = kind + " purge"
			}
			t.Run(name, func(t *testing.T) {
				d := newTestDB(t)
				ctx := context.Background()
				now := time.Now()
				gone := fill(t, d, kind, "gone")
				stays := fill(t, d, UserOIDC, "stays")

				plan, err := d.UserRemovalPlan(ctx, gone.user.ID)
				if err != nil {
					t.Fatal(err)
				}
				if plan.Sessions != 1 || plan.Devices != 1 || plan.RunningRuns != 1 || plan.Tokens != 1 || plan.Webhooks != 1 ||
					plan.IntakeKeys != 1 || plan.PushSubscription != 1 || len(plan.Hooks) != 1 || plan.Hooks[0].HookID != 4242 ||
					plan.Hooks[0].Repository != "org/repo-gone" || plan.Tombstoned || plan.Clean {
					t.Fatalf("plan = %+v", plan)
				}
				// The token stays readable until the last step, for the webhooks at GitHub.
				if err := d.CloseUser(ctx, gone.user.ID, now); err != nil {
					t.Fatal(err)
				}
				if tok, err := d.UserGitHubToken(ctx, gone.user.ID); err != nil || tok == "" {
					t.Fatalf("token after the first step: %v", err)
				}
				if _, err := d.SessionUser(ctx, []byte("session-gone"), now); !errors.Is(err, ErrNotFound) {
					t.Fatalf("session after the first step: %v", err)
				}
				if _, err := d.EraseUser(ctx, gone.user.ID, purge); err != nil {
					t.Fatal(err)
				}

				// The user cannot sign in as before. The same account gets a new user.
				again, err := d.LoginUser(ctx, Identity{Kind: kind, Issuer: gone.user.Issuer, Subject: gone.user.Subject, DisplayName: "back"}, now)
				if kind == UserGitHub {
					again, err = d.LoginGitHub(ctx, GitHubLogin{Identity: Identity{Kind: UserGitHub, Subject: gone.user.Subject, DisplayName: "back"},
						Token: OAuthToken{Access: "gho_fake_new"}, Rec: rec(), Name: "N", Emails: []string{"n@example.com"}, DefaultEmail: "n@example.com"}, now)
				}
				if err != nil {
					t.Fatal(err)
				}
				if again.ID == gone.user.ID || again.WorkspaceID == gone.user.WorkspaceID {
					t.Fatalf("a login after the removal found the old user: %+v", again)
				}
				if n := count(t, d, `SELECT count(*) FROM repository WHERE workspace_id = $1`, again.WorkspaceID); n != 0 {
					t.Fatalf("the new workspace is not empty: %d repositories", n)
				}

				ws := gone.user.WorkspaceID
				for table, want := range map[string]int{"login_session": 0, "user_token": 0} {
					if n := count(t, d, `SELECT count(*) FROM `+table+` WHERE user_id = $1`, gone.user.ID); n != want {
						t.Fatalf("%s rows = %d", table, n)
					}
				}
				for _, table := range []string{"repository_webhook", "push_subscription"} {
					if n := count(t, d, `SELECT count(*) FROM `+table+` WHERE workspace_id = $1`, ws); n != 0 {
						t.Fatalf("%s rows = %d", table, n)
					}
				}
				if purge {
					for _, table := range []string{"workspace", "repository", "device", "work_item", "run", "audit_log", "intake_source", "enrolment_token", "settings", "step_setting"} {
						col := "workspace_id"
						if table == "workspace" {
							col = "id"
						}
						if n := count(t, d, `SELECT count(*) FROM `+table+` WHERE `+col+` = $1`, ws); n != 0 {
							t.Fatalf("purge left %d rows in %s", n, table)
						}
					}
					if n := count(t, d, `SELECT count(*) FROM app_user WHERE id = $1`, gone.user.ID); n != 0 {
						t.Fatalf("purge left the user")
					}
				} else {
					if n := count(t, d, `SELECT count(*) FROM device WHERE workspace_id = $1 AND NOT revoked`, ws); n != 0 {
						t.Fatalf("%d devices are not revoked", n)
					}
					if n := count(t, d, `SELECT count(*) FROM run WHERE workspace_id = $1 AND status = 'running'`, ws); n != 0 {
						t.Fatalf("%d runs still run", n)
					}
					if n := count(t, d, `SELECT count(*) FROM intake_source WHERE workspace_id = $1 AND key_hash IS NOT NULL`, ws); n != 0 {
						t.Fatalf("%d intake keys are left", n)
					}
					if n := count(t, d, `SELECT count(*) FROM enrolment_token WHERE workspace_id = $1 AND used_at IS NULL`, ws); n != 0 {
						t.Fatalf("%d enrolment tokens are left", n)
					}
					if n := count(t, d, `SELECT count(*) FROM work_item WHERE workspace_id = $1`, ws); n != 1 {
						t.Fatalf("the work of the workspace is not kept: %d", n)
					}
					var name, email, subject string
					if err := d.pool.QueryRow(ctx, `SELECT u.display_name, u.subject, p.git_email FROM app_user u JOIN profile p ON p.user_id = u.id
						WHERE u.id = $1`, gone.user.ID).Scan(&name, &subject, &email); err != nil {
						t.Fatal(err)
					}
					if name != "" || email != "" || !strings.HasPrefix(subject, "removed:") || strings.Contains(subject, gone.user.Subject) {
						t.Fatalf("the user is not anonymised: %q %q %q", name, subject, email)
					}
					if w, err := d.GetWorkspace(ctx, ws); err != nil || w.State != WorkspaceSuspended {
						t.Fatalf("workspace = %+v, %v", w, err)
					}
					if p, err := d.UserRemovalPlan(ctx, gone.user.ID); err != nil || !p.Clean {
						t.Fatalf("plan after the removal: %+v, %v", p, err)
					}
				}

				// The other user is untouched.
				if tok, err := d.Workspace(stays.user.WorkspaceID).Token(ctx); err != nil || tok != "ghp_fake_stays" {
					t.Fatalf("token of the other user: %v", err)
				}
				if _, err := d.SessionUser(ctx, []byte("session-stays"), now); err != nil {
					t.Fatalf("session of the other user: %v", err)
				}
				if n := count(t, d, `SELECT count(*) FROM device WHERE workspace_id = $1 AND NOT revoked`, stays.user.WorkspaceID); n != 1 {
					t.Fatalf("device of the other user: %d", n)
				}
				if n := count(t, d, `SELECT count(*) FROM audit_log WHERE workspace_id = $1`, stays.user.WorkspaceID); n == 0 {
					t.Fatal("the audit rows of the other user are gone")
				}
				if n := count(t, d, `SELECT count(*) FROM pg_trigger WHERE tgname = 'audit_log_no_change' AND tgenabled = 'O'`); n != 1 {
					t.Fatal("the guard of the audit log is not back on")
				}
			})
		}
	}
}

func TestRemovalTwiceAndOfAnUnknownUser(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	u := fill(t, d, UserOIDC, "a").user
	if err := d.CloseUser(ctx, u.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := d.EraseUser(ctx, u.ID, false); err != nil {
		t.Fatal(err)
	}
	// A second run changes nothing and reports nothing left.
	if err := d.CloseUser(ctx, u.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	e, err := d.EraseUser(ctx, u.ID, false)
	if err != nil || e.Tokens+e.Webhooks+e.IntakeKeys+e.PushSubscriptions != 0 {
		t.Fatalf("second erase = %+v, %v", e, err)
	}
	// A purge after a keep deletes the rest.
	if _, err := d.EraseUser(ctx, u.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := d.UserRemovalPlan(ctx, u.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("plan of a purged user: %v", err)
	}
	if err := d.CloseUser(ctx, u.ID, time.Now()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("close of a purged user: %v", err)
	}
	if _, err := d.EraseUser(ctx, "no-such-id", true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("erase of an unknown user: %v", err)
	}
}

func TestListUsersCountsAndHoldsNoSecret(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	a := fill(t, d, UserGitHub, "7")
	fill(t, d, UserOIDC, "b")
	rows, err := d.ListUsers(ctx)
	if err != nil || len(rows) != 2 {
		t.Fatalf("rows = %+v, %v", rows, err)
	}
	r := rows[0]
	if r.ID != a.user.ID || r.Kind != UserGitHub || r.Devices != 1 || r.Repositories != 1 || r.OpenWorkItems != 1 || r.LastLoginAt == nil || r.Removed {
		t.Fatalf("row = %+v", r)
	}
}
