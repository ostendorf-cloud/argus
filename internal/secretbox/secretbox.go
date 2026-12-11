// Package secretbox seals small secrets for storage in the database. It uses AES-256-GCM from
// the standard library.
//
// A sealed value is: version byte 0x01, key id (4 bytes), nonce (12 bytes), ciphertext with
// its GCM tag. The key id is the first four bytes of the SHA-256 of the key. It only tells
// which key to try, it is no secret. The additional data binds a value to its place, for
// example a table, a field and a row id, so a value copied to another row does not open.
//
// Rotation: the new key becomes the current one and the previous one is kept as an old key.
// Values sealed under an old key still open, and NeedsRotation reports them, so a caller can
// seal them again under the current key.
package secretbox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

const (
	version   = 0x01
	keySize   = 32
	keyIDSize = 4
	nonceSize = 12
	// headerSize is everything in front of the ciphertext.
	headerSize = 1 + keyIDSize + nonceSize
)

// Overhead is the number of bytes a sealed value is longer than the plain value.
const Overhead = headerSize + 16

// ErrOpen means a sealed value could not be opened: no key fits, the additional data differs,
// or the value was changed. The text never says which, and never holds key material.
var ErrOpen = errors.New("secretbox: the value does not open")

type key struct {
	id   [keyIDSize]byte
	aead cipher.AEAD
}

// Box seals with the current key and opens with the current key and the old ones.
type Box struct {
	current key
	old     []key
}

// New makes a Box. Every key is 32 bytes. Old keys are only used to open.
func New(current []byte, old ...[]byte) (*Box, error) {
	cur, err := newKey(current)
	if err != nil {
		return nil, fmt.Errorf("current key: %w", err)
	}
	b := &Box{current: cur}
	for i, o := range old {
		k, err := newKey(o)
		if err != nil {
			return nil, fmt.Errorf("old key %d: %w", i+1, err)
		}
		if k.id == cur.id {
			return nil, errors.New("an old key equals the current key")
		}
		b.old = append(b.old, k)
	}
	return b, nil
}

func newKey(raw []byte) (key, error) {
	if len(raw) != keySize {
		return key{}, fmt.Errorf("the key has %d bytes, want %d", len(raw), keySize)
	}
	block, err := aes.NewCipher(raw)
	if err != nil {
		return key{}, errors.New("the key is not usable")
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return key{}, errors.New("the key is not usable")
	}
	sum := sha256.Sum256(raw)
	k := key{aead: aead}
	copy(k.id[:], sum[:keyIDSize])
	return k, nil
}

// ParseKey decodes a key from its text form: 32 bytes as standard or URL safe base64, with or
// without padding. The error never echoes the text.
func ParseKey(text string) ([]byte, error) {
	text = strings.TrimSpace(text)
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if raw, err := enc.DecodeString(text); err == nil && len(raw) == keySize {
			return raw, nil
		}
	}
	return nil, errors.New("the key is not 32 bytes in base64")
}

// NewKeyText returns a new random key in the text form ParseKey reads.
func NewKeyText() (string, error) {
	raw := make([]byte, keySize)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(raw), nil
}

// Seal encrypts plain under the current key. aad must be the same at Open.
func (b *Box) Seal(aad string, plain []byte) ([]byte, error) {
	nonce := make([]byte, nonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return nil, errors.New("secretbox: no random nonce")
	}
	out := make([]byte, 0, headerSize+len(plain)+b.current.aead.Overhead())
	out = append(out, version)
	out = append(out, b.current.id[:]...)
	out = append(out, nonce...)
	return b.current.aead.Seal(out, nonce, plain, []byte(aad)), nil
}

// Open decrypts a sealed value. Any failure is ErrOpen.
func (b *Box) Open(aad string, sealed []byte) ([]byte, error) {
	if len(sealed) < headerSize+16 || sealed[0] != version {
		return nil, ErrOpen
	}
	var id [keyIDSize]byte
	copy(id[:], sealed[1:1+keyIDSize])
	nonce := sealed[1+keyIDSize : headerSize]
	for _, k := range append([]key{b.current}, b.old...) {
		if k.id != id {
			continue
		}
		plain, err := k.aead.Open(nil, nonce, sealed[headerSize:], []byte(aad))
		if err != nil {
			return nil, ErrOpen
		}
		return plain, nil
	}
	return nil, ErrOpen
}

// NeedsRotation reports whether the value is sealed under a key other than the current one.
func (b *Box) NeedsRotation(sealed []byte) bool {
	if len(sealed) < headerSize {
		return false
	}
	var id [keyIDSize]byte
	copy(id[:], sealed[1:1+keyIDSize])
	return id != b.current.id
}
