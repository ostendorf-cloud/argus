package knowledge

import (
	"archive/tar"
	"fmt"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
)

func ruleSkill(name string) []byte {
	return []byte("---\nname: " + name + "\ndescription: Rule for " + name + ".\n---\nBody of " + name + "\n")
}

func rulesTree() Tree {
	tree := sampleTree()
	tree.Files["repositories/Acme/Widget/AGENTS.md"] = []byte("# Widget rules\n\nUse tabs.\n")
	tree.Files["repositories/Acme/Widget/skills/widget-style/SKILL.md"] = ruleSkill("widget-style")
	tree.Files["repositories/Acme/Widget/skills/widget-style/scripts/run.sh"] = []byte("#!/bin/sh\n")
	tree.Exec["repositories/Acme/Widget/skills/widget-style/scripts/run.sh"] = true
	tree.Files["repositories/other/tool/skills/tool-style/SKILL.md"] = ruleSkill("tool-style")
	return tree
}

func TestValidateRulesBelowRepositories(t *testing.T) {
	st, ps := Validate(rulesTree())
	if HasErrors(ps) {
		t.Fatalf("problems: %v", ps)
	}
	if len(st.Rules) != 2 || st.Rules[0].Key != "acme/widget" || st.Rules[1].Key != "other/tool" {
		t.Fatalf("rules = %+v", st.Rules)
	}
	w := st.Rules[0]
	if w.Dir != "Acme/Widget" || !strings.Contains(w.Instructions, "Use tabs") || len(w.Skills) != 1 {
		t.Fatalf("widget = %+v", w)
	}
	if sk := w.Skills[0]; sk.Repository != "acme/widget" || sk.SourcePath != "repositories/Acme/Widget/skills/widget-style/SKILL.md" {
		t.Fatalf("skill = %+v", sk)
	}
}

// The files below repositories/ go through the same text checks as the rest. The characters
// are built at run time, so none stands in this source file.
func TestRuleFilesRefuseBlankLookingCharacters(t *testing.T) {
	for _, r := range []rune{0x00A0, 0x2003, 0x3000, 0x2800} {
		want := fmt.Sprintf("U+%04X at line 2", r)
		for name, files := range map[string]map[string]string{
			"instructions":       {"repositories/a/b/AGENTS.md": "first\nsecond " + string(r) + " line\n"},
			"skill body":         {"repositories/a/b/skills/s/SKILL.md": "---\nname: s\ndescription: d\n---\nfirst\nsecond " + string(r) + " line\n"},
			"skill front matter": {"repositories/a/b/skills/s/SKILL.md": "---\nname: s\ndescription: a" + string(r) + "b\n---\nbody\n"},
		} {
			tree := sampleTree()
			for p, c := range files {
				tree.Files[p] = []byte(c)
			}
			_, ps := Validate(tree)
			if !HasErrors(ps) {
				t.Errorf("%s U+%04X: no error", name, r)
				continue
			}
			if name == "instructions" && !hasMessage(ps, want) {
				t.Errorf("%s U+%04X: %v", name, r, ps)
			}
		}
	}
}

