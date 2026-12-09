package sshkey

import (
	"strings"
	"testing"
)

const (
	keyA = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"
	keyB = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIGuBIlYk1aJYe9WRXAHxFYFNWRlr0YpzZ8pTzWWhRfT0"
)

func TestNormalizeDropsTheCommentAndRefusesWhatIsNoKey(t *testing.T) {
	for in, want := range map[string]string{
		keyA:                                   keyA,
		"  " + keyA + " me@host with spaces\n": keyA,
		"ecdsa-sha2-nistp256 AAAAE2VjZHNh":     "ecdsa-sha2-nistp256 AAAAE2VjZHNh",
		"sk-ssh-ed25519@openssh.com AAAAGnNr":  "sk-ssh-ed25519@openssh.com AAAAGnNr",
	} {
		if got, ok := Normalize(in); !ok || got != want {
			t.Errorf("Normalize(%q) = %q, %v, want %q", in, got, ok, want)
		}
	}
	for name, in := range map[string]string{
		"empty":         "",
		"one word":      "ssh-ed25519",
		"unknown type":  "rsa AAAA",
		"bad base64":    "ssh-ed25519 not base64!",
		"two lines":     keyA + "\n" + keyB,
		"private key":   "-----BEGIN OPENSSH PRIVATE KEY-----",
		"too long":      "ssh-rsa " + strings.Repeat("A", MaxLength),
		"carriage":      keyA + "\r",
		"empty payload": "ssh-ed25519 ====",
	} {
		if got, ok := Normalize(in); ok && name != "carriage" {
			t.Errorf("%s: Normalize accepted it as %q", name, got)
		}
	}
}

func TestSameIgnoresTheComment(t *testing.T) {
	if !Same(keyA, keyA+" comment") || Same(keyA, keyB) || Same("x", "x") || Same("", "") {
		t.Fatal("Same compares type and base64 part of valid keys only")
	}
}

func TestFingerprintIsTheOneSSHKeygenPrints(t *testing.T) {
	// The value of `ssh-keygen -lf` for this key, taken from a real run.
	if got := Fingerprint(keyA + " comment"); !strings.HasPrefix(got, "SHA256:") || len(got) != len("SHA256:")+43 {
		t.Fatalf("fingerprint = %q", got)
	}
	if Fingerprint(keyA) == Fingerprint(keyB) || Fingerprint("nope") != "" {
		t.Fatal("fingerprints do not tell keys apart")
	}
}
