package knowledge

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/frontmatter"
)

func TestAllowRulesAreNotFilteredByText(t *testing.T) {
	// A prefix test cannot keep a command out, so these are accepted. A push is stopped
	// by the runner's own deny rules and by the missing credential, and every added allow
	// entry is a loosening item.
	for _, rule := range []string{"Bash(git push:*)", "Bash(git  push)", "Bash( git push)", "Bash(git:*)", "Bash(env git push)", "Bash(go test:*)"} {
		s := mustSettings(t, `{"permissions": {"allow": ["`+rule+`"]}}`)
		got := Loosening(ToolSettings{}, s, nil, nil)
		if len(got) != 1 || got[0].Kind != LoosePermAllowAdded || got[0].Value != rule {
			t.Fatalf("%s: loosening = %v", rule, got)
		}
	}
}

func TestDomainsAccepted(t *testing.T) {
	s := mustSettings(t, `{"sandbox": {"network": {"allowedDomains": ["Example.COM", "*.Example.com", "a.co.uk", "x.github.io", "*.sub.co.uk", "xn--bcher-kva.de"], "deniedDomains": ["EVIL.example.com", "*.github.io", "*.co.uk", "*.s3.amazonaws.com"]}}}`)
	want := []string{"*.example.com", "*.sub.co.uk", "a.co.uk", "example.com", "x.github.io", "xn--bcher-kva.de"}
	if !reflect.DeepEqual(s.Sandbox.Network.AllowedDomains, want) {
		t.Fatalf("got %q", s.Sandbox.Network.AllowedDomains)
	}
	if !reflect.DeepEqual(s.Sandbox.Network.DeniedDomains, []string{"*.co.uk", "*.github.io", "*.s3.amazonaws.com", "evil.example.com"}) {
		t.Fatalf("got %q", s.Sandbox.Network.DeniedDomains)
	}
}

func TestLooseningTokenCoversWhatTheOwnerSees(t *testing.T) {
	hookSettings := mustSettings(t, `{"hooks": {"Stop": [{"matcher": "", "hooks": [{"type": "command", "command": "${ARGUS_HOOKS}/h.sh"}]}]}}`)
	// The same hook name with two different scripts.
	a := LooseningToken(Loosening(hookSettings, hookSettings, map[string]string{"h.sh": "echo a\n"}, map[string]string{"h.sh": "echo b\n"}))
	b := LooseningToken(Loosening(hookSettings, hookSettings, map[string]string{"h.sh": "echo a\n"}, map[string]string{"h.sh": "echo c\n"}))
	if a == "" || b == "" || a == b {
		t.Fatalf("two different edits of one hook file must give two tokens, got %q and %q", a, b)
	}
	// A new hook with two different scripts.
	x := LooseningToken(Loosening(ToolSettings{}, hookSettings, nil, map[string]string{"h.sh": "one"}))
	y := LooseningToken(Loosening(ToolSettings{}, hookSettings, nil, map[string]string{"h.sh": "two"}))
	if x == y {
		t.Fatal("two different new hook scripts must give two tokens")
	}
	// A removed script.
	r1 := LooseningToken(Loosening(hookSettings, ToolSettings{}, map[string]string{"h.sh": "one"}, nil))
	r2 := LooseningToken(Loosening(hookSettings, ToolSettings{}, map[string]string{"h.sh": "two"}, nil))
	if r1 == r2 {
		t.Fatal("two different removed hook scripts must give two tokens")
	}
	// Every other kind names its full entry, so a different entry gives a different token.
	one := mustSettings(t, `{"sandbox": {"network": {"allowedDomains": ["a.example.com"]}}}`)
	two := mustSettings(t, `{"sandbox": {"network": {"allowedDomains": ["b.example.com"]}}}`)
	if LooseningToken(Loosening(ToolSettings{}, one, nil, nil)) == LooseningToken(Loosening(ToolSettings{}, two, nil, nil)) {
		t.Fatal("different domains must give different tokens")
	}
}

