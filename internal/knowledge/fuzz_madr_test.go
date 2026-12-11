package knowledge

import (
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
)

var slugShape = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

const goodRecord = "---\nstatus: accepted\ndate: 2026-12-08\n---\n\n# Use one queue\n\n" +
	"## Context and Problem Statement\n\nWe need ordering.\n\n## Decision Outcome\n\nOne queue.\n\n## Consequences\n\nSimple.\n"

// FuzzParseRecord reads a decision record. A record that parses must be valid, must render to
// text that parses to the same record, and a record that is refused must stay refused when
// the same text gets a second copy of a structural heading.
func FuzzParseRecord(f *testing.F) {
	f.Add("decisions/0001-use-one-queue.md", []byte(goodRecord))
	f.Add("docs/decisions/0002-x.md", []byte(strings.Replace(goodRecord, "accepted", "superseded by ADR-0001", 1)))
	f.Add("decisions/0001-x.md", []byte(strings.Replace(goodRecord, "Simple.", "## Context and Problem Statement", 1)))
	f.Add("decisions/0000-x.md", []byte(goodRecord))
	f.Add("repositories/o/n/decisions/0003-x.md", []byte("---\nstatus: 'proposed'\ndate: 2026-02-30\n---\n# T\n"))
	f.Add("decisions/0001-x.md", []byte(strings.ReplaceAll(goodRecord, "\n", "\r\n")))
	f.Fuzz(func(t *testing.T, path string, src []byte) {
		r, err := ParseRecord(path, src)
		if err != nil {
			if strings.Contains(string(src), "\r\n") {
				return
			}
			again, err2 := ParseRecord(path, append(append([]byte{}, src...), []byte("\n## Consequences\n")...))
			if err2 == nil {
				t.Fatalf("a refused record is accepted after an added heading: %+v", again)
			}
			return
		}
		if verr := r.Validate(); verr != nil {
			t.Fatalf("parsed record is not valid: %v", verr)
		}
		if !slugShape.MatchString(r.Slug) || r.Number < 1 || r.Number > 9999 {
			t.Fatalf("number %d slug %q", r.Number, r.Slug)
		}
		out := RenderRecord(r)
		back, err := ParseRecord(path, []byte(out))
		if err != nil {
			t.Fatalf("a rendered record is refused: %v\n%s", err, out)
		}
		if back != r {
			t.Fatalf("round trip changed the record:\n%+v\n%+v", r, back)
		}
		if RenderRecord(back) != out {
			t.Fatal("render is not stable")
		}
	})
}

// FuzzRenderProposal checks that a proposal either fails or renders to a file that reads back
// with the same texts.
func FuzzRenderProposal(f *testing.F) {
	f.Add("Use one queue", "ctx", "dec", "cons", "use-one-queue", "2026-12-08")
	f.Add("T\nx", "## Decision Outcome", "d", "c", "s", "2026-12-08")
	f.Add("T", "a\r\nb", "d", "c", "Bad Slug", "2026-13-01")
	f.Fuzz(func(t *testing.T, title, ctx, dec, cons, slug, date string) {
		out, err := RenderProposal(api.ADRProposal{Title: title, Context: ctx, Decision: dec, Consequences: cons}, slug, date)
		if err != nil {
			return
		}
		r, err := ParseRecord("decisions/0001-"+slug+".md", []byte(out))
		if err != nil {
			t.Fatalf("a rendered proposal is refused: %v\n%s", err, out)
		}
		if RenderRecord(r) != out {
			t.Fatal("render of the parsed proposal differs")
		}
	})
}

// FuzzRuleKey checks that a key is lower case owner/name that makes a local directory, and
// that the record directory of a key leads back to the key.
func FuzzRuleKey(f *testing.F) {
	for _, s := range []string{"Acme/Widget", "o/.github", "o/..", "../x", "o/n/x", "o/n\n", "O/N", "a/b/../c", "K/x", ""} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		key, ok := RuleKey(s)
		if !ok {
			return
		}
		owner, name, found := strings.Cut(key, "/")
		if !found || strings.Contains(name, "/") || key != strings.ToLower(key) || owner == "" || name == "" ||
			name == "." || name == ".." || strings.ContainsAny(key, "\x00\\\n\r \t") {
			t.Fatalf("RuleKey(%q) = %q", s, key)
		}
		dir := RuleRecordDir(key)
		if path.Clean(dir) != dir || !filepath.IsLocal(dir) {
			t.Fatalf("record directory %q of %q is not local", dir, key)
		}
		if back, ok := RuleRecordKey(dir); !ok || back != key {
			t.Fatalf("record directory %q leads to %q", dir, back)
		}
		if again, ok := RuleKey(key); !ok || again != key {
			t.Fatalf("the key %q is not stable", key)
		}
	})
}

// FuzzSlug checks the shape of every slug and that it is stable.
func FuzzSlug(f *testing.F) {
	f.Add("Use one queue")
	f.Add("Ärger über Ölpreise ß")
	f.Add(strings.Repeat("ab-", 40))
	f.Add("İstanbul --- K")
	f.Fuzz(func(t *testing.T, title string) {
		s := Slug(title)
		if !slugShape.MatchString(s) || len(s) > MaxSlug {
			t.Fatalf("Slug(%q) = %q", title, s)
		}
		if Slug(s) != s {
			t.Fatalf("Slug is not stable: %q then %q", s, Slug(s))
		}
	})
}
