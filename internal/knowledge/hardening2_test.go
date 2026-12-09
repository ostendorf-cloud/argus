package knowledge

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// Hidden characters are built at run time, so none stands in this source file.
var hiddenSamples = []rune{
	0xE0041, 0xE0001, 0xE007F, // tag characters
	0x00AD, 0x034F, 0x115F, 0x1160, 0x3164, 0xFFA0, 0x180E, // soft hyphen and fillers
	0x2061, 0x2064, 0x206A, 0x206F, // invisible operators and deprecated controls
	0xFE0F, 0xFE00, 0xE0100, 0xE01EF, // variation selectors
	0x200D, 0x200B, 0x202E, 0x2066, 0xFEFF, 0x2028, 0x2029, // joiner, zero width, bidi, separators
	0xFFF9, 0xFFFC, 0xFDD0, 0xFFFF, 0xE000, // annotation marks, noncharacters, private use
}

func TestHiddenCharactersAreRefusedWithTheirCode(t *testing.T) {
	for _, r := range hiddenSamples {
		want := fmt.Sprintf("invisible or formatting character U+%04X at line 2", r)
		text := "first line\nsecond " + string(r) + " line\n"

		tree := sampleTree()
		tree.Files["AGENTS.md"] = []byte(text)
		_, ps := Validate(tree)
		if !hasMessage(ps, want) {
			t.Errorf("AGENTS.md U+%04X: %v", r, ps)
		}

		_, ps = ParseSkill("x", skillFiles("---\nname: x\ndescription: d\n---\n"+text, nil), true)
		if len(ps) != 1 || !strings.Contains(ps[0].Message, fmt.Sprintf("U+%04X", r)) || ps[0].Line != 6 || !strings.HasSuffix(ps[0].Message, "at line 6") {
			t.Errorf("SKILL.md body U+%04X: %v", r, ps)
		}

		_, ps = ParseSkill("x", skillFiles("---\nname: x\ndescription: d\n---\n", map[string]string{"n.txt": text}), true)
		if !hasMessage(ps, want) {
			t.Errorf("supporting file U+%04X: %v", r, ps)
		}
	}
	for _, text := range []string{"plain ascii\n", "ümlaut ✓ 日本語 ñ\r\n", "tab\tok", "plain space ok"} {
		tree := sampleTree()
		tree.Files["AGENTS.md"] = []byte(text)
		if _, ps := Validate(tree); HasErrors(ps) {
			t.Errorf("%q: %v", text, ps)
		}
	}
}

// Blank-looking characters are built at run time, so none stands in this source file.
func TestBlankLookingCharactersAreRefusedWithTheirCode(t *testing.T) {
	samples := []rune{0x00A0, 0x1680, 0x2000, 0x2005, 0x200A, 0x202F, 0x205F, 0x3000, 0x2800}
	for _, r := range samples {
		want := fmt.Sprintf("blank-looking character U+%04X at line 2", r)
		text := "first line\nsecond " + string(r) + " line\n"

		tree := sampleTree()
		tree.Files["AGENTS.md"] = []byte(text)
		if _, ps := Validate(tree); !hasMessage(ps, want) {
			t.Errorf("AGENTS.md U+%04X: %v", r, ps)
		}

		_, ps := ParseSkill("x", skillFiles("---\nname: x\ndescription: d\n---\n", map[string]string{"n.txt": text}), true)
		if !hasMessage(ps, want) {
			t.Errorf("supporting file U+%04X: %v", r, ps)
		}

		_, ps = ParseSkill("x", skillFiles("---\nname: x\ndescription: a"+string(r)+"b\n---\nbody\n", nil), true)
		if !HasErrors(ps) {
			t.Errorf("front matter U+%04X is accepted: %v", r, ps)
		}
	}
}

