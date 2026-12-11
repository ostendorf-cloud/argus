package store

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// The states of the webhook of a repository.
const (
	// WebhookPending: the hook is asked for or made, no signed delivery came yet.
	WebhookPending = "pending"
	// WebhookVerified: a signed delivery, for example the ping of GitHub, arrived.
	WebhookVerified = "verified"
	// WebhookFailed: GitHub refused to make the hook, see Webhook.ReasonCode.
	WebhookFailed = "failed"
)

// The reason codes of a failed webhook.
const (
	// WebhookReasonPermission: the token lacks the permission to manage webhooks.
	WebhookReasonPermission = "permission"
	// WebhookReasonError: any other failure, Reason has the text.
	WebhookReasonError = "error"
)

// webhookSecretAAD binds the sealed secret to its row and field.
func webhookSecretAAD(repositoryID string) string {
	return "argus/repository_webhook/sealed_secret/" + repositoryID
}

// Webhook is the webhook of one repository. It never holds the secret.
type Webhook struct {
	RepositoryID string
	// Key is the random part of the URL GitHub calls.
	Key string
	// GitHubHookID is nil until GitHub made the hook.
	GitHubHookID   *int64
	State          string
	ReasonCode     string
	Reason         string
	CreatedAt      time.Time
	VerifiedAt     *time.Time
	LastDeliveryAt *time.Time
	// IssuesEvent is true when the hook subscribes to issue events. Hooks made before the
	// intake do not.
	IssuesEvent bool
}

const webhookColumns = `repository_id, hook_key, github_hook_id, state, reason_code, reason, created_at, verified_at, last_delivery_at, issues_event`

func scanWebhook(row pgx.Row) (Webhook, error) {
	var w Webhook
	err := row.Scan(&w.RepositoryID, &w.Key, &w.GitHubHookID, &w.State, &w.ReasonCode, &w.Reason, &w.CreatedAt, &w.VerifiedAt, &w.LastDeliveryAt, &w.IssuesEvent)
	w.CreatedAt = w.CreatedAt.UTC()
	w.VerifiedAt, w.LastDeliveryAt = utcPtr(w.VerifiedAt), utcPtr(w.LastDeliveryAt)
	return w, err
}

// randomText returns n random bytes of crypto/rand in the given encoding.
func randomText(n int, enc func([]byte) string) string {
	b := make([]byte, n)
	// crypto/rand.Read never fails, it aborts the program instead.
	_, _ = rand.Read(b)
	return enc(b)
}

// CreateWebhook asks for the webhook of a repository: a new random key and a new secret of 32
// random bytes, sealed in the database. A hook that exists is replaced, and the caller removes
// the old one at GitHub. It returns the row and the secret in hex. The secret is shown here
// once and never again.
func (s *Store) CreateWebhook(ctx context.Context, repositoryID string) (Webhook, string, error) {
	if s.box == nil {
		return Webhook{}, "", ErrNoVault
	}
	secret := randomText(32, hex.EncodeToString)
	sealed, err := s.box.Seal(webhookSecretAAD(repositoryID), []byte(secret))
	if err != nil {
		return Webhook{}, "", fmt.Errorf("seal webhook secret: %w", err)
	}
	key := randomText(24, base64.RawURLEncoding.EncodeToString)
	w, err := scanWebhook(s.pool.QueryRow(ctx, `INSERT INTO repository_webhook (repository_id, workspace_id, hook_key, sealed_secret, state)
		SELECT id, workspace_id, $3, $4, 'pending' FROM repository
		WHERE id = $1 AND workspace_id = $2 AND removed_at IS NULL
		ON CONFLICT (repository_id) DO UPDATE SET hook_key = EXCLUDED.hook_key, sealed_secret = EXCLUDED.sealed_secret,
			github_hook_id = NULL, issues_event = false, state = 'pending', reason_code = '', reason = '', created_at = now(),
			verified_at = NULL, last_delivery_at = NULL
		RETURNING `+webhookColumns, repositoryID, s.workspaceID, key, sealed))
	if err != nil {
		return Webhook{}, "", fmt.Errorf("create webhook of %s: %w", repositoryID, notFound(err))
	}
	return w, secret, nil
}

// GetWebhook returns the webhook of a repository, or ErrNotFound.
func (s *Store) GetWebhook(ctx context.Context, repositoryID string) (Webhook, error) {
	w, err := scanWebhook(s.pool.QueryRow(ctx, `SELECT `+webhookColumns+` FROM repository_webhook
		WHERE repository_id = $1 AND workspace_id = $2`, repositoryID, s.workspaceID))
	if err != nil {
		return Webhook{}, fmt.Errorf("get webhook of %s: %w", repositoryID, notFound(err))
	}
	return w, nil
}

// ListWebhooks returns the webhooks of the workspace.
func (s *Store) ListWebhooks(ctx context.Context) ([]Webhook, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+webhookColumns+` FROM repository_webhook
		WHERE workspace_id = $1 ORDER BY repository_id`, s.workspaceID)
	out, err := collect(rows, err, scanWebhook)
	if err != nil {
		return nil, fmt.Errorf("list webhooks: %w", err)
	}
	return out, nil
}

