package frontmatter

import (
	"strings"
	"testing"
)

func TestParseList(t *testing.T) {
	src := "version: 1\nname: x\nsteps:\n  # a comment\n  - id: a\n    text: |\n      one\n      - two\n      # three\n\n  - id: b\n    kind: \"k\"\n"
	head, items, found, err := ParseList([]byte(src), "steps", 5)
	if err != nil || !found {
		t.Fatalf("err = %v, found = %v", err, found)
	}
	if v, _ := head.String("name"); v != "x" {
		t.Fatalf("head = %v", head.Keys())
	}
	if len(items) != 2 {
		t.Fatalf("items = %d", len(items))
	}
	if got, _ := items[0].String("text"); got != "one\n- two\n# three\n" {
		t.Fatalf("text = %q", got)
	}
	if items[0].Start != 5 || items[1].Start != 11 || items[1].Line("kind") != 12 {
		t.Fatalf("lines = %d %d %d", items[0].Start, items[1].Start, items[1].Line("kind"))
	}
}

func TestParseListNoKey(t *testing.T) {
	head, items, found, err := ParseList([]byte("a: b\n"), "steps", 5)
	if err != nil || found || len(items) != 0 || !head.Has("a") {
		t.Fatalf("head = %v, items = %v, found = %v, err = %v", head.Keys(), items, found, err)
	}
}

func TestParseListErrors(t *testing.T) {
	tests := []struct{ name, src, want string }{
		{"no dash", "steps:\n  id: a\n", "start with a dash"},
		{"nothing after", "steps:\n  - id: a\nother: 1\n", "nothing may follow"},
		{"bad indent", "steps:\n  - id: a\n   kind: b\n", "not consistent"},
		{"two spaces after dash", "steps:\n  -  id: a\n", "one space"},
		{"empty dash", "steps:\n  -\n", "one space"},
		{"too many", "steps:\n  - a: 1\n  - a: 2\n  - a: 3\n", "more than 2 entries"},
		{"error line", "steps:\n  - id: a\n  - id: b\n    id: c\n", "line 4"},
		{"nested sequence", "steps:\n  - id: a\n    x:\n      - y\n", "sequences are not supported"},
		{"tab", "steps:\n  - id: a\n    kind:\tb\n", "tabs are not allowed"},
		{"head error", "a b\nsteps:\n  - id: a\n", "line 1"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, _, _, err := ParseList([]byte(tc.src), "steps", 2)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}
