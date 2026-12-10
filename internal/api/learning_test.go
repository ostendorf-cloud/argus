package api

import (
	"strings"
	"testing"
)

func learningRecord() ADRProposal {
	return ADRProposal{Title: "Passkeys come first", Context: "Two apps researched it.", Decision: "Offer passkeys first.", Consequences: "A recovery path is needed."}
}

func TestLearningsValidateAsTheGlobalProposalsOfAPlan(t *testing.T) {
	good := Learnings{ADRs: []ADRProposal{learningRecord()}, GlobalSkills: []SkillProposal{{Name: "passkey-login", Description: "Add passkey login.", Text: "---\nname: passkey-login\n---\n\nText.\n"}}}
	if err := good.Validate(); err != nil {
		t.Fatalf("valid learnings: %v", err)
	}
	if (Learnings{}).Validate() != nil || !(Learnings{}).Empty() || good.Empty() {
		t.Fatal("an empty answer is valid and empty")
	}
	for name, c := range map[string]struct {
		l    Learnings
		want string
	}{
		"record without a decision": {Learnings{ADRs: []ADRProposal{{Title: "T", Context: "c", Consequences: "q"}}}, "record proposal 1"},
		"record with a slice":       {Learnings{ADRs: []ADRProposal{{Title: "T", Context: "c", Decision: "d", Consequences: "q", Slice: "a"}}}, "names no slice"},
		"reserved skill name":       {Learnings{GlobalSkills: []SkillProposal{{Name: ReservedSkillName, Description: "x", Text: "y"}}}, "reserved"},
		"repeated skill name": {Learnings{GlobalSkills: []SkillProposal{{Name: "a-b", Description: "x", Text: "y"}, {Name: "a-b", Description: "x", Text: "y"}}},
			"used twice"},
	} {
		if err := c.l.Validate(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", name, err, c.want)
		}
	}
}

func TestLearningsMakeEveryRecordGlobalWithoutChangingTheOriginal(t *testing.T) {
	in := Learnings{ADRs: []ADRProposal{learningRecord()}}
	out := in.Global()
	if !out.ADRs[0].Global || in.ADRs[0].Global {
		t.Fatalf("global = %+v, original = %+v", out.ADRs, in.ADRs)
	}
}
