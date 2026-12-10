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

func TestParseListHiddenInComment(t *testing.T) {
	for _, r := range []rune{0x200b, 0x202e, 0x00a0, 0x1b} {
		src := "steps:\n  # c" + string(r) + "\n  - id: a\n"
		if _, _, _, err := ParseList([]byte(src), "steps", 5); err == nil {
			t.Fatalf("a comment with U+%04X must be refused", r)
		}
	}
}

func FuzzParseList(f *testing.F) {
	for _, s := range []string{
		"", "steps:\n", "steps:\n  - id: a\n", "v: 1\nsteps:\n  # c\n  - id: a\n    t: |\n      x\n  - id: b\n",
		"steps:\n  - a\n", "steps:\n- id: a\n", "steps:\n  - id: a\n    - b\n", "steps:\n  # " + string(rune(0x200b)) + "\n",
		"steps:\r\n  - id: a\r\n", "steps:\n  -\n", "steps:\n\t- id: a\n", "a: \xff\n",
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, src []byte) {
		// The call returns, so the parser ends. A failure is an error, never a panic.
		_, items, _, err := ParseList(src, "steps", 5)
		if err == nil && len(items) > 5 {
			t.Fatal("more entries than the cap")
		}
	})
}