func TestSupportingFilesMustBeText(t *testing.T) {
	// An override and a tag character followed by one NUL byte used to count as binary.
	tricky := "ok " + string(rune(0x202e)) + string(rune(0xE0041)) + "\x00"
	for name, body := range map[string]string{"nul": "a\x00b", "invalid": "a\xffb", "tricky": tricky} {
		_, ps := ParseSkill("x", skillFiles("---\nname: x\ndescription: d\n---\n", map[string]string{"x.txt": body}), true)
		if len(ps) != 1 || !strings.Contains(ps[0].Message, "binary files are not supported yet") {
			t.Errorf("%s: %v", name, ps)
		}
		tree := sampleTree()
		tree.Files["tools/claude/hooks/report.sh"] = []byte(body)
		if _, vps := Validate(tree); !hasMessage(vps, "binary files are not supported yet") {
			t.Errorf("hook %s: %v", name, vps)
		}
		tree = sampleTree()
		tree.Files["decisions/0002-x.md"] = []byte(body)
		if _, vps := Validate(tree); !hasMessage(vps, "binary files are not supported yet") {
			t.Errorf("record %s: %v", name, vps)
		}
	}
}

func TestFilesystemPathsAreCleaned(t *testing.T) {
	ok := map[string]string{
		"./out":          "./out",
		"./out/":         "./out",
		"./a//b/./c":     "./a/b/c",
		"~/.cache//x/":   "~/.cache/x",
		"/tmp/./x":       "/tmp/x",
		"//tmp//x":       "/tmp/x",
		"./":             "./",
		"./.":            "./",
		"~/./.cache":     "~/.cache",
		"/usr/local/bin": "/usr/local/bin",
	}
	for in, want := range ok {
		s := mustSettings(t, `{"sandbox": {"filesystem": {"allowWrite": ["`+in+`"]}}}`)
		if got := s.Sandbox.Filesystem.AllowWrite; !reflect.DeepEqual(got, []string{want}) {
			t.Errorf("%q gave %q, want %q", in, got, want)
		}
	}
	// Two spellings of one path are one entry.
	s := mustSettings(t, `{"sandbox": {"filesystem": {"denyRead": ["~/.ssh", "~//.ssh/", "~/./.ssh"]}}}`)
	if !reflect.DeepEqual(s.Sandbox.Filesystem.DenyRead, []string{"~/.ssh"}) {
		t.Errorf("got %q", s.Sandbox.Filesystem.DenyRead)
	}
	for _, in := range []string{"/", "//", "///", "/.", "/./", "/./.", "~", "~/", "~//", "~/.", "~/./", "~/././", "/a/../b", "~/a/..", "./a/../.."} {
		_, err := ParseToolSettings([]byte(`{"sandbox": {"filesystem": {"denyWrite": ["` + in + `"]}}}`))
		if err == nil {
			t.Errorf("%q must be refused", in)
		}
	}
}