func TestValidateRulesRejects(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
		msg   string
	}{
		{"owner with a space", map[string]string{"repositories/a b/c/AGENTS.md": "x"}, "owner directory name"},
		{"owner too long", map[string]string{"repositories/" + strings.Repeat("a", 40) + "/c/AGENTS.md": "x"}, "owner directory name"},
		{"name too long", map[string]string{"repositories/a/" + strings.Repeat("c", 101) + "/AGENTS.md": "x"}, "repository directory name"},
		{"owner with a dash first", map[string]string{"repositories/-a/c/AGENTS.md": "x"}, "owner directory name"},
		{"owner is dot dot", map[string]string{"repositories/../c/AGENTS.md": "x"}, "owner directory name"},
		{"name with a colon", map[string]string{"repositories/a/c:d/AGENTS.md": "x"}, "repository directory name"},
		{"file in the owner directory", map[string]string{"repositories/a/AGENTS.md": "x"}, "<owner>/<name>"},
		{"file in repositories", map[string]string{"repositories/AGENTS.md": "x"}, "<owner>/<name>"},
		{"tools below a repository", map[string]string{"repositories/a/b/tools/claude/settings.json": "{}"}, "per repository are not supported"},
		{"skill clashes with a global skill", map[string]string{"repositories/a/b/skills/docs/SKILL.md": string(ruleSkill("docs"))}, "already used by skills/docs"},
		{"skill clashes with another repository", map[string]string{
			"repositories/a/b/skills/shared/SKILL.md": string(ruleSkill("shared")),
			"repositories/a/c/skills/shared/SKILL.md": string(ruleSkill("shared")),
		}, "already used by repositories/a/b/skills/shared"},
		{"reserved skill name", map[string]string{"repositories/a/b/skills/argus-decisions/SKILL.md": string(ruleSkill("argus-decisions"))}, "reserved"},
		{"skill name differs from directory", map[string]string{"repositories/a/b/skills/one/SKILL.md": string(ruleSkill("two"))}, "name must equal the directory name"},
		{"skill with an unknown key", map[string]string{"repositories/a/b/skills/one/SKILL.md": "---\nname: one\ndescription: d\nhooks: x\n---\n"}, "the key hooks is not allowed"},
		{"skill with allowed-tools", map[string]string{"repositories/a/b/skills/one/SKILL.md": "---\nname: one\ndescription: d\nallowed-tools: Bash\n---\n"}, "allowed-tools"},
		{"instructions with a control character", map[string]string{"repositories/a/b/AGENTS.md": "a\x01b"}, "control character"},
		{"instructions over the cap", map[string]string{"repositories/a/b/AGENTS.md": strings.Repeat("x", MaxRuleInstructions+1)}, "larger than 32 KiB"},
		{"repository directories differing in case", map[string]string{
			"repositories/a/b/AGENTS.md": "x",
			"repositories/A/b/AGENTS.md": "y",
		}, "only in case"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tree := sampleTree()
			for p, c := range tc.files {
				tree.Files[p] = []byte(c)
			}
			_, ps := Validate(tree)
			if !HasErrors(ps) {
				t.Fatalf("no error, problems %v", ps)
			}
			var text []string
			for _, p := range ps {
				text = append(text, p.String())
			}
			if !strings.Contains(strings.Join(text, "\n"), tc.msg) {
				t.Fatalf("problems %q do not contain %q", text, tc.msg)
			}
			if _, _, _, err := Build(tree); err == nil {
				t.Fatal("Build accepted the state")
			}
		})
	}
}

func TestValidateRulesCaps(t *testing.T) {
	t.Run("directories", func(t *testing.T) {
		tree := sampleTree()
		for i := 0; i <= MaxRuleDirs; i++ {
			tree.Files["repositories/o/r"+itoa(i)+"/AGENTS.md"] = []byte("x")
		}
		_, ps := Validate(tree)
		if !HasErrors(ps) || !strings.Contains(ps[len(ps)-1].Message, "the limit is 50") {
			t.Fatalf("problems %v", ps)
		}
	})
	t.Run("skills in one directory", func(t *testing.T) {
		tree := sampleTree()
		for i := 0; i <= MaxRuleDirSkills; i++ {
			n := "s" + itoa(i)
			tree.Files["repositories/o/r/skills/"+n+"/SKILL.md"] = ruleSkill(n)
		}
		_, ps := Validate(tree)
		if !HasErrors(ps) || !strings.Contains(ps[len(ps)-1].Message, "the limit is 50") {
			t.Fatalf("problems %v", ps)
		}
	})
	t.Run("skills in the state", func(t *testing.T) {
		tree := sampleTree()
		// 2 global skills, so 199 more fit and 200 do not.
		for i := 0; i < MaxSkillsPerState-1; i++ {
			n := "s" + itoa(i)
			tree.Files["repositories/o/r"+itoa(i/MaxRuleDirSkills)+"/skills/"+n+"/SKILL.md"] = ruleSkill(n)
		}
		if _, ps := Validate(tree); !HasErrors(ps) {
			t.Fatalf("no error: %v", ps)
		}
	})
}

