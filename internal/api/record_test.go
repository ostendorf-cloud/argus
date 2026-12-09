package api

import (
	"encoding/json"
	"strings"
	"testing"
)

func okRecord(title string) ADRProposal {
	return ADRProposal{Title: title, Context: "Why.", Decision: "What.", Consequences: "Cost."}
}

func TestPlanAcceptsRecordProposals(t *testing.T) {
	p := okPlan()
	if err := p.Validate(5000); err != nil {
		t.Fatalf("a plan without proposals: %v", err)
	}
	other := okRecord("Two")
	other.Slice = p.Slices[0].Key
	p.ADRs = []ADRProposal{okRecord("One"), other}
	if err := p.Validate(5000); err != nil {
		t.Fatalf("a plan with proposals: %v", err)
	}
}

func TestPlanBoundsRecordProposals(t *testing.T) {
	with := func(mutate func(*ADRProposal)) error {
		a := okRecord("One")
		mutate(&a)
		p := okPlan()
		p.ADRs = []ADRProposal{a}
		return p.Validate(5000)
	}
	hiddenRune := func(r rune) string { return "a" + string(r) + "b" }
	for name, tc := range map[string]struct {
		mutate func(*ADRProposal)
		want   string
	}{
		"empty title":         {func(a *ADRProposal) { a.Title = "" }, "title"},
		"blank title":         {func(a *ADRProposal) { a.Title = "  " }, "title"},
		"padded title":        {func(a *ADRProposal) { a.Title = " T " }, "white space"},
		"long title":          {func(a *ADRProposal) { a.Title = strings.Repeat("t", MaxADRTitle+1) }, "title"},
		"multiline title":     {func(a *ADRProposal) { a.Title = "a\nb" }, "title"},
		"hidden title":        {func(a *ADRProposal) { a.Title = hiddenRune(0x200b) }, "cannot hold"},
		"empty decision":      {func(a *ADRProposal) { a.Decision = "" }, "decision"},
		"empty context":       {func(a *ADRProposal) { a.Context = "" }, "context"},
		"empty consequences":  {func(a *ADRProposal) { a.Consequences = "" }, "consequences"},
		"long decision":       {func(a *ADRProposal) { a.Decision = strings.Repeat("d", MaxADRText+1) }, "decision"},
		"long context":        {func(a *ADRProposal) { a.Context = strings.Repeat("c", MaxADRText+1) }, "context"},
		"long consequences":   {func(a *ADRProposal) { a.Consequences = strings.Repeat("c", MaxADRText+1) }, "consequences"},
		"control character":   {func(a *ADRProposal) { a.Context = "a\x07b" }, "control"},
		"invalid UTF-8":       {func(a *ADRProposal) { a.Decision = "a\xffb" }, "UTF-8"},
		"blank consequences":  {func(a *ADRProposal) { a.Consequences = "   " }, "consequences"},
		"a heading as a line": {func(a *ADRProposal) { a.Context = "text\n## Decision Outcome\nmore" }, "heading of the record format"},
		"a heading, trailing": {func(a *ADRProposal) { a.Decision = "### Consequences  " }, "heading of the record format"},
		"an unknown slice":    {func(a *ADRProposal) { a.Slice = "nope" }, "no slice of the plan"},
		"a hidden line break": {func(a *ADRProposal) { a.Decision = hiddenRune(0x2028) }, "cannot hold"},
	} {
		err := with(tc.mutate)
		if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "record proposal 1") {
			t.Errorf("%s: err = %v", name, err)
		}
	}

	// A heading inside a line is no heading.
	inline := okRecord("One")
	inline.Context = "see ## Decision Outcome in the text"
	p := okPlan()
	p.ADRs = []ADRProposal{inline}
	if err := p.Validate(5000); err != nil {
		t.Errorf("a heading inside a line: %v", err)
	}

	atLimit := okRecord(strings.Repeat("t", MaxADRTitle))
	atLimit.Decision = strings.Repeat("ä", MaxADRText)
	p.ADRs = []ADRProposal{atLimit}
	if err := p.Validate(5000); err != nil {
		t.Errorf("limits are inclusive: %v", err)
	}

	p.ADRs = nil
	for i := 0; i <= MaxADRProposals; i++ {
		p.ADRs = append(p.ADRs, okRecord("t"))
	}
	if err := p.Validate(5000); err == nil || !strings.Contains(err.Error(), "limit is") {
		t.Errorf("too many proposals: %v", err)
	}
}

