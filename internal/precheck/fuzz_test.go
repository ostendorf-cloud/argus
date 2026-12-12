package precheck

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/core"
)

// gitQuote writes a path the way git does with the default quoting: a path with a control
// character, a quote, a backslash or a non-ASCII byte is quoted and escaped.
func gitQuote(s string) string {
	plain := true
	for i := 0; i < len(s); i++ {
		if c := s[i]; c < 0x20 || c == 0x7f || c == '"' || c == '\\' || c >= 0x80 {
			plain = false
			break
		}
	}
	if plain {
		return s
	}
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"':
			b.WriteString(`\"`)
		case c == '\\':
			b.WriteString(`\\`)
		case c == '\t':
			b.WriteString(`\t`)
		case c == '\n':
			b.WriteString(`\n`)
		case c == '\r':
			b.WriteString(`\r`)
		case c < 0x20 || c >= 0x7f:
			fmt.Fprintf(&b, `\%03o`, c)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// sidePath is a path of a '---' or '+++' line: git adds a tab after a path with a space.
func sidePath(prefix, p string) string {
	q := gitQuote(prefix + p)
	if strings.Contains(p, " ") && !strings.HasPrefix(q, `"`) {
		q += "\t"
	}
	return q
}

type entry struct {
	kind uint8
	a, b string
}

const kinds = 7

// render writes the diff that git prints for the entry.
func (e entry) render() string {
	a, b := e.a, e.b
	var s strings.Builder
	head := func(x, y string) { fmt.Fprintf(&s, "diff --git %s %s\n", gitQuote("a/"+x), gitQuote("b/"+y)) }
	switch e.kind % kinds {
	case 0: // modified
		head(a, a)
		s.WriteString("index 1111111..2222222 100644\n--- " + sidePath("a/", a) + "\n+++ " + sidePath("b/", a) + "\n@@ -1 +1 @@\n-old\n+new\n")
	case 1: // added
		head(a, a)
		s.WriteString("new file mode 100644\nindex 0000000..2222222\n--- /dev/null\n+++ " + sidePath("b/", a) + "\n@@ -0,0 +1 @@\n+new\n")
	case 2: // deleted
		head(a, a)
		s.WriteString("deleted file mode 100644\nindex 1111111..0000000\n--- " + sidePath("a/", a) + "\n+++ /dev/null\n@@ -1 +0,0 @@\n-old\n")
	case 3: // renamed, no content change
		head(a, b)
		s.WriteString("similarity index 100%\nrename from " + gitQuote(a) + "\nrename to " + gitQuote(b) + "\n")
	case 4: // copied with a change
		head(a, b)
		s.WriteString("similarity index 90%\ncopy from " + gitQuote(a) + "\ncopy to " + gitQuote(b) + "\nindex 1111111..2222222 100644\n--- " + sidePath("a/", a) + "\n+++ " + sidePath("b/", b) + "\n@@ -1 +1 @@\n-old\n+new\n")
	case 5: // mode change only
		head(a, a)
		s.WriteString("old mode 100644\nnew mode 100755\n")
	default: // binary
		head(a, a)
		s.WriteString("index 1111111..2222222 100644\nBinary files " + gitQuote("a/"+a) + " and " + gitQuote("b/"+a) + " differ\n")
	}
	return s.String()
}

// want is the file the parser must report for the entry.
func (e entry) want() File {
	switch e.kind % kinds {
	case 1:
		return File{NewPath: e.a, Status: StatusAdded}
	case 2:
		return File{OldPath: e.a, Status: StatusDeleted}
	case 3:
		return File{OldPath: e.a, NewPath: e.b, Status: StatusRenamed}
	case 4:
		return File{OldPath: e.a, NewPath: e.b, Status: StatusAdded}
	default:
		return File{OldPath: e.a, NewPath: e.a, Status: StatusModified}
	}
}

// scopePaths are the paths the scope check must look at for the entry.
func (e entry) scopePaths() []string {
	switch e.kind % kinds {
	case 3:
		if e.a == e.b {
			return []string{e.a}
		}
		return []string{e.a, e.b}
	case 4:
		return []string{e.b}
	default:
		return []string{e.a}
	}
}

func validName(s string) bool {
	return s != "" && !strings.ContainsRune(s, 0) && !strings.HasSuffix(s, "\t") && !strings.HasSuffix(s, " ")
}

// FuzzRenderedDiff renders entries the way git does, parses them again and checks that the
// parser reports exactly the paths that went in and that the scope check names every path
// outside the planned prefix.
func FuzzRenderedDiff(f *testing.F) {
	f.Add(uint8(0), "internal/foo/a.go", "", uint8(3), "docs/a b/c", "internal/foo/b.go", "internal/foo")
	f.Add(uint8(4), "a b/x", "y b/z", uint8(5), "caf\xc3\xa9/\"q\".txt", "", "a b")
	f.Add(uint8(3), "tab\tname\nnl", "new\\name", uint8(6), "x b/x b/x", "", "x")
	f.Add(uint8(2), "internal/foo/../../etc/passwd", "", uint8(1), "internal/foo/../x", "", "internal/foo")
	f.Add(uint8(1), "Internal/Foo/a.go", "", uint8(0), "internal//foo/a.go", "", "internal/foo")
	f.Fuzz(func(t *testing.T, k1 uint8, a1, b1 string, k2 uint8, a2, b2, prefix string) {
		es := []entry{{k1, a1, b1}, {k2, a2, b2}}
		var raw strings.Builder
		for _, e := range es {
			if !validName(e.a) || !validName(e.b) && e.kind%kinds >= 3 && e.kind%kinds <= 4 {
				t.Skip()
			}
			if base := path.Base(e.a); lockManifests[base] != "" {
				t.Skip()
			}
			if base := path.Base(e.b); lockManifests[base] != "" {
				t.Skip()
			}
			raw.WriteString(e.render())
		}
		d, err := Parse(raw.String())
		if err != nil {
			t.Fatalf("a diff in the format of git is refused: %v\n%s", err, raw.String())
		}
		if len(d.Files) != len(es) {
			t.Fatalf("got %d files, want %d\n%s", len(d.Files), len(es), raw.String())
		}
		for i, e := range es {
			w, g := e.want(), d.Files[i]
			if g.OldPath != w.OldPath || g.NewPath != w.NewPath || g.Status != w.Status {
				t.Fatalf("entry %d: got %q -> %q %s, want %q -> %q %s\n%s", i, g.OldPath, g.NewPath, g.Status, w.OldPath, w.NewPath, w.Status, raw.String())
			}
		}

		pl := path.Clean(strings.TrimSpace(prefix))
		if strings.TrimSpace(prefix) == "" {
			t.Skip()
		}
		var wantOut []string
		for _, e := range es {
			for _, p := range e.scopePaths() {
				clean := p == path.Clean(p) && !strings.HasPrefix(p, "/") && p != ".." && !strings.HasPrefix(p, "../")
				in := pl == "." || p == pl || strings.HasPrefix(p, pl+"/")
				if !clean || !in {
					wantOut = append(wantOut, p)
				}
			}
		}
		var gotOut []string
		for _, fd := range checkScope(d, []string{prefix}) {
			gotOut = append(gotOut, fd.File)
		}
		if fmt.Sprint(gotOut) != fmt.Sprint(wantOut) {
			t.Fatalf("scope %q: reported %q, want %q\n%s", prefix, gotOut, wantOut, raw.String())
		}
	})
}

// FuzzParseRaw feeds arbitrary text to the parser and the checks. A refusal stays a refusal
// after a harmless change, an accepted diff never holds a path the scope check cannot see, and
// nothing panics.
func FuzzParseRaw(f *testing.F) {
	entries, _ := filepath.Glob(filepath.Join("testdata", "*.diff"))
	for _, p := range entries {
		if b, err := os.ReadFile(p); err == nil {
			f.Add(string(b))
		}
	}
	f.Add("diff --git a/x b/x\nrename from x\nrename to y\ndeleted file mode 100644\n")
	f.Add("diff --git a/x b/x\ndeleted file mode 100644\n--- a/x\n+++ b/../../y\n@@ -1 +0,0 @@\n-a\n")
	f.Add("diff --git a/a b/a\nnew file mode 100644\n--- a/secret\n+++ b/a\n@@ -0,0 +1 @@\n+x\n")
	f.Add("diff --git a/\xff b/\xff\nold mode 100644\nnew mode 100755\n")
	f.Add("diff --git \"a/\\t\" \"b/\\t\"\nBinary files a/x and b/x differ\n")
	f.Fuzz(func(t *testing.T, raw string) {
		d, err := Parse(raw)
		if err != nil {
			if r := CheckRaw(raw, Plan{Paths: []string{"."}}); r.Gate == core.GateGreen || r.Gate == core.GateRed {
				t.Fatalf("a diff that does not parse gave gate %s", r.Gate)
			}
			return
		}
		if len(d.Files) == 0 {
			t.Fatal("accepted diff without files")
		}
		binary := false
		for _, fd := range d.Files {
			if fd.Path() == "" {
				t.Fatal("file without a path")
			}
			if fd.Status == StatusDeleted && fd.NewPath != "" {
				t.Fatal("deleted file with a new path")
			}
			if fd.Status == StatusRenamed && (fd.OldPath == "" || fd.NewPath == "") {
				t.Fatal("rename without both paths")
			}
			binary = binary || fd.Binary
		}
		if !binary {
			if _, err := Parse(raw + "\nzz-not-a-diff-line\n"); err == nil && !strings.HasSuffix(strings.TrimRight(raw, "\n"), "\\") {
				t.Fatalf("garbage after an accepted diff is accepted")
			}
		}
		// With the whole repository in scope, only an odd path may leave a scope finding.
		scope := checkScope(d, []string{"."})
		odd := map[string]bool{}
		for _, fd := range scope {
			odd[fd.File] = true
		}
		for _, fd := range d.Files {
			for _, p := range uniquePaths(fd) {
				if clean := isCleanRelative(p); odd[p] == clean {
					t.Fatalf("path %q: clean=%v reported=%v", p, clean, odd[p])
				}
			}
		}
		rep := Check(d, Plan{Paths: []string{"internal"}, Limits: core.DefaultLimits()})
		for _, fd := range rep.Findings {
			if fd.Severity == "" {
				t.Fatal("finding without severity")
			}
		}
	})
}

// FuzzCheckAttached must never accept text that is not byte for byte the attached content.
func FuzzCheckAttached(f *testing.F) {
	f.Add("# T\n\nbody\n", "# T\n\nbody\n", "100644", false)
	f.Add("a\n", "a\r\n", "100644", true)
	f.Add("a\n", "a\n", "100755", false)
	f.Fuzz(func(t *testing.T, content, added, mode string, cr bool) {
		if strings.ContainsAny(mode, "\r\n") || strings.ContainsAny(content, "\x00") {
			t.Skip()
		}
		lines := strings.Split(strings.TrimSuffix(added, "\n"), "\n")
		var diff strings.Builder
		diff.WriteString("diff --git a/docs/decisions/0001-x.md b/docs/decisions/0001-x.md\nnew file mode " + mode + "\nindex 0000000..2222222\n--- /dev/null\n+++ b/docs/decisions/0001-x.md\n")
		diff.WriteString("@@ -0,0 +1," + strconv.Itoa(len(lines)) + " @@\n")
		for _, l := range lines {
			if strings.ContainsAny(l, "\r") {
				t.Skip()
			}
			diff.WriteString("+" + l)
			if cr {
				diff.WriteString("\r")
			}
			diff.WriteString("\n")
		}
		d, err := Parse(diff.String())
		if err != nil {
			return
		}
		got := CheckAttached(d, []Attached{{Target: "docs/decisions", Slug: "x", Content: content}}, nil)
		if len(got) == 0 {
			want := strings.Join(lines, "\n") + "\n"
			if want != content || mode != "100644" || cr || added == "" {
				t.Fatalf("accepted %q for content %q with mode %q cr=%v", added, content, mode, cr)
			}
		}
	})
}

// TestParseLinear measures the parser and the checks with doubling sizes. A quadratic step
// would make the largest run take far longer than a linear one.
func TestParseLinear(t *testing.T) {
	build := func(n int) string {
		var b strings.Builder
		for i := range n {
			dir := "d" + strconv.Itoa(i)
			fmt.Fprintf(&b, "diff --git a/%s/go.sum b/%s/go.sum\nindex 1111111..2222222 100644\n--- a/%s/go.sum\n+++ b/%s/go.sum\n@@ -1 +1 @@\n-a\n+b\n", dir, dir, dir, dir)
		}
		return b.String()
	}
	run := func(n int) time.Duration {
		raw := build(n)
		return bestOf(3, func() {
			r := CheckRaw(raw, Plan{Paths: []string{"."}, Limits: core.DefaultLimits()})
			if r.Gate == core.GateUnavailable {
				t.Fatalf("unavailable: %s", r.Reason)
			}
		})
	}
	small, large := run(4000), run(16000)
	requireNotSuperlinear(t, small, large, "checks of many files")
}

// bestOf runs f n times and returns the shortest time. A busy machine slows single runs, and
// the shortest one is the least disturbed.
func bestOf(n int, f func()) time.Duration {
	best := time.Duration(1<<63 - 1)
	for range n {
		start := time.Now()
		f()
		if d := time.Since(start); d < best {
			best = d
		}
	}
	return best
}

// requireNotSuperlinear compares the time for an input of size n with the time for 4n. Linear
// work takes about 4 times as long and quadratic work about 16 times. A factor of 12 leaves
// room for a loaded machine and still fails a quadratic step. The small slack covers timer
// resolution for very short runs.
func requireNotSuperlinear(t *testing.T, small, large time.Duration, what string) {
	t.Helper()
	if large > small*12+5*time.Millisecond {
		t.Fatalf("%s: %v for the size n and %v for 4n, more than 12 times", what, small, large)
	}
}

// TestParseOneLongLine checks a diff with one huge line and one huge path.
func TestParseOneLongLine(t *testing.T) {
	run := func(size int) time.Duration {
		long := strings.Repeat("a", size)
		raw := "diff --git a/" + long + " b/" + long + "\n--- a/" + long + "\n+++ b/" + long + "\n@@ -1 +1 @@\n-" + long + "\n+" + long + "\n"
		return bestOf(3, func() {
			if _, err := Parse(raw); err != nil {
				t.Fatal(err)
			}
		})
	}
	requireNotSuperlinear(t, run(1<<20), run(4<<20), "a long line")
}
