package knowledge

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
)

const settingsWithHook = `{
  "permissions": {"allow": ["WebSearch"]},
  "sandbox": {"network": {"allowedDomains": ["proxy.golang.org"]}},
  "hooks": {"Stop": [{"matcher": "", "hooks": [{"type": "command", "command": "${ARGUS_HOOKS}/report.sh now"}]}]}
}`

func sampleTree() Tree {
	return Tree{
		Commit: "0123456789abcdef0123456789abcdef01234567",
		Files: map[string][]byte{
			"argus.yaml":                   []byte("version: 1\ndescription: Test\n"),
			"AGENTS.md":                    []byte("# Global rules\n\nBe brief.\n"),
			"skills/go-style/SKILL.md":     []byte(goodSkill),
			"skills/go-style/scripts/c.sh": []byte("#!/bin/sh\n"),
			"skills/docs/SKILL.md":         []byte("---\nname: docs\ndescription: >\n  Write docs\n  in plain words.\n---\nBody\n"),
			"tools/claude/settings.json":   []byte(settingsWithHook),
			"tools/claude/hooks/report.sh": []byte("#!/bin/sh\nexit 0\n"),
			"tools/codex/config.toml":      []byte("x = 1\n"),
			"decisions/0001-first.md":      []byte(RenderRecord(Record{Number: 1, Slug: "first", Title: "First", Status: StatusAccepted, Date: "2026-12-08", Context: "c", Decision: "d", Consequences: "e"})),
		},
		Exec: map[string]bool{"skills/go-style/scripts/c.sh": true},
	}
}

func TestBuild(t *testing.T) {
	bundle, raw, hash, err := Build(sampleTree())
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	if hash != hex.EncodeToString(sum[:]) {
		t.Fatal("the hash is not the SHA-256 of the bytes")
	}
	var decoded api.KnowledgeBundle
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(decoded, bundle) {
		t.Fatal("the bytes do not decode to the returned struct")
	}
	if bundle.Version != 1 || bundle.Commit != "0123456789abcdef0123456789abcdef01234567" || bundle.Instructions != "# Global rules\n\nBe brief.\n" {
		t.Fatalf("header: %+v", bundle)
	}
	// The accepted global record of the tree comes as the generated skill, sorted among the others.
	if len(bundle.Skills) != 3 || bundle.Skills[0].Name != ReservedSkillName || bundle.Skills[1].Name != "docs" || bundle.Skills[2].Name != "go-style" {
		t.Fatalf("skills are not sorted by name: %+v", bundle.Skills)
	}
	goStyle := bundle.Skills[2]
	if len(goStyle.Files) != 2 || goStyle.Files[0].Path != "SKILL.md" || goStyle.Files[1].Path != "scripts/c.sh" {
		t.Fatalf("files: %+v", goStyle.Files)
	}
	if goStyle.Files[0].Mode != 0o644 || goStyle.Files[1].Mode != 0o755 {
		t.Fatalf("modes: %o %o", goStyle.Files[0].Mode, goStyle.Files[1].Mode)
	}
	for _, f := range append(goStyle.Files, bundle.Hooks...) {
		s := sha256.Sum256(f.Content)
		if f.SHA256 != hex.EncodeToString(s[:]) {
			t.Fatalf("%s has a wrong digest", f.Path)
		}
	}
	if !bytes.Equal(goStyle.Files[0].Content, CanonicalSkill(mustSkill(t, "go-style", goodSkill))) {
		t.Fatal("SKILL.md in the bundle is not the canonical form")
	}
	if len(bundle.Hooks) != 1 || bundle.Hooks[0].Path != "report.sh" || bundle.Hooks[0].Mode != 0o755 {
		t.Fatalf("hooks: %+v", bundle.Hooks)
	}
	if want := `{"permissions":{"allow":["WebSearch"]},"sandbox":{"network":{"allowedDomains":["proxy.golang.org"]}},"hooks":{"Stop":[{"matcher":"","hooks":[{"type":"command","command":"${ARGUS_HOOKS}/report.sh now"}]}]}}`; string(bundle.Settings) != want {
		t.Fatalf("settings:\n%s\nwant\n%s", bundle.Settings, want)
	}
	// The codex file is not part of the bundle.
	if bytes.Contains(raw, []byte("config.toml")) {
		t.Fatal("the bundle holds an unrelated file")
	}
}

func mustSkill(t *testing.T, dir, src string) Skill {
	t.Helper()
	sk, ps := ParseSkill(dir, map[string][]byte{SkillFile: []byte(src)}, true)
	if len(ps) != 0 {
		t.Fatal(ps)
	}
	return sk
}

