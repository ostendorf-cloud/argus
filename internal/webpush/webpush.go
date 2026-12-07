// Package webpush sends web push messages (RFC 8030) with VAPID (RFC 8292) and the
// aes128gcm payload encryption (RFC 8291). It uses only the standard library.
package webpush

import (
	"context"
	"errors"
	"net/http"
	"time"
)

// Keys is the VAPID key pair of the server, an ECDSA P-256 key.
type Keys struct {
	// Private is the raw 32 byte scalar.
	Private []byte
	// Public is the uncompressed point, 65 bytes.
	Public []byte
}

// PublicKeyBase64 is the public key as the browser's PushManager.subscribe takes it:
// base64url without padding.
func (k Keys) PublicKeyBase64() string { return "" }

// Subscription is one browser subscription. P256dh and Auth are base64url as the browser gives them.
type Subscription struct {
	Endpoint string
	P256dh   string
	Auth     string
}

// ErrGone means the push service no longer knows the subscription (404 or 410).
// The caller deletes it.
var ErrGone = errors.New("push subscription is gone")

// GenerateKeys creates a new VAPID key pair.
func GenerateKeys() (Keys, error) { return Keys{}, errors.New("webpush: not implemented") }

// Send encrypts payload for the subscription and posts it to the push service.
// subject is the VAPID contact, a mailto: or https: URL. hc nil means http.DefaultClient.
func Send(ctx context.Context, hc *http.Client, sub Subscription, keys Keys, subject string, payload []byte, ttl time.Duration) error {
	return errors.New("webpush: not implemented")
}
