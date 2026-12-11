package logging

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestRequestIDReachesALineLoggedWithTheContext(t *testing.T) {
	var buf bytes.Buffer
	log, err := New(&buf, env(nil), JSON)
	if err != nil {
		t.Fatal(err)
	}
	ctx := WithRequestID(context.Background(), "abc-123")
	log.InfoContext(ctx, "with")
	log.Info("without")
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if !strings.Contains(lines[0], `"request_id":"abc-123"`) {
		t.Errorf("line with context: %s", lines[0])
	}
	if strings.Contains(lines[1], "request_id") {
		t.Errorf("line without context: %s", lines[1])
	}
}

func TestValidRequestID(t *testing.T) {
	for id, want := range map[string]bool{
		"abc-123_X.y:z":         true,
		"":                      false,
		"a b":                   false,
		"a\nb":                  false,
		"é":                     false,
		strings.Repeat("a", 64): true,
		strings.Repeat("a", 65): false,
	} {
		if got := ValidRequestID(id); got != want {
			t.Errorf("ValidRequestID(%q) = %v, want %v", id, got, want)
		}
	}
	if id := NewRequestID(); !ValidRequestID(id) || len(id) != 16 {
		t.Errorf("NewRequestID = %q", id)
	}
}
