package knowledge

import (
	"reflect"
	"strings"
	"testing"
)

func renderSteps() []PipelineStep {
	return []PipelineStep{
		{ID: "implement", Kind: KindImplement, Provider: ProviderClaude, Model: "claude-sonnet-5-5", Effort: "low"},
		{ID: "precheck", Kind: KindPrecheck},
		{ID: "review", Kind: KindReview, Provider: ProviderClaude, Instructions: "Look at the tests first.\n\nThen the code.\n"},
		{ID: "merge", Kind: KindMerge},
	}
}

func renderedPipeline(t *testing.T, p Pipeline) string {
	t.Helper()
	text, _ := RenderPipeline(p)
	return text
}

func TestRenderThenParseGivesTheSameDefinition(t *testing.T) {
	odd := []string{
		"one line",
		"two lines\nsecond\n",
		"no final line feed\nsecond",
		"two final line feeds\n\n",
		"many final line feeds\n\n\n\n",
		"\nleading blank line\ntext\n",
		"# not a comment\n- not a list\nkey: value\nsteps:\n  - id: x\n",
		"  indented first line\nsecond\n",
		"first\n  indented second\n    more\n",
		"trailing spaces  \nsecond  \n",
		"a line of spaces\n   \nfollows\n",
		"quote \" and \\ backslash\nand 'single'\n",
		"unicode: ünï cöde\nsecond\n",
		"|- looks like a header\n> another\n",
		"colon: in a one line value",
		"- a dash first",
		"#hash first",
		"'single quoted'",
		`"double quoted"`,
		"ends with colon:",
		"a #hash inside",
		"   ",
		"\n\n",
	}
	for _, text := range odd {
		t.Run(strings.ReplaceAll(text, "\n", "~"), func(t *testing.T) {
			p := Pipeline{Version: 1, Name: "own", Kind: PipelineDevelopment, Description: "Use for \"odd\": text, # and more.", Steps: renderSteps()}
			own := PipelineStep{ID: "check", Kind: KindSession, Provider: ProviderClaude, Brief: text, Access: AccessRead, Result: ResultNotes}
			p.Steps = append(p.Steps[:2:2], append([]PipelineStep{own}, p.Steps[2:]...)...)
			p.Steps[0].Instructions = text
			got, parsed, problems := CheckPipelineDefinition(p)
			if strings.TrimSpace(text) == "" {
				// An own step needs a brief, and a blank one is refused with the field.
				if len(problems) == 0 || problems[0].Field != "steps[2].brief" {
					t.Fatalf("blank brief: problems = %+v", problems)
				}
				return
			}
			if len(problems) != 0 {
				t.Fatalf("problems = %+v\n%s", problems, got)
			}
			want := p
			want.Path = PipelineFile("own")
			if !reflect.DeepEqual(parsed, want) {
				t.Fatalf("parsed differs\nwant %+v\ngot  %+v\n%s", want, parsed, got)
			}
			if again, _ := RenderPipeline(parsed); again != got {
				t.Fatalf("render is not stable\n%s\n%s", got, again)
			}
		})
	}
}

func TestEveryRenderedBuiltInPipelinePassesTheValidation(t *testing.T) {
	for _, p := range BuiltinPipelines(nil) {
		text, parsed, problems := CheckPipelineDefinition(p)
		if len(problems) != 0 {
			t.Fatalf("%s: %+v\n%s", p.Name, problems, text)
		}
		if parsed.Name != p.Name || len(parsed.Steps) != len(p.Steps) {
			t.Fatalf("%s: parsed = %+v", p.Name, parsed)
		}
		if _, ps := ParsePipeline(PipelineFile(p.Name), []byte(text)); HasErrors(ps) {
			t.Fatalf("%s: %+v", p.Name, ps)
		}
	}
}