func TestBuildCarriesTheRules(t *testing.T) {
	b, raw, hash, err := Build(rulesTree())
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Repositories) != 1 || b.Repositories[0].Name != "acme/widget" || !strings.Contains(b.Repositories[0].Instructions, "Use tabs") {
		t.Fatalf("repositories = %+v", b.Repositories)
	}
	by := map[string]api.BundleSkill{}
	for _, sk := range b.Skills {
		by[sk.Name] = sk
	}
	if by["widget-style"].Repository != "acme/widget" || by["tool-style"].Repository != "other/tool" || by["docs"].Repository != "" {
		t.Fatalf("skills = %+v", by)
	}
	var script *api.BundleFile
	for i, f := range by["widget-style"].Files {
		if f.Path == "scripts/run.sh" {
			script = &by["widget-style"].Files[i]
		}
	}
	if script == nil || script.Mode != ModeExec {
		t.Fatalf("the executable bit of a repository skill file is lost: %+v", script)
	}
	for i := 1; i < len(b.Skills); i++ {
		if b.Skills[i-1].Name >= b.Skills[i].Name {
			t.Fatal("skills are not sorted by name")
		}
	}
	// Same tree, same bytes.
	_, raw2, hash2, err := Build(rulesTree())
	if err != nil || hash != hash2 || string(raw) != string(raw2) {
		t.Fatal("the bundle is not deterministic")
	}
	// A change of a repository file changes the hash.
	tree := rulesTree()
	tree.Files["repositories/Acme/Widget/AGENTS.md"] = []byte("# Other\n")
	if _, _, h, err := Build(tree); err != nil || h == hash {
		t.Fatalf("the hash did not follow the content: %v", err)
	}
}

func TestBundleWithoutRulesKeepsItsBytes(t *testing.T) {
	_, raw, _, err := Build(sampleTree())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "repositories") || strings.Contains(string(raw), `"repository"`) {
		t.Fatal("a bundle without rules carries the new fields")
	}
}

func TestReadTarballRules(t *testing.T) {
	tree, ps, err := read(t,
		dir(wrap),
		file(wrap+"argus.yaml", "version: 1\n"),
		dir(wrap+"repositories/"),
		dir(wrap+"repositories/Acme/"),
		dir(wrap+"repositories/Acme/Widget/"),
		file(wrap+"repositories/Acme/Widget/AGENTS.md", "rules"),
		file(wrap+"repositories/Acme/Widget/skills/a/SKILL.md", "skill"),
		entry{name: wrap + "repositories/Acme/Widget/skills/a/run.sh", typ: tar.TypeReg, body: "x", mode: 0o755},
		file(wrap+"repositories/Acme/Widget/notes.txt", "ignored"),
	)
	if err != nil {
		t.Fatal(err)
	}
	if HasErrors(ps) || len(ps) != 1 || !ps[0].Warning {
		t.Fatalf("problems %v", ps)
	}
	for _, p := range []string{"repositories/Acme/Widget/AGENTS.md", "repositories/Acme/Widget/skills/a/SKILL.md", "repositories/Acme/Widget/skills/a/run.sh"} {
		if _, ok := tree.Files[p]; !ok {
			t.Fatalf("%s is missing from %v", p, keys(tree.Files))
		}
	}
	if !tree.Exec["repositories/Acme/Widget/skills/a/run.sh"] {
		t.Fatal("the executable bit is lost")
	}
}

