package knowledge

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

type entry struct {
	name string
	typ  byte
	body string
	mode int64
	link string
}

func file(name, body string) entry {
	return entry{name: name, typ: tar.TypeReg, body: body, mode: 0o644}
}
func dir(name string) entry { return entry{name: name, typ: tar.TypeDir, mode: 0o755} }

func makeTar(t testing.TB, entries ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeXGlobalHeader, Name: "pax_global_header", PAXRecords: map[string]string{"comment": "0123456789abcdef"}}); err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Typeflag: e.typ, Mode: e.mode, Linkname: e.link, Size: int64(len(e.body))}
		if e.typ != tar.TypeReg {
			h.Size = 0
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatalf("%q: %v", e.name, err)
		}
		if e.typ == tar.TypeReg {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

const wrap = "owner-repo-abc123/"

func read(t *testing.T, entries ...entry) (Tree, []Problem, error) {
	t.Helper()
	return ReadTarball(bytes.NewReader(makeTar(t, entries...)))
}

func TestReadTarball(t *testing.T) {
	tree, ps, err := read(t,
		dir(wrap),
		file(wrap+"argus.yaml", "version: 1\n"),
		file(wrap+"AGENTS.md", "# Rules\n"),
		file(wrap+"README.md", "ignored"),
		dir(wrap+"skills/"),
		dir(wrap+"skills/go/"),
		file(wrap+"skills/go/SKILL.md", "skill"),
		entry{name: wrap + "skills/go/run.sh", typ: tar.TypeReg, body: "#!/bin/sh", mode: 0o755},
		file(wrap+"skills/go/refs/a.md", "ref"),
		file(wrap+"tools/claude/settings.json", "{}"),
		entry{name: wrap + "tools/claude/hooks/guard.sh", typ: tar.TypeReg, body: "exit 0", mode: 0o755},
		file(wrap+"tools/codex/config.toml", "x = 1"),
		file(wrap+"decisions/0001-first.md", "record"),
		file(wrap+"web/src/app.vue", "outside"),
		file("loose-file-outside-wrapper", "x"),
	)
	if err != nil || len(ps) != 0 {
		t.Fatalf("err %v problems %v", err, ps)
	}
	want := []string{"argus.yaml", "AGENTS.md", "skills/go/SKILL.md", "skills/go/run.sh", "skills/go/refs/a.md", "tools/claude/settings.json", "tools/claude/hooks/guard.sh", "tools/codex/config.toml", "decisions/0001-first.md"}
	if len(tree.Files) != len(want) {
		t.Fatalf("files = %v", keys(tree.Files))
	}
	for _, p := range want {
		if _, ok := tree.Files[p]; !ok {
			t.Errorf("missing %s", p)
		}
	}
	if string(tree.Files["AGENTS.md"]) != "# Rules\n" {
		t.Fatalf("content = %q", tree.Files["AGENTS.md"])
	}
	if !tree.Exec["skills/go/run.sh"] || !tree.Exec["tools/claude/hooks/guard.sh"] || tree.Exec["AGENTS.md"] {
		t.Fatalf("exec bits = %v", tree.Exec)
	}
}

func keys(m map[string][]byte) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestReadTarballProblems(t *testing.T) {
	tests := []struct {
		name    string
		entries []entry
		msg     string
		path    string
		warning bool
	}{
		{name: "parent traversal", entries: []entry{file(wrap+"../x", "x")}, msg: "unsafe path"},
		{name: "traversal inside", entries: []entry{file(wrap+"skills/../../x", "x")}, msg: "unsafe path"},
		{name: "absolute path", entries: []entry{file("/etc/passwd", "x")}, msg: "absolute"},
		{name: "backslash", entries: []entry{file(wrap+"skills\\x", "x")}, msg: "backslash"},
		{name: "invalid utf8", entries: []entry{file(wrap+"a\xffb", "x")}, msg: "UTF-8"},
		{name: "empty segment", entries: []entry{file(wrap+"a//b", "x")}, msg: "empty, . or .. segment"},
		{name: "dot segment", entries: []entry{file(wrap+"./a", "x")}, msg: "empty, . or .. segment"},
		{name: "long component", entries: []entry{file(wrap+strings.Repeat("a", 256), "x")}, msg: "longer than 255"},
		{name: "long path", entries: []entry{file(wrap+strings.Repeat("a/", 600)+"a", "x")}, msg: "empty or too long"},
		{name: "case fold duplicate", entries: []entry{file(wrap+"skills/Go/SKILL.md", "x"), file(wrap+"skills/go/SKILL.md", "x")}, msg: "only in case", path: "skills/go/SKILL.md"},
		{name: "case fold duplicate of a directory", entries: []entry{dir(wrap + "Skills/"), file(wrap+"skills/a/SKILL.md", "x")}, msg: "only in case"},
		{name: "same path twice", entries: []entry{file(wrap+"AGENTS.md", "1"), file(wrap+"AGENTS.md", "2")}, msg: "appears twice", path: "AGENTS.md"},
		{name: "symlink in skills", entries: []entry{{name: wrap + "skills/a/SKILL.md", typ: tar.TypeSymlink, link: "/etc/passwd"}}, msg: "symbolic link", path: "skills/a/SKILL.md"},
		{name: "symlink to a directory in skills", entries: []entry{{name: wrap + "skills/a", typ: tar.TypeSymlink, link: "../x"}}, msg: "symbolic link"},
		{name: "hard link in tools", entries: []entry{{name: wrap + "tools/claude/settings.json", typ: tar.TypeLink, link: wrap + "AGENTS.md"}}, msg: "hard link"},
		{name: "symlink AGENTS.md", entries: []entry{{name: wrap + "AGENTS.md", typ: tar.TypeSymlink, link: "x"}}, msg: "symbolic link", path: "AGENTS.md"},
		{name: "symlink argus.yaml", entries: []entry{{name: wrap + "argus.yaml", typ: tar.TypeSymlink, link: "x"}}, msg: "symbolic link"},
		{name: "symlink in decisions", entries: []entry{{name: wrap + "decisions/0001-a.md", typ: tar.TypeSymlink, link: "x"}}, msg: "symbolic link"},
		{name: "device in skills", entries: []entry{{name: wrap + "skills/a/dev", typ: tar.TypeChar}}, msg: "device"},
		{name: "fifo in skills", entries: []entry{{name: wrap + "skills/a/pipe", typ: tar.TypeFifo}}, msg: "device"},
		{name: "AGENTS.md as directory", entries: []entry{dir(wrap + "AGENTS.md/")}, msg: "must be a regular file"},
		{name: "skills as file", entries: []entry{file(wrap+"skills", "x")}, msg: "must be a directory"},
		{name: "file in skills directory", entries: []entry{file(wrap+"skills/README.md", "x")}, msg: "only skill directories", warning: true},
		{name: "SKILL.md over its cap", entries: []entry{file(wrap+"skills/a/SKILL.md", strings.Repeat("a", MaxSkillFile+1))}, msg: "larger than 64 KiB"},
		{name: "AGENTS.md over its cap", entries: []entry{file(wrap+"AGENTS.md", strings.Repeat("a", MaxInstructions+1))}, msg: "larger than 32 KiB"},
		{name: "settings over its cap", entries: []entry{file(wrap+"tools/claude/settings.json", strings.Repeat("a", MaxSettingsFile+1))}, msg: "larger than 64 KiB"},
		{name: "hook over its cap", entries: []entry{file(wrap+"tools/claude/hooks/a.sh", strings.Repeat("a", MaxHookFile+1))}, msg: "larger than 64 KiB"},
		{name: "record over its cap", entries: []entry{file(wrap+"decisions/0001-a.md", strings.Repeat("a", MaxRecordFile+1))}, msg: "larger than 64 KiB"},
		{name: "manifest over its cap", entries: []entry{file(wrap+"argus.yaml", strings.Repeat("a", MaxManifest+1))}, msg: "larger than 8 KiB"},
		{name: "nested hook", entries: []entry{file(wrap+"tools/claude/hooks/sub/a.sh", "x")}, msg: "directly in"},
		{name: "stray file in decisions", entries: []entry{file(wrap+"decisions/notes.txt", "x")}, msg: "decisions/NNNN-slug.md", warning: true},
		{name: "skill too deep", entries: []entry{file(wrap+"skills/a/b/c/d/e.md", "x")}, msg: "deeper than 3"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tree, ps, err := read(t, tc.entries...)
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, p := range ps {
				if strings.Contains(p.Message, tc.msg) && (tc.path == "" || p.Path == tc.path) && p.Warning == tc.warning {
					found = true
				}
			}
			if !found {
				t.Fatalf("want a problem with %q, got %v", tc.msg, ps)
			}
			if !tc.warning && !HasErrors(ps) {
				t.Fatal("the state must be invalid")
			}
			// The entry that broke a rule never reaches the tree.
			for p := range tree.Files {
				if strings.Contains(p, "..") || strings.HasPrefix(p, "/") {
					t.Fatalf("tree holds the unsafe path %q", p)
				}
			}
			if tc.path != "" && tc.name != "case fold duplicate" && tc.name != "same path twice" {
				if _, ok := tree.Files[tc.path]; ok {
					t.Fatalf("tree holds %s although it was rejected", tc.path)
				}
			}
		})
	}
}

