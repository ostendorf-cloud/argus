package api

import (
	"encoding/json"
	"strings"
	"testing"
)

func okADR(title string) ADRProposal {
	return ADRProposal{Title: title, Context: "Why.", Decision: "What.", Consequences: "Cost."}
}

func TestPlanAcceptsADRProposals(t *testing.T) {
	p := okPlan()
	if err := p.Validate(5000); err != nil {
		t.Fatalf("a plan without proposals: %v", err)
	}
	p.ADRs = []ADRProposal{okADR("One"), {Title: "Two", Decision: "Only a decision."}}
	if err := p.Validate(5000); err != nil {
		t.Fatalf("a plan with proposals: %v", err)
	}
}

func TestPlanBoundsADRProposals(t *testing.T) {
	with := func(mutate func(*ADRProposal)) error {
		a := okADR("One")
		mutate(&a)
		p := okPlan()
		p.ADRs = []ADRProposal{a}
		return p.Validate(5000)
	}
	for name, tc := range map[string]struct {
		mutate func(*ADRProposal)
		want   string
	}{
		"empty title":        {func(a *ADRProposal) { a.Title = "" }, "title"},
		"blank title":        {func(a *ADRProposal) { a.Title = "  " }, "title"},
		"long title":         {func(a *ADRProposal) { a.Title = strings.Repeat("t", MaxADRTitle+1) }, "title"},
		"multiline title":    {func(a *ADRProposal) { a.Title = "a\nb" }, "title"},
		"empty decision":     {func(a *ADRProposal) { a.Decision = "" }, "decision"},
		"long decision":      {func(a *ADRProposal) { a.Decision = strings.Repeat("d", MaxADRText+1) }, "decision"},
		"long context":       {func(a *ADRProposal) { a.Context = strings.Repeat("c", MaxADRText+1) }, "context"},
		"long consequences":  {func(a *ADRProposal) { a.Consequences = strings.Repeat("c", MaxADRText+1) }, "consequences"},
		"control character":  {func(a *ADRProposal) { a.Context = "a\x07b" }, "control"},
		"invalid UTF-8":      {func(a *ADRProposal) { a.Decision = "a\xffb" }, "UTF-8"},
		"blank consequences": {func(a *ADRProposal) { a.Consequences = "   " }, "consequences"},
	} {
		err := with(tc.mutate)
		if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "ADR proposal 1") {
			t.Errorf("%s: err = %v", name, err)
		}
	}

	atLimit := okADR(strings.Repeat("t", MaxADRTitle))
	atLimit.Decision = strings.Repeat("ä", MaxADRText)
	p := okPlan()
	p.ADRs = []ADRProposal{atLimit}
	if err := p.Validate(5000); err != nil {
		t.Errorf("limits are inclusive: %v", err)
	}

	p.ADRs = nil
	for i := 0; i <= MaxADRProposals; i++ {
		p.ADRs = append(p.ADRs, okADR("t"))
	}
	if err := p.Validate(5000); err == nil || !strings.Contains(err.Error(), "limit is") {
		t.Errorf("too many proposals: %v", err)
	}
}

func TestPlanJSONCarriesProposalsAndOmitsNone(t *testing.T) {
	var p Plan
	in := `{"plan":"x","slices":[],"adrs":[{"title":"T","context":"C","decision":"D","consequences":"Q"}]}`
	if err := json.Unmarshal([]byte(in), &p); err != nil || len(p.ADRs) != 1 || p.ADRs[0].Title != "T" || p.ADRs[0].Consequences != "Q" {
		t.Fatalf("decoded: %+v, %v", p, err)
	}
	out, err := json.Marshal(okPlan())
	if err != nil || strings.Contains(string(out), "adrs") {
		t.Fatalf("a plan without proposals encodes no adrs key: %s, %v", out, err)
	}
}

func TestNewADRValidate(t *testing.T) {
	good := NewADR{ADRProposal: okADR("T")}
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{ADRProposed, ADRAccepted} {
		n := good
		n.Status = status
		if err := n.Validate(); err != nil {
			t.Errorf("status %q: %v", status, err)
		}
	}
	for _, status := range []string{ADRRejected, ADRSuperseded, "other"} {
		n := good
		n.Status = status
		if err := n.Validate(); err == nil {
			t.Errorf("status %q must fail", status)
		}
	}
	n := good
	n.SupersedesID, n.Status = "x", ADRProposed
	if err := n.Validate(); err == nil {
		t.Error("a replacing record must be accepted")
	}
	n.Title = ""
	if err := n.Validate(); err == nil {
		t.Error("a record without a title must fail")
	}
}
