package knowledge

import (
	"strings"
	"testing"
	"time"
)

func TestMatchGlob(t *testing.T) {
	tests := []struct {
		glob, path string
		want       bool
	}{
		{"main.go", "main.go", true},
		{"main.go", "other.go", false},
		{"*.go", "main.go", true},
		{"*.go", "dir/main.go", false},
		{"**/*.go", "main.go", true},
		{"**/*.go", "a/b/c/main.go", true},
		{"**/*.go", "a/b/c/main.rs", false},
		{"src/**", "src", true},
		{"src/**", "src/a/b", true},
		{"src/**", "other/a", false},
		{"src/**/test", "src/test", true},
		{"src/**/test", "src/a/b/test", true},
		{"src/**/test", "src/a/b/tests", false},
		{"a/*/c", "a/b/c", true},
		{"a/*/c", "a/b/b/c", false},
		{"a/*/c", "a/c", false},
		{"file?.txt", "file1.txt", true},
		{"file?.txt", "file12.txt", false},
		{"file?.txt", "file.txt", false},
		{"?", "ü", true},
		{"*test*", "mytests", true},
		{"a*b*c", "aXbYc", true},
		{"a*b*c", "aXbY", false},
		{"*", "a", true},
		{"*", "a/b", false},
		{"**", "a/b/c", true},
		{"**/a", "x/y/a", true},
		{"**/a/**", "x/a/y", true},
		{"**/**/a", "a", true},
		{".github/workflows/*.yaml", ".github/workflows/ci.yaml", true},
		{"./src/**", "src/a", false},
		{"src/**", "./src/a/", true},
		// Invalid globs match nothing.
		{"", "a", false},
		{"/abs", "abs", false},
		{"../x", "x", false},
		{"a[bc]", "ab", false},
		{"a{b,c}", "ab", false},
		{"a**", "ab", false},
		{"a//b", "a/b", false},
		{`a\*`, "a*", false},
	}
	for _, tc := range tests {
		if got := MatchGlob(tc.glob, tc.path); got != tc.want {
			t.Errorf("MatchGlob(%q, %q) = %v, want %v", tc.glob, tc.path, got, tc.want)
		}
	}
}

func TestMatchGlobHostile(t *testing.T) {
	long := strings.Repeat("a/", 5000) + "b"
	patterns := []string{
		"**/**/**/**/a",
		strings.Repeat("**/", 60) + "a",
		strings.Repeat("*/", 90) + "a",
		strings.Repeat("*a", 80),
		"*a*a*a*a*a*a*a*a*a*a*a*a*a*b",
		strings.Repeat("**/*/", 30) + "z",
	}
	start := time.Now()
	for _, g := range patterns {
		if len(g) > MaxGlobLen {
			g = g[:MaxGlobLen]
			g = strings.TrimRight(g, "/*")
		}
		MatchGlob(g, long)
		MatchGlob(g, strings.Repeat("a", 4000)+"c")
		Overlaps(g, long)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("hostile patterns took %v", d)
	}
	if MatchGlob("**/**/**/**/a", long) {
		t.Fatal("the path does not end in a")
	}
	if !MatchGlob("**/**/**/**/b", long) {
		t.Fatal("the path ends in b")
	}
}

func TestCheckGlob(t *testing.T) {
	for _, g := range []string{"a", "a/b", "**", "**/x/*.y", "a?", "x/**/y"} {
		if err := CheckGlob(g); err != nil {
			t.Errorf("%q: %v", g, err)
		}
	}
	for _, g := range []string{"", "/a", "a/", "a//b", "..", "a/../b", "./a", "a**b", "a[", "{a}", "a\\b", "a\x00b", strings.Repeat("a", MaxGlobLen+1), "\xff"} {
		if err := CheckGlob(g); err == nil {
			t.Errorf("%q must be invalid", g)
		}
	}
}

func TestOverlaps(t *testing.T) {
	tests := []struct {
		glob, planned string
		want          bool
	}{
		// A literal prefix: one is a path prefix of the other.
		{"docs/**", "docs/decisions", true},
		{"docs/**", "docs", true},
		{"docs/**", "docs/a/b.md", true},
		{"docs/**", "doc", false},
		{"docs/**", "documents/a", false},
		{"docs/user/*.md", "docs", true},
		{"docs/user/*.md", "docs/user/a.md", true},
		{"docs/user/*.md", "docs/dev/a.md", false},
		{"internal/server/brief.go", "internal/server", true},
		{"internal/server/brief.go", "internal/server/brief.go", true},
		{"internal/server/brief.go", "internal/server/other.go", false},
		{"internal/server/brief.go", "internal/server/brief.go/x", true},
		// No literal prefix: the planned path must match.
		{"**/*.tf", "infra/main.tf", true},
		{"**/*.tf", "main.tf", true},
		{"**/*.tf", "infra", false},
		{"**/*.tf", "infra/main.go", false},
		{"*.md", "README.md", true},
		{"*.md", "docs/a.md", false},
		// Edge cases.
		{"docs/**", "", false},
		{"/etc", "etc", false},
		{"a/**", "./a/", true},
	}
	for _, tc := range tests {
		if got := Overlaps(tc.glob, tc.planned); got != tc.want {
			t.Errorf("Overlaps(%q, %q) = %v, want %v", tc.glob, tc.planned, got, tc.want)
		}
	}
}
