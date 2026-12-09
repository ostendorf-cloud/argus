package frontmatter

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestSplit(t *testing.T) {
	tests := []struct {
		name     string
		src      string
		head     string
		body     string
		wantErr  string
		wantNone bool
	}{
		{name: "plain", src: "---\na: b\n---\nbody\n", head: "a: b\n", body: "body\n"},
		{name: "empty head", src: "---\n---\nx", head: "", body: "x"},
		{name: "no body", src: "---\na: b\n---", head: "a: b\n", body: ""},
		{name: "crlf", src: "---\r\na: b\r\n---\r\nbody", head: "a: b\r\n", body: "body"},
		{name: "marker with trailing spaces", src: "---\na: b\n---  \nbody", head: "a: b\n", body: "body"},
		{name: "second marker belongs to the body", src: "---\na: b\n---\n---\nx", head: "a: b\n", body: "---\nx"},
		{name: "no front matter", src: "# Title\n", wantNone: true},
		{name: "empty file", src: "", wantNone: true},
		{name: "only the marker", src: "---\n", wantErr: "not closed"},
		{name: "not closed", src: "---\na: b\n", wantErr: "not closed"},
		{name: "marker with text", src: "--- x\na: b\n---\n", wantNone: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			head, body, err := Split([]byte(tc.src))
			switch {
			case tc.wantNone:
				if !errors.Is(err, ErrNoFrontMatter) {
					t.Fatalf("err = %v, want ErrNoFrontMatter", err)
				}
			case tc.wantErr != "":
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want it to contain %q", err, tc.wantErr)
				}
			default:
				if err != nil {
					t.Fatal(err)
				}
				if string(head) != tc.head || string(body) != tc.body {
					t.Fatalf("head %q body %q, want %q and %q", head, body, tc.head, tc.body)
				}
			}
		})
	}
}

func TestSplitRejectsLargeHead(t *testing.T) {
	src := "---\n" + strings.Repeat("a: b\n", MaxHeadBytes/5+10) + "---\n"
	if _, _, err := Split([]byte(src)); err == nil || !strings.Contains(err.Error(), "larger") {
		t.Fatalf("err = %v, want a size error", err)
	}
}