func TestParseHookCommand(t *testing.T) {
	tests := []struct {
		cmd  string
		file string
		args []string
		ok   bool
	}{
		{"${ARGUS_HOOKS}/a.sh", "a.sh", []string{}, true},
		{"${ARGUS_HOOKS}/a.sh x=1 --y:z -", "a.sh", []string{"x=1", "--y:z", "-"}, true},
		{"${ARGUS_HOOKS}/a.sh 1 2 3 4 5 6 7 8", "a.sh", []string{"1", "2", "3", "4", "5", "6", "7", "8"}, true},
		{"${ARGUS_HOOKS}/a.sh 1 2 3 4 5 6 7 8 9", "", nil, false},
		{"${ARGUS_HOOKS}/", "", nil, false},
		{"${ARGUS_HOOKS}/.", "", nil, false},
		{"${ARGUS_HOOKS}/..", "", nil, false},
		{"${ARGUS_HOOKS}/a/b", "", nil, false},
		{"$ARGUS_HOOKS/a.sh", "", nil, false},
		{"a.sh", "", nil, false},
	}
	for _, tc := range tests {
		file, args, ok := parseHookCommand(tc.cmd)
		if ok != tc.ok || file != tc.file || (ok && !reflect.DeepEqual(args, tc.args)) {
			t.Errorf("%q: got %q %q %v", tc.cmd, file, args, ok)
		}
	}
}

func TestGlobRejectsOddPaths(t *testing.T) {
	for _, tc := range []struct{ glob, path string }{
		{"a/*/b", "a//b"},
		{"**/x", "../x"},
		{"**", "a/../b"},
		{"**", "a/./b"},
		{"**", "/abs"},
		{"**/x", "a//x"},
	} {
		if MatchGlob(tc.glob, tc.path) {
			t.Errorf("MatchGlob(%q, %q) must be false", tc.glob, tc.path)
		}
		if Overlaps(tc.glob, tc.path) {
			t.Errorf("Overlaps(%q, %q) must be false", tc.glob, tc.path)
		}
	}
	if Overlaps("a/**", "a//b") || Overlaps("a/**", "a/../b") {
		t.Error("Overlaps must reject odd planned paths")
	}
}

func TestReadTarballRejectsConflictsAndNames(t *testing.T) {
	tests := []struct {
		name    string
		entries []entry
		msg     string
	}{
		{name: "file then directory", entries: []entry{file(wrap+"skills/a/x", "1"), file(wrap+"skills/a/x/y", "2")}, msg: "below a file"},
		{name: "directory then file", entries: []entry{file(wrap+"skills/a/x/y", "2"), file(wrap+"skills/a/x", "1")}, msg: "both a file and a directory"},
		{name: "file then directory entry", entries: []entry{file(wrap+"skills/a/x", "1"), dir(wrap + "skills/a/x/")}, msg: "both a file and a directory"},
		{name: "hooks file below a hook file", entries: []entry{file(wrap+"tools/claude/hooks/h", "1"), file(wrap+"tools/claude/hooks/h/i", "2")}, msg: "below a file"},
		{name: "nfc and nfd", entries: []entry{file(wrap+"skills/a/café", "1"), file(wrap+"skills/a/café", "2")}, msg: "ASCII letters"},
		{name: "long s folds to s", entries: []entry{file(wrap+"skills/a/ſ", "1")}, msg: "ASCII letters"},
		{name: "kelvin sign", entries: []entry{file(wrap+"skills/a/K", "1")}, msg: "ASCII letters"},
		{name: "newline in name", entries: []entry{file(wrap+"tools/claude/hooks/a\nb", "1")}, msg: "ASCII letters"},
		{name: "control in name", entries: []entry{file(wrap+"skills/a/\x1b[2J", "1")}, msg: "ASCII letters"},
		{name: "space in name", entries: []entry{file(wrap+"tools/claude/hooks/a b", "1")}, msg: "ASCII letters"},
		{name: "trailing space", entries: []entry{file(wrap+"skills/a/b ", "1")}, msg: "ASCII letters"},
		{name: "leading space", entries: []entry{file(wrap+"skills/a/ b", "1")}, msg: "ASCII letters"},
		{name: "semicolon", entries: []entry{file(wrap+"tools/claude/hooks/a;b", "1")}, msg: "ASCII letters"},
		{name: "pipe", entries: []entry{file(wrap+"tools/claude/hooks/a|b", "1")}, msg: "ASCII letters"},
		{name: "ampersand", entries: []entry{file(wrap+"skills/a/b&c", "1")}, msg: "ASCII letters"},
		{name: "dollar", entries: []entry{file(wrap+"skills/a/$x", "1")}, msg: "ASCII letters"},
		{name: "backtick", entries: []entry{file(wrap+"skills/a/`x`", "1")}, msg: "ASCII letters"},
		{name: "quote", entries: []entry{file(wrap+"skills/a/it's", "1")}, msg: "ASCII letters"},
		{name: "double quote", entries: []entry{file(wrap+"skills/a/\"x\"", "1")}, msg: "ASCII letters"},
		{name: "angle brackets", entries: []entry{file(wrap+"skills/a/<x>", "1")}, msg: "ASCII letters"},
		{name: "star", entries: []entry{file(wrap+"skills/a/*", "1")}, msg: "ASCII letters"},
		{name: "question mark", entries: []entry{file(wrap+"skills/a/?", "1")}, msg: "ASCII letters"},
		{name: "ascii in decisions", entries: []entry{file(wrap+"decisions/0001-ä.md", "1")}, msg: "ASCII letters"},
		{name: "two wrappers", entries: []entry{file(wrap+"skills/a/SKILL.md", "1"), file("other-wrapper/skills/b/SKILL.md", "2")}, msg: "outside the directory that wraps"},
		{name: "file outside the wrapper", entries: []entry{dir(wrap), file("stray", "x")}, msg: "outside the directory that wraps"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tree, ps, err := read(t, tc.entries...)
			if err != nil {
				t.Fatal(err)
			}
			if !HasErrors(ps) || !hasMessage(ps, tc.msg) {
				t.Fatalf("want an error with %q, got %v", tc.msg, ps)
			}
			for _, p := range ps {
				if strings.ContainsAny(p.String(), "\n\x1b") {
					t.Fatalf("a problem repeats a hostile name: %q", p.String())
				}
			}
			_ = tree
		})
	}
}

