package knowledge

import (
	"strings"
	"testing"
)

func sampleRecord() Record {
	return Record{
		Number: 7, Slug: "use-postgres", Title: "Use PostgreSQL for the store", Status: StatusAccepted, Date: "2026-12-08",
		Context:      "We need a database.\n\nTwo options exist:\n\n- PostgreSQL\n- SQLite\n\n```\n# not a heading\n```",
		Decision:     "Use PostgreSQL.",
		Consequences: "Operators run a database.\nBackups are needed.",
	}
}

func TestRecordRoundTrip(t *testing.T) {
	variants := map[string]func(r *Record){
		"accepted":   func(r *Record) {},
		"proposed":   func(r *Record) { r.Status = StatusProposed },
		"rejected":   func(r *Record) { r.Status = StatusRejected },
		"deprecated": func(r *Record) { r.Status = StatusDeprecated },
		"superseded": func(r *Record) { r.Status, r.SupersededBy = StatusSuperseded, 12 },
		"unicode": func(r *Record) {
			r.Title, r.Context = "Größe wählen ✓", "Text mit Ümläuten: ünd \"Anführungszeichen\""
		},
		"yaml lookalike": func(r *Record) { r.Context = "status: nope\n---\ndate: x" },
		"first number":   func(r *Record) { r.Number = 1 },
		"last number":    func(r *Record) { r.Number = 9999 },
		"hash in title":  func(r *Record) { r.Title = "Use C# and F#" },
		"colon in title": func(r *Record) { r.Title = "Decision: use X" },
	}
	for name, mod := range variants {
		for _, global := range []bool{false, true} {
			t.Run(name, func(t *testing.T) {
				r := sampleRecord()
				mod(&r)
				if err := r.Validate(); err != nil {
					t.Fatal(err)
				}
				text := RenderRecord(r)
				got, err := ParseRecord(r.Path(global), []byte(text))
				if err != nil {
					t.Fatalf("%v\n%s", err, text)
				}
				if got != r {
					t.Fatalf("round trip changed the record:\n got %+v\nwant %+v", got, r)
				}
				if RenderRecord(got) != text {
					t.Fatal("render is not stable")
				}
			})
		}
	}
}

func TestRenderRecordFormat(t *testing.T) {
	r := Record{Number: 3, Slug: "x", Title: "Title", Status: StatusSuperseded, SupersededBy: 4, Date: "2026-01-02", Context: "C", Decision: "D", Consequences: "E"}
	want := "---\nstatus: superseded by ADR-0004\ndate: 2026-01-02\n---\n\n# Title\n\n## Context and Problem Statement\n\nC\n\n## Decision Outcome\n\nD\n\n### Consequences\n\nE\n"
	if got := RenderRecord(r); got != want {
		t.Fatalf("got\n%q\nwant\n%q", got, want)
	}
	if got := FileName(3, "x"); got != "0003-x.md" {
		t.Fatal(got)
	}
	if got := r.Path(true); got != "decisions/0003-x.md" {
		t.Fatal(got)
	}
	if got := r.Path(false); got != "docs/decisions/0003-x.md" {
		t.Fatal(got)
	}
}

