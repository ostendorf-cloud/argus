package api

import (
	"encoding/json"
	"strings"
	"testing"
)

func okSkill(name string) SkillProposal {
	return SkillProposal{Name: name, Description: "Do it.", Text: "---\nname: " + name + "\ndescription: Do it.\n---\n\nSteps.\n"}
}

func TestPlanAcceptsGlobalProposals(t *testing.T) {
	p := okPlan()
	global := okRecord("Everywhere")
	global.Global = true
	p.ADRs = []ADRProposal{global}
	p.GlobalSkills = []SkillProposal{okSkill("one"), okSkill("two")}
	if err := p.Validate(5000); err != nil {
		t.Fatalf("a plan with global proposals: %v", err)
	}
	// Global records do not count against the limit of the records of the repository.
	p.ADRs = nil
	for i := 0; i < MaxADRProposals; i++ {
		p.ADRs = append(p.ADRs, okRecord("t"))
	}
	p.ADRs = append(p.ADRs, global, global, global, global)
	if err := p.Validate(5000); err != nil {
		t.Fatalf("local limit and global proposals: %v", err)
	}
}

func TestPlanBoundsGlobalProposals(t *testing.T) {
	slice := okPlan().Slices[0].Key
	withSkill := func(mutate func(*SkillProposal)) error {
		s := okSkill("one")
		mutate(&s)
		p := okPlan()
		p.GlobalSkills = []SkillProposal{s}
		return p.Validate(5000)
	}
	for name, tc := range map[string]struct {
		mutate func(*SkillProposal)
		want   string
	}{
		"upper case":      {func(s *SkillProposal) { s.Name = "One" }, "lower case"},
		"double hyphen":   {func(s *SkillProposal) { s.Name = "a--b" }, "lower case"},
		"slash":           {func(s *SkillProposal) { s.Name = "../x" }, "lower case"},
		"too long":        {func(s *SkillProposal) { s.Name = strings.Repeat("a", MaxSkillName+1) }, "at most"},
		"reserved":        {func(s *SkillProposal) { s.Name = "argus-decisions" }, "reserved"},
		"reserved suffix": {func(s *SkillProposal) { s.Name = "argus-decisions-0123456789" }, "reserved"},
		"no description":  {func(s *SkillProposal) { s.Description = "" }, "description"},
		"two lines":       {func(s *SkillProposal) { s.Description = "a\nb" }, "control character"},
		"no text":         {func(s *SkillProposal) { s.Text = "" }, "text"},
		"control":         {func(s *SkillProposal) { s.Text = "a\x00b" }, "control character"},
		"carriage return": {func(s *SkillProposal) { s.Text = "a\r\nb\n" }, "control character"},
	} {
		if err := withSkill(tc.mutate); err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "skill proposal 1") {
			t.Errorf("%s: err = %v", name, err)
		}
	}

	p := okPlan()
	p.GlobalSkills = []SkillProposal{okSkill("one"), okSkill("one")}
	if err := p.Validate(5000); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Errorf("a repeated name: %v", err)
	}

	// A text over the limit is left to the server, which drops it with a note.
	big := okSkill("one")
	big.Text += strings.Repeat("x", MaxSkillText)
	p.GlobalSkills = []SkillProposal{big}
	if err := p.Validate(5000); err != nil {
		t.Errorf("a long text: %v", err)
	}
	if err := big.Validate(); err == nil || !strings.Contains(err.Error(), "limit is") {
		t.Errorf("the owner edit is limited: %v", err)
	}

	g := okRecord("Everywhere")
	g.Global, g.Slice = true, slice
	p = okPlan()
	p.ADRs = []ADRProposal{g}
	if err := p.Validate(5000); err == nil || !strings.Contains(err.Error(), "names no slice") {
		t.Errorf("a global record with a slice: %v", err)
	}
}

func TestPlanJSONCarriesGlobalProposals(t *testing.T) {
	var p Plan
	in := `{"plan":"x","slices":[],"adrs":[{"title":"T","context":"C","decision":"D","consequences":"Q","global":true}],` +
		`"global_skills":[{"name":"n","description":"d","text":"t"}]}`
	if err := json.Unmarshal([]byte(in), &p); err != nil || len(p.ADRs) != 1 || !p.ADRs[0].Global || len(p.GlobalSkills) != 1 || p.GlobalSkills[0].Name != "n" {
		t.Fatalf("decoded: %+v, %v", p, err)
	}
	out, err := json.Marshal(okPlan())
	if err != nil || strings.Contains(string(out), "global") {
		t.Fatalf("a plan without global proposals encodes no global key: %s, %v", out, err)
	}
	// The by-hand request knows no global flag.
	n := NewDecisionRecord{ADRProposal: okRecord("T"), Scope: RecordScopeGlobal}
	n.Global = true
	if err := n.Validate(); err == nil {
		t.Error("global is part of a plan only")
	}
}
