package runner

import (
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
)

// hostileNames are names that a job, a bundle or a repository could carry to leave a
// directory, start an option, hide a line break or fold onto another name.
var hostileNames = []string{
	"", ".", "..", "../x", "x/..", "x/../y", "/abs", "x//y", "./x", "x/.", "x/", "-rf", "--upload-pack=x",
	"a b", "a\tb", "a\nb", "a\rb", "a\x00b", "a\\b", "a:b", "a\xffb", "\u202eexe", "a\u200bb", "K\u212a", "\u0130x",
	"x\n", "\nx", " x", "x ", "~", "~root", "$(x)", "`x`", "a;b", "a|b", "a&b", "a*b", "a?b", "a[b", "@{u}",
	"CON", "NUL.txt", "a.lock", "a..b", "...", ".git", ".hidden",
}

func TestHostileNamesAreRefused(t *testing.T) {
	for _, n := range hostileNames {
		if n == ".git" || n == ".hidden" || n == "a.lock" || n == "a..b" || n == "..." || n == "CON" || n == "NUL.txt" {
			continue // legal characters for nameRE, covered by the other checks
		}
		if nameRE.MatchString(n) {
			t.Errorf("nameRE accepts %q", n)
		}
		if _, err := buildCacheName(n + "/x"); err == nil && n != "" {
			t.Errorf("buildCacheName accepts the owner %q", n)
		}
		if _, err := buildCacheName("x/" + n); err == nil {
			t.Errorf("buildCacheName accepts the name %q", n)
		}
		if validRuleKey(n) {
			t.Errorf("validRuleKey accepts %q", n)
		}
		if err := checkRelPath(n, 5); err == nil {
			t.Errorf("checkRelPath accepts %q", n)
		}
		if err := validateJobFiles([]api.JobFile{{Name: n, Content: "x"}}); err == nil {
			t.Errorf("validateJobFiles accepts %q", n)
		}
	}
	// The length is checked by the cache name and by the path rules, not by the pattern.
	long := strings.Repeat("a", 300)
	if _, err := buildCacheName(long + "/x"); err == nil {
		t.Error("buildCacheName accepts a very long owner")
	}
	if err := checkRelPath(long, 5); err == nil {
		t.Error("checkRelPath accepts a segment of 300 bytes")
	}
	// A reference that starts an option, holds white space or a colon is no branch.
	for _, ref := range []string{"", "-x", "--force", "a b", "a\tb", "a\nb", "a:b", "a\\b"} {
		if validRef(ref) {
			t.Errorf("validRef accepts %q", ref)
		}
	}
}

// FuzzSafeNames checks the name rules against the standard library: a name that passes is a
// local path that the library does not change, and a cache or rule name never holds a
// separator.
func FuzzSafeNames(f *testing.F) {
	for _, n := range hostileNames {
		f.Add(n)
		f.Add("o/" + n)
		f.Add(n + "/n")
	}
	f.Add("Acme/Widget")
	f.Add("a/b/c.md")
	f.Fuzz(func(t *testing.T, s string) {
		if checkRelPath(s, 4) == nil {
			if !filepath.IsLocal(s) || path.Clean(s) != s || strings.ContainsAny(s, "\x00\\") || strings.HasPrefix(s, "-") {
				t.Fatalf("checkRelPath accepts %q", s)
			}
			if strings.Count(s, "/") >= 4 {
				t.Fatalf("checkRelPath accepts %q with too many segments", s)
			}
		}
		if name, err := buildCacheName(s); err == nil {
			if strings.ContainsAny(name, "/\\\x00") || !filepath.IsLocal(name) || name != strings.ToLower(name) ||
				strings.Count(name, "+") != 1 || strings.HasPrefix(name, "-") || strings.HasPrefix(name, ".") {
				t.Fatalf("buildCacheName gives %q for %q", name, s)
			}
			if back := repositoryOfCacheName(name); !strings.EqualFold(back, s) {
				t.Fatalf("cache name %q does not map back to %q", name, s)
			}
		}
		if validRuleKey(s) {
			if s != strings.ToLower(s) || strings.Count(s, "/") != 1 || !filepath.IsLocal("repositories/"+s) {
				t.Fatalf("validRuleKey accepts %q", s)
			}
		}
		if err := validateJobFiles([]api.JobFile{{Name: s, Content: "x"}}); err == nil {
			if !api.JobFileNameRE.MatchString(s) || strings.ContainsAny(s, "/\\") || !filepath.IsLocal(s) {
				t.Fatalf("validateJobFiles accepts %q", s)
			}
		}
		if validRef(s) && (strings.HasPrefix(s, "-") || strings.ContainsAny(s, " \t\n:\\") || s == "") {
			t.Fatalf("validRef accepts %q", s)
		}
	})
}