func TestSplitArchivePath(t *testing.T) {
	// The tar writer cannot encode some of these, so the check is tested on its own.
	for name, bad := range map[string]int{
		"a/b":                           -1,
		"a/b/":                          -1,
		"":                              0,
		"/":                             0,
		"a\x00b":                        2,
		"a\\b":                          2,
		"\xff/a":                        1,
		"/a/b":                          3,
		"a/../b":                        4,
		"a/./b":                         4,
		"a//b":                          4,
		"..":                            4,
		strings.Repeat("a", 256) + "/b": 5,
	} {
		if _, got := splitArchivePath(name); got != bad {
			t.Errorf("splitArchivePath(%q) = %d, want %d", name, got, bad)
		}
	}
}

func TestReadTarballProblemsDoNotLeakContent(t *testing.T) {
	_, ps, err := read(t, file(wrap+"../secret-name", "secret-content"), file(wrap+"skills/x/y", strings.Repeat("secret-content", MaxSkillDirBytes)))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ps {
		if strings.Contains(p.String(), "secret") {
			t.Fatalf("problem repeats content: %v", p)
		}
	}
}

func TestReadTarballEntryCountCap(t *testing.T) {
	var es []entry
	for i := 0; i <= MaxTarballEntries; i++ {
		es = append(es, file(wrap+"x/"+itoa(i), ""))
	}
	_, _, err := read(t, es...)
	if !errors.Is(err, ErrLimit) || !strings.Contains(err.Error(), "3000") {
		t.Fatalf("err = %v, want ErrLimit", err)
	}
	// Exactly at the cap is fine. The global header and the wrapper count as entries.
	_, _, err = read(t, es[:MaxTarballEntries-1]...)
	if err != nil {
		t.Fatal(err)
	}
}