func TestRenderIsCanonical(t *testing.T) {
	p := Pipeline{Name: "docs", Kind: PipelineDevelopment, Description: "Docs only.", Steps: renderSteps()}
	want := `version: 1
name: docs
description: Docs only.
kind: development
steps:
  - id: implement
    kind: implement
    model: claude-sonnet-5-5
    effort: low
  - id: precheck
    kind: precheck
  - id: review
    kind: review
    instructions: |
      Look at the tests first.

      Then the code.
  - id: merge
    kind: merge
`
	if got := renderedPipeline(t, p); got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

func TestProblemsCarryTheFieldTheyBelongTo(t *testing.T) {
	base := func() Pipeline {
		return Pipeline{Name: "docs", Kind: PipelineDevelopment, Description: "Docs only.", Steps: renderSteps()}
	}
	tests := []struct {
		name  string
		edit  func(p *Pipeline)
		field string
	}{
		{"empty description", func(p *Pipeline) { p.Description = "" }, "description"},
		{"long description", func(p *Pipeline) { p.Description = strings.Repeat("a", MaxPipelineDescription+1) }, "description"},
		{"unknown kind", func(p *Pipeline) { p.Kind = "other" }, "kind"},
		{"bad name", func(p *Pipeline) { p.Name = "Docs" }, "name"},
		{"bad model", func(p *Pipeline) { p.Steps[0].Model = "no good" }, "steps[0].model"},
		{"bad effort", func(p *Pipeline) { p.Steps[0].Effort = "huge" }, "steps[0].effort"},
		{"model on precheck", func(p *Pipeline) { p.Steps[1].Model = "sonnet" }, "steps[1].model"},
		{"duplicate id", func(p *Pipeline) { p.Steps[1].ID = "implement" }, "steps[1].id"},
		{"bad id", func(p *Pipeline) { p.Steps[2].ID = "Review" }, "steps[2].id"},
		{"empty step kind", func(p *Pipeline) { p.Steps[2].Kind = "" }, "steps[2].kind"},
		{"order", func(p *Pipeline) { p.Steps[0], p.Steps[1] = p.Steps[1], p.Steps[0] }, "steps[1]"},
		{"own step without brief", func(p *Pipeline) {
			p.Steps = append(p.Steps[:2:2], append([]PipelineStep{{ID: "mine", Kind: KindSession, Access: AccessRead, Result: ResultNotes}}, p.Steps[2:]...)...)
		}, "steps[2].brief"},
		{"own step with a bad access", func(p *Pipeline) {
			p.Steps = append(p.Steps[:2:2], append([]PipelineStep{{ID: "mine", Kind: KindSession, Brief: "x", Access: "rw", Result: ResultNotes}}, p.Steps[2:]...)...)
		}, "steps[2].access"},
		{"control character in a brief", func(p *Pipeline) { p.Steps[2].Instructions = "a\x01b\n" }, "steps[2].instructions"},
		{"missing merge", func(p *Pipeline) { p.Steps = p.Steps[:3] }, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := base()
			tc.edit(&p)
			_, _, problems := CheckPipelineDefinition(p)
			if len(problems) == 0 {
				t.Fatal("no problem")
			}
			found := false
			for _, pr := range problems {
				if pr.Field == tc.field {
					found = true
				}
			}
			if !found {
				t.Fatalf("no problem for %q: %+v", tc.field, problems)
			}
		})
	}
}

func TestTheDefinitionIsTrimmedLikeAFile(t *testing.T) {
	p := Pipeline{Name: " docs ", Kind: " development", Description: "  Docs only. ", Steps: renderSteps()}
	p.Steps[0].Model = " claude-sonnet-5-5 "
	_, parsed, problems := CheckPipelineDefinition(p)
	if len(problems) != 0 || parsed.Name != "docs" || parsed.Description != "Docs only." || parsed.Steps[0].Model != "claude-sonnet-5-5" {
		t.Fatalf("parsed = %+v, problems = %+v", parsed, problems)
	}
}