func (s *Store) webhookUpdate(ctx context.Context, repositoryID, set string, args ...any) error {
	tag, err := s.pool.Exec(ctx, `UPDATE repository_webhook SET `+set+` WHERE repository_id = $1 AND workspace_id = $2`,
		append([]any{repositoryID, s.workspaceID}, args...)...)
	if err != nil {
		return fmt.Errorf("update webhook of %s: %w", repositoryID, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("update webhook of %s: %w", repositoryID, ErrNotFound)
	}
	return nil
}

// SetWebhookCreated stores the id GitHub gave the hook. The state stays pending until a signed
// delivery comes.
func (s *Store) SetWebhookCreated(ctx context.Context, repositoryID string, githubHookID int64) error {
	// A hook made now subscribes to every event of github.HookEvents, the issues included.
	return s.webhookUpdate(ctx, repositoryID, `github_hook_id = $3, reason_code = '', reason = '', issues_event = true,
		state =CASE WHEN state = 'verified' THEN 'verified' ELSE 'pending' END`, githubHookID)
}

// SetWebhookFailed records that GitHub refused the hook. code is one of the WebhookReason
// constants.
func (s *Store) SetWebhookFailed(ctx context.Context, repositoryID, code, reason string) error {
	return s.webhookUpdate(ctx, repositoryID, `state = 'failed', reason_code = $3, reason = $4`, code, reason)
}

// DeleteWebhook removes the row of the webhook. A repository without one gets ErrNotFound.
func (s *Store) DeleteWebhook(ctx context.Context, repositoryID string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM repository_webhook WHERE repository_id = $1 AND workspace_id = $2`,
		repositoryID, s.workspaceID)
	if err != nil {
		return fmt.Errorf("delete webhook of %s: %w", repositoryID, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("delete webhook of %s: %w", repositoryID, ErrNotFound)
	}
	return nil
}

// webhookDeliveryCap is the most delivery ids the store keeps for one workspace. The oldest
// ones go first. A variable so that a test can lower it.
var webhookDeliveryCap = 10000

// RecordWebhookDelivery remembers a delivery id of this workspace received at the given time.
// It returns false when the workspace knows the id, so the delivery is a repeat and does
// nothing. The workspace keeps at most webhookDeliveryCap ids, the oldest are dropped.
func (s *Store) RecordWebhookDelivery(ctx context.Context, deliveryID string, at time.Time) (bool, error) {
	tag, err := s.pool.Exec(ctx, `INSERT INTO webhook_delivery (delivery_id, workspace_id, received_at) VALUES ($1, $2, $3)
		ON CONFLICT (workspace_id, delivery_id) DO NOTHING`, deliveryID, s.workspaceID, at)
	if err != nil {
		return false, fmt.Errorf("record webhook delivery: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return false, nil
	}
	// A failed trim must not fail the delivery: the id is stored and a retry would count as a
	// repeat. The hourly purge by age removes what is left.
	_, _ = s.pool.Exec(ctx, `DELETE FROM webhook_delivery WHERE workspace_id = $1 AND delivery_id IN (
			SELECT delivery_id FROM webhook_delivery WHERE workspace_id = $1
			ORDER BY received_at DESC, delivery_id DESC OFFSET $2)`, s.workspaceID, webhookDeliveryCap)
	return true, nil
}

// TouchWebhook notes a signed delivery: the hook exists and works, so it is verified. A ping
// can arrive before the id of the hook is stored, so the id is not required here.
func (s *Store) TouchWebhook(ctx context.Context, repositoryID string, at time.Time) error {
	return s.webhookUpdate(ctx, repositoryID, `last_delivery_at = $3, verified_at = COALESCE(verified_at, $3),
		state = 'verified', reason_code = '', reason = ''`, at)
}

// WebhookRoute is what the receiver needs to check and route a delivery.
type WebhookRoute struct {
	WorkspaceID  string
	RepositoryID string
	// Repository is the "owner/repo" name.
	Repository string
	// Secret is the signing secret. It never leaves the receiver.
	Secret []byte
}

// WebhookByKey finds the hook a URL names. It sees all workspaces, as the key is the only thing a
// delivery carries. An unknown key, a removed repository and a secret no key opens give
// ErrNotFound or ErrOpen.
func (d *DB) WebhookByKey(ctx context.Context, key string) (WebhookRoute, error) {
	if d.box == nil {
		return WebhookRoute{}, ErrNoVault
	}
	var r WebhookRoute
	var sealed []byte
	err := d.pool.QueryRow(ctx, `SELECT h.workspace_id, h.repository_id, r.name, h.sealed_secret
		FROM repository_webhook h JOIN repository r ON r.id = h.repository_id AND r.workspace_id = h.workspace_id
		WHERE h.hook_key = $1 AND r.removed_at IS NULL`, key).Scan(&r.WorkspaceID, &r.RepositoryID, &r.Repository, &sealed)
	if err != nil {
		return WebhookRoute{}, fmt.Errorf("find webhook: %w", notFound(err))
	}
	if r.Secret, err = d.box.Open(webhookSecretAAD(r.RepositoryID), sealed); err != nil {
		return WebhookRoute{}, fmt.Errorf("open webhook secret: %w", err)
	}
	return r, nil
}

// PurgeWebhookDeliveries deletes the delivery ids received before the time and returns how many.
func (d *DB) PurgeWebhookDeliveries(ctx context.Context, before time.Time) (int64, error) {
	tag, err := d.pool.Exec(ctx, `DELETE FROM webhook_delivery WHERE received_at < $1`, before)
	if err != nil {
		return 0, fmt.Errorf("purge webhook deliveries: %w", err)
	}
	return tag.RowsAffected(), nil
}
