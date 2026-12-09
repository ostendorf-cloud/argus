// Package sshkey handles OpenSSH public key lines: the form Argus stores, compares and shows.
// Two lines name the same key when type and base64 part match. The comment is never part of
// the key, so it is never stored and never sent anywhere.
package sshkey

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"slices"
	"strings"
)

// MaxLength is the longest key line Argus takes. An ed25519 key has about 100 characters, a
// 4096 bit RSA key about 750.
const MaxLength = 1024

// types are the prefixes of the key types in the one line public key form.
var types = []string{"ssh-", "ecdsa-sha2-", "sk-ssh-", "sk-ecdsa-"}

// Normalize returns the key of a public key line without its comment: "<type> <base64>". It
// reports false for anything that is not exactly one public key line.
func Normalize(line string) (string, bool) {
	text := strings.TrimSpace(line)
	fields := strings.Fields(text)
	if text == "" || len(text) > MaxLength || strings.ContainsAny(text, "\r\n") || len(fields) < 2 {
		return "", false
	}
	if !slices.ContainsFunc(types, func(p string) bool { return strings.HasPrefix(fields[0], p) }) {
		return "", false
	}
	blob, err := base64.StdEncoding.DecodeString(fields[1])
	if err != nil || !blobType(blob, fields[0]) {
		return "", false
	}
	return fields[0] + " " + fields[1], true
}

// blobType reports whether the first string of the key blob, a 4 byte big endian length and
// that many bytes, is the declared type. A line whose type and blob disagree is no key.
func blobType(blob []byte, declared string) bool {
	if len(blob) < 4 {
		return false
	}
	n := binary.BigEndian.Uint32(blob)
	if uint64(n) != uint64(len(declared)) || uint64(len(blob)) < 4+uint64(n) {
		return false
	}
	return string(blob[4:4+n]) == declared
}

// Same reports whether two lines name the same key.
func Same(a, b string) bool {
	na, ok := Normalize(a)
	if !ok {
		return false
	}
	nb, ok := Normalize(b)
	return ok && na == nb
}

// Fingerprint is the SHA256 fingerprint in the form ssh-keygen prints, or "" for a bad line.
func Fingerprint(line string) string {
	n, ok := Normalize(line)
	if !ok {
		return ""
	}
	blob, err := base64.StdEncoding.DecodeString(strings.Fields(n)[1])
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(blob)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}
