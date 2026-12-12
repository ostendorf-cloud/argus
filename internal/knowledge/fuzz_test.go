package knowledge

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"path"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func gunzipForSeed(f *testing.F, gz []byte) []byte {
	f.Helper()
	r, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		f.Fatal(err)
	}
	raw, err := io.ReadAll(r)
	if err != nil {
		f.Fatal(err)
	}
	return raw
}

func gzipBytes(raw []byte) []byte {
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	_, _ = w.Write(raw)
	_ = w.Close()
	return buf.Bytes()
}

// FuzzReadTarInvariants feeds arbitrary tar bytes through the archive reader, the validator and
// the bundle builder. It adds to FuzzReadTar: no two paths that differ only in case, no file
// below a file, names that stay in the read areas, the same answer when the archive is read
// again and the same bundle from two builds.
func FuzzReadTarInvariants(f *testing.F) {
	f.Add(gunzipForSeed(f, makeTar(f,
		dir(wrap),
		file(wrap+"argus.yaml", "version: 1\n"),
		file(wrap+"AGENTS.md", "# Rules\n"),
		dir(wrap+"skills/"),
		file(wrap+"skills/go/SKILL.md", "---\nname: go\ndescription: Go style\n---\nbody\n"),
		entry{name: wrap + "tools/claude/hooks/guard.sh", typ: tar.TypeReg, body: "exit 0", mode: 0o755},
		file(wrap+"decisions/0001-first.md", "record"),
		file(wrap+"repositories/acme/web/AGENTS.md", "rules"),
	)))
	f.Add(gunzipForSeed(f, makeTar(f,
		file(wrap+"../x", "x"),
		file(wrap+"skills/Go/SKILL.md", "x"),
		file(wrap+"skills/go/SKILL.md", "x"),
		entry{name: wrap + "skills/a/SKILL.md", typ: tar.TypeSymlink, link: "/etc/passwd"},
		entry{name: wrap + "skills/a/dev", typ: tar.TypeChar},
		file(wrap+"a\xffb", "x"),
		file(wrap+"skills", "x"),
	)))
	f.Add([]byte{})
	f.Add(bytes.Repeat([]byte{0}, 1024))
	f.Fuzz(func(t *testing.T, raw []byte) {
		gz := gzipBytes(raw)
		tree, ps, err := ReadTarball(bytes.NewReader(gz))
		if err != nil {
			if len(tree.Files) != 0 || len(tree.Exec) != 0 {
				t.Fatal("an error comes with files")
			}
			return
		}
		if len(ps) > MaxProblems+1 {
			t.Fatalf("%d problems", len(ps))
		}
		var total int
		folded := map[string]string{}
		for p, body := range tree.Files {
			total += len(body)
			segs := strings.Split(p, "/")
			for _, s := range segs {
				if s == "" || s == "." || s == ".." || len(s) > MaxPathComponent || !isAlnum(s[0]) {
					t.Fatalf("unsafe path %q", p)
				}
			}
			if !utf8.ValidString(p) || !safePath(p) || len(p) > MaxPathBytes || path.Clean(p) != p {
				t.Fatalf("unsafe path %q", p)
			}
			if !relevantTop(segs[0]) {
				t.Fatalf("path %q outside the read areas", p)
			}
			if prev, ok := folded[strings.ToLower(p)]; ok {
				t.Fatalf("%q and %q differ only in case", prev, p)
			}
			folded[strings.ToLower(p)] = p
			for i := 1; i < len(segs); i++ {
				if _, ok := tree.Files[strings.Join(segs[:i], "/")]; ok {
					t.Fatalf("%q lies below a file", p)
				}
			}
		}
		if total > MaxTarballExtracted || len(tree.Files) > MaxTarballEntries {
			t.Fatalf("caps broken: %d bytes, %d files", total, len(tree.Files))
		}
		for p := range tree.Exec {
			if _, ok := tree.Files[p]; !ok {
				t.Fatalf("exec bit of a missing file %q", p)
			}
		}
		tree2, ps2, err2 := ReadTarball(bytes.NewReader(gz))
		if err2 != nil || len(tree2.Files) != len(tree.Files) || len(ps2) != len(ps) {
			t.Fatal("a second read gives another answer")
		}
		st, vps := Validate(tree)
		if !HasErrors(ps) && !HasErrors(vps) {
			_, _, h1, e1 := Build(tree)
			_, _, h2, e2 := Build(tree)
			if (e1 == nil) != (e2 == nil) || h1 != h2 {
				t.Fatal("two builds of one tree differ")
			}
			_ = st
		}
	})
}

