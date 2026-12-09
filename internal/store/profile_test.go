package store

import (
	"context"
	"errors"
	"sync"
	"testing"
)

const testKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"

// The profile a user has before the migration becomes the default profile, with its name, its
// email and its confirmation. A repository without a profile of its own uses it.
func TestMigrationMakesTheOldProfileTheDefault(t *testing.T) {
	d, migs := newTestDBBefore(t, "0017")
	ctx := context.Background()
	for _, q := range []string{
		`INSERT INTO workspace (id, name) VALUES ('ws-old', 'old')`,
		`INSERT INTO settings (workspace_id) VALUES ('ws-old')`,
		`INSERT INTO app_user (id, kind, issuer, subject) VALUES ('user-old', 'oidc', 'https://issuer.example', 'sub-old')`,
		`INSERT INTO user_workspace (user_id, workspace_id) VALUES ('user-old', 'ws-old')`,
		`INSERT INTO profile (user_id, git_name, git_email, confirmed_at) VALUES ('user-old', 'Old Name', 'old@example.com', now())`,
		`INSERT INTO repository (id, workspace_id, name) VALUES ('repo-old', 'ws-old', 'org/old')`,
	} {
		if _, err := d.pool.Exec(ctx, q); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
	}
	if err := d.applyMigrations(ctx, migs); err != nil {
		t.Fatalf("migration: %v", err)
	}
	s := d.Workspace("ws-old")
	list, err := s.ListProfiles(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("profiles = %+v, err = %v", list, err)
	}
	p := list[0]
	if !p.Default || !p.Confirmed || p.GitName != "Old Name" || p.GitEmail != "old@example.com" || p.Label == "" || p.SigningKey != "" {
		t.Fatalf("profile = %+v", p)
	}
	used, err := s.RepositoryProfile(ctx, "repo-old")
	if err != nil || used.ID != p.ID {
		t.Fatalf("profile of the repository = %+v, err = %v", used, err)
	}
	if ok, err := s.SetupComplete(ctx); err != nil || ok {
		t.Fatalf("setup without a token: %v, %v", ok, err)
	}
}

func profileFixture(t *testing.T) (*Store, string) {
	t.Helper()
	d := newTestDB(t)
	u := login(t, d, UserOIDC, "https://issuer.example", "profiles")
	s := d.Workspace(u.WorkspaceID)
	if err := s.SetProfile(context.Background(), "Ada Owner", "ada@example.com"); err != nil {
		t.Fatal(err)
	}
	repo, err := s.CreateRepository(context.Background(), "org/app")
	if err != nil {
		t.Fatal(err)
	}
	return s, repo
}

func TestExactlyOneProfileIsTheDefault(t *testing.T) {
	s, _ := profileFixture(t)
	ctx := context.Background()
	def, err := s.Profile(ctx)
	if err != nil || !def.Default {
		t.Fatalf("default = %+v, err = %v", def, err)
	}
	other, err := s.CreateProfile(ctx, ProfileFields{Label: "Work", GitName: "Ada Work", GitEmail: "ada@work.example", SigningKey: testKey})
	if err != nil {
		t.Fatal(err)
	}
	// The same label in other letters is the same label.
	if _, err := s.CreateProfile(ctx, ProfileFields{Label: "work", GitName: "x", GitEmail: "x@example.com"}); !errors.Is(err, ErrExists) {
		t.Fatalf("a second label work: %v", err)
	}
	if err := s.UpdateProfile(ctx, other, ProfileFields{Label: def.Label, GitName: "x", GitEmail: "x@example.com"}); !errors.Is(err, ErrExists) {
		t.Fatalf("a label in use: %v", err)
	}
	if err := s.SetDefaultProfile(ctx, other); err != nil {
		t.Fatal(err)
	}
	list, err := s.ListProfiles(ctx)
	if err != nil || len(list) != 2 || list[0].ID != other || !list[0].Default || list[1].Default {
		t.Fatalf("profiles = %+v, err = %v", list, err)
	}
	if now, err := s.Profile(ctx); err != nil || now.ID != other {
		t.Fatalf("default = %+v, err = %v", now, err)
	}
	// The old default can go now, the new one cannot.
	if err := s.DeleteProfile(ctx, other); !errors.Is(err, ErrProfileDefault) {
		t.Fatalf("delete the default: %v", err)
	}
	if err := s.DeleteProfile(ctx, def.ID); err != nil {
		t.Fatalf("delete the old default: %v", err)
	}
	if err := s.DeleteProfile(ctx, def.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete twice: %v", err)
	}
}

