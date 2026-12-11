package knowledge

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/core"
)

const docsPipeline = `version: 1
name: docs
description: Use for slices that change documentation only.
kind: development
steps:
  - id: write
    kind: implement
    model: claude-sonnet-5-5
    effort: low
    instructions: |
      Change documentation files only.
  - id: style
    kind: session
    brief: |
      Check the prose for the style rules.
      # not a comment, text of the brief
    access: write
    result: notes
  - id: checks
    kind: precheck
  - id: review
    kind: review
    effort: medium
  - id: security
    kind: session
    brief: Look for leaked secrets.
    access: read
    result: blocking
  - id: ship
    kind: merge
`

func problemText(ps []Problem) string {
	var b strings.Builder
	for _, p := range ps {
		b.WriteString(p.String() + "\n")
	}
	return b.String()
}

func TestParsePipelineValid(t *testing.T) {
	p, ps := ParsePipeline("pipeline/docs.yaml", []byte(docsPipeline))
	if HasErrors(ps) {
		t.Fatalf("problems:\n%s", problemText(ps))
	}
	if p.Name != "docs" || p.Kind != PipelineDevelopment || len(p.Steps) != 6 {
		t.Fatalf("pipeline = %+v", p)
	}
	w := p.Steps[0]
	if w.Provider != "claude" || w.Model != "claude-sonnet-5-5" || w.Effort != "low" || w.Instructions != "Change documentation files only.\n" {
		t.Fatalf("step 0 = %+v", w)
	}
	if got := p.Steps[1].Brief; !strings.Contains(got, "# not a comment") {
		t.Fatalf("brief = %q", got)
	}
	// What the file leaves out stays empty, the workspace settings fill it when the step runs.
	if rv := p.Steps[3]; rv.Model != "" || rv.Effort != "medium" {
		t.Fatalf("review = %+v", rv)
	}
	if pc := p.Steps[2]; pc.Provider != "" || pc.Model != "" {
		t.Fatalf("precheck holds session fields: %+v", pc)
	}
}

// dev builds a development pipeline file from step blocks.
func dev(steps ...string) string {
	return "version: 1\nname: x\ndescription: d\nkind: development\nsteps:\n" + strings.Join(steps, "")
}

const (
	sImpl   = "  - id: impl\n    kind: implement\n"
	sPre    = "  - id: pre\n    kind: precheck\n"
	sRev    = "  - id: rev\n    kind: review\n"
	sMerge  = "  - id: merge\n    kind: merge\n"
	sRework = "  - id: fix\n    kind: rework\n"
)

func own(id, access string) string {
	return "  - id: " + id + "\n    kind: session\n    brief: text\n    access: " + access + "\n    result: notes\n"
}