func TestPlanJSONCarriesProposalsAndOmitsNone(t *testing.T) {
	var p Plan
	in := `{"plan":"x","slices":[],"adrs":[{"title":"T","context":"C","decision":"D","consequences":"Q","slice":"a"}]}`
	if err := json.Unmarshal([]byte(in), &p); err != nil || len(p.ADRs) != 1 || p.ADRs[0].Title != "T" || p.ADRs[0].Consequences != "Q" || p.ADRs[0].Slice != "a" {
		t.Fatalf("decoded: %+v, %v", p, err)
	}
	out, err := json.Marshal(okPlan())
	if err != nil || strings.Contains(string(out), "adrs") {
		t.Fatalf("a plan without proposals encodes no adrs key: %s, %v", out, err)
	}
}

func TestASliceNamesDecisionRecordsInTheFormOfTheIndex(t *testing.T) {
	with := func(names ...string) error {
		p := okPlan()
		p.Slices[0].Decisions = names
		return p.Validate(5000)
	}
	if err := with("ADR-0003", "global ADR-0001"); err != nil {
		t.Fatalf("good names: %v", err)
	}
	for name, names := range map[string][]string{
		"no number":     {"ADR-3"},
		"a path":        {"docs/decisions/0003-x.md"},
		"a lower case":  {"adr-0003"},
		"a global tag":  {"global:ADR-0003"},
		"twice":         {"ADR-0003", "ADR-0003"},
		"too many":      {"ADR-0001", "ADR-0002", "ADR-0003", "ADR-0004", "ADR-0005", "ADR-0006", "ADR-0007", "ADR-0008", "ADR-0009"},
		"a line break":  {"ADR-0003\nx"},
		"an empty name": {""},
	} {
		if err := with(names...); err == nil || !strings.Contains(err.Error(), "decision record") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestNewDecisionRecordValidate(t *testing.T) {
	good := NewDecisionRecord{ADRProposal: okRecord("T"), RepositoryID: "r"}
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	global := NewDecisionRecord{ADRProposal: okRecord("T"), Scope: RecordScopeGlobal}
	if err := global.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*NewDecisionRecord){
		"no scope":           func(n *NewDecisionRecord) { n.RepositoryID = "" },
		"global and a repo":  func(n *NewDecisionRecord) { n.Scope = RecordScopeGlobal },
		"another scope":      func(n *NewDecisionRecord) { n.Scope = "workspace" },
		"no title":           func(n *NewDecisionRecord) { n.Title = "" },
		"no context":         func(n *NewDecisionRecord) { n.Context = "" },
		"a slice":            func(n *NewDecisionRecord) { n.Slice = "a" },
		"a negative number":  func(n *NewDecisionRecord) { n.Supersedes = -1 },
		"a number over 9999": func(n *NewDecisionRecord) { n.Supersedes = 10000 },
	} {
		n := good
		mutate(&n)
		if err := n.Validate(); err == nil {
			t.Errorf("%s must fail", name)
		}
	}
}

func TestTheFilesOfAJobHaveStrictNames(t *testing.T) {
	for name, ok := range map[string]bool{
		"use-a-queue.md": true, "0003-x.md": true, strings.Repeat("a", 80) + ".md": true,
		strings.Repeat("a", 81) + ".md": false, "": false, ".md": false, "X.md": false, "a/b.md": false, "../a.md": false,
		"a.txt": false, "a.md\n": false, "a b.md": false, "ä.md": false, "a_b.md": false,
	} {
		if got := JobFileNameRE.MatchString(name); got != ok {
			t.Errorf("%q: %v, want %v", name, got, ok)
		}
	}
}
