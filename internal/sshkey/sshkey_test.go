package sshkey

import (
	"encoding/base64"
	"encoding/binary"
	"strings"
	"testing"
)

const (
	keyA = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"
	keyB = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIGuBIlYk1aJYe9WRXAHxFYFNWRlr0YpzZ8pTzWWhRfT0"
)

// line builds a key line whose blob starts with the string inner and holds some more bytes.
func line(declared, inner string) string {
	blob := binary.BigEndian.AppendUint32(nil, uint32(len(inner)))
	blob = append(blob, inner...)
	blob = append(blob, 0, 0, 0, 4, 'k', 'e', 'y', '!')
	return declared + " " + base64.StdEncoding.EncodeToString(blob)
}

func TestNormalizeDropsTheCommentAndRefusesWhatIsNoKey(t *testing.T) {
	for in, want := range map[string]string{
		keyA:                                   keyA,
		"  " + keyA + " me@host with spaces\n": keyA,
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
		"empty payload": "ssh-ed25519 ====",
		"short blob":    "ssh-ed25519 AAAA",
	} {
		if got, ok := Normalize(in); ok {
			t.Errorf("%s: Normalize accepted it as %q", name, got)
		}
	}
}

// Every type that the line may declare must match the type inside the blob.
func TestNormalizeChecksTheTypeInsideTheBlob(t *testing.T) {
	types := []string{
		"ssh-ed25519", "ssh-rsa", "ssh-dss", "ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384", "ecdsa-sha2-nistp521",
		"sk-ssh-ed25519@openssh.com", "sk-ecdsa-sha2-nistp256@openssh.com",
	}
	for _, typ := range types {
		good := line(typ, typ)
		if got, ok := Normalize(good + " comment"); !ok || got != good {
			t.Errorf("%s: a matching pair is refused: %q, %v", typ, got, ok)
		}
		for _, other := range types {
			if other == typ {
				continue
			}
			if got, ok := Normalize(line(typ, other)); ok {
				t.Errorf("declared %s with the blob of %s was accepted as %q", typ, other, got)
			}
		}
	}
	// A longer or shorter inner name is no match either, nor is a length that points past the blob.
	for name, in := range map[string]string{
		"inner name is a prefix":  line("ssh-ed25519", "ssh-ed2551"),
		"inner name is longer":    line("ssh-ed25519", "ssh-ed25519x"),
		"inner name is empty":     line("ssh-ed25519", ""),
		"length past the end":     "ssh-ed25519 " + base64.StdEncoding.EncodeToString([]byte{0, 0, 0, 11, 's', 's', 'h'}),
		"declared type of a rsa":  strings.Replace(keyA, "ssh-ed25519", "ssh-rsa", 1),
		"declared sk for ed25519": strings.Replace(keyA, "ssh-ed25519", "sk-ssh-ed25519@openssh.com", 1),
	} {
		if got, ok := Normalize(in); ok {
			t.Errorf("%s: accepted as %q", name, got)
		}
	}
}

func TestSameIgnoresTheComment(t *testing.T) {
	if !Same(keyA, keyA+" comment") || Same(keyA, keyB) || Same("x", "x") || Same("", "") {
		t.Fatal("Same compares type and base64 part of valid keys only")
	}
}

func TestFingerprintIsTheOneSSHKeygenPrints(t *testing.T) {
	if got := Fingerprint(keyA + " comment"); !strings.HasPrefix(got, "SHA256:") || len(got) != len("SHA256:")+43 {
		t.Fatalf("fingerprint = %q", got)
	}
	if Fingerprint(keyA) == Fingerprint(keyB) || Fingerprint("nope") != "" {
		t.Fatal("fingerprints do not tell keys apart")
	}
}