func TestReadTarballAllowsSafeNames(t *testing.T) {
	_, ps, err := read(t, file(wrap+"skills/go-style/refs/Notes_v1.2.md", "x"), file(wrap+"tools/claude/hooks/Guard-1.sh", "x"), file(wrap+"decisions/0001-a.md", "x"))
	if err != nil || len(ps) != 0 {
		t.Fatalf("err %v problems %v", err, ps)
	}
}

// rawRegular writes a tar with one regular file whose name ends in a slash. The tar
// writer refuses to write that, so the header block is made by hand.
func rawRegular(t *testing.T, name string) []byte {
	t.Helper()
	var block [512]byte
	copy(block[0:], name)
	copy(block[100:], "0000644\x00")
	copy(block[108:], "0000000\x00")
	copy(block[116:], "0000000\x00")
	copy(block[124:], "00000000000\x00")
	copy(block[136:], "00000000000\x00")
	copy(block[148:], "        ")
	block[156] = '0'
	copy(block[257:], "ustar\x0000")
	sum := 0
	for _, b := range block {
		sum += int(b)
	}
	copy(block[148:], fmt.Sprintf("%06o\x00 ", sum))
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(block[:]); err != nil {
		t.Fatal(err)
	}
	if _, err := gz.Write(make([]byte, 1024)); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestReadTarballRegularFileWithTrailingSlash(t *testing.T) {
	_, ps, err := ReadTarball(bytes.NewReader(rawRegular(t, wrap+"skills/a/")))
	if err != nil {
		t.Fatal(err)
	}
	if !hasMessage(ps, "ends in a slash") {
		t.Fatalf("problems: %v", ps)
	}
}

// hid returns "a", the rune r and "b". The runes are built at run time so that no hidden
// character stands in this source file.
func hid(r rune) string { return "a" + string(r) + "b" }

func TestTextContent(t *testing.T) {
	bad := map[string]string{
		"escape":         "a\x1b[31mred",
		"nul":            "a\x00b",
		"bell":           "a\ab",
		"delete":         "a\x7fb",
		"c1":             "a\u0085b",
		"bidi override":  hid(0x202e),
		"bidi isolate":   hid(0x2066),
		"zero width":     hid(0x200b),
		"joiner":         hid(0x200d),
		"bom inside":     "a" + string(rune(0xFEFF)) + "b",
		"word joiner":    hid(0x2060),
		"invalid utf8":   "a\xffb",
		"line separator": hid(0x2028),
	}
	for name, text := range bad {
		t.Run(name, func(t *testing.T) {
			// AGENTS.md
			tree := sampleTree()
			tree.Files["AGENTS.md"] = []byte("line one\n" + text + "\n")
			if _, ps := Validate(tree); !HasErrors(ps) {
				t.Fatal("AGENTS.md must be refused")
			}
			// The SKILL.md body.
			sk, ps := ParseSkill("x", skillFiles("---\nname: x\ndescription: d\n---\nfirst\n"+text+"\n", nil), true)
			if len(ps) == 0 {
				t.Fatalf("the body must be refused, got %+v", sk)
			}
			// A supporting text file.
			_, ps = ParseSkill("x", skillFiles("---\nname: x\ndescription: d\n---\n", map[string]string{"notes.md": "ok\n" + text}), true)
			if len(ps) == 0 {
				t.Fatal("the supporting text file must be refused")
			}
			if name == "nul" || name == "invalid utf8" {
				if !hasMessage(ps, "binary files are not supported") {
					t.Fatalf("want the binary message, got %v", ps)
				}
			} else if !hasMessage(ps, "U+") {
				t.Fatalf("want the rune in the message, got %v", ps)
			}
			// A hook file and a decision file go through the same check.
			tree = sampleTree()
			tree.Files["tools/claude/hooks/report.sh"] = []byte("#!/bin/sh\n" + text)
			if _, vps := Validate(tree); !HasErrors(vps) {
				t.Fatal("the hook file must be refused")
			}
			tree = sampleTree()
			tree.Files["decisions/0002-x.md"] = []byte(text)
			if _, vps := Validate(tree); !HasErrors(vps) {
				t.Fatal("the decision file must be refused")
			}
		})
	}
	// Tab, line feed and carriage return are fine, and so is ordinary Unicode.
	ok := "tab\there\r\nümlaut ✓ 日本語\n"
	tree := sampleTree()
	tree.Files["AGENTS.md"] = []byte(ok)
	if _, ps := Validate(tree); HasErrors(ps) {
		t.Fatalf("problems: %v", ps)
	}
	if _, ps := ParseSkill("x", skillFiles("---\nname: x\ndescription: d\n---\n"+ok, map[string]string{"n.md": ok}), true); len(ps) != 0 {
		t.Fatalf("problems: %v", ps)
	}
}

func TestTextProblemLines(t *testing.T) {
	_, ps := ParseSkill("x", skillFiles("---\nname: x\ndescription: d\n---\nfine\nbad \x1b here\n", nil), true)
	if len(ps) != 1 || ps[0].Line != 6 {
		t.Fatalf("problems: %v", ps)
	}
	tree := sampleTree()
	tree.Files["AGENTS.md"] = []byte("a\nb\nc " + hid(0x202e) + "\n")
	_, ps = Validate(tree)
	if len(ps) != 1 || ps[0].Path != "AGENTS.md" || ps[0].Line != 3 {
		t.Fatalf("problems: %v", ps)
	}
}

func TestFrontMatterValuesRefuseHiddenCharacters(t *testing.T) {
	for _, v := range []string{hid(0x202e), hid(0x200b), hid(0x2066)} {
		src := "---\nname: x\ndescription: \"" + v + "\"\n---\n"
		if _, ps := ParseSkill("x", skillFiles(src, nil), true); len(ps) == 0 {
			t.Errorf("%q must be refused in a description", v)
		}
	}
}

func TestBundleSizeCountsOnlyBundleFiles(t *testing.T) {
	tree := sampleTree()
	// 3.5 MiB of decision records and tool files is valid and not in the bundle.
	for i := 0; i < 55; i++ {
		tree.Files[fmt.Sprintf("decisions/%04d-big.md", i+10)] = bytes.Repeat([]byte("x"), 60<<10)
	}
	tree.Files["tools/codex/big.toml"] = bytes.Repeat([]byte("x"), 60<<10)
	if _, _, _, err := Build(tree); err != nil {
		t.Fatal(err)
	}
}

func TestSkillFileNames(t *testing.T) {
	for _, name := range []string{"a b", "a\nb", "..", "a/../b", "x;y", "é", "a//b"} {
		files := skillFiles("---\nname: x\ndescription: d\n---\n", map[string]string{name: "x"})
		_, ps := ParseSkill("x", files, true)
		if len(ps) == 0 {
			t.Errorf("%q must be refused as a name", name)
		}
		for _, p := range ps {
			if strings.ContainsAny(p.String(), "\n") {
				t.Errorf("problem repeats the name: %q", p.String())
			}
		}
	}
}

func TestJSONBrokenSyntaxStillGetsAPosition(t *testing.T) {
	_, err := ParseToolSettings([]byte("{\n\"PERMISSIONS\": ]"))
	if err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("err = %v", err)
	}
}