func TestReadTarballRejectsRuleEntries(t *testing.T) {
	tests := []struct {
		name    string
		entries []entry
		msg     string
	}{
		{"a link as the instructions", []entry{{name: wrap + "repositories/a/b/AGENTS.md", typ: tar.TypeSymlink, link: "/etc/passwd", mode: 0o777}}, "not a symbolic link"},
		{"a link as a skill file", []entry{{name: wrap + "repositories/a/b/skills/s/SKILL.md", typ: tar.TypeSymlink, link: "../../../../AGENTS.md", mode: 0o777}}, "not a symbolic link"},
		{"a link as a directory", []entry{{name: wrap + "repositories/a/b", typ: tar.TypeSymlink, link: "../..", mode: 0o777}}, "not a symbolic link"},
		{"a tools directory", []entry{dir(wrap + "repositories/a/b/tools/"), file(wrap+"repositories/a/b/tools/claude/settings.json", "{}")}, "per repository are not supported"},
		{"an empty tools directory", []entry{dir(wrap + "repositories/a/b/tools/")}, "per repository are not supported"},
		{"an unsafe name", []entry{file(wrap+"repositories/a/b c/AGENTS.md", "x")}, "characters other than"},
		{"a name that is a dot dot", []entry{file(wrap+"repositories/../AGENTS.md", "x")}, "unsafe path"},
		{"instructions over the cap", []entry{file(wrap+"repositories/a/b/AGENTS.md", strings.Repeat("x", MaxRuleInstructions+1))}, "larger than 32 KiB"},
		{"two directories differing in case", []entry{file(wrap+"repositories/a/b/AGENTS.md", "x"), file(wrap+"repositories/A/b/AGENTS.md", "y")}, "only in case"},
		{"a file in the owner directory", []entry{file(wrap+"repositories/a/AGENTS.md", "x")}, "<owner>/<name>"},
		{"a file called skills", []entry{file(wrap+"repositories/a/b/skills", "x")}, "skills must be a directory"},
		{"a directory called AGENTS.md", []entry{dir(wrap + "repositories/a/b/AGENTS.md/")}, "regular file"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			entries := append([]entry{dir(wrap), file(wrap+"argus.yaml", "version: 1\n")}, tc.entries...)
			_, ps, err := read(t, entries...)
			if err != nil {
				t.Fatal(err)
			}
			var text []string
			for _, p := range ps {
				text = append(text, p.String())
			}
			if !HasErrors(ps) || !strings.Contains(strings.Join(text, "\n"), tc.msg) {
				t.Fatalf("problems %q, want an error with %q", text, tc.msg)
			}
		})
	}
}

func TestReadTarballRuleDirectoryCap(t *testing.T) {
	entries := []entry{dir(wrap), file(wrap+"argus.yaml", "version: 1\n")}
	for i := 0; i <= MaxRuleDirs; i++ {
		entries = append(entries, file(wrap+"repositories/o/r"+itoa(i)+"/AGENTS.md", "x"))
	}
	tree, ps, err := read(t, entries...)
	if err != nil {
		t.Fatal(err)
	}
	if !HasErrors(ps) || !strings.Contains(ps[0].Message, "more than 50 directories") {
		t.Fatalf("problems %v", ps)
	}
	if _, ok := tree.Files["repositories/o/r50/AGENTS.md"]; ok {
		t.Fatal("the directory over the cap was read")
	}
}

func TestReadTarballRuleSkillCaps(t *testing.T) {
	entries := []entry{dir(wrap), file(wrap+"argus.yaml", "version: 1\n")}
	for i := 0; i <= MaxRuleDirSkills; i++ {
		entries = append(entries, file(wrap+"repositories/o/r/skills/s"+itoa(i)+"/SKILL.md", "x"))
	}
	_, ps, err := read(t, entries...)
	if err != nil {
		t.Fatal(err)
	}
	if !HasErrors(ps) || !strings.Contains(ps[0].Message, "more than 50 skills") {
		t.Fatalf("problems %v", ps)
	}
}

func TestRuleKey(t *testing.T) {
	for in, want := range map[string]string{"Acme/Widget": "acme/widget", "a/b.c_d-e": "a/b.c_d-e", "A/B_c": "a/b_c", "A/.github": "a/.github", "a/_x": "a/_x"} {
		if got, ok := RuleKey(in); !ok || got != want {
			t.Errorf("RuleKey(%q) = %q, %v", in, got, ok)
		}
	}
	for _, in := range []string{"", "a", "a/", "/b", "a/b/c", "a/..", "../b", "a/b c", "-a/b", "a/b\x00", "a/.", "a/..", ".a/b", "_a/b", "a/é"} {
		if _, ok := RuleKey(in); ok {
			t.Errorf("RuleKey(%q) accepted", in)
		}
	}
}