func TestParsePipelineProblems(t *testing.T) {
	long := strings.Repeat("a", MaxStepBrief+1)
	var many []string
	many = append(many, sImpl)
	for i := range MaxPipelineSteps {
		many = append(many, fmt.Sprintf("  - id: s%d\n    kind: session\n    brief: b\n    access: read\n    result: notes\n", i))
	}
	tests := []struct {
		name string
		src  string
		want string
	}{
		{"no version", "name: x\ndescription: d\nkind: development\nsteps:\n" + sImpl, "version is required"},
		{"bad version", strings.Replace(dev(sImpl), "version: 1", "version: 2", 1), "version must be 1"},
		{"unknown key", "colour: red\n" + dev(sImpl), "the key colour is not known"},
		{"name differs from file", strings.Replace(dev(sImpl, sPre, sRev, sMerge), "name: x", "name: y", 1), "name must be the name of the file"},
		{"no description", strings.Replace(dev(sImpl, sPre, sRev, sMerge), "description: d\n", "", 1), "description is required"},
		{"unknown pipeline kind", strings.Replace(dev(sImpl), "kind: development", "kind: other", 1), "pipeline kind"},
		{"unknown step kind", dev("  - id: a\n    kind: deploy\n"), "step kind deploy is not known"},
		{"unknown provider", dev("  - id: a\n    kind: implement\n    provider: openai\n"), "provider openai is not known"},
		{"bad model", dev("  - id: a\n    kind: implement\n    model: \"bad model\"\n"), "model name is not valid"},
		{"bad effort", dev("  - id: a\n    kind: implement\n    effort: extreme\n"), "effort extreme is not known"},
		{"duplicate id", dev(sImpl, strings.Replace(sPre, "pre", "impl", 1)), "step id impl is used twice"},
		{"no implement", dev(sPre, sRev, sMerge), "needs an implement step"},
		{"no precheck", dev(sImpl, sRev, sMerge), "needs a precheck step"},
		{"no review", dev(sImpl, sPre, sMerge), "needs a review step"},
		{"no merge", dev(sImpl, sPre, sRev), "needs a merge step"},
		{"merge not last", dev(sImpl, sPre, sRev, sMerge, own("late", "read")), "merge step must be the last"},
		{"wrong order", dev(sImpl, sRev, sPre, sMerge), "order implement, precheck, review, merge"},
		{"rework before implement", dev(sRework, sImpl, sPre, sRev, sMerge), "rework step must stand after implement"},
		{"fixed step twice", dev(sImpl, strings.Replace(sImpl, "impl", "impl2", 1), sPre, sRev, sMerge), "appears twice"},
		{"own step before implement", dev(own("early", "read"), sImpl, sPre, sRev, sMerge), "after the implement step"},
		{"write after precheck", dev(sImpl, sPre, own("late", "write"), sRev, sMerge), "must come before precheck"},
		{"read after review is fine but session needs brief", dev(sImpl, sPre, sRev, "  - id: a\n    kind: session\n    access: read\n    result: notes\n", sMerge), "needs a brief"},
		{"own step without access", dev(sImpl, "  - id: a\n    kind: session\n    brief: b\n    result: notes\n", sPre, sRev, sMerge), "needs access"},
		{"own step bad result", dev(sImpl, "  - id: a\n    kind: session\n    brief: b\n    access: read\n    result: maybe\n", sPre, sRev, sMerge), "result must be blocking or notes"},
		{"brief on fixed step", dev("  - id: a\n    kind: implement\n    brief: b\n"), "belongs to a step of the kind session"},
		{"model on precheck", dev(sImpl, "  - id: a\n    kind: precheck\n    model: x\n"), "runs no session"},
		{"plan in development", dev("  - id: a\n    kind: plan\n"), "belongs to a refinement"},
		{"brief too long", dev(sImpl, "  - id: a\n    kind: session\n    brief: "+long+"\n    access: read\n    result: notes\n"), "longer than"},
		{"too many steps", dev(many...), "more than 30 entries"},
		{"nested list in step", dev("  - id: a\n    kind: implement\n    instructions:\n      - x\n"), "sequences are not supported"},
		{"hidden character", dev("  - id: a\n    kind: implement\n    instructions: \"a" + string(rune(0x200b)) + "b\"\n"), "invisible or formatting"},
		{"no steps", "version: 1\nname: x\ndescription: d\nkind: development\n", "needs a list steps"},
		{"content after list", dev(sImpl) + "extra: 1\n", "nothing may follow"},
		{"refinement without plan", "version: 1\nname: x\ndescription: d\nkind: refinement\nsteps:\n" + own("a", "read"), "needs the step kind plan"},
		{"refinement own step that writes", "version: 1\nname: x\ndescription: d\nkind: refinement\nsteps:\n  - id: p\n    kind: plan\n" + own("a", "write"), "may only read"},
		{"refinement own step before the plan", "version: 1\nname: x\ndescription: d\nkind: refinement\nsteps:\n" + own("a", "read") + "  - id: p\n    kind: plan\n", "must come after the plan step"},
		{"refinement review", "version: 1\nname: x\ndescription: d\nkind: refinement\nsteps:\n  - id: p\n    kind: plan\n" + sRev, "takes the step kind plan"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.want == "" {
				t.Skip("covered elsewhere")
			}
			_, ps := ParsePipeline("pipeline/x.yaml", []byte(tc.src))
			if !HasErrors(ps) || !strings.Contains(problemText(ps), tc.want) {
				t.Fatalf("want a problem with %q, got:\n%s", tc.want, problemText(ps))
			}
		})
	}
}

func TestParsePipelineRefusesAScalarStepsKey(t *testing.T) {
	src := "version: 1\nname: docs\ndescription: Docs.\nkind: development\nsteps: implement\n"
	_, ps := ParsePipeline("pipeline/docs.yaml", []byte(src))
	if !HasErrors(ps) || !strings.Contains(problemText(ps), "steps must be a list") {
		t.Fatalf("problems:\n%s", problemText(ps))
	}
}

func TestParsePipelineLines(t *testing.T) {
	_, ps := ParsePipeline("pipeline/x.yaml", []byte(dev(sImpl, "  - id: a\n    kind: precheck\n    model: x\n", sRev, sMerge)))
	if len(ps) != 1 || ps[0].Line != 10 {
		t.Fatalf("problems = %v", ps)
	}
}