func TestBuildIsDeterministic(t *testing.T) {
	_, first, firstHash, err := Build(sampleTree())
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 30; i++ {
		// A new map each time, so the iteration order of the maps changes.
		tree := sampleTree()
		files := map[string][]byte{}
		for k, v := range tree.Files {
			files[k] = v
		}
		tree.Files = files
		_, raw, hash, err := Build(tree)
		if err != nil {
			t.Fatal(err)
		}
		if hash != firstHash || !bytes.Equal(raw, first) {
			t.Fatalf("run %d gave other bytes", i)
		}
	}
}

func TestBuildHashFollowsContent(t *testing.T) {
	_, _, base, _ := Build(sampleTree())
	changes := map[string]func(*Tree){
		"instructions": func(t *Tree) { t.Files["AGENTS.md"] = []byte("other") },
		"skill body":   func(t *Tree) { t.Files["skills/docs/SKILL.md"] = append(t.Files["skills/docs/SKILL.md"], 'x') },
		"skill file":   func(t *Tree) { t.Files["skills/go-style/scripts/c.sh"] = []byte("other") },
		"exec bit":     func(t *Tree) { t.Exec = nil },
		"hook":         func(t *Tree) { t.Files["tools/claude/hooks/report.sh"] = []byte("other") },
		"settings": func(t *Tree) {
			t.Files["tools/claude/settings.json"] = []byte(strings.Replace(settingsWithHook, "WebSearch", "Bash(make:*)", 1))
		},
		"commit": func(t *Tree) { t.Commit = "ffff" },
	}
	for name, mod := range changes {
		tree := sampleTree()
		mod(&tree)
		if _, _, h, err := Build(tree); err != nil || h == base {
			t.Errorf("%s: hash unchanged or error %v", name, err)
		}
	}
	// Changes that the canonical form removes do not change the hash.
	same := map[string]func(*Tree){
		"settings order": func(t *Tree) {
			t.Files["tools/claude/settings.json"] = []byte(strings.Replace(settingsWithHook, `["WebSearch"]`, `["WebSearch", "WebSearch"]`, 1))
		},
		"unrelated file": func(t *Tree) { t.Files["tools/codex/config.toml"] = []byte("y = 2") },
		"record":         func(t *Tree) { t.Files["decisions/0002-x.md"] = []byte("broken") },
		"skill key quoting": func(t *Tree) {
			t.Files["skills/docs/SKILL.md"] = []byte("---\nname: \"docs\"\ndescription: 'Write docs in plain words.'\n---\nBody\n")
		},
	}
	for name, mod := range same {
		tree := sampleTree()
		mod(&tree)
		if _, _, h, err := Build(tree); err != nil || (name != "skill key quoting" && h != base) {
			t.Errorf("%s: hash changed or error %v", name, err)
		}
	}
}

func TestCanonicalSkill(t *testing.T) {
	sk := mustSkill(t, "go-style", goodSkill)
	got := string(CanonicalSkill(sk))
	want := "---\nname: \"go-style\"\ndescription: \"How Go code is written here.\"\nlicense: \"MIT\"\ncompatibility: \"Needs Go 1.27\"\nmetadata:\n  argus-ci-job: \"lint\"\n  argus-paths: \"**/*.go\"\n  argus-tags: \"go, style\"\n  author: \"me\"\n---\n# Go style\n\nUse gofmt.\n"
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
	// The canonical form is a fixed point: parsing it and writing it again gives the same bytes.
	again := mustSkill(t, "go-style", got)
	if string(CanonicalSkill(again)) != got {
		t.Fatal("the canonical form is not stable")
	}
	if again.Description != sk.Description || !reflect.DeepEqual(again.Metadata, sk.Metadata) {
		t.Fatal("the canonical form changed a value")
	}
}

func TestCanonicalSkillSameForDifferentSpellings(t *testing.T) {
	spellings := []string{
		"---\nname: x\ndescription: \"a: b\\nc\"\n---\nbody",
		"---\nname: 'x'\ndescription: |-\n  a: b\n  c\n---\nbody",
		"# comment\n---\n---\nbody",
		"---\r\nname: x\r\ndescription: |-\r\n  a: b\r\n  c\r\n---\r\nbody",
	}
	var want string
	for i, s := range spellings {
		if strings.HasPrefix(s, "# comment") {
			continue
		}
		got := string(CanonicalSkill(mustSkill(t, "x", s)))
		if i == 0 {
			want = got
		}
		if got != want {
			t.Fatalf("spelling %d gives\n%q\nwant\n%q", i, got, want)
		}
	}
	if !strings.Contains(want, `description: "a: b\nc"`) {
		t.Fatalf("got %q", want)
	}
}

func TestCanonicalSkillOmitsEmptyOptionals(t *testing.T) {
	got := string(CanonicalSkill(mustSkill(t, "x", "---\nname: x\ndescription: d\nmetadata:\n---\nB")))
	if got != "---\nname: \"x\"\ndescription: \"d\"\n---\nB" {
		t.Fatalf("got %q", got)
	}
}

