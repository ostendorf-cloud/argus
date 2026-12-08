package api

import (
	"strings"
	"testing"
)

func okSlice(key string, deps ...string) Slice {
	return Slice{
		Key: key, Title: "Title " + key, Description: "Do the work of " + key + ".",
		Acceptance: []string{"It works."}, DependsOn: deps, EstimatedLines: 100,
		PlannedPaths: []string{"internal/" + key}, GeneratedPaths: nil,
	}
}

func okPlan(slices ...Slice) Plan {
	if len(slices) == 0 {
		slices = []Slice{okSlice("one")}
	}
	return Plan{Text: "The plan.", Slices: slices}
}

func TestValidateAcceptsAGoodPlan(t *testing.T) {
	p := okPlan(okSlice("a"), okSlice("b", "a"), okSlice("c", "a", "b"))
	if err := p.Validate(5000); err != nil {
		t.Fatal(err)
	}
}

func TestValidateRejects(t *testing.T) {
	long := func(n int) string { return strings.Repeat("x", n) }
	with := func(f func(s *Slice)) Plan {
		s := okSlice("one")
		f(&s)
		return okPlan(s)
	}
	cases := []struct {
		name string
		plan Plan
		want string
	}{
		{"empty text", Plan{Text: " ", Slices: []Slice{okSlice("one")}}, "plan text must not be blank"},
		{"text above limit", Plan{Text: long(MaxPlanText + 1), Slices: []Slice{okSlice("one")}}, "plan text has"},
		{"control character in text", Plan{Text: "a\x07b", Slices: []Slice{okSlice("one")}}, "control character"},
		{"NUL in text", Plan{Text: "a\x00b", Slices: []Slice{okSlice("one")}}, "control character"},
		{"invalid UTF-8", Plan{Text: "a\xffb", Slices: []Slice{okSlice("one")}}, "UTF-8"},
		{"no slice", Plan{Text: "x"}, "at least one slice"},
		{"too many slices", okPlan(manySlices(MaxSlices + 1)...), "13 slices"},
		{"bad key", with(func(s *Slice) { s.Key = "Bad Key" }), "key"},
		{"key too long", with(func(s *Slice) { s.Key = long(33) }), "key"},
		{"empty title", with(func(s *Slice) { s.Title = "" }), "title must not be empty"},
		{"title above limit", with(func(s *Slice) { s.Title = long(121) }), "title has 121"},
		{"title with newline", with(func(s *Slice) { s.Title = "a\nb" }), "control character"},
		{"description above limit", with(func(s *Slice) { s.Description = long(8001) }), "description has"},
		{"no acceptance", with(func(s *Slice) { s.Acceptance = nil }), "acceptance criteria"},
		{"too many acceptance", with(func(s *Slice) { s.Acceptance = make([]string, 21) }), "acceptance criteria"},
		{"acceptance above limit", with(func(s *Slice) { s.Acceptance = []string{long(501)} }), "acceptance criterion has"},
		{"empty acceptance", with(func(s *Slice) { s.Acceptance = []string{""} }), "must not be empty"},
		{"zero lines", with(func(s *Slice) { s.EstimatedLines = 0 }), "changed lines"},
		{"lines above limit", with(func(s *Slice) { s.EstimatedLines = 5001 }), "changed lines"},
		{"no planned path", with(func(s *Slice) { s.PlannedPaths = nil }), "planned paths"},
		{"too many planned paths", with(func(s *Slice) { s.PlannedPaths = make([]string, 51) }), "planned paths"},
		{"too many generated paths", with(func(s *Slice) { s.GeneratedPaths = make([]string, 51) }), "generated paths"},
		{"absolute path", with(func(s *Slice) { s.PlannedPaths = []string{"/etc"} }), "not relative"},
		{"backslash in path", with(func(s *Slice) { s.PlannedPaths = []string{"a\\..\\b"} }), "backslash"},
		{"leading backslash", with(func(s *Slice) { s.PlannedPaths = []string{"\\etc"} }), "backslash"},
		{"parent path", with(func(s *Slice) { s.PlannedPaths = []string{"a/../b"} }), "leaves the repository"},
		{"long path", with(func(s *Slice) { s.PlannedPaths = []string{long(301)} }), "longer than"},
		{"control character in path", with(func(s *Slice) { s.GeneratedPaths = []string{"a\tb\x01"} }), "control character"},
		{"empty path", with(func(s *Slice) { s.PlannedPaths = []string{" "} }), "empty"},
		{"duplicate key", okPlan(okSlice("a"), okSlice("a")), "used by more than one"},
		{"unknown dependency", okPlan(okSlice("a", "zzz")), "no slice of the plan"},
		{"self dependency", okPlan(okSlice("a", "a")), "depends on itself"},
		{"double dependency", okPlan(okSlice("a"), okSlice("b", "a", "a")), "twice"},
		{"cycle of two", okPlan(okSlice("a", "b"), okSlice("b", "a")), "a -> b -> a"},
		{"cycle of three", okPlan(okSlice("a", "c"), okSlice("b", "a"), okSlice("c", "b")), "cycle"},
		{"cycle behind a root", okPlan(okSlice("r"), okSlice("a", "r", "b"), okSlice("b", "a")), "cycle"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := c.plan.Validate(5000)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want an error with %q", err, c.want)
			}
		})
	}
}