// FuzzReadTarballRefusesLinks adds one entry of an unsafe kind to a clean archive. The state
// must turn invalid, whatever name the entry has inside the read areas.
func FuzzReadTarballRefusesLinks(f *testing.F) {
	f.Add("skills/a/SKILL.md", uint8(0))
	f.Add("tools/claude/settings.json", uint8(1))
	f.Add("decisions/0001-x.md", uint8(2))
	f.Add("repositories/o/n/AGENTS.md", uint8(3))
	f.Fuzz(func(t *testing.T, name string, kind uint8) {
		types := []byte{tar.TypeSymlink, tar.TypeLink, tar.TypeChar, tar.TypeBlock, tar.TypeFifo}
		typ := types[int(kind)%len(types)]
		segs := strings.Split(name, "/")
		if len(segs) < 2 || !relevantTop(segs[0]) || !safePath(name) {
			t.Skip()
		}
		base := []entry{file(wrap+"argus.yaml", "version: 1\n")}
		clean, ps, err := read2(t, base...)
		if err != nil || HasErrors(ps) || len(clean.Files) != 1 {
			t.Fatalf("base archive: %v %v", err, ps)
		}
		bad := append(base, entry{name: wrap + name, typ: typ, link: "../../etc/passwd"})
		tree, ps, err := read2(t, bad...)
		if err != nil {
			return
		}
		if _, ok := tree.Files[name]; ok {
			t.Fatalf("a link or device entry %q is kept as a file", name)
		}
		if !HasErrors(ps) && len(segs) > 2 {
			t.Fatalf("entry %q of type %c gave no error", name, typ)
		}
	})
}

func read2(t *testing.T, entries ...entry) (Tree, []Problem, error) {
	t.Helper()
	return ReadTarball(bytes.NewReader(makeTar(t, entries...)))
}

// TestReadTarballStopsAtTheExpansionCap reads a stream that unpacks to far more than the cap.
// The read must stop at the cap and not at the end of the stream.
func TestReadTarballStopsAtTheExpansionCap(t *testing.T) {
	// A stream of four times the size must take about as long: the read stops at the cap.
	read := func(mib int) time.Duration {
		var buf bytes.Buffer
		w := gzip.NewWriter(&buf)
		var tb bytes.Buffer
		tw := tar.NewWriter(&tb)
		if err := tw.WriteHeader(&tar.Header{Name: wrap + "decisions/0001-a.md", Typeflag: tar.TypeReg, Mode: 0o644, Size: 1 << 30}); err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write(tb.Bytes())
		zeros := make([]byte, 1<<20)
		for range mib {
			_, _ = w.Write(zeros)
		}
		_ = w.Close()
		return bestOf(3, func() {
			_, ps, err := ReadTarball(bytes.NewReader(buf.Bytes()))
			if err == nil && !HasErrors(ps) {
				t.Fatal("an entry of 1 GiB is accepted")
			}
		})
	}
	requireNotSuperlinear(t, read(40), read(160), "the expansion cap")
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

func TestReadTarballRefusesVeryDeepPaths(t *testing.T) {
	deep := wrap + strings.Repeat("a/", MaxPathDepth) + "f"
	_, ps, err := read2(t, file(deep, "x"))
	if err != nil || !HasErrors(ps) || !strings.Contains(ps[0].Message, "40 segments") {
		t.Fatalf("err %v problems %v", err, ps)
	}
	ok := wrap + strings.Repeat("a/", MaxPathDepth-3) + "f"
	if _, ps, err := read2(t, file(ok, "x")); err != nil || HasErrors(ps) {
		t.Fatalf("err %v problems %v", err, ps)
	}
}

// TestReadTarballDeepPathsAreFast reads the largest number of entries with the longest paths.
// The work per entry grows with the depth of the path, so this is the worst case of the reader.
func TestReadTarballDeepPathsAreFast(t *testing.T) {
	tail := func(i int) string {
		return string(rune('a'+i%26)) + string(rune('a'+i/26%26)) + string(rune('a'+i/676%26))
	}
	shapes := map[string]func(i int) string{
		"shared parents":   func(i int) string { return strings.Repeat("a/", MaxPathDepth-3) + tail(i) },
		"distinct parents": func(i int) string { return tail(i) + "/" + strings.Repeat("a/", MaxPathDepth-4) + "f" },
	}
	for name, shape := range shapes {
		t.Run(name, func(t *testing.T) {
			read := func(count int) time.Duration {
				var entries []entry
				for i := range count {
					entries = append(entries, file(wrap+shape(i), ""))
				}
				data := makeTar(t, entries...)
				return bestOf(3, func() {
					if _, _, err := ReadTarball(bytes.NewReader(data)); err != nil {
						t.Fatal(err)
					}
				})
			}
			// The largest allowed archive has four times the entries of the small one.
			requireNotSuperlinear(t, read((MaxTarballEntries-1)/4), read(MaxTarballEntries-1), "deep paths")
		})
	}
}
