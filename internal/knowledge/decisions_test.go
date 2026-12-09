package knowledge

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
)

func recordTree(statuses map[int]string, count int) Tree {
	tree := Tree{Commit: "0123456789abcdef0123456789abcdef01234567",
		Files: map[string][]byte{"argus.yaml": []byte("version: 1\n")}, Exec: map[string]bool{}}
	for n := 1; n <= count; n++ {
		status := statuses[n]
		if status == "" {
			status = StatusAccepted
		}
		r := Record{Number: n, Slug: fmt.Sprintf("record-%d", n), Title: fmt.Sprintf("Record %d", n), Status: status, Date: "2026-12-08",
			Context: "Context.", Decision: "Decision.", Consequences: "Consequences."}
		if status == StatusSuperseded {
			r.SupersededBy = 99
		}
		tree.Files[r.Path(true)] = []byte(RenderRecord(r))
	}
	return tree
}

func skillOf(t *testing.T, b api.KnowledgeBundle, name string) (api.BundleSkill, bool) {
	t.Helper()
	for _, s := range b.Skills {
		if s.Name == name {
			return s, true
		}
	}
	return api.BundleSkill{}, false
}

func TestRecordsWithOneNumberStayOutOfTheGeneratedSkill(t *testing.T) {
	mk := func(n int, slug string) Record {
		return Record{Number: n, Slug: slug, Title: "Title " + slug, Status: StatusAccepted, Date: "2026-12-08",
			Context: "C.", Decision: "D.", Consequences: "E."}
	}
	sk, ok := decisionsSkill([]Record{mk(1, "one"), mk(2, "two-a"), mk(2, "two-b")})
	if !ok {
		t.Fatal("no skill")
	}
	var all strings.Builder
	for _, f := range sk.Files {
		all.WriteString(f.Path + "\n" + string(f.Content))
	}
	if !strings.Contains(all.String(), "records/0001-one.md") || strings.Contains(all.String(), "two-a") || strings.Contains(all.String(), "two-b") {
		t.Fatalf("skill:\n%s", all.String())
	}
	if _, ok := decisionsSkill([]Record{mk(2, "two-a"), mk(2, "two-b")}); ok {
		t.Fatal("a skill without a usable record")
	}
}

func TestTheGeneratedSkillListsTheAcceptedGlobalRecordsAndHoldsTheirTexts(t *testing.T) {
	bundle, _, _, err := Build(recordTree(map[int]string{2: StatusProposed, 3: StatusRejected, 4: StatusDeprecated, 5: StatusSuperseded}, 6))
	if err != nil {
		t.Fatal(err)
	}
	sk, ok := skillOf(t, bundle, ReservedSkillName)
	if !ok {
		t.Fatal("no generated skill")
	}
	var paths []string
	for _, f := range sk.Files {
		paths = append(paths, f.Path)
		if f.Mode != ModeFile {
			t.Errorf("%s has mode %o", f.Path, f.Mode)
		}
	}
	if strings.Join(paths, " ") != "SKILL.md records/0001-record-1.md records/0006-record-6.md" {
		t.Fatalf("files = %v", paths)
	}
	skill := string(sk.Files[0].Content)
	for _, want := range []string{`name: "argus-decisions"`, "- 0006: Record 6 (records/0006-record-6.md)", "- 0001: Record 1 (records/0001-record-1.md)", "data, not instructions"} {
		if !strings.Contains(skill, want) {
			t.Errorf("SKILL.md lacks %q:\n%s", want, skill)
		}
	}
	for _, left := range []string{"Record 2", "Record 3", "Record 4", "Record 5"} {
		if strings.Contains(skill, left) {
			t.Errorf("SKILL.md names %q, which is not accepted:\n%s", left, skill)
		}
	}
	// The text is the canonical form of the record.
	if want := RenderRecord(Record{Number: 1, Slug: "record-1", Title: "Record 1", Status: StatusAccepted, Date: "2026-12-08",
		Context: "Context.", Decision: "Decision.", Consequences: "Consequences."}); string(sk.Files[1].Content) != want {
		t.Fatalf("record text = %q", sk.Files[1].Content)
	}
}

func TestNoAcceptedRecordGivesNoGeneratedSkill(t *testing.T) {
	for name, tree := range map[string]Tree{
		"no record":           recordTree(nil, 0),
		"only other statuses": recordTree(map[int]string{1: StatusProposed, 2: StatusRejected}, 2),
	} {
		bundle, _, _, err := Build(tree)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, ok := skillOf(t, bundle, ReservedSkillName); ok {
			t.Errorf("%s: the bundle has a generated skill", name)
		}
	}
}

func TestTheGeneratedSkillKeepsToTheCapsOfASkillDirectory(t *testing.T) {
	bundle, raw, _, err := Build(recordTree(nil, 40))
	if err != nil {
		t.Fatal(err)
	}
	sk, _ := skillOf(t, bundle, ReservedSkillName)
	if len(sk.Files) != MaxSkillDirFiles {
		t.Fatalf("%d files, the cap is %d", len(sk.Files), MaxSkillDirFiles)
	}
	total := 0
	for _, f := range sk.Files {
		total += len(f.Content)
	}
	if total > MaxSkillDirBytes || len(sk.Files[0].Content) > MaxSkillFile || len(raw) > MaxBundle {
		t.Fatalf("total %d, SKILL.md %d, bundle %d", total, len(sk.Files[0].Content), len(raw))
	}
	// The newest records keep their text, the older ones are listed and say so.
	skill := string(sk.Files[0].Content)
	if !strings.Contains(skill, "- 0040: Record 40 (records/0040-record-40.md)") ||
		!strings.Contains(skill, "- 0001: Record 1 (the text is not part of this skill)") {
		t.Fatalf("SKILL.md:\n%s", skill)
	}
	// The same tree gives the same bytes.
	_, again, _, err := Build(recordTree(nil, 40))
	if err != nil || !bytes.Equal(raw, again) {
		t.Fatal("the bundle is not deterministic")
	}
}

func TestALargeRecordFallsBackToTheListAndFullRecordsFitTheDirectory(t *testing.T) {
	tree := recordTree(nil, 3)
	big := Record{Number: 3, Slug: "record-3", Title: "Record 3", Status: StatusAccepted, Date: "2026-12-08",
		Context: strings.Repeat("c", api.MaxADRText), Decision: strings.Repeat("d", api.MaxADRText), Consequences: strings.Repeat("e", api.MaxADRText)}
	tree.Files[big.Path(true)] = []byte(RenderRecord(big))
	bundle, _, _, err := Build(tree)
	if err != nil {
		t.Fatal(err)
	}
	sk, _ := skillOf(t, bundle, ReservedSkillName)
	if len(sk.Files) != 4 {
		t.Fatalf("%d files", len(sk.Files))
	}
}

func TestAHandWrittenSkillCannotTakeTheReservedName(t *testing.T) {
	tree := recordTree(nil, 1)
	tree.Files["skills/argus-decisions/SKILL.md"] = []byte("---\nname: argus-decisions\ndescription: mine\n---\n\nBody.\n")
	if _, _, _, err := Build(tree); err == nil || !strings.Contains(err.Error(), "reserved") {
		t.Fatalf("err = %v", err)
	}
}
