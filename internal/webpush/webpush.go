// Package webpush sends web push messages (RFC 8030) with VAPID (RFC 8292) and the
// aes128gcm payload encryption (RFC 8291). It uses only the standard library.
package webpush

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/asn1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const (
	// recordSize is the "rs" field of the aes128gcm header. Send writes a single record.
	recordSize = 4096
	// headerSize is salt (16) + rs (4) + idlen (1) + the ephemeral public key (65).
	headerSize = 16 + 4 + 1 + 65
	// maxPayload is the largest payload Send accepts. Push services take a body of at most
	// 4096 bytes: header, payload, one padding delimiter byte and the 16 byte GCM tag.
	maxPayload = recordSize - headerSize - 1 - 16
	// vapidLifetime is how long a VAPID token is valid. RFC 8292 allows at most 24 hours.
	vapidLifetime = 12 * time.Hour
	// errorBodyBytes is how much of an error response ends up in the error text.
	errorBodyBytes = 200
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
func (k Keys) PublicKeyBase64() string { return base64.RawURLEncoding.EncodeToString(k.Public) }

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
func GenerateKeys() (Keys, error) {
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return Keys{}, fmt.Errorf("webpush: generate keys: %w", err)
	}
	return Keys{Private: key.Bytes(), Public: key.PublicKey().Bytes()}, nil
}

// Send encrypts payload for the subscription and posts it to the push service.
// subject is the VAPID contact, a mailto: or https: URL. hc nil means http.DefaultClient.
func Send(ctx context.Context, hc *http.Client, sub Subscription, keys Keys, subject string, payload []byte, ttl time.Duration) error {
	if hc == nil {
		hc = http.DefaultClient
	}
	endpoint, err := parseEndpoint(sub.Endpoint)
	if err != nil {
		return err
	}
	uaPublic, err := decodeBase64URL(sub.P256dh)
	if err != nil {
		return fmt.Errorf("webpush: p256dh: %w", err)
	}
	authSecret, err := decodeBase64URL(sub.Auth)
	if err != nil {
		return fmt.Errorf("webpush: auth: %w", err)
	}

	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return fmt.Errorf("webpush: salt: %w", err)
	}
	ephemeral, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return fmt.Errorf("webpush: ephemeral key: %w", err)
	}
	body, err := encrypt(salt, ephemeral, uaPublic, authSecret, payload)
	if err != nil {
		return err
	}
	token, err := vapidToken(keys, endpoint.Scheme+"://"+endpoint.Host, subject, time.Now().Add(vapidLifetime))
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return errors.New("webpush: build the request failed")
	}
	req.Header.Set("Authorization", "vapid t="+token+", k="+keys.PublicKeyBase64())
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("TTL", strconv.FormatInt(max(int64(ttl/time.Second), 0), 10))

	resp, err := hc.Do(req)
	if err != nil {
		// The endpoint is a capability URL. Keep it out of the error text.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("webpush: post: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	switch resp.StatusCode {
	case http.StatusOK, http.StatusCreated, http.StatusAccepted, http.StatusNoContent:
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil
	case http.StatusNotFound, http.StatusGone:
		return ErrGone
	}
	text, _ := io.ReadAll(io.LimitReader(resp.Body, errorBodyBytes))
	return fmt.Errorf("webpush: push service answered %d: %s", resp.StatusCode, bytes.TrimSpace(text))
}

// parseEndpoint accepts an https URL. Plain http passes only for 127.0.0.1 and localhost,
// which tests use.
func parseEndpoint(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil, errors.New("webpush: the endpoint is not a URL")
	}
	local := u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost"
	if u.Scheme != "https" && (u.Scheme != "http" || !local) {
		return nil, errors.New("webpush: the endpoint is not https")
	}
	return u, nil
}

// decodeBase64URL decodes base64url with or without padding.
func decodeBase64URL(s string) ([]byte, error) {
	for len(s) > 0 && s[len(s)-1] == '=' {
		s = s[:len(s)-1]
	}
	return base64.RawURLEncoding.DecodeString(s)
}