func TestParseValues(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want map[string]string
	}{
		{name: "plain", src: "name: my-skill\n", want: map[string]string{"name": "my-skill"}},
		{name: "plain with spaces and hash", src: "d: use for C# code\n", want: map[string]string{"d": "use for C# code"}},
		{name: "plain with url", src: "d: see https://example.com/a\n", want: map[string]string{"d": "see https://example.com/a"}},
		{name: "plain trims", src: "d:    spaced   \n", want: map[string]string{"d": "spaced"}},
		{name: "empty", src: "d:\n", want: map[string]string{"d": ""}},
		{name: "double quoted", src: `d: "a \"b\" \\ c\nd"` + "\n", want: map[string]string{"d": "a \"b\" \\ c\nd"}},
		{name: "double quoted with colon and hash", src: `d: "a: b # c"` + "\n", want: map[string]string{"d": "a: b # c"}},
		{name: "single quoted", src: "d: 'it''s: fine'\n", want: map[string]string{"d": "it's: fine"}},
		{name: "comment lines and blanks", src: "# top\n\na: 1\n  # indented comment\nb: 2\n", want: map[string]string{"a": "1", "b": "2"}},
		{name: "crlf", src: "a: 1\r\nb: 2\r\n", want: map[string]string{"a": "1", "b": "2"}},
		{name: "literal clip", src: "d: |\n  one\n  two\n\nnext: x\n", want: map[string]string{"d": "one\ntwo\n", "next": "x"}},
		{name: "literal strip", src: "d: |-\n  one\n  two\n", want: map[string]string{"d": "one\ntwo"}},
		{name: "literal keep", src: "d: |+\n  one\n\n\nnext: x\n", want: map[string]string{"d": "one\n\n\n", "next": "x"}},
		{name: "literal keeps deeper indent", src: "d: |\n  a\n    b\n  c\n", want: map[string]string{"d": "a\n  b\nc\n"}},
		{name: "literal keeps blank line inside", src: "d: |\n  a\n\n  b\n", want: map[string]string{"d": "a\n\nb\n"}},
		{name: "literal keeps hash lines", src: "d: |\n  # not a comment\n", want: map[string]string{"d": "# not a comment\n"}},
		{name: "folded", src: "d: >\n  one\n  two\n\n  three\n", want: map[string]string{"d": "one two\nthree\n"}},
		{name: "folded strip", src: "d: >-\n  one\n  two\n", want: map[string]string{"d": "one two"}},
		{name: "folded more indented", src: "d: >\n  a\n    b\n  c\n", want: map[string]string{"d": "a\n  b\nc\n"}},
		{name: "empty block", src: "d: |\nnext: x\n", want: map[string]string{"d": "", "next": "x"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			doc, err := Parse([]byte(tc.src))
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]string{}
			for _, k := range doc.Keys() {
				s, ok := doc.String(k)
				if !ok {
					t.Fatalf("key %s is no scalar", k)
				}
				got[k] = s
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestParseMap(t *testing.T) {
	src := "name: x\nmetadata:\n  b: \"two\"\n  a: 'one'\n  # comment\n  c: |\n    text\n    more\n  d:\nafter: y\n"
	doc, err := Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	m, ok := doc.Map("metadata")
	if !ok {
		t.Fatal("metadata is no map")
	}
	want := map[string]string{"b": "two", "a": "one", "c": "text\nmore\n", "d": ""}
	if !reflect.DeepEqual(m, want) {
		t.Fatalf("got %q, want %q", m, want)
	}
	if got := doc.MapKeys("metadata"); !reflect.DeepEqual(got, []string{"b", "a", "c", "d"}) {
		t.Fatalf("map keys %v", got)
	}
	if got := doc.Keys(); !reflect.DeepEqual(got, []string{"name", "metadata", "after"}) {
		t.Fatalf("keys %v", got)
	}
	if _, ok := doc.String("metadata"); ok {
		t.Fatal("String must not return a map")
	}
	if _, ok := doc.Map("name"); ok {
		t.Fatal("Map must not return a scalar")
	}
	if doc.Line("after") != 10 {
		t.Fatalf("line of after = %d", doc.Line("after"))
	}
}

func TestParseRejects(t *testing.T) {
	tests := []struct {
		name string
		src  string
		line int
		msg  string
	}{
		{name: "tab", src: "a: 1\n\tb: 2\n", line: 2, msg: "tabs"},
		{name: "tab inside value", src: "a: x\ty\n", line: 1, msg: "tabs"},
		{name: "anchor", src: "a: &x 1\n", line: 1, msg: "anchors"},
		{name: "alias", src: "a: *x\n", line: 1, msg: "aliases"},
		{name: "tag", src: "a: !!str 1\n", line: 1, msg: "tags"},
		{name: "flow sequence", src: "a: [1, 2]\n", line: 1, msg: "flow"},
		{name: "flow map", src: "a: {b: 1}\n", line: 1, msg: "flow"},
		{name: "sequence value", src: "a: - b\n", line: 1, msg: "sequences"},
		{name: "sequence line", src: "a:\n  - b\n", line: 2, msg: "sequences"},
		{name: "sequence at top", src: "- b\n", line: 1, msg: "sequences"},
		{name: "document marker", src: "a: 1\n---\nb: 2\n", line: 2, msg: "document"},
		{name: "document end", src: "a: 1\n...\n", line: 2, msg: "document"},
		{name: "duplicate key", src: "a: 1\nb: 2\na: 3\n", line: 3, msg: "twice"},
		{name: "duplicate nested key", src: "m:\n  a: 1\n  a: 2\n", line: 3, msg: "twice"},
		{name: "bad key", src: "a b: 1\n", line: 1, msg: "key may only"},
		{name: "dotted key", src: "a.b: 1\n", line: 1, msg: "key may only"},
		{name: "quoted key", src: "\"a\": 1\n", line: 1, msg: "kind of key"},
		{name: "no colon", src: "just text\n", line: 1, msg: "key: value"},
		{name: "no space after colon", src: "a:b\n", line: 1, msg: "space must follow"},
		{name: "unexpected indent", src: "a: 1\n  b: 2\n", line: 2, msg: "indentation"},
		{name: "deep nesting", src: "m:\n  a:\n    b: 1\n", line: 3, msg: "one level"},
		{name: "inconsistent indent", src: "m:\n    a: 1\n  b: 2\n", line: 3, msg: "not consistent"},
		{name: "unclosed double", src: "a: \"x\n", line: 1, msg: "not closed"},
		{name: "unclosed single", src: "a: 'x\n", line: 1, msg: "not closed"},
		{name: "unknown escape", src: `a: "\t"` + "\n", line: 1, msg: "escapes"},
		{name: "trailing escape", src: `a: "x\` + "\n", line: 1, msg: "not closed"},
		{name: "text after quote", src: "a: \"x\" y\n", line: 1, msg: "after the closing quote"},
		{name: "comment after quote", src: "a: \"x\" # c\n", line: 1, msg: "comments"},
		{name: "comment after plain", src: "a: x # c\n", line: 1, msg: "comments"},
		{name: "colon in plain", src: "a: x: y\n", line: 1, msg: "colon"},
		{name: "trailing colon in plain", src: "a: x:\n", line: 1, msg: "colon"},
		{name: "complex key", src: "a: ? b\n", line: 1, msg: "complex"},
		{name: "reserved indicator", src: "a: @x\n", line: 1, msg: "needs quotes"},
		{name: "bad block header", src: "a: |2\n  x\n", line: 1, msg: "block scalar header"},
		{name: "block header comment", src: "a: | # c\n  x\n", line: 1, msg: "block scalar header"},
		{name: "control character", src: "a: x\x01y\n", line: 1, msg: "control"},
		{name: "nul", src: "a: x\x00y\n", line: 1, msg: "control"},
		{name: "line separator", src: "a: x\u2028y\n", line: 1, msg: "invisible or formatting character U+2028"},
		{name: "bom inside", src: "a: x\ufeffy\n", line: 1, msg: "invisible or formatting character U+FEFF"},
		{name: "lone carriage return", src: "a: x\ry\n", line: 1, msg: "control"},
		{name: "invalid utf8", src: "a: \xff\n", line: 0, msg: "UTF-8"},
		{name: "merge key", src: "<<: x\n", line: 1, msg: "key may only"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.src))
			var fe *Error
			if !errors.As(err, &fe) {
				t.Fatalf("err = %v, want *Error", err)
			}
			if fe.Line != tc.line || !strings.Contains(fe.Msg, tc.msg) {
				t.Fatalf("got line %d %q, want line %d containing %q", fe.Line, fe.Msg, tc.line, tc.msg)
			}
			if strings.Contains(err.Error(), "\x01") {
				t.Fatal("the error repeats file content")
			}
		})
	}
}

func TestParseCaps(t *testing.T) {
	var b strings.Builder
	for i := 0; i <= MaxKeys; i++ {
		b.WriteString("k")
		b.WriteString(strings.Repeat("a", i%5))
		b.WriteString(string(rune('A' + i/5)))
		b.WriteString(": x\n")
	}
	if _, err := Parse([]byte(b.String())); err == nil || !strings.Contains(err.Error(), "keys") {
		t.Fatalf("err = %v, want a key count error", err)
	}
	b.Reset()
	b.WriteString("m:\n")
	for i := 0; i <= MaxMapEntries; i++ {
		b.WriteString("  k")
		b.WriteString(strings.Repeat("a", i%5))
		b.WriteString(string(rune('A' + i/5)))
		b.WriteString(": x\n")
	}
	if _, err := Parse([]byte(b.String())); err == nil || !strings.Contains(err.Error(), "entries") {
		t.Fatalf("err = %v, want an entry count error", err)
	}
	if _, err := Parse([]byte("a: " + strings.Repeat("x", MaxHeadBytes))); err == nil || !strings.Contains(err.Error(), "larger") {
		t.Fatalf("err = %v, want a size error", err)
	}
	if _, err := Parse([]byte(strings.Repeat("k", MaxKeyLen+1) + ": x\n")); err == nil {
		t.Fatal("a key over the cap must fail")
	}
}

func TestErrorsCarryNoContent(t *testing.T) {
	secret := "hunter2-secret-value"
	for _, src := range []string{
		"a: &" + secret + "\n",
		"a: [" + secret + "]\n",
		"a: " + secret + ": " + secret + "\n",
		"a: \"" + secret + "\" extra\n",
		"a: " + secret + " # c\n",
		secret + "\n",
		secret + " x: y\n",
	} {
		_, err := Parse([]byte(src))
		if err == nil {
			t.Fatalf("%q must fail", src)
		}
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("error %q repeats file content", err)
		}
	}
}

func TestQuoteRoundTrip(t *testing.T) {
	for _, s := range []string{"", "plain", "a \"b\" c", `back\slash`, "two\nlines", "end\n", `\n literal`, "ünïcode ✓", "a: b # c", "'single'", "- dash", "[x]"} {
		if !ValidText(s) {
			t.Fatalf("%q must be valid text", s)
		}
		doc, err := Parse([]byte("k: " + Quote(s) + "\n"))
		if err != nil {
			t.Fatalf("%q: %v", s, err)
		}
		if got, _ := doc.String("k"); got != s {
			t.Fatalf("round trip of %q gave %q", s, got)
		}
	}
	for _, s := range []string{"a\tb", "a\x00b", "a\rb", "a\u2028b", "\xff", "a\u202eb", "a\u200bb", "a\u2066b", "a\u2060b", "a\x1bb"} {
		if ValidText(s) {
			t.Fatalf("%q must not be valid text", s)
		}
	}
}

func FuzzParse(f *testing.F) {
	seeds := []string{
		"", "a: b\n", "a: |\n  x\n  y\n", "a: >-\n  x\n\n  y\n", "m:\n  a: 'b'\n  c: \"d\\n\"\n",
		"a: &x 1\nb: *x\n", "- a\n", "a: [1\n", "a: \"\\u0041\"\n", "a: 'it''s'\n", "a:\n  b:\n    c: d\n",
		"\t", "a: |+\n\n\n", "# c\n\na: b # c\n", "---\na: b\n...\n", "a: x\r\nb: y\r\n",
		"---\nname: x\n---\nbody", "a: \xff\n", "a: |2\n x\n", strings.Repeat("a: b\n", 70),
	}
	for _, s := range seeds {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, src []byte) {
		head, body, err := Split(src)
		if err == nil && len(head)+len(body) > len(src) {
			t.Fatal("Split returned more bytes than it was given")
		}
		doc, err := Parse(src)
		if err != nil {
			var fe *Error
			if !errors.As(err, &fe) {
				t.Fatalf("error of type %T", err)
			}
			if len(src) <= MaxHeadBytes && fe.Line > strings.Count(string(src), "\n")+1 {
				t.Fatalf("line %d is outside the input", fe.Line)
			}
			return
		}
		if len(src) > MaxHeadBytes {
			t.Fatal("input over the cap was accepted")
		}
		if len(doc.Keys()) > MaxKeys {
			t.Fatal("more keys than the cap")
		}
		// Write every key, scalar and map entry back with Quote. The re-parse must give
		// exactly the same keys, in the same order, with the same values.
		var b strings.Builder
		for _, k := range doc.Keys() {
			if s, ok := doc.String(k); ok {
				if !ValidText(s) {
					t.Fatalf("accepted text of %s is not valid text", k)
				}
				b.WriteString(k + ": " + Quote(s) + "\n")
				continue
			}
			m, ok := doc.Map(k)
			if !ok || len(m) == 0 {
				t.Fatalf("key %s is neither a scalar nor a map with entries", k)
			}
			b.WriteString(k + ":\n")
			for _, mk := range doc.MapKeys(k) {
				if !ValidText(m[mk]) {
					t.Fatalf("accepted text of %s.%s is not valid text", k, mk)
				}
				b.WriteString("  " + mk + ": " + Quote(m[mk]) + "\n")
			}
		}
		again, err := Parse([]byte(b.String()))
		if err != nil {
			t.Fatalf("re-parse failed: %v", err)
		}
		if !reflect.DeepEqual(again.Keys(), doc.Keys()) {
			t.Fatalf("the key set changed: %v and %v", doc.Keys(), again.Keys())
		}
		for _, k := range doc.Keys() {
			if s, ok := doc.String(k); ok {
				if got, ok := again.String(k); !ok || got != s {
					t.Fatalf("round trip of key %s changed the value", k)
				}
				continue
			}
			m, _ := doc.Map(k)
			got, ok := again.Map(k)
			if !ok || !reflect.DeepEqual(got, m) || !reflect.DeepEqual(again.MapKeys(k), doc.MapKeys(k)) {
				t.Fatalf("round trip of map %s changed it", k)
			}
		}
	})
}