func TestParseRecordTolerates(t *testing.T) {
	src := "---\r\nstatus: accepted\r\ndate: 2026-01-02\r\n---\r\n\r\n\r\n# Title  \r\n\r\n## Context and Problem Statement\r\nC\r\n\r\n## Decision Outcome  \r\n\r\n\r\nD\r\n### Consequences\r\nE\r\n\r\n"
	r, err := ParseRecord("docs/decisions/0001-t.md", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if r.Title != "Title" || r.Context != "C" || r.Decision != "D" || r.Consequences != "E" {
		t.Fatalf("got %+v", r)
	}
}

func TestParseRecordErrors(t *testing.T) {
	good := RenderRecord(sampleRecord())
	with := func(from, to string) string {
		if !strings.Contains(good, from) {
			t.Fatalf("sample lacks %q", from)
		}
		return strings.Replace(good, from, to, 1)
	}
	const p = "docs/decisions/0007-use-postgres.md"
	tests := []struct {
		name string
		path string
		src  string
		want string
	}{
		{name: "bad file name", path: "docs/decisions/use-postgres.md", src: good, want: "NNNN-slug.md"},
		{name: "upper case slug", path: "docs/decisions/0001-Use.md", src: good, want: "NNNN-slug.md"},
		{name: "other directory", path: "docs/adr/0001-use.md", src: good, want: "NNNN-slug.md"},
		{name: "number zero", path: "docs/decisions/0000-use.md", src: good, want: "at least 0001"},
		{name: "slug too long", path: "docs/decisions/0001-" + strings.Repeat("a", MaxSlug+1) + ".md", src: good, want: "NNNN-slug.md"},
		{name: "no front matter", path: p, src: "# Title\n", want: p + ":1: the file must start with a front matter"},
		{name: "unclosed front matter", path: p, src: "---\nstatus: accepted\n", want: ":1: the front matter is not closed"},
		{name: "unknown key", path: p, src: with("date:", "owner: me\ndate:"), want: ":3: the key owner is not known"},
		{name: "bad front matter", path: p, src: with("status: accepted", "status accepted"), want: ":2: expected a line"},
		{name: "missing status", path: p, src: with("status: accepted\n", ""), want: "the key status is required"},
		{name: "missing date", path: p, src: with("date: 2026-12-08\n", ""), want: "the key date is required"},
		{name: "unknown status", path: p, src: with("accepted", "done"), want: ":2: the status must be"},
		{name: "superseded without number", path: p, src: with("accepted", "superseded"), want: ":2: the status must be"},
		{name: "superseded by itself", path: p, src: with("accepted", "superseded by ADR-0007"), want: "another record"},
		{name: "bad date", path: p, src: with("2026-12-08", "08.12.2026"), want: ":3: the date must be"},
		{name: "impossible date", path: p, src: with("2026-12-08", "2026-13-40"), want: ":3: the date must be"},
		{name: "short date", path: p, src: with("2026-12-08", "2026-1-5"), want: ":3: the date must be"},
		{name: "no title", path: p, src: with("# Use PostgreSQL for the store\n", ""), want: "the title line"},
		{name: "empty title", path: p, src: with("# Use PostgreSQL for the store", "# "), want: "title must be"},
		{name: "missing context heading", path: p, src: with("## Context and Problem Statement\n", ""), want: "Context and Problem Statement"},
		{name: "headings out of order", path: p, src: with("## Decision Outcome", "## Decision Outcome\n\nx\n\n## Context and Problem Statement"), want: "out of order"},
		{name: "missing consequences", path: p, src: with("### Consequences", "### Notes"), want: "Consequences"},
		{name: "duplicate heading", path: p, src: good + "\n### Consequences\n\nmore\n", want: "twice"},
		{name: "empty context", path: p, src: with(sampleRecord().Context, ""), want: "context text must not be empty"},
		{name: "text too long", path: p, src: with("Use PostgreSQL.", strings.Repeat("a", 8001)), want: "longer than 8000"},
		{name: "file too large", path: p, src: good + strings.Repeat("a", MaxRecordFile), want: "larger than 64 KiB"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseRecord(tc.path, []byte(tc.src))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
			if !strings.HasPrefix(err.Error(), tc.path) {
				t.Fatalf("the error does not name the file: %v", err)
			}
		})
	}
}

func TestRecordValidate(t *testing.T) {
	mods := map[string]func(r *Record){
		"number 0":                     func(r *Record) { r.Number = 0 },
		"number 10000":                 func(r *Record) { r.Number = 10000 },
		"slug empty":                   func(r *Record) { r.Slug = "" },
		"slug upper":                   func(r *Record) { r.Slug = "Ab" },
		"title newline":                func(r *Record) { r.Title = "a\nb" },
		"title padded":                 func(r *Record) { r.Title = " a" },
		"title too long":               func(r *Record) { r.Title = strings.Repeat("a", 121) },
		"bad status":                   func(r *Record) { r.Status = "open" },
		"superseded by 0":              func(r *Record) { r.Status = StatusSuperseded },
		"stray superseded":             func(r *Record) { r.SupersededBy = 3 },
		"bad date":                     func(r *Record) { r.Date = "today" },
		"empty decision":               func(r *Record) { r.Decision = "" },
		"padded decision":              func(r *Record) { r.Decision = "x\n" },
		"carriage return":              func(r *Record) { r.Context = "a\r\nb" },
		"heading inside":               func(r *Record) { r.Context = "a\n## Decision Outcome\nb" },
		"heading with trailing spaces": func(r *Record) { r.Consequences = "a\n### Consequences  \nb" },
		"control char":                 func(r *Record) { r.Context = "a\x01b" },
	}
	for name, mod := range mods {
		t.Run(name, func(t *testing.T) {
			r := sampleRecord()
			mod(&r)
			if err := r.Validate(); err == nil {
				t.Fatal("must be invalid")
			}
		})
	}
}

func TestSlug(t *testing.T) {
	tests := []struct{ in, want string }{
		{"Use PostgreSQL for the store", "use-postgresql-for-the-store"},
		{"  Spaces   and --- dashes  ", "spaces-and-dashes"},
		{"Größe & Ärger über Öl", "groesse-aerger-ueber-oel"},
		{"Café crème", "cafe-creme"},
		{"C# and F#", "c-and-f"},
		{"Version 2.0", "version-2-0"},
		{"日本語", "decision"},
		{"", "decision"},
		{"---", "decision"},
		{"!!!", "decision"},
		{"UPPER", "upper"},
		{strings.Repeat("a", 100), strings.Repeat("a", 60)},
		{strings.Repeat("word ", 20), strings.Repeat("word-", 11) + "word"},
		{strings.Repeat("abcdefghi ", 10), strings.Repeat("abcdefghi-", 5) + "abcdefghi"},
	}
	for _, tc := range tests {
		got := Slug(tc.in)
		if got != tc.want {
			t.Errorf("Slug(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if len(got) > MaxSlug {
			t.Errorf("Slug(%q) is %d bytes", tc.in, len(got))
		}
		if !recordPathPattern.MatchString("docs/decisions/0001-" + got + ".md") {
			t.Errorf("Slug(%q) = %q does not fit the file name pattern", tc.in, got)
		}
	}
}
