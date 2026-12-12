package api

import (
	"fmt"
	"strings"
	"testing"
)

func okSlice(key string, deps ...string) Slice {
	return Slice{
		Key: key, Type: "feat", Branch: "work-" + key, Title: "Title " + key, Description: "Do the work of " + key + ".",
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

func TestValidateAcceptsDotAsTheOnlyPlannedPath(t *testing.T) {
	s := okSlice("a")
	s.PlannedPaths = []string{"."}
	if err := okPlan(s).Validate(5000); err != nil {
		t.Fatal(err)
	}
	if !s.MayChangeAnyPath() || okSlice("b").MayChangeAnyPath() {
		t.Error("MayChangeAnyPath is wrong")
	}
}

func TestValidateAcceptsAGoodPlan(t *testing.T) {
	p := okPlan(okSlice("a"), okSlice("b", "a"), okSlice("c", "a", "b"))
	if err := p.Validate(5000); err != nil {
		t.Fatal(err)
	}
}

func TestValidateSliceSummary(t *testing.T) {
	with := func(summary string) error {
		s := okSlice("one")
		s.Summary = summary
		return okPlan(s).Validate(5000)
	}
	// The summary is optional. An old plan has none.
	for _, ok := range []string{"", "Ein Satz.\nZwei Sätze.", strings.Repeat("ä", 300)} {
		if err := with(ok); err != nil {
			t.Errorf("summary %.20q: %v", ok, err)
		}
	}
	for name, bad := range map[string]string{
		"blank":         "   ",
		"above limit":   strings.Repeat("ä", 301),
		"control":       "a\x07b",
		"invalid UTF-8": "a\xffb",
	} {
		if err := with(bad); err == nil || !strings.Contains(err.Error(), "summary") {
			t.Errorf("%s: err = %v", name, err)
		}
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
		{"no type", with(func(s *Slice) { s.Type = "" }), "has the type"},
		{"unknown type", with(func(s *Slice) { s.Type = "feature" }), "has the type"},
		{"upper case type", with(func(s *Slice) { s.Type = "Fix" }), "has the type"},
		{"type with a slash", with(func(s *Slice) { s.Type = "feat/x" }), "has the type"},
		{"no branch", with(func(s *Slice) { s.Branch = "" }), "has the branch"},
		{"short branch", with(func(s *Slice) { s.Branch = "ab" }), "has the branch"},
		{"long branch", with(func(s *Slice) { s.Branch = long(51) }), "has the branch"},
		{"upper case branch", with(func(s *Slice) { s.Branch = "Add-It" }), "has the branch"},
		{"branch with a slash", with(func(s *Slice) { s.Branch = "feat/add-it" }), "has the branch"},
		{"branch with a space", with(func(s *Slice) { s.Branch = "add it" }), "has the branch"},
		{"branch with a leading dash", with(func(s *Slice) { s.Branch = "-add-it" }), "has the branch"},
		{"branch with a trailing dash", with(func(s *Slice) { s.Branch = "add-it-" }), "has the branch"},
		{"branch with a doubled dash", with(func(s *Slice) { s.Branch = "add--it" }), "has the branch"},
		{"branch with a dot", with(func(s *Slice) { s.Branch = "add.it" }), "has the branch"},
		{"branch with a line break", with(func(s *Slice) { s.Branch = "add-it\nx" }), "has the branch"},
		{"duplicate branch", okPlan(withBranch(okSlice("a"), "same-name"), withBranch(okSlice("b"), "same-name")), "which slice \"a\" has too"},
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
		{"dot with other paths", with(func(s *Slice) { s.PlannedPaths = []string{"internal/a", "."} }), "single planned path"},
		{"long path", with(func(s *Slice) { s.PlannedPaths = []string{long(301)} }), "longer than"},
		{"control character in path", with(func(s *Slice) { s.GeneratedPaths = []string{"a\tb\x01"} }), "control character"},
		{"empty path", with(func(s *Slice) { s.PlannedPaths = []string{" "} }), "empty"},
		{"skill without a scope", with(func(s *Slice) { s.Skills = []string{"review"} }), "names the skill"},
		{"skill with another scope", with(func(s *Slice) { s.Skills = []string{"local:review"} }), "names the skill"},
		{"skill with upper case", with(func(s *Slice) { s.Skills = []string{"repo:Review"} }), "names the skill"},
		{"skill with a slash", with(func(s *Slice) { s.Skills = []string{"repo:a/b"} }), "names the skill"},
		{"skill without a name", with(func(s *Slice) { s.Skills = []string{"global:"} }), "names the skill"},
		{"skill name above limit", with(func(s *Slice) { s.Skills = []string{"repo:" + long(65)} }), "names the skill"},
		{"skill with a line break", with(func(s *Slice) { s.Skills = []string{"repo:a\n"} }), "names the skill"},
		{"duplicate skill", with(func(s *Slice) { s.Skills = []string{"repo:a", "repo:a"} }), "twice"},
		{"too many skills", with(func(s *Slice) {
			for i := 0; i < 9; i++ {
				s.Skills = append(s.Skills, fmt.Sprintf("repo:s%d", i))
			}
		}), "limit is 8"},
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

func withBranch(s Slice, branch string) Slice {
	s.Branch = branch
	return s
}

func TestSameSlugWithAnotherTypeIsAnotherBranch(t *testing.T) {
	a, b := withBranch(okSlice("a"), "same-name"), withBranch(okSlice("b"), "same-name")
	b.Type = "fix"
	if err := okPlan(a, b).Validate(5000); err != nil {
		t.Fatal(err)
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

func TestValidateAcceptsSkillNamesAtTheEdge(t *testing.T) {
	s := okSlice("one")
	s.Skills = []string{"global:a", "repo:" + strings.Repeat("x", 64), "repo:a-1"}
	for i := len(s.Skills); i < MaxSliceSkills; i++ {
		s.Skills = append(s.Skills, fmt.Sprintf("global:s%d", i))
	}
	if err := okPlan(s).Validate(5000); err != nil {
		t.Fatal(err)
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
