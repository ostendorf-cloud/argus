package store

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"
)

func TestWebhookLifecycle(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	s := d.Workspace(DefaultWorkspaceID)
	repo, err := s.CreateRepository(ctx, "org/hooked")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetWebhook(ctx, repo); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a repository without a hook: %v", err)
	}
	hook, secret, err := s.CreateWebhook(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(secret) != 64 || hook.State != WebhookPending || hook.GitHubHookID != nil || len(hook.Key) < 30 {
		t.Fatalf("new hook = %+v, secret length %d", hook, len(secret))
	}

	// The secret is sealed: the row holds no plain text, and the route opens it.
	var sealed []byte
	if err := d.pool.QueryRow(ctx, `SELECT sealed_secret FROM repository_webhook WHERE repository_id = $1`, repo).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte(secret)) {
		t.Fatal("the secret is stored in plain text")
	}
	route, err := d.WebhookByKey(ctx, hook.Key)
	if err != nil || string(route.Secret) != secret || route.RepositoryID != repo || route.WorkspaceID != DefaultWorkspaceID || route.Repository != "org/hooked" {
		t.Fatalf("route = %+v, err = %v", route, err)
	}
	if _, err := d.WebhookByKey(ctx, "unknown"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown key: %v", err)
	}

	// The secret is bound to its row: the same bytes in another row do not open.
	other, err := s.CreateRepository(ctx, "org/other")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.CreateWebhook(ctx, other); err != nil {
		t.Fatal(err)
	}
	if _, err := d.pool.Exec(ctx, `UPDATE repository_webhook SET sealed_secret = $1 WHERE repository_id = $2`, sealed, other); err != nil {
		t.Fatal(err)
	}
	otherHook, err := s.GetWebhook(ctx, other)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.WebhookByKey(ctx, otherHook.Key); !errors.Is(err, ErrOpen) {
		t.Fatalf("a secret moved to another row: %v", err)
	}

	// A ping can come before the id is stored. The id then does not reset the state.
	if err := s.TouchWebhook(ctx, repo, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.SetWebhookCreated(ctx, repo, 77); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetWebhook(ctx, repo)
	if err != nil || got.State != WebhookVerified || got.GitHubHookID == nil || *got.GitHubHookID != 77 || got.LastDeliveryAt == nil || got.VerifiedAt == nil {
		t.Fatalf("hook after the ping = %+v, err = %v", got, err)
	}

	// A new hook replaces the old one: new key, new secret, state pending.
	again, secret2, err := s.CreateWebhook(ctx, repo)
	if err != nil || again.Key == hook.Key || secret2 == secret || again.State != WebhookPending || again.GitHubHookID != nil {
		t.Fatalf("re-created hook = %+v, err = %v", again, err)
	}
	if _, err := d.WebhookByKey(ctx, hook.Key); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the old key still works: %v", err)
	}

	if err := s.SetWebhookFailed(ctx, repo, WebhookReasonPermission, "no"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetWebhook(ctx, repo); got.State != WebhookFailed || got.ReasonCode != WebhookReasonPermission || got.Reason != "no" {
		t.Fatalf("failed hook = %+v", got)
	}

	// Removing the repository removes the hook, and its key stops working.
	if err := s.RemoveRepository(ctx, repo); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetWebhook(ctx, repo); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the hook of a removed repository: %v", err)
	}
	if err := s.DeleteWebhook(ctx, repo); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete of a missing hook: %v", err)
	}
	if _, _, err := s.CreateWebhook(ctx, repo); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a hook for a removed repository: %v", err)
	}
}

func TestWebhookDeliveriesAreRememberedAndPurged(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	s := d.Workspace(DefaultWorkspaceID)
	fresh, err := s.RecordWebhookDelivery(ctx, "guid-1", time.Now())
	if err != nil || !fresh {
		t.Fatalf("first delivery: %v, %v", fresh, err)
	}
	if fresh, err = s.RecordWebhookDelivery(ctx, "guid-1", time.Now()); err != nil || fresh {
		t.Fatalf("a redelivery counts as fresh: %v, %v", fresh, err)
	}
	if n, err := d.PurgeWebhookDeliveries(ctx, time.Now().Add(-time.Hour)); err != nil || n != 0 {
		t.Fatalf("purge of nothing old: %d, %v", n, err)
	}
	if n, err := d.PurgeWebhookDeliveries(ctx, time.Now().Add(time.Hour)); err != nil || n != 1 {
		t.Fatalf("purge: %d, %v", n, err)
	}
	if fresh, err = s.RecordWebhookDelivery(ctx, "guid-1", time.Now()); err != nil || !fresh {
		t.Fatalf("a purged id is new again: %v, %v", fresh, err)
	}
}
