package api

import "testing"

func TestASliceMayNameAPipelineInTheFormOfAName(t *testing.T) {
	s := Slice{Key: "a", Type: "feat", Branch: "add-a-thing", Title: "Add a thing", Description: "Build it.",
		Acceptance: []string{"works"}, EstimatedLines: 10, PlannedPaths: []string{"internal/a"}}
	for _, name := range []string{"", "docs", "code-2"} {
		s.Pipeline = name
		if err := (Plan{Text: "plan", Slices: []Slice{s}}).Validate(1000); err != nil {
			t.Errorf("pipeline %q: %v", name, err)
		}
	}
	for _, name := range []string{"Docs", "-docs", "docs-", "a b", "docs\n"} {
		s.Pipeline = name
		if err := (Plan{Text: "plan", Slices: []Slice{s}}).Validate(1000); err == nil {
			t.Errorf("pipeline %q is accepted", name)
		}
	}
}
