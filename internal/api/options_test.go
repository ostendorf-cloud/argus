package api

import (
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCleanOptions(t *testing.T) {
	got, rec, err := CleanOptions([]string{"  PostgreSQL ", "SQ\x00L\x1bite", "multi\nline\tlabel", "bidi" + string(rune(0x202e)) + "text"}, 2)
	if err != nil || rec != 2 {
		t.Fatalf("err = %v, recommend = %d", err, rec)
	}
	want := []string{"PostgreSQL", "SQLite", "multi line label", "biditext"}
	if !slices.Equal(got, want) {
		t.Fatalf("options = %q, want %q", got, want)
	}
	if got, rec, err := CleanOptions(nil, 0); got != nil || rec != 0 || err != nil {
		t.Fatalf("no options: %v %d %v", got, rec, err)
	}
}

func TestCleanOptionsRejects(t *testing.T) {
	long := strings.Repeat("ä", MaxOptionRunes+1)
	for name, tc := range map[string]struct {
		options   []string
		recommend int
	}{
		"one option":          {[]string{"a"}, 0},
		"seven options":       {[]string{"a", "b", "c", "d", "e", "f", "g"}, 0},
		"empty option":        {[]string{"a", " \x00 "}, 0},
		"too long":            {[]string{"a", long}, 0},
		"duplicate":           {[]string{"Yes", "yes"}, 0},
		"duplicate after cut": {[]string{"ab", "a\x00b"}, 0},
		"recommend too high":  {[]string{"a", "b"}, 3},
		"recommend negative":  {[]string{"a", "b"}, -1},
		"recommend alone":     {nil, 1},
	} {
		if _, _, err := CleanOptions(tc.options, tc.recommend); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	// 200 characters is fine, counted in runes and not in bytes.
	if _, _, err := CleanOptions([]string{"a", strings.Repeat("ä", MaxOptionRunes)}, 0); err != nil {
		t.Errorf("200 runes: %v", err)
	}
	if _, _, err := CleanOptions([]string{"1", "2", "3", "4", "5", "6"}, 6); err != nil {
		t.Errorf("six options: %v", err)
	}
}

func TestClockSkewText(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	for name, tc := range map[string]struct {
		signed time.Time
		want   string
	}{
		"device ahead":  {now.Add(33 * time.Minute), "signature time is 33m0s ahead of the server clock"},
		"device behind": {now.Add(-6 * time.Minute), "signature time is 6m0s behind the server clock"},
	} {
		pub, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodPost, "/runner/v1/poll", nil)
		Sign(r, "dev", key, nil, tc.signed)
		err = Verify(r, pub, nil, now)
		if err == nil || err.Error() != tc.want || !IsClockSkew(err.Error()) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
	for _, text := range []string{"signature does not match", "signature time is missing or malformed"} {
		if IsClockSkew(text) {
			t.Errorf("%q is no clock skew", text)
		}
	}
}