// FuzzCanonicalSkill parses a SKILL.md, writes its canonical form and parses that again.
// The canonical head must hold only name, description, license, compatibility and
// metadata, and every field must equal the one of the first parse.
func FuzzCanonicalSkill(f *testing.F) {
	f.Add([]byte(goodSkill))
	f.Add([]byte("---\nname: x\ndescription: |\n  a\n  hooks: x\n  allowed-tools: Bash\n---\nbody"))
	f.Add([]byte("---\nname: x\ndescription: \"a\\nhooks: y\"\nmetadata:\n  k: |\n    v\n    paths: z\n---\n"))
	f.Add([]byte("---\nname: x\ndescription: d\nlicense: 'it''s'\ncompatibility: >\n  a\n  b\n---\n---\nbody\n"))
	f.Fuzz(func(t *testing.T, src []byte) {
		sk, ps := ParseSkill("x", map[string][]byte{SkillFile: src}, true)
		if len(ps) != 0 {
			return
		}
		checkCanonical(t, sk)
	})
}

// FuzzCanonicalSkillValues builds a SKILL.md from hostile values, quoted the way a
// careful author would, and checks the same invariant.
func FuzzCanonicalSkillValues(f *testing.F) {
	f.Add("d", "MIT", "go", "k", "v", "body")
	f.Add("a\nhooks: x", "l\nname: y", "c\"\\", "argus-tags", "go", "---\nname: z\n---")
	f.Add(hid(0x202e), "", "", "key", "line1\nline2", "")
	f.Fuzz(func(t *testing.T, desc, license, compat, mk, mv, body string) {
		var b strings.Builder
		b.WriteString("---\nname: x\n")
		for _, kv := range [][2]string{{"description", desc}, {"license", license}, {"compatibility", compat}} {
			if !frontmatter.ValidText(kv[1]) {
				return
			}
			b.WriteString(kv[0] + ": " + frontmatter.Quote(kv[1]) + "\n")
		}
		if mk != "" {
			if !frontmatter.ValidKey(mk) || !frontmatter.ValidText(mv) {
				return
			}
			b.WriteString("metadata:\n  " + mk + ": " + frontmatter.Quote(mv) + "\n")
		}
		b.WriteString("---\n" + body)
		sk, ps := ParseSkill("x", map[string][]byte{SkillFile: []byte(b.String())}, true)
		if len(ps) != 0 {
			return
		}
		checkCanonical(t, sk)
	})
}