func TestParsePipelineFileCap(t *testing.T) {
	src := dev(sImpl) + "# " + strings.Repeat("x", MaxPipelineFile)
	if _, ps := ParsePipeline("pipeline/x.yaml", []byte(src)); !strings.Contains(problemText(ps), "larger than") {
		t.Fatalf("problems = %v", ps)
	}
}

func TestBuiltinPipelinesAreValid(t *testing.T) {
	set := map[core.StepType]core.StepSetting{core.StepReview: {Model: "opus", Effort: "max"}}
	ps := BuiltinPipelines(set)
	if len(ps) != 2 || ps[0].Name != "default" || ps[1].Name != "refinement" || !ps[0].BuiltIn {
		t.Fatalf("builtin = %+v", ps)
	}
	if got := ps[0].Steps[2]; got.Kind != "review" || got.Model != "opus" || got.Effort != "max" {
		t.Fatalf("review = %+v", got)
	}
	// The built-in pipelines pass the rules that apply to a file.
	for _, p := range ps {
		var b strings.Builder
		fmt.Fprintf(&b, "version: 1\nname: %s\ndescription: %s\nkind: %s\nsteps:\n", p.Name, p.Description, p.Kind)
		for _, s := range p.Steps {
			fmt.Fprintf(&b, "  - id: %s\n    kind: %s\n", s.ID, s.Kind)
		}
		if _, probs := ParsePipeline("pipeline/"+p.Name+".yaml", []byte(b.String())); HasErrors(probs) {
			t.Fatalf("%s: %s", p.Name, problemText(probs))
		}
	}
}

func TestValidatePipelinesInTree(t *testing.T) {
	files := map[string][]byte{
		ManifestFile:              []byte("version: 1\n"),
		"pipeline/docs.yaml":      []byte(docsPipeline),
		"pipeline/README.md":      []byte("text"),
		"pipeline/broken.yaml":    []byte("name: broken\n"),
		"pipeline/sub/other.yaml": []byte("x"),
	}
	st, ps := Validate(Tree{Commit: strings.Repeat("a", 40), Files: files})
	if len(st.Pipelines) != 1 || st.Pipelines[0].Name != "docs" {
		t.Fatalf("pipelines = %+v", st.Pipelines)
	}
	text := problemText(ps)
	if !HasErrors(ps) || !strings.Contains(text, "pipeline/broken.yaml") || !strings.Contains(text, "pipeline/README.md: the file is ignored") {
		t.Fatalf("problems:\n%s", text)
	}
}

// TestGuideExampleIsValid keeps the example of the guide in line with the checks.
func TestGuideExampleIsValid(t *testing.T) {
	guide, err := os.ReadFile(filepath.Join("..", "..", "docs", "user", "2.guides", "8.pipelines.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(guide), "```yaml\nversion: 1\nname: docs\n")
	if !ok {
		t.Fatal("the guide has no example of the pipeline docs")
	}
	example, _, _ := strings.Cut(rest, "```")
	p, ps := ParsePipeline("pipeline/docs.yaml", []byte("version: 1\nname: docs\n"+example))
	if HasErrors(ps) || len(p.Steps) != 6 {
		t.Fatalf("steps = %d, problems:\n%s", len(p.Steps), problemText(ps))
	}
}

// TestGuideRefinementExampleIsValid keeps the example of a refinement pipeline with own steps in line with the checks.
func TestGuideRefinementExampleIsValid(t *testing.T) {
	guide, err := os.ReadFile(filepath.Join("..", "..", "docs", "user", "2.guides", "8.pipelines.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(guide), "```yaml\nversion: 1\nname: refinement\n")
	if !ok {
		t.Fatal("the guide has no example of the pipeline refinement")
	}
	example, _, _ := strings.Cut(rest, "```")
	p, ps := ParsePipeline("pipeline/refinement.yaml", []byte("version: 1\nname: refinement\n"+example))
	if HasErrors(ps) || len(p.Steps) != 3 {
		t.Fatalf("steps = %d, problems:\n%s", len(p.Steps), problemText(ps))
	}
}

func TestValidatePipelinesCap(t *testing.T) {
	files := map[string][]byte{ManifestFile: []byte("version: 1\n")}
	for i := range MaxPipelines + 1 {
		n := fmt.Sprintf("p%d", i)
		files["pipeline/"+n+".yaml"] = []byte(strings.Replace(dev(sImpl, sPre, sRev, sMerge), "name: x", "name: "+n, 1))
	}
	_, ps := Validate(Tree{Files: files})
	if !strings.Contains(problemText(ps), "more than 20 pipelines") {
		t.Fatalf("problems:\n%s", problemText(ps))
	}
}