// Two switches of the default at once both succeed, one after the other, and one default remains.
func TestConcurrentDefaultSwitchesBothSucceed(t *testing.T) {
	s, _ := profileFixture(t)
	ctx := context.Background()
	var ids []string
	for _, label := range []string{"A", "B", "C"} {
		id, err := s.CreateProfile(ctx, ProfileFields{Label: label, GitName: "Ada", GitEmail: "ada@" + label + ".example"})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	for round := range 20 {
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i := range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				errs[i] = s.SetDefaultProfile(ctx, ids[(round+i)%3])
			}()
		}
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Fatalf("round %d, switch %d: %v", round, i, err)
			}
		}
		list, err := s.ListProfiles(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defaults := 0
		for _, p := range list {
			if p.Default {
				defaults++
			}
		}
		if defaults != 1 {
			t.Fatalf("round %d: %d defaults", round, defaults)
		}
	}
}

func TestSetupNeedsTheDefaultProfileOnly(t *testing.T) {
	d := newTestDB(t)
	u := login(t, d, UserOIDC, "https://issuer.example", "setup")
	s := d.Workspace(u.WorkspaceID)
	ctx := context.Background()
	if err := s.SaveToken(ctx, "ghp_fake_setup", TokenRecord{Kind: "classic", GitHubLogin: "setup", GitHubID: 1}); err != nil {
		t.Fatal(err)
	}
	// A complete second profile does not complete the setup while the default is empty.
	other, err := s.CreateProfile(ctx, ProfileFields{Label: "Work", GitName: "Ada", GitEmail: "ada@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.SetupComplete(ctx); err != nil || ok {
		t.Fatalf("setup with an empty default profile: %v, %v", ok, err)
	}
	if err := s.SetDefaultProfile(ctx, other); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.SetupComplete(ctx); err != nil || !ok {
		t.Fatalf("setup with a complete default profile: %v, %v", ok, err)
	}
}

func TestRepositoryUsesItsProfileAndFallsBackToTheDefault(t *testing.T) {
	s, repo := profileFixture(t)
	ctx := context.Background()
	def, _ := s.Profile(ctx)
	// Without a choice the repository shows the default profile.
	if p, err := s.RepositoryProfile(ctx, repo); err != nil || p.ID != def.ID {
		t.Fatalf("profile = %+v, err = %v", p, err)
	}
	work, err := s.CreateProfile(ctx, ProfileFields{Label: "Work", GitName: "Ada Work", GitEmail: "ada@work.example", SigningKey: testKey})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetRepositoryProfile(ctx, repo, work); err != nil {
		t.Fatal(err)
	}
	p, err := s.RepositoryProfile(ctx, repo)
	if err != nil || p.ID != work || p.GitEmail != "ada@work.example" || p.SigningKey != testKey {
		t.Fatalf("profile = %+v, err = %v", p, err)
	}
	if r, err := s.GetRepository(ctx, repo); err != nil || r.ProfileID != work {
		t.Fatalf("repository = %+v, err = %v", r, err)
	}
	all, err := s.RepositoryProfiles(ctx)
	if err != nil || all[repo].ID != work {
		t.Fatalf("profiles = %+v, err = %v", all, err)
	}
	// The profile is deleted: the repository falls back to the default.
	if err := s.DeleteProfile(ctx, work); err != nil {
		t.Fatal(err)
	}
	if p, err := s.RepositoryProfile(ctx, repo); err != nil || p.ID != def.ID {
		t.Fatalf("after the delete: %+v, err = %v", p, err)
	}
	// The default changes: a repository without a choice follows it.
	other, err := s.CreateProfile(ctx, ProfileFields{Label: "Other", GitName: "Ada Other", GitEmail: "ada@other.example"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetDefaultProfile(ctx, other); err != nil {
		t.Fatal(err)
	}
	if p, err := s.RepositoryProfile(ctx, repo); err != nil || p.ID != other {
		t.Fatalf("after the new default: %+v, err = %v", p, err)
	}
	// An empty id resets the choice, an unknown profile is refused.
	if err := s.SetRepositoryProfile(ctx, repo, def.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRepositoryProfile(ctx, repo, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRepositoryProfile(ctx, repo, "no-such-profile"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown profile: %v", err)
	}
	// A removed repository that is added again starts with the default profile.
	if err := s.SetRepositoryProfile(ctx, repo, def.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveRepository(ctx, repo); err != nil {
		t.Fatal(err)
	}
	again, err := s.CreateRepository(ctx, "org/app")
	if err != nil || again != repo {
		t.Fatalf("add again: %q, %v", again, err)
	}
	if r, _ := s.GetRepository(ctx, again); r.ProfileID != "" {
		t.Fatalf("profile of a re-added repository = %q", r.ProfileID)
	}
}
