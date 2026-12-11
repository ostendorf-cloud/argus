package knowledge

import (
	"strings"
	"testing"
)

func ruleRecord(number int, slug, status string) []byte {
	return []byte(RenderRecord(Record{Number: number, Slug: slug, Title: "Title " + slug, Status: status, Date: "2026-12-08",
		Context: "Context.", Decision: "Decision of " + slug + ".", Consequences: "Consequences."}))
}

func ruleRecordTree() Tree {
	tree := sampleTree()
	tree.Files["decisions/0001-global-rule.md"] = ruleRecord(1, "global-rule", StatusAccepted)
	tree.Files["repositories/Acme/Widget/decisions/0001-use-tabs.md"] = ruleRecord(1, "use-tabs", StatusAccepted)
	tree.Files["repositories/Acme/Widget/decisions/0002-old-way.md"] = ruleRecord(2, "old-way", StatusRejected)
	tree.Files["repositories/other/tool/decisions/0001-tool-rule.md"] = ruleRecord(1, "tool-rule", StatusAccepted)
	return tree
}

func TestTheRecordsBelowARepositoryDirectoryNumberApartFromTheGlobalOnes(t *testing.T) {
	st, ps := Validate(ruleRecordTree())
	if HasErrors(ps) {
		t.Fatalf("problems: %v", ps)
	}
	if len(st.Records) != 1 || len(st.Rules) != 2 {
		t.Fatalf("records = %d, rules = %d", len(st.Records), len(st.Rules))
	}
	w := st.Rules[0]
	if w.Key != "acme/widget" || len(w.Records) != 2 || w.Records[0].Number != 1 || w.Records[1].Number != 2 {
		t.Fatalf("widget = %+v", w)
	}
}

func TestADuplicateNumberInADirectoryOfARepositoryIsAWarning(t *testing.T) {
	tree := sampleTree()
	tree.Files["repositories/a/b/decisions/0001-one.md"] = ruleRecord(1, "one", StatusAccepted)
	tree.Files["repositories/a/b/decisions/0001-uno.md"] = ruleRecord(1, "uno", StatusAccepted)
	tree.Files["repositories/a/b/decisions/notes.md"] = []byte("x\n")
	st, ps := Validate(tree)
	if HasErrors(ps) {
		t.Fatalf("problems: %v", ps)
	}
	if len(st.Rules) != 1 || len(st.Rules[0].Records) != 1 || len(ps) != 2 {
		t.Fatalf("rules = %+v, problems = %v", st.Rules, ps)
	}
}

func TestTheAcceptedRecordsOfARepositoryReachItsSkillOnly(t *testing.T) {
	bundle, _, _, err := Build(ruleRecordTree())
	if err != nil {
		t.Fatal(err)
	}
	global, ok := skillOf(t, bundle, ReservedSkillName)
	if !ok || global.Repository != "" {
		t.Fatalf("global skill = %+v", global)
	}
	for _, f := range global.Files {
		if strings.Contains(string(f.Content), "use-tabs") || strings.Contains(string(f.Content), "tool-rule") {
			t.Fatalf("a record of a repository is in the global skill: %s", f.Path)
		}
	}
	name := RuleRecordSkillName("acme/widget")
	sk, ok := skillOf(t, bundle, name)
	if !ok || sk.Repository != "acme/widget" {
		t.Fatalf("skill of the repository = %+v", sk)
	}
	var paths []string
	for _, f := range sk.Files {
		paths = append(paths, f.Path)
		if strings.Contains(string(f.Content), "tool-rule") || strings.Contains(string(f.Content), "global-rule") || strings.Contains(string(f.Content), "old-way") {
			t.Fatalf("file %s holds a record of another scope", f.Path)
		}
	}
	if strings.Join(paths, " ") != "SKILL.md records/0001-use-tabs.md" {
		t.Fatalf("files = %v", paths)
	}
	other, ok := skillOf(t, bundle, RuleRecordSkillName("other/tool"))
	if !ok || other.Repository != "other/tool" || name == other.Name {
		t.Fatalf("skill of the other repository = %+v", other)
	}
}

func TestAHandWrittenSkillCannotTakeAGeneratedName(t *testing.T) {
	for _, name := range []string{ReservedSkillName, RuleRecordSkillName("acme/widget")} {
		tree := sampleTree()
		tree.Files["skills/"+name+"/SKILL.md"] = []byte("---\nname: " + name + "\ndescription: d\n---\nbody\n")
		if _, ps := Validate(tree); !HasErrors(ps) {
			t.Errorf("the name %s is accepted", name)
		}
	}
	tree := sampleTree()
	tree.Files["skills/argus-decisions-extra/SKILL.md"] = []byte("---\nname: argus-decisions-extra\ndescription: d\n---\nbody\n")
	if _, ps := Validate(tree); HasErrors(ps) {
		t.Errorf("an unrelated name is refused: %v", ps)
	}
}

func TestTheArchiveKeepsTheRecordFilesBelowARepositoryDirectoryAndIgnoresOtherNames(t *testing.T) {
	tree, ps, err := read(t,
		dir(wrap),
		file(wrap+"argus.yaml", "version: 1\n"),
		dir(wrap+"repositories/"), dir(wrap+"repositories/a/"), dir(wrap+"repositories/a/b/"), dir(wrap+"repositories/a/b/decisions/"),
		file(wrap+"repositories/a/b/decisions/0001-one.md", "x\n"),
		file(wrap+"repositories/a/b/decisions/notes.md", "x\n"),
		file(wrap+"repositories/a/b/decisions/sub/0002-two.md", "x\n"),
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := tree.Files["repositories/a/b/decisions/0001-one.md"]; !ok || len(tree.Files) != 2 {
		t.Fatalf("files = %v", tree.Files)
	}
	warnings := 0
	for _, p := range ps {
		if !p.Warning {
			t.Fatalf("problem = %+v", p)
		}
		warnings++
	}
	if warnings != 2 {
		t.Fatalf("problems = %+v", ps)
	}
}

func TestTheRuleRecordKeyReadsOnlyADirectoryOfARepository(t *testing.T) {
	for dir, want := range map[string]string{
		"repositories/Acme/Widget/decisions":  "acme/widget",
		"repositories/a/b/decisions":          "a/b",
		"repositories/Acme/.github/decisions": "acme/.github",
		"repositories/acme/.x.y/decisions":    "acme/.x.y",
		"repositories/acme/./decisions":       "",
		"repositories/acme/../decisions":      "",
		"repositories/a/b/skills":             "",
		"repositories/a/decisions":            "",
		"decisions":                           "",
		"repositories/../b/decisions":         "",
	} {
		if got, ok := RuleRecordKey(dir); got != want || ok != (want != "") {
			t.Errorf("RuleRecordKey(%q) = %q, %v", dir, got, ok)
		}
	}
}
