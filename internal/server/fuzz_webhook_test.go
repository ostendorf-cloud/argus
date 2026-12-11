package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

func sign(secret, body []byte) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func TestValidSignatureNeedsASecret(t *testing.T) {
	body := []byte(`{"zen":"x"}`)
	if validSignature(nil, body, sign(nil, body)) || validSignature([]byte{}, body, sign([]byte{}, body)) {
		t.Fatal("a signature made with an empty secret is accepted")
	}
	if !validSignature([]byte("s"), body, sign([]byte("s"), body)) {
		t.Fatal("a correct signature is refused")
	}
}

// FuzzValidSignature checks that the signature check accepts exactly the one header the secret
// and the body give, and refuses every changed body, secret and header.
func FuzzValidSignature(f *testing.F) {
	f.Add([]byte("secret"), []byte(`{"zen":"x"}`), "sha256=")
	f.Add([]byte("s"), []byte(""), "SHA256=00")
	f.Add([]byte(""), []byte("x"), "sha256=b613679a0814d9ec772f95d778c35fc5ff1697c493715653c6c712144292c5ad")
	f.Add([]byte("k"), []byte("x"), "sha1=00")
	f.Fuzz(func(t *testing.T, secret, body []byte, header string) {
		got := validSignature(secret, body, header)
		want := sign(secret, body)
		if got {
			if len(secret) == 0 || !strings.EqualFold(header, want) || !strings.HasPrefix(header, "sha256=") {
				t.Fatalf("header %q accepted", header)
			}
		}
		if len(secret) == 0 {
			return
		}
		if !validSignature(secret, body, want) {
			t.Fatal("the correct signature is refused")
		}
		if validSignature(secret, append(append([]byte{}, body...), 0), want) {
			t.Fatal("a longer body keeps the signature")
		}
		if len(body) > 0 && validSignature(secret, body[1:], want) {
			t.Fatal("a shorter body keeps the signature")
		}
		for _, h := range []string{want + "0", " " + want, want + " ", want[:len(want)-1], strings.Replace(want, "sha256=", "SHA256=", 1), want[len("sha256="):], "sha1=" + want[len("sha256="):]} {
			if validSignature(secret, body, h) {
				t.Fatalf("changed header %q accepted", h)
			}
		}
		if validSignature(append(append([]byte{}, secret...), 'x'), body, want) {
			t.Fatal("another secret is accepted")
		}
	})
}

// FuzzParseHint reads event bodies. The hint is only a hint: a body that is not an object, a
// field of the wrong type and a deep nesting end as an unknown event, and never panic.
func FuzzParseHint(f *testing.F) {
	f.Add("push", []byte(`{"after":"abc","ref":"refs/heads/feat/x"}`))
	f.Add("check_run", []byte(`{"check_run":{"head_sha":"a","head_branch":"b","pull_requests":[{"number":3}],"check_suite":{"head_sha":"c"}}}`))
	f.Add("status", []byte(`{"sha":"a","branches":[{"name":"b"}]}`))
	f.Add("pull_request", []byte(`{"number":1,"pull_request":{"number":2,"head":{"sha":"s","ref":"r"}}}`))
	f.Add("pull_request", []byte(`{"number":"1"}`))
	f.Add("ping", []byte(`{}`))
	f.Add("push", []byte(strings.Repeat("[", 5000)))
	f.Fuzz(func(t *testing.T, event string, body []byte) {
		h, known := parseHint(event, body)
		if !known && (len(h.shas) > 0 || len(h.prs) > 0 || len(h.branches) > 0) {
			t.Fatal("hint of an unknown event")
		}
		switch event {
		case "check_run", "check_suite", "status", "pull_request", "push":
		default:
			if known {
				t.Fatalf("event %q is known", event)
			}
		}
	})
}
