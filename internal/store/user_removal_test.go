package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestRemovingAUserDeletesTheTokenAndTheSessionsAndKeepsTheProfile(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	now := time.Now()
	u := login(t, d, UserOIDC, "i", "gone")
	other := login(t, d, UserOIDC, "i", "stays")
	s := d.Workspace(u.WorkspaceID)
	if err := s.SetProfile(ctx, "Ada", "ada@example.com"); err != nil {
		t.Fatal(err)
	}
	for _, x := range []User{u, other} {
		if err := d.Workspace(x.WorkspaceID).SaveToken(ctx, "ghp_fake_"+x.ID, rec()); err != nil {
			t.Fatal(err)
		}
		if err := d.CreateSession(ctx, x.ID, []byte("hash-"+x.ID), now.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}

	if err := d.RemoveUser(ctx, u.ID, now); err != nil {
		t.Fatal(err)
	}
	var tokens, sessions int
	if err := d.pool.QueryRow(ctx, `SELECT count(*) FROM user_token WHERE user_id = $1`, u.ID).Scan(&tokens); err != nil || tokens != 0 {
		t.Fatalf("sealed token rows of the removed user = %d, %v", tokens, err)
	}
	if err := d.pool.QueryRow(ctx, `SELECT count(*) FROM login_session WHERE user_id = $1`, u.ID).Scan(&sessions); err != nil || sessions != 0 {
		t.Fatalf("sessions of the removed user = %d, %v", sessions, err)
	}
	if _, err := s.Token(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Token of the removed user: %v", err)
	}
	if p, err := s.Profile(ctx); err != nil || p.GitName != "Ada" {
		t.Fatalf("the profile is kept: %+v, %v", p, err)
	}
	if w, err := d.GetWorkspace(ctx, u.WorkspaceID); err != nil || w.State != WorkspaceSuspended {
		t.Fatalf("workspace = %+v, %v", w, err)
	}
	// Another user keeps the token and the session.
	if got, err := d.Workspace(other.WorkspaceID).Token(ctx); err != nil || got != "ghp_fake_"+other.ID {
		t.Fatalf("token of the other user = %q, %v", got, err)
	}
	if _, err := d.SessionUser(ctx, []byte("hash-"+other.ID), now); err != nil {
		t.Fatalf("session of the other user: %v", err)
	}
}

func TestARejectionCountsOnlyForTheVersionOfTheToken(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	u := login(t, d, UserOIDC, "i", "a")
	s := d.Workspace(u.WorkspaceID)
	if err := s.SaveToken(ctx, "ghp_fake_one", rec()); err != nil {
		t.Fatal(err)
	}
	v1, err := s.TokenVersion(ctx)
	if err != nil || v1 == "" {
		t.Fatalf("version = %q, %v", v1, err)
	}
	if again, _ := s.TokenVersion(ctx); again != v1 {
		t.Fatal("the version changes without a new token")
	}
	if err := s.SaveToken(ctx, "ghp_fake_two", rec()); err != nil {
		t.Fatal(err)
	}
	v2, _ := s.TokenVersion(ctx)
	if v2 == v1 {
		t.Fatal("a new token kept the version")
	}

	// The rejection of the old token changes nothing.
	if changed, err := d.MarkTokenRejected(ctx, u.WorkspaceID, v1, "old"); err != nil || changed {
		t.Fatalf("stale rejection: %v, %v", changed, err)
	}
	if w, _ := d.GetWorkspace(ctx, u.WorkspaceID); w.State != WorkspaceActive {
		t.Fatalf("state = %s", w.State)
	}
	// The one of the stored token does, once.
	if changed, err := d.MarkTokenRejected(ctx, u.WorkspaceID, v2, "now"); err != nil || !changed {
		t.Fatalf("current rejection: %v, %v", changed, err)
	}
	if changed, _ := d.MarkTokenRejected(ctx, u.WorkspaceID, v2, "again"); changed {
		t.Fatal("a workspace that is not active was changed")
	}
	// A deleted and stored token is a new version, even for the same text.
	if err := d.SetWorkspaceState(ctx, u.WorkspaceID, WorkspaceActive, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteToken(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveToken(ctx, "ghp_fake_two", rec()); err != nil {
		t.Fatal(err)
	}
	if changed, _ := d.MarkTokenRejected(ctx, u.WorkspaceID, v2, "stale"); changed {
		t.Fatal("a rejection of a removed token counted")
	}
	// A workspace without a token and a known version changes nothing.
	if err := s.DeleteToken(ctx); err != nil {
		t.Fatal(err)
	}
	if changed, _ := d.MarkTokenRejected(ctx, u.WorkspaceID, v2, "none"); changed {
		t.Fatal("a rejection without a stored token counted")
	}
	// Without a version the state alone decides.
	if changed, err := d.MarkTokenRejected(ctx, u.WorkspaceID, "", "no version"); err != nil || !changed {
		t.Fatalf("rejection without a version: %v, %v", changed, err)
	}
}