func TestBuildRejectsInvalidStates(t *testing.T) {
	tests := []struct {
		name string
		mod  func(t *Tree)
		msg  string
	}{
		{name: "no manifest", mod: func(t *Tree) { delete(t.Files, "argus.yaml") }, msg: "argus.yaml is missing"},
		{name: "bad manifest", mod: func(t *Tree) { t.Files["argus.yaml"] = []byte("version: 3\n") }, msg: "version must be 1"},
		{name: "bad skill", mod: func(t *Tree) { t.Files["skills/docs/SKILL.md"] = []byte("---\nname: other\ndescription: d\n---\n") }, msg: "skills/docs/SKILL.md:2"},
		{name: "skill allowed-tools", mod: func(t *Tree) {
			t.Files["skills/docs/SKILL.md"] = []byte("---\nname: docs\ndescription: d\nallowed-tools: Bash\n---\n")
		}, msg: "allowed-tools"},
		{name: "skill without SKILL.md", mod: func(t *Tree) { t.Files["skills/empty/notes.md"] = []byte("x") }, msg: "file is missing"},
		{name: "bad settings", mod: func(t *Tree) { t.Files["tools/claude/settings.json"] = []byte(`{"env": {}}`) }, msg: "tools/claude/settings.json: the key env"},
		{name: "hook without file", mod: func(t *Tree) { delete(t.Files, "tools/claude/hooks/report.sh") }, msg: "report.sh"},
		{name: "AGENTS.md not text", mod: func(t *Tree) { t.Files["AGENTS.md"] = []byte("a\xffb") }, msg: "not valid UTF-8"},
		{name: "too many skills", mod: func(t *Tree) {
			for i := 0; i <= MaxSkillsPerState; i++ {
				n := "s" + itoa(i)
				t.Files["skills/"+n+"/SKILL.md"] = []byte("---\nname: " + n + "\ndescription: d\n---\n")
			}
		}, msg: "limit is 200"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tree := sampleTree()
			tc.mod(&tree)
			_, _, _, err := Build(tree)
			if err == nil || !strings.Contains(err.Error(), tc.msg) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.msg)
			}
			if _, ps := Validate(tree); !HasErrors(ps) {
				t.Fatal("Validate must report an error")
			}
		})
	}
}

func TestValidateWarnings(t *testing.T) {
	tree := sampleTree()
	tree.Files["AGENTS.md"] = []byte(strings.Repeat("line\n", WarnInstructionLines+5))
	tree.Files["decisions/0002-broken.md"] = []byte("no front matter")
	tree.Files["decisions/0001-again.md"] = tree.Files["decisions/0001-first.md"]
	st, ps := Validate(tree)
	if HasErrors(ps) {
		t.Fatalf("warnings must not invalidate: %v", ps)
	}
	if len(ps) != 3 {
		t.Fatalf("problems: %v", ps)
	}
	for _, p := range ps {
		if !p.Warning {
			t.Fatalf("%v must be a warning", p)
		}
	}
	if len(st.Records) != 1 || st.Records[0].Slug != "again" {
		t.Fatalf("records: %+v", st.Records)
	}
	if _, _, _, err := Build(tree); err != nil {
		t.Fatalf("a state with warnings builds: %v", err)
	}
}

func TestValidateEmptyRepository(t *testing.T) {
	tree := Tree{Files: map[string][]byte{"argus.yaml": []byte("version: 1\n")}}
	bundle, raw, hash, err := Build(tree)
	if err != nil {
		t.Fatal(err)
	}
	if hash == "" || len(bundle.Skills) != 0 || len(bundle.Hooks) != 0 || string(bundle.Settings) != "{}" || bundle.Instructions != "" {
		t.Fatalf("got %+v", bundle)
	}
	if !strings.Contains(string(raw), `"skills":[]`) || !strings.Contains(string(raw), `"hooks":[]`) {
		t.Fatalf("empty lists must be [] not null: %s", raw)
	}
}

func TestBuildBundleSizeCap(t *testing.T) {
	tree := sampleTree()
	// 3.2 MiB of skill files is within every cap of the archive but over the bundle cap
	// after base64 encoding.
	chunk := bytes.Repeat([]byte("a"), 400<<10)
	for i := 0; i < 8; i++ {
		tree.Files["skills/big"+itoa(i)+"/SKILL.md"] = []byte("---\nname: big" + itoa(i) + "\ndescription: d\n---\n")
		tree.Files["skills/big"+itoa(i)+"/data.bin"] = chunk
	}
	_, _, _, err := Build(tree)
	if !errors.Is(err, ErrLimit) {
		t.Fatalf("err = %v, want ErrLimit", err)
	}
}
