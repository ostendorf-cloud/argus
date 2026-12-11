package knowledge

import (
	"reflect"
	"strings"
	"testing"
)

// hostileBase is a valid pipeline: the implement step, the precheck, an own step, the review and
// the merge.
func hostileBase() Pipeline {
	steps := renderSteps()
	own := PipelineStep{ID: "check", Kind: KindSession, Provider: ProviderClaude, Brief: "Check it.", Access: AccessRead, Result: ResultNotes}
	steps[0].Model, steps[0].Effort = "", ""
	steps[2].Instructions = ""
	steps = append(steps[:2:2], append([]PipelineStep{own}, steps[2:]...)...)
	return Pipeline{Version: 1, Name: "own", Kind: PipelineDevelopment, Description: "Plain.", Steps: steps}
}

// A hostile value in any field either reads back as the same definition or is refused with a
// problem. It never reads back as another definition.
func TestHostileValuesRoundTripOrAreRefused(t *testing.T) {
	values := map[string]string{
		"carriage return":      "line one\r\nline two\r\n",
		"lone carriage return": "a\rb",
		"tab":                  "col\tumn\n\tindented with a tab\n",
		"hidden characters":    "zero" + string(rune(0x200b)) + "width" + string(rune(0x202e)) + "flip" + string(rune(0xa0)) + "nbsp" + string(rune(0xfeff)) + "bom\x00nul\x1b[31mesc",
		"document start":       "---\nnot a new document\n",
		"document end":         "text\n...\nmore\n",
		"both markers":         "---\nkey: value\n...\n---\n",
		"delimiter":            "before\n" + ExtraInstructionsMarker + "\nafter\n",
		"delimiter spaced":     "pipeline\n  extra   instructions\n",
		"very long line":       strings.Repeat("word ", 4000),
		"very long word":       strings.Repeat("x", 20000),
		"newline in one line":  "first\nsecond",
	}
	type setter func(p *Pipeline, v string)
	fields := map[string]setter{
		"description":  func(p *Pipeline, v string) { p.Description = v },
		"instructions": func(p *Pipeline, v string) { p.Steps[0].Instructions = v },
		"brief":        func(p *Pipeline, v string) { p.Steps[2].Brief = v },
		"model":        func(p *Pipeline, v string) { p.Steps[0].Model = v },
		"effort":       func(p *Pipeline, v string) { p.Steps[0].Effort = v },
		"id":           func(p *Pipeline, v string) { p.Steps[0].ID = v },
		"provider":     func(p *Pipeline, v string) { p.Steps[0].Provider = v },
		"access":       func(p *Pipeline, v string) { p.Steps[2].Access = v },
		"result":       func(p *Pipeline, v string) { p.Steps[2].Result = v },
	}
	t.Run("the base is valid", func(t *testing.T) {
		if _, _, problems := CheckPipelineDefinition(hostileBase()); len(problems) != 0 {
			t.Fatalf("problems = %+v", problems)
		}
	})
	base := hostileBase
	for fname, set := range fields {
		for vname, v := range values {
			t.Run(fname+"/"+vname, func(t *testing.T) {
				p := base()
				set(&p, v)
				text, parsed, problems := CheckPipelineDefinition(p)
				if len(problems) > 0 {
					return
				}
				want := trimPipeline(p)
				want.Path = PipelineFile("own")
				if !reflect.DeepEqual(parsed, want) {
					t.Fatalf("parsed differs from the input\nwant %+v\ngot  %+v\n%q", want, parsed, text)
				}
				// The text on its own reads back the same, not only the check that made it.
				again, ps := ParsePipeline(PipelineFile("own"), []byte(text))
				if HasErrors(ps) || !reflect.DeepEqual(again, want) {
					t.Fatalf("the text reads back differently: %+v\n%q", ps, text)
				}
			})
		}
	}
	// A delimiter text in a step text is refused, in any spelling.
	for _, name := range []string{"delimiter", "delimiter spaced"} {
		p := base()
		p.Steps[0].Instructions = values[name]
		if _, _, problems := CheckPipelineDefinition(p); len(problems) == 0 {
			t.Errorf("%s in the instructions is not refused", name)
		}
	}
}

// Text with odd characters that no rule refuses keeps them exactly.
func TestOddInstructionTextReadsBackExactly(t *testing.T) {
	for name, text := range map[string]string{
		"tab":            "col\tumn\n\tindented\n",
		"document start": "---\nnot a new document\n",
		"document end":   "text\n...\nmore\n",
		"long line":      strings.Repeat("word ", 4000),
	} {
		p := hostileBase()
		p.Steps[0].Instructions = text
		_, parsed, problems := CheckPipelineDefinition(p)
		if len(problems) > 0 {
			t.Logf("%s is refused: %+v", name, problems)
			continue
		}
		if parsed.Steps[0].Instructions != text {
			t.Errorf("%s reads back as %q", name, parsed.Steps[0].Instructions)
		}
	}
}