func checkCanonical(t *testing.T, sk Skill) {
	t.Helper()
	canon := CanonicalSkill(sk)
	head, body, err := frontmatter.Split(canon)
	if err != nil {
		t.Fatalf("canonical form does not split: %v", err)
	}
	doc, err := frontmatter.Parse(head)
	if err != nil {
		t.Fatalf("canonical head does not parse: %v", err)
	}
	want := []string{"name", "description"}
	if sk.License != "" {
		want = append(want, "license")
	}
	if sk.Compatibility != "" {
		want = append(want, "compatibility")
	}
	if len(sk.Metadata) > 0 {
		want = append(want, "metadata")
	}
	if !reflect.DeepEqual(doc.Keys(), want) {
		t.Fatalf("canonical keys %v, want exactly %v", doc.Keys(), want)
	}
	for k, v := range map[string]string{"name": sk.Name, "description": sk.Description, "license": sk.License, "compatibility": sk.Compatibility} {
		if got, ok := doc.String(k); doc.Has(k) && (!ok || got != v) {
			t.Fatalf("canonical %s changed", k)
		}
	}
	if len(sk.Metadata) > 0 {
		got, ok := doc.Map("metadata")
		if !ok || !reflect.DeepEqual(got, sk.Metadata) || len(doc.MapKeys("metadata")) != len(sk.Metadata) {
			t.Fatal("canonical metadata changed")
		}
	}
	if !bytes.Equal(body, sk.Body) {
		t.Fatal("canonical body changed")
	}
	again, ps := ParseSkill("x", map[string][]byte{SkillFile: canon}, true)
	if len(ps) != 0 {
		t.Fatalf("canonical form does not parse as a skill: %v", ps)
	}
	if !bytes.Equal(CanonicalSkill(again), canon) {
		t.Fatal("canonical form is not a fixed point")
	}
}
