package api

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"
)

// Headers of a signed runner request.
const (
	HeaderDevice    = "X-Argus-Device"
	HeaderTime      = "X-Argus-Time"
	HeaderSignature = "X-Argus-Signature"
)

// MaxClockSkew is how far the time of a signed request may differ from the server clock.
const MaxClockSkew = 5 * time.Minute

// signingString is what the device key signs: method, path, unix time and body hash.
func signingString(method, path, unixTime string, body []byte) []byte {
	sum := sha256.Sum256(body)
	return []byte(method + "\n" + path + "\n" + unixTime + "\n" + hex.EncodeToString(sum[:]))
}

// Sign adds the device headers to r. body is the exact request body.
func Sign(r *http.Request, deviceID string, key ed25519.PrivateKey, body []byte, now time.Time) {
	ts := strconv.FormatInt(now.Unix(), 10)
	sig := ed25519.Sign(key, signingString(r.Method, r.URL.Path, ts, body))
	r.Header.Set(HeaderDevice, deviceID)
	r.Header.Set(HeaderTime, ts)
	r.Header.Set(HeaderSignature, base64.StdEncoding.EncodeToString(sig))
}

// DeviceID returns the device a request claims to come from. Verify proves the claim.
func DeviceID(r *http.Request) string { return r.Header.Get(HeaderDevice) }

// Verify checks the signature of r against the public key of the claimed device.
func Verify(r *http.Request, key ed25519.PublicKey, body []byte, now time.Time) error {
	if len(key) != ed25519.PublicKeySize {
		return errors.New("device key has the wrong size")
	}
	ts := r.Header.Get(HeaderTime)
	sec, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return errors.New("signature time is missing or malformed")
	}
	if d := now.Sub(time.Unix(sec, 0)); d > MaxClockSkew || d < -MaxClockSkew {
		return fmt.Errorf("signature time is %s away from the server clock", d.Round(time.Second))
	}
	// Strict: one signature has exactly one text form, so a replay guard can key on the text.
	sig, err := base64.StdEncoding.Strict().DecodeString(r.Header.Get(HeaderSignature))
	if err != nil {
		return errors.New("signature is not base64")
	}
	if !ed25519.Verify(key, signingString(r.Method, r.URL.Path, ts, body), sig) {
		return errors.New("signature does not match")
	}
	return nil
}