func TestNetworkEntriesSecondRound(t *testing.T) {
	rejectAllowed := []string{
		"*.s3.amazonaws.com", "*.blogspot.com", "*.workers.dev", "*.appspot.com", "*.edu.au", "*.ne.jp", "*.or.jp", "*.go.kr",
		"*.nip.io", "*.sslip.io", "*.ngrok.io", "*.ngrok-free.app", "*.trycloudflare.com", "*.fly.dev", "*.onrender.com",
		"*.repl.co", "*.glitch.me", "*.firebaseapp.com", "*.azurestaticapps.net", "*.r2.dev", "*.foo.github.io", "*.eu-west-1.amazonaws.com",
		"github.io", "co.uk", "127.0.0.1.nip.io", "a.sslip.io",
		"foo.lan", "foo.home.arpa", "home.arpa", "a.test", "a.example", "a.invalid", "a.localdomain", "db.corp", "a.intranet",
		"exam" + string(rune(0x212a)) + "le.com", // KELVIN SIGN
		"b" + string(rune(0xfc)) + "cher.de",     // u with diaeresis
	}
	for _, e := range rejectAllowed {
		if _, err := ParseToolSettings([]byte(`{"sandbox": {"network": {"allowedDomains": ["` + e + `"]}}}`)); err == nil {
			t.Errorf("allowedDomains %q must be refused", e)
		}
	}
	// The shared suffix guard also covers WebFetch.
	for _, h := range []string{"github.io", "co.uk", "a.nip.io"} {
		if _, err := ParseToolSettings([]byte(`{"permissions": {"allow": ["WebFetch(domain:` + h + `)"]}}`)); err == nil {
			t.Errorf("WebFetch %q must be refused", h)
		}
	}
	// A broad suffix can be denied. Local names stay refused in a deny list too.
	for _, e := range []string{"*.github.io", "*.co.uk", "*.s3.amazonaws.com", "github.io", "*.nip.io", "xn--bcher-kva.de"} {
		if _, err := ParseToolSettings([]byte(`{"sandbox": {"network": {"deniedDomains": ["` + e + `"]}}}`)); err != nil {
			t.Errorf("deniedDomains %q must be accepted: %v", e, err)
		}
	}
	for _, e := range []string{"foo.lan", "127.0.0.1", "*.com", "exam" + string(rune(0x212a)) + "le.com"} {
		if _, err := ParseToolSettings([]byte(`{"sandbox": {"network": {"deniedDomains": ["` + e + `"]}}}`)); err == nil {
			t.Errorf("deniedDomains %q must be refused", e)
		}
	}
	// Ordinary names stay possible.
	for _, e := range []string{"*.example.com", "proxy.golang.org", "*.bbc.co.uk", "x.github.io", "xn--bcher-kva.de", "registry.npmjs.org"} {
		if _, err := ParseToolSettings([]byte(`{"sandbox": {"network": {"allowedDomains": ["` + e + `"]}}}`)); err != nil {
			t.Errorf("allowedDomains %q must be accepted: %v", e, err)
		}
	}
}

func TestPathSegmentsStartWithLetterOrDigit(t *testing.T) {
	for _, name := range []string{"-rf", "--", ".git/config", ".gitignore", ".hidden", "a/.git/x", "a/-b", "_x", "a/_x", ".env"} {
		_, ps := ParseSkill("x", skillFiles("---\nname: x\ndescription: d\n---\n", map[string]string{name: "x"}), true)
		if len(ps) == 0 {
			t.Errorf("skill file %q must be refused", name)
		}
		tree, aps, err := read(t, file(wrap+"skills/a/"+name, "x"))
		if err != nil || !HasErrors(aps) || len(tree.Files) != 0 {
			t.Errorf("archive path %q: err %v problems %v files %v", name, err, aps, keys(tree.Files))
		}
	}
	for _, name := range []string{"a-b", "refs/Notes_v1.2.md", "0.txt", "scripts/run.sh"} {
		if _, ps := ParseSkill("x", skillFiles("---\nname: x\ndescription: d\n---\n", map[string]string{name: "x"}), true); len(ps) != 0 {
			t.Errorf("skill file %q must be accepted: %v", name, ps)
		}
	}
	if !safePath("a/b.c-d_e") || safePath("") || safePath("a//b") || safePath("a/.") || safePath("/a") || safePath("a/") {
		t.Error("safePath basics")
	}
}

func TestBashRulesOfOnlyWildcards(t *testing.T) {
	for _, body := range []string{"?", "??", "*?", ": ?", "[]", "[*]", "*", ":*", " : * ? "} {
		if _, err := ParseToolSettings([]byte(`{"permissions": {"allow": ["Bash(` + body + `)"]}}`)); err == nil {
			t.Errorf("Bash(%s) must be refused", body)
		}
	}
	for _, body := range []string{"go test:*", "make ?", "ls [a]*"} {
		if _, err := ParseToolSettings([]byte(`{"permissions": {"allow": ["Bash(` + body + `)"]}}`)); err != nil {
			t.Errorf("Bash(%s) must be accepted: %v", body, err)
		}
	}
}