func itoa(i int) string {
	const digits = "0123456789"
	if i == 0 {
		return "0"
	}
	var b []byte
	for ; i > 0; i /= 10 {
		b = append([]byte{digits[i%10]}, b...)
	}
	return string(b)
}

func TestReadTarballSizeCaps(t *testing.T) {
	// A bomb: 40 MiB of zeros inside one entry that is skipped. It compresses to a few KiB.
	zeros := strings.Repeat("\x00", 1<<20)
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for i := 0; i < 40; i++ {
		if err := tw.WriteHeader(&tar.Header{Name: wrap + "big/" + itoa(i), Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(zeros))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(zeros)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if buf.Len() > MaxTarballCompressed {
		t.Fatalf("test archive is %d bytes, it must be small", buf.Len())
	}
	counting := &countReader{r: bytes.NewReader(buf.Bytes())}
	if _, _, err := ReadTarball(counting); !errors.Is(err, ErrLimit) || !strings.Contains(err.Error(), "20 MiB") {
		t.Fatalf("err = %v, want the unpacked size cap", err)
	}

	// Compressed over the cap: random data does not compress.
	random := make([]byte, MaxTarballCompressed+1<<20)
	state := uint64(88172645463325252)
	for i := range random {
		state ^= state << 13
		state ^= state >> 7
		state ^= state << 17
		random[i] = byte(state)
	}
	counting = &countReader{r: bytes.NewReader(makeTar(t, file(wrap+"skills/a/blob", string(random[:MaxSkillDirBytes])), file(wrap+"x/1", string(random)), file(wrap+"x/2", string(random[:3<<20]))))}
	if _, _, err := ReadTarball(counting); !errors.Is(err, ErrLimit) {
		t.Fatalf("err = %v, want ErrLimit", err)
	}
	if counting.n > MaxTarballCompressed+4096 {
		t.Fatalf("read %d bytes of the source, the cap is %d", counting.n, MaxTarballCompressed)
	}
}

type countReader struct {
	r io.Reader
	n int
}

func (c *countReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

func TestReadTarballSkillDirCaps(t *testing.T) {
	var es []entry
	for i := 0; i <= MaxSkillDirFiles; i++ {
		es = append(es, file(wrap+"skills/a/f"+itoa(i), "x"))
	}
	_, ps, err := read(t, es...)
	if err != nil || !hasMessage(ps, "more than 20 files") {
		t.Fatalf("err %v problems %v", err, ps)
	}

	chunk := strings.Repeat("a", 200<<10)
	_, ps, err = read(t, file(wrap+"skills/a/1", chunk), file(wrap+"skills/a/2", chunk), file(wrap+"skills/a/3", chunk))
	if err != nil || !hasMessage(ps, "larger than") {
		t.Fatalf("err %v problems %v", err, ps)
	}

	es = es[:0]
	for i := 0; i <= MaxSkillsPerState; i++ {
		es = append(es, file(wrap+"skills/s"+itoa(i)+"/SKILL.md", "x"))
	}
	_, ps, err = read(t, es...)
	if err != nil || !hasMessage(ps, "more than 200 skills") {
		t.Fatalf("err %v problems %v", err, ps)
	}

	es = es[:0]
	for i := 0; i <= MaxHookFiles; i++ {
		es = append(es, file(wrap+"tools/claude/hooks/h"+itoa(i), "x"))
	}
	_, ps, err = read(t, es...)
	if err != nil || !hasMessage(ps, "more than 10 hook files") {
		t.Fatalf("err %v problems %v", err, ps)
	}

	es = es[:0]
	for i := 0; i <= MaxRecordFiles; i++ {
		es = append(es, file(wrap+"decisions/"+pad4(i+1)+"-a.md", "x"))
	}
	_, ps, err = read(t, es...)
	if err != nil || !hasMessage(ps, "more than 500 decision records") {
		t.Fatalf("err %v problems %v", err, ps)
	}
}

func pad4(i int) string {
	s := itoa(i)
	return strings.Repeat("0", 4-len(s)) + s
}

func hasMessage(ps []Problem, sub string) bool {
	for _, p := range ps {
		if strings.Contains(p.Message, sub) {
			return true
		}
	}
	return false
}

func TestReadTarballBroken(t *testing.T) {
	good := makeTar(t, file(wrap+"AGENTS.md", "x"))
	tests := []struct {
		name string
		in   io.Reader
		msg  string
	}{
		{name: "not gzip", in: strings.NewReader("plain text"), msg: "not gzip"},
		{name: "empty", in: strings.NewReader(""), msg: "not gzip"},
		{name: "truncated", in: bytes.NewReader(good[:len(good)-12]), msg: "not a valid tar"},
		{name: "read error", in: io.MultiReader(bytes.NewReader(good[:20]), iotest.ErrReader(errors.New("boom"))), msg: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := ReadTarball(tc.in)
			if err == nil || !strings.Contains(err.Error(), tc.msg) {
				t.Fatalf("err = %v, want %q", err, tc.msg)
			}
		})
	}
}

func TestReadTarballProblemCap(t *testing.T) {
	var es []entry
	for i := 0; i < 500; i++ {
		es = append(es, file(wrap+"../"+itoa(i), "x"))
	}
	_, ps, err := read(t, es...)
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) > MaxProblems+1 || !strings.Contains(ps[len(ps)-1].Message, "more problems") {
		t.Fatalf("got %d problems, the last is %v", len(ps), ps[len(ps)-1])
	}
}

func FuzzReadTarball(f *testing.F) {
	seed := func(es ...entry) { f.Add(makeTar(f, es...)) }
	seed()
	seed(file(wrap+"argus.yaml", "version: 1\n"), file(wrap+"AGENTS.md", "x"), file(wrap+"skills/a/SKILL.md", "---\nname: a\ndescription: d\n---\n"))
	seed(file(wrap+"../x", "x"), file("/abs", "x"), file(wrap+"a\\b", "x"))
	seed(entry{name: wrap + "skills/a", typ: tar.TypeSymlink, link: "/etc"}, entry{name: wrap + "tools/x", typ: tar.TypeLink, link: "y"})
	seed(file(wrap+"skills/A/SKILL.md", "x"), file(wrap+"skills/a/SKILL.md", "x"))
	seed(file(wrap+"tools/claude/settings.json", "{}"), entry{name: wrap + "tools/claude/hooks/h.sh", typ: tar.TypeReg, body: "x", mode: 0o755})
	seed(file(wrap+"decisions/0001-a.md", "x"), dir(wrap+"decisions/"))
	f.Add([]byte("not gzip"))
	f.Add([]byte{})
	f.Add([]byte{0x1f, 0x8b, 0x08, 0, 0, 0, 0, 0, 0, 0xff})
	f.Fuzz(checkTarball)
}

// FuzzReadTar feeds raw tar bytes, compressed by the test, so the fuzzer reaches the entry
// rules without having to produce a valid gzip stream first.
func FuzzReadTar(f *testing.F) {
	seed := func(es ...entry) {
		gz, err := gzip.NewReader(bytes.NewReader(makeTar(f, es...)))
		if err != nil {
			f.Fatal(err)
		}
		raw, err := io.ReadAll(gz)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(raw)
	}
	seed(file(wrap+"argus.yaml", "version: 1\n"), file(wrap+"AGENTS.md", "x"), file(wrap+"skills/a/SKILL.md", "---\nname: a\ndescription: d\n---\n"))
	seed(file(wrap+"../x", "x"), file("/abs", "x"), file(wrap+"a\\b", "x"), file(wrap+"skills//a", "x"))
	seed(entry{name: wrap + "skills/a", typ: tar.TypeSymlink, link: "/etc"}, entry{name: wrap + "tools/x", typ: tar.TypeLink, link: "y"}, entry{name: wrap + "skills/c", typ: tar.TypeChar})
	seed(file(wrap+"skills/A/SKILL.md", "x"), file(wrap+"skills/a/SKILL.md", "x"), dir(wrap+"Skills/"))
	seed(file(wrap+"tools/claude/settings.json", "{}"), entry{name: wrap + "tools/claude/hooks/h.sh", typ: tar.TypeReg, body: "x", mode: 0o755}, file(wrap+"tools/claude/hooks/d/e.sh", "x"))
	seed(file(wrap+"decisions/0001-a.md", "x"), file(wrap+"decisions/b.md", "x"), dir(wrap+"decisions/"))
	f.Fuzz(func(t *testing.T, raw []byte) {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		if _, err := gz.Write(raw); err != nil {
			t.Fatal(err)
		}
		if err := gz.Close(); err != nil {
			t.Fatal(err)
		}
		checkTarball(t, buf.Bytes())
	})
}

func checkTarball(t *testing.T, data []byte) {
	{
		src := &countReader{r: bytes.NewReader(data)}
		tree, ps, err := ReadTarball(src)
		if src.n > MaxTarballCompressed+4096 {
			t.Fatalf("read %d bytes, the cap is %d", src.n, MaxTarballCompressed)
		}
		if len(ps) > MaxProblems+1 {
			t.Fatalf("%d problems", len(ps))
		}
		if err != nil {
			if len(tree.Files) != 0 {
				t.Fatal("a failed read must return an empty tree")
			}
			return
		}
		if len(tree.Files) > MaxTarballEntries {
			t.Fatalf("%d files", len(tree.Files))
		}
		total := 0
		skillDirs := map[string]int{}
		for p, b := range tree.Files {
			total += len(b)
			if total > MaxTarballExtracted {
				t.Fatal("the tree is larger than the extraction cap")
			}
			if _, bad := splitArchivePath(p); bad >= 0 || strings.HasPrefix(p, "/") || strings.Contains(p, "\\") || strings.Contains(p, "\x00") {
				t.Fatalf("unsafe path %q in the tree", p)
			}
			caps := map[string]int{ManifestFile: MaxManifest, "AGENTS.md": MaxInstructions, SettingsFile: MaxSettingsFile}
			if c, ok := caps[p]; ok && len(b) > c {
				t.Fatalf("%s is %d bytes", p, len(b))
			}
			switch {
			case strings.HasSuffix(p, "/"+SkillFile) && strings.Count(p, "/") == 2 && len(b) > MaxSkillFile:
				t.Fatalf("%s is %d bytes", p, len(b))
			case strings.HasPrefix(p, "skills/"):
				skillDirs[strings.SplitN(p, "/", 3)[1]] += len(b)
			case strings.HasPrefix(p, "decisions/") && len(b) > MaxRecordFile:
				t.Fatalf("%s is %d bytes", p, len(b))
			case strings.HasPrefix(p, HooksDir+"/") && len(b) > MaxHookFile:
				t.Fatalf("%s is %d bytes", p, len(b))
			}
		}
		for d, n := range skillDirs {
			if n > MaxSkillDirBytes {
				t.Fatalf("skill %s holds %d bytes", d, n)
			}
		}
		if len(skillDirs) > MaxSkillsPerState {
			t.Fatalf("%d skills", len(skillDirs))
		}
		// Whatever the tree holds, validation must not panic or fail to build.
		st, vps := Validate(tree)
		_ = st
		_ = vps
	}
}