func manySlices(n int) []Slice {
	out := make([]Slice, n)
	for i := range out {
		out[i] = okSlice("s" + strings.Repeat("a", i))
	}
	return out
}

func TestValidateLimitsAtTheEdge(t *testing.T) {
	s := okSlice("one")
	s.Title = strings.Repeat("t", 120)
	s.Description = strings.Repeat("d", 8000)
	s.Acceptance = make([]string, 20)
	for i := range s.Acceptance {
		s.Acceptance[i] = strings.Repeat("a", 500)
	}
	s.EstimatedLines = 5000
	s.PlannedPaths = make([]string, 50)
	for i := range s.PlannedPaths {
		s.PlannedPaths[i] = strings.Repeat("p", 300)
	}
	p := Plan{Text: strings.Repeat("x", MaxPlanText), Slices: []Slice{s}}
	if err := p.Validate(5000); err != nil {
		t.Fatal(err)
	}
	if err := okPlan(manySlices(MaxSlices)...).Validate(5000); err != nil {
		t.Fatal(err)
	}
	if err := (Plan{Text: "multi\nline\ttext", Slices: []Slice{okSlice("one")}}).Validate(5000); err != nil {
		t.Fatalf("newline and tab are allowed in a text: %v", err)
	}
}

func TestValidateUsesTheLineLimitOfTheItem(t *testing.T) {
	s := okSlice("one")
	s.EstimatedLines = 300
	if err := okPlan(s).Validate(200); err == nil {
		t.Fatal("300 lines must fail a limit of 200")
	}
	if err := okPlan(s).Validate(300); err != nil {
		t.Fatal(err)
	}
}

func TestValidateConceptChange(t *testing.T) {
	good := func() Plan {
		p := okPlan()
		p.ConceptChange = &ConceptChange{Reason: "The idea adds a new part.", Text: "# Concept\n\nNew text.\n"}
		return p
	}
	if err := good().Validate(5000); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		edit func(c *ConceptChange)
		want string
	}{
		{"empty reason", func(c *ConceptChange) { c.Reason = "" }, "reason"},
		{"long reason", func(c *ConceptChange) { c.Reason = strings.Repeat("r", MaxConceptReason+1) }, "reason"},
		{"empty text", func(c *ConceptChange) { c.Text = "  " }, "concept text must not be empty"},
		{"long text", func(c *ConceptChange) { c.Text = strings.Repeat("t", MaxConceptBytes+1) }, "concept text has"},
		{"control character", func(c *ConceptChange) { c.Text = "a\x1bb" }, "control character"},
		{"invalid UTF-8", func(c *ConceptChange) { c.Text = "a\xff" }, "UTF-8"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := good()
			c.edit(p.ConceptChange)
			err := p.Validate(5000)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want %q", err, c.want)
			}
		})
	}
	p := good()
	p.ConceptChange.Text = strings.Repeat("t", MaxConceptBytes)
	if err := p.Validate(5000); err != nil {
		t.Fatalf("a text at the cap must pass: %v", err)
	}
}

func TestValidateConceptTextOfTheOwner(t *testing.T) {
	if err := ValidateConceptText("# Fine\n"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateConceptText(""); err == nil {
		t.Fatal("an empty text must fail")
	}
}