// encrypt builds the aes128gcm body of RFC 8291: the header with salt, record size and the
// ephemeral public key, then one encrypted record. uaPublic is the p256dh key of the
// browser, authSecret its auth value. Salt and ephemeral key are parameters so a test can
// check the result against the vector of the RFC.
func encrypt(salt []byte, ephemeral *ecdh.PrivateKey, uaPublic, authSecret, plaintext []byte) ([]byte, error) {
	if len(salt) != 16 {
		return nil, errors.New("webpush: the salt must have 16 bytes")
	}
	if len(authSecret) != 16 {
		return nil, errors.New("webpush: the auth secret must have 16 bytes")
	}
	if len(plaintext) > maxPayload {
		return nil, fmt.Errorf("webpush: the payload has %d bytes, at most %d fit", len(plaintext), maxPayload)
	}
	peer, err := ecdh.P256().NewPublicKey(uaPublic)
	if err != nil {
		return nil, fmt.Errorf("webpush: p256dh is not a P-256 point: %w", err)
	}
	secret, err := ephemeral.ECDH(peer)
	if err != nil {
		return nil, fmt.Errorf("webpush: ecdh: %w", err)
	}
	asPublic := ephemeral.PublicKey().Bytes()

	// RFC 8291 section 3.4: mix the auth secret and both public keys into the key material.
	keyInfo := "WebPush: info\x00" + string(uaPublic) + string(asPublic)
	ikm, err := hkdf.Key(sha256.New, secret, authSecret, keyInfo, 32)
	if err != nil {
		return nil, fmt.Errorf("webpush: derive the key material: %w", err)
	}
	// RFC 8188 section 2.2 and 2.3: content encryption key and nonce of the first record.
	prk, err := hkdf.Extract(sha256.New, ikm, salt)
	if err != nil {
		return nil, fmt.Errorf("webpush: derive the key: %w", err)
	}
	cek, err := hkdf.Expand(sha256.New, prk, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, fmt.Errorf("webpush: derive the key: %w", err)
	}
	nonce, err := hkdf.Expand(sha256.New, prk, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, fmt.Errorf("webpush: derive the nonce: %w", err)
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, fmt.Errorf("webpush: cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("webpush: cipher: %w", err)
	}

	out := make([]byte, 0, headerSize+len(plaintext)+1+gcm.Overhead())
	out = append(out, salt...)
	out = binary.BigEndian.AppendUint32(out, recordSize)
	out = append(out, byte(len(asPublic)))
	out = append(out, asPublic...)
	// 0x02 is the padding delimiter of the last record.
	record := make([]byte, 0, len(plaintext)+1)
	record = append(record, plaintext...)
	record = append(record, 0x02)
	return gcm.Seal(out, nonce, record, nil), nil
}

// vapidToken builds the ES256 JWT of RFC 8292. audience is the origin of the push service.
func vapidToken(keys Keys, audience, subject string, expires time.Time) (string, error) {
	key, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), keys.Private)
	if err != nil {
		return "", errors.New("webpush: the private key is not a P-256 scalar")
	}
	claims, err := json.Marshal(struct {
		Aud string `json:"aud"`
		Exp int64  `json:"exp"`
		Sub string `json:"sub"`
	}{audience, expires.Unix(), subject})
	if err != nil {
		return "", fmt.Errorf("webpush: vapid claims: %w", err)
	}
	enc := base64.RawURLEncoding
	input := enc.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`)) + "." + enc.EncodeToString(claims)
	digest := sha256.Sum256([]byte(input))
	der, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	if err != nil {
		return "", fmt.Errorf("webpush: sign the vapid token: %w", err)
	}
	// A JWT carries the signature as r||s with 32 bytes each, not as ASN.1.
	var sig struct{ R, S *big.Int }
	if _, err := asn1.Unmarshal(der, &sig); err != nil {
		return "", fmt.Errorf("webpush: sign the vapid token: %w", err)
	}
	raw := make([]byte, 64)
	sig.R.FillBytes(raw[:32])
	sig.S.FillBytes(raw[32:])
	return input + "." + enc.EncodeToString(raw), nil
}
