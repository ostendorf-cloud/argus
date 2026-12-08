package secretbox

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func keyOf(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }

func mustBox(t *testing.T, cur []byte, old ...[]byte) *Box {
	t.Helper()
	b, err := New(cur, old...)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRoundTrip(t *testing.T) {
	b := mustBox(t, keyOf(1))
	sealed, err := b.Seal("row-1/token", []byte("fake-value"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte("fake-value")) {
		t.Fatal("the sealed value holds the plain text")
	}
	got, err := b.Open("row-1/token", sealed)
	if err != nil || string(got) != "fake-value" {
		t.Fatalf("Open = %q, %v", got, err)
	}
	// A second seal differs: the nonce is random.
	again, _ := b.Seal("row-1/token", []byte("fake-value"))
	if bytes.Equal(sealed, again) {
		t.Fatal("two seals of one value are equal")
	}
}

func TestWrongKeyAndWrongAAD(t *testing.T) {
	sealed, _ := mustBox(t, keyOf(1)).Seal("a", []byte("x"))
	if _, err := mustBox(t, keyOf(2)).Open("a", sealed); !errors.Is(err, ErrOpen) {
		t.Fatalf("wrong key: %v", err)
	}
	if _, err := mustBox(t, keyOf(1)).Open("b", sealed); !errors.Is(err, ErrOpen) {
		t.Fatalf("wrong aad: %v", err)
	}
}

func TestTamper(t *testing.T) {
	b := mustBox(t, keyOf(1))
	sealed, _ := b.Seal("a", []byte("some longer plain text"))
	for i := range sealed {
		changed := bytes.Clone(sealed)
		changed[i] ^= 0x01
		if _, err := b.Open("a", changed); !errors.Is(err, ErrOpen) {
			t.Fatalf("a change of byte %d opened: %v", i, err)
		}
	}
	for _, short := range [][]byte{nil, {version}, sealed[:headerSize], sealed[:len(sealed)-1]} {
		if _, err := b.Open("a", short); !errors.Is(err, ErrOpen) {
			t.Fatalf("a short value opened: %v", err)
		}
	}
}

func TestRotation(t *testing.T) {
	old := mustBox(t, keyOf(1))
	sealed, _ := old.Seal("a", []byte("x"))
	rotated := mustBox(t, keyOf(2), keyOf(1))
	if !rotated.NeedsRotation(sealed) {
		t.Fatal("a value under the old key does not need rotation")
	}
	got, err := rotated.Open("a", sealed)
	if err != nil || string(got) != "x" {
		t.Fatalf("Open under the old key = %q, %v", got, err)
	}
	fresh, _ := rotated.Seal("a", got)
	if rotated.NeedsRotation(fresh) {
		t.Fatal("a value under the current key needs rotation")
	}
	// Without the old key the old value is lost, the new one still opens.
	dropped := mustBox(t, keyOf(2))
	if _, err := dropped.Open("a", sealed); !errors.Is(err, ErrOpen) {
		t.Fatalf("old value without the old key: %v", err)
	}
	if _, err := dropped.Open("a", fresh); err != nil {
		t.Fatal(err)
	}
}

func TestNewChecksKeys(t *testing.T) {
	if _, err := New(keyOf(1)[:31]); err == nil {
		t.Fatal("a short key passed")
	}
	if _, err := New(keyOf(1), keyOf(1)); err == nil {
		t.Fatal("an old key equal to the current one passed")
	}
	if _, err := New(keyOf(1), []byte("short")); err == nil {
		t.Fatal("a short old key passed")
	}
}

func TestParseKey(t *testing.T) {
	text, err := NewKeyText()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := ParseKey(" " + text + "\n")
	if err != nil || len(raw) != 32 {
		t.Fatalf("ParseKey = %d bytes, %v", len(raw), err)
	}
	for _, bad := range []string{"", "not base64 !!", "c2hvcnQ="} {
		_, err := ParseKey(bad)
		if err == nil {
			t.Fatalf("ParseKey(%q) passed", bad)
		}
		if bad != "" && strings.Contains(err.Error(), bad) {
			t.Fatalf("the error echoes the input: %v", err)
		}
	}
}
