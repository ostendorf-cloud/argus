package knowledge

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/frontmatter"
)

// PipelineDir is the directory of the pipeline definitions in the configuration repository.
// One file holds one pipeline: pipeline/<name>.yaml.
const PipelineDir = "pipeline"

// PipelineVersion is the only version of the format.
const PipelineVersion = "1"

// Caps on the pipeline definitions.
const (
	// MaxPipelines is the largest number of pipelines in one state.
	MaxPipelines = 20
	// MaxPipelineSteps is the largest number of steps of one pipeline.
	MaxPipelineSteps = 30
	// MaxPipelineFile is the largest pipeline file in bytes.
	MaxPipelineFile = 64 << 10
	// MaxStepBrief is the longest brief of an own step in bytes.
	MaxStepBrief = 16 << 10
	// MaxStepInstructions is the longest extra instruction of a fixed step in bytes.
	MaxStepInstructions = 4 << 10
	// MaxPipelineDescription is the longest description in characters.
	MaxPipelineDescription = 200
)

// Kinds of a pipeline.
const (
	PipelineRefinement  = "refinement"
	PipelineDevelopment = "development"
)

// The step kinds. The fixed kinds are steps that Argus knows. KindSession is a step of the
// owner: a session with an own brief.
const (
	KindPlan      = "plan"
	KindImplement = "implement"
	KindPrecheck  = "precheck"
	KindReview    = "review"
	KindRework    = "rework"
	KindMerge     = "merge"
	KindSession   = "session"
)

// Access of an own step.
const (
	AccessRead  = "read"
	AccessWrite = "write"
)

// Result of an own step. Blocking findings hold the pipeline at that step: the findings go
// to the rework step like those of a review. Notes are kept with the work item and block
// nothing.
const (
	ResultBlocking = "blocking"
	ResultNotes    = "notes"
)

// ProviderClaude is the only provider in this version. The field exists so that another
// provider needs no change of the format.
const ProviderClaude = "claude"

// Providers are the valid values of the provider field.
var Providers = []string{ProviderClaude}

// PipelineKinds are the valid kinds of a pipeline.
var PipelineKinds = []string{PipelineRefinement, PipelineDevelopment}

// StepKinds are the valid kinds of a step.
var StepKinds = []string{KindPlan, KindImplement, KindPrecheck, KindReview, KindRework, KindMerge, KindSession}

// PipelineStep is one step of a pipeline. Model and Effort are what the file sets, empty when
// it leaves them out: the engine then takes the setting of the workspace for the step. Both
// stay empty for a step that runs no session. The built-in pipelines carry the values that
// apply.
type PipelineStep struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
	Effort   string `json:"effort,omitempty"`
	// Instructions are extra instructions that Argus adds to the brief of a fixed step.
	Instructions string `json:"instructions,omitempty"`
	// Brief, Access and Result belong to an own step.
	Brief  string `json:"brief,omitempty"`
	Access string `json:"access,omitempty"`
	Result string `json:"result,omitempty"`
}

// Pipeline is one pipeline definition.
type Pipeline struct {
	Version     int            `json:"version"`
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Kind        string         `json:"kind"`
	Steps       []PipelineStep `json:"steps"`
	// BuiltIn marks a pipeline that Argus describes itself, because the configuration
	// repository defines none.
	BuiltIn bool `json:"built_in"`
	// Path is the file of the pipeline in the configuration repository, empty for a built-in one.
	Path string `json:"path,omitempty"`
}

var (
	pipelineNameRE = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,38}[a-z0-9])?$`)
	stepIDRE       = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,30}[a-z0-9])?$`)
)

var pipelineKeys = []string{"version", "name", "description", "kind", "steps"}
var stepKeys = []string{"id", "kind", "provider", "model", "effort", "instructions", "brief", "access", "result"}

// requiredDevelopment are the fixed steps that every development pipeline holds, and why. The
// engine takes them from no definition.
//
//   - implement: nothing else produces the change.
//   - precheck: it checks the signature and the subject of the commits against the rules of
//     the repository before a review starts. The engine merges only commits that passed it.
//   - review: its approve verdict names the commit that may be merged. The merge needs an
//     approve on the head commit and a green CI on it.
//   - merge: it is the end of the pipeline and the only place where a pull request is merged.
var requiredDevelopment = []string{KindImplement, KindPrecheck, KindReview, KindMerge}

// runsSession reports whether a fixed kind runs as a session and so has a model and an effort.
func runsSession(kind string) bool {
	return core.StepType(kind).NeedsSession()
}

func in(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// ParsePipeline reads and checks one pipeline file. file is the path in the repository. The
// pipeline is complete only when no returned problem is an error. The name must be the name
// of the file without its extension.
func ParsePipeline(file string, src []byte) (Pipeline, []Problem) {
	var ps []Problem
	fail := func(line int, format string, args ...any) {
		ps = append(ps, Problem{Path: file, Line: line, Message: fmt.Sprintf(format, args...)})
	}
	if len(src) > MaxPipelineFile {
		fail(0, "the file is larger than %d KiB", MaxPipelineFile>>10)
		return Pipeline{}, ps
	}
	head, items, found, err := frontmatter.ParseList(src, "steps", MaxPipelineSteps)
	if err != nil {
		line := 0
		if fe, ok := err.(*frontmatter.Error); ok {
			line = fe.Line
			fail(line, "%s", fe.Msg)
		} else {
			fail(0, "%s", err.Error())
		}
		return Pipeline{}, ps
	}
	p := Pipeline{Path: file}
	for _, k := range head.Keys() {
		if !in(pipelineKeys, k) {
			fail(head.Line(k), "the key %s is not known, use %s", shortName(k), strings.Join(pipelineKeys, ", "))
		}
	}
	scalar := func(h frontmatter.Doc, key string, one bool, max int, line func(string) int) (string, bool) {
		if !h.Has(key) {
			return "", false
		}
		v, ok := h.String(key)
		v = strings.TrimSpace(v)
		switch {
		case !ok:
			fail(line(key), "%s must be a single value", key)
			return "", false
		case one && strings.ContainsAny(v, "\n\r"):
			fail(line(key), "%s must be one line", key)
			return "", false
		case max > 0 && len(v) > max:
			fail(line(key), "%s is longer than %d bytes", key, max)
			return "", false
		}
		return v, true
	}
	headLine := head.Line

	if v, ok := scalar(head, "version", true, 0, headLine); !head.Has("version") {
		fail(0, "the key version is required, write version: 1")
	} else if ok && v != PipelineVersion {
		fail(headLine("version"), "version must be %s", PipelineVersion)
	} else if ok {
		p.Version = 1
	}

	name, _ := scalar(head, "name", true, 0, headLine)
	stem := strings.TrimSuffix(file[strings.LastIndexByte(file, '/')+1:], ".yaml")
	switch {
	case !head.Has("name"):
		fail(0, "the key name is required")
	case !pipelineNameRE.MatchString(name):
		fail(headLine("name"), "name must be 1 to 40 characters of a-z, 0-9 and -, start with a letter and end with a letter or digit")
	case name != stem:
		fail(headLine("name"), "name must be the name of the file without .yaml, which is %s", shortName(stem))
	default:
		p.Name = name
	}

	desc, _ := scalar(head, "description", true, 0, headLine)
	switch {
	case !head.Has("description") || desc == "":
		fail(headLine("description"), "the description is required: one line that tells the plan step when to use this pipeline")
	case utf8.RuneCountInString(desc) > MaxPipelineDescription:
		fail(headLine("description"), "the description is longer than %d characters", MaxPipelineDescription)
	default:
		p.Description = desc
	}

	kind, _ := scalar(head, "kind", true, 0, headLine)
	switch {
	case !head.Has("kind"):
		fail(0, "the key kind is required, use refinement or development")
	case !in(PipelineKinds, kind):
		fail(headLine("kind"), "the pipeline kind %s is not known, use refinement or development", shortName(kind))
	default:
		p.Kind = kind
	}

	if !found && head.Has("steps") {
		fail(headLine("steps"), "steps must be a list of steps, write steps: on its own line and the steps below it")
		return p, ps
	}
	if !found || len(items) == 0 {
		fail(0, "the pipeline needs a list steps with at least one step")
		return p, ps
	}
	seen := map[string]bool{}
	for _, it := range items {
		st, sps := parseStep(file, it, seen)
		ps = append(ps, sps...)
		p.Steps = append(p.Steps, st)
	}
	if !HasErrors(ps) && p.Kind != "" {
		ps = append(ps, checkPipelineOrder(file, p, items)...)
	}
	return p, ps
}

// parseStep reads one step. seen holds the ids of the steps before it.
func parseStep(file string, it frontmatter.Item, seen map[string]bool) (PipelineStep, []Problem) {
	var ps []Problem
	fail := func(key, format string, args ...any) {
		line := it.Line(key)
		if line == 0 {
			line = it.Start
		}
		ps = append(ps, Problem{Path: file, Line: line, Message: fmt.Sprintf(format, args...)})
	}
	var st PipelineStep
	for _, k := range it.Keys() {
		if !in(stepKeys, k) {
			fail(k, "the step key %s is not known, use %s", shortName(k), strings.Join(stepKeys, ", "))
		}
	}
	get := func(key string, one bool, max int) string {
		if !it.Has(key) {
			return ""
		}
		v, ok := it.String(key)
		if !ok {
			fail(key, "%s must be a single value", key)
			return ""
		}
		if one {
			v = strings.TrimSpace(v)
			if strings.ContainsAny(v, "\n\r") {
				fail(key, "%s must be one line", key)
				return ""
			}
		}
		if max > 0 && len(v) > max {
			fail(key, "%s is longer than %d bytes", key, max)
			return ""
		}
		return v
	}

	st.ID = get("id", true, 0)
	switch {
	case !it.Has("id"):
		fail("id", "a step needs an id")
	case !stepIDRE.MatchString(st.ID):
		fail("id", "a step id must be 1 to 32 characters of a-z, 0-9 and -, start with a letter and end with a letter or digit")
	case seen[st.ID]:
		fail("id", "the step id %s is used twice", st.ID)
	}
	seen[st.ID] = true

	st.Kind = get("kind", true, 0)
	if !it.Has("kind") {
		fail("kind", "the step %s needs a kind, use one of %s", shortName(st.ID), strings.Join(StepKinds, ", "))
		return st, ps
	}
	if !in(StepKinds, st.Kind) {
		fail("kind", "the step kind %s is not known, use one of %s", shortName(st.Kind), strings.Join(StepKinds, ", "))
		return st, ps
	}
	own := st.Kind == KindSession
	runs := own || runsSession(st.Kind)

	st.Provider = get("provider", true, 0)
	st.Model = get("model", true, 0)
	st.Effort = get("effort", true, 0)
	st.Instructions = get("instructions", false, MaxStepInstructions)
	if HasExtraInstructionsMarker(st.Instructions) {
		fail("instructions", "the instructions contain %q, the delimiter of the instruction block in a brief", ExtraInstructionsMarker)
	}
	st.Brief = get("brief", false, MaxStepBrief)
	st.Access = get("access", true, 0)
	st.Result = get("result", true, 0)

	if !runs {
		for _, k := range []string{"provider", "model", "effort", "instructions"} {
			if it.Has(k) {
				fail(k, "the %s step runs no session, so it takes no %s", st.Kind, k)
			}
		}
	}
	if !own {
		for _, k := range []string{"brief", "access", "result"} {
			if it.Has(k) {
				fail(k, "%s belongs to a step of the kind session, a %s step has its own brief in Argus", k, st.Kind)
			}
		}
	} else if it.Has("instructions") {
		fail("instructions", "an own step has a brief, use brief instead of instructions")
	}
	if runs {
		switch {
		case !it.Has("provider"):
			st.Provider = ProviderClaude
		case !in(Providers, st.Provider):
			fail("provider", "the provider %s is not known, only %s is valid in this version", shortName(st.Provider), strings.Join(Providers, ", "))
		}
		// A model or an effort that the file leaves out stays empty. The engine takes the
		// setting of the workspace for the step then, so a change in the app still counts.
		if it.Has("model") {
			if err := core.ValidModel(st.Model); err != nil {
				fail("model", "the model name is not valid: use 1 to 64 letters, digits, - . _ [ ], starting with a letter or digit")
			}
		}
		if it.Has("effort") {
			if err := core.ValidEffort(st.Effort); err != nil {
				fail("effort", "the effort %s is not known, use one of %s", shortName(st.Effort), strings.Join(core.Efforts, ", "))
			}
		}
	}
	if own {
		if !it.Has("brief") || strings.TrimSpace(st.Brief) == "" {
			fail("brief", "an own step needs a brief: the text the session starts from")
		}
		switch {
		case !it.Has("access"):
			fail("access", "an own step needs access: read or write")
		case st.Access != AccessRead && st.Access != AccessWrite:
			fail("access", "access must be read or write")
		}
		switch {
		case !it.Has("result"):
			fail("result", "an own step needs result: blocking or notes")
		case st.Result != ResultBlocking && st.Result != ResultNotes:
			fail("result", "result must be blocking or notes")
		}
	}
	return st, ps
}

// checkPipelineOrder checks the steps against each other: which steps must be there, how
// often, in which order and where an own step may stand.
func checkPipelineOrder(file string, p Pipeline, items []frontmatter.Item) []Problem {
	var ps []Problem
	fail := func(i int, format string, args ...any) {
		ps = append(ps, Problem{Path: file, Line: items[i].Start, Message: fmt.Sprintf(format, args...)})
	}
	pos := map[string]int{}
	for i, st := range p.Steps {
		if st.Kind == KindSession {
			continue
		}
		if _, dup := pos[st.Kind]; dup {
			fail(i, "the step kind %s appears twice, a fixed step may stand once", st.Kind)
			continue
		}
		pos[st.Kind] = i
	}
	last := len(p.Steps) - 1

	if p.Kind == PipelineRefinement {
		for i, st := range p.Steps {
			switch {
			case st.Kind == KindSession:
				// The engine runs no session between the plan and the plan gate yet. A definition
				// that validated and then did not run as written would be worse than a refusal.
				fail(i, "an own step in a refinement pipeline is not supported yet: the engine runs only the plan step, use a development pipeline for an own step")
			case st.Kind != KindPlan:
				fail(i, "a refinement pipeline takes the step kind plan, not %s", st.Kind)
			}
		}
		if !hasPos(pos, KindPlan) {
			ps = append(ps, Problem{Path: file, Message: "a refinement pipeline needs the step kind plan"})
		}
		return ps
	}

	// A development pipeline.
	if hasPos(pos, KindPlan) {
		fail(pos[KindPlan], "the step kind plan belongs to a refinement pipeline, a development pipeline starts with a slice that is planned already")
	}
	for _, k := range requiredDevelopment {
		if !hasPos(pos, k) {
			ps = append(ps, Problem{Path: file, Message: missingStepMessage(k)})
		}
	}
	if len(ps) > 0 {
		return ps
	}
	impl, pre, rev, merge := pos[KindImplement], pos[KindPrecheck], pos[KindReview], pos[KindMerge]
	if merge != last {
		fail(merge, "the merge step must be the last step")
	}
	if impl >= pre || pre >= rev || rev >= merge {
		fail(impl, "the fixed steps must stand in the order implement, precheck, review, merge")
	}
	if i, ok := pos[KindRework]; ok && (i < impl || i > merge) {
		fail(i, "the rework step must stand after implement and before merge")
	}
	for i, st := range p.Steps {
		if st.Kind != KindSession {
			continue
		}
		switch {
		case i < impl:
			fail(i, "an own step must come after the implement step, there is nothing to work on before it")
		case i > merge:
			fail(i, "an own step must come before the merge step")
		case st.Access == AccessWrite && i > pre:
			fail(i, "an own step that writes to the branch must come before precheck: a change after the checks and the review would void them")
		}
	}
	return ps
}

func hasPos(pos map[string]int, k string) bool { _, ok := pos[k]; return ok }

func missingStepMessage(kind string) string {
	switch kind {
	case KindImplement:
		return "a development pipeline needs an implement step: nothing else makes the change"
	case KindPrecheck:
		return "a development pipeline needs a precheck step: Argus merges only commits that passed the checks of signature and subject, no pipeline may leave it out"
	case KindReview:
		return "a development pipeline needs a review step: the merge needs the approve of a review on the head commit, no pipeline may leave it out"
	default:
		return "a development pipeline needs a merge step as its last step: it is the only place where Argus merges, and it waits for green CI on the approved commit"
	}
}

// validatePipelines reads the files below pipeline/ of a tree. A file that is not
// pipeline/<name>.yaml is a warning and is skipped. The result is sorted by name.
func validatePipelines(tree Tree, ps []Problem) ([]Pipeline, []Problem) {
	var files []string
	for _, p := range sortedPaths(tree.Files) {
		if strings.HasPrefix(p, PipelineDir+"/") {
			files = append(files, p)
		}
	}
	var out []Pipeline
	for _, p := range files {
		rest := strings.TrimPrefix(p, PipelineDir+"/")
		if strings.Contains(rest, "/") || !strings.HasSuffix(rest, ".yaml") || rest == ".yaml" {
			ps = append(ps, Problem{Path: p, Warning: true, Message: "the file is ignored, a pipeline is pipeline/<name>.yaml"})
			continue
		}
		if len(out) >= MaxPipelines {
			ps = append(ps, Problem{Path: PipelineDir, Message: fmt.Sprintf("the repository has more than %d pipelines", MaxPipelines)})
			break
		}
		pl, pps := ParsePipeline(p, tree.Files[p])
		ps = append(ps, pps...)
		if !HasErrors(pps) {
			out = append(out, pl)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, ps
}

// BuiltinPipelines describes the pipelines that Argus runs when the configuration repository
// defines none. settings holds the model and the effort of each session step as the owner set
// them in the app. A step missing there takes the default of the engine.
func BuiltinPipelines(settings map[core.StepType]core.StepSetting) []Pipeline {
	set := core.DefaultStepSettings()
	for k, v := range settings {
		set[k] = v
	}
	step := func(id string, kind core.StepType) PipelineStep {
		st := PipelineStep{ID: id, Kind: string(kind)}
		if kind.NeedsSession() {
			st.Provider, st.Model, st.Effort = ProviderClaude, set[kind].Model, set[kind].Effort
		}
		return st
	}
	return []Pipeline{
		{Version: 1, Name: "default", Kind: PipelineDevelopment, BuiltIn: true,
			Description: "Turns one planned slice into a merged pull request. Use it for every slice.",
			Steps: []PipelineStep{step("implement", core.StepImplement), step("precheck", core.StepPrecheck),
				step("review", core.StepReview), step("rework", core.StepRework), step("merge", core.StepMerge)}},
		{Version: 1, Name: "refinement", Kind: PipelineRefinement, BuiltIn: true,
			Description: "Turns an idea into a plan and ready slices. The owner approves the plan.",
			Steps:       []PipelineStep{step("plan", core.StepPlan)}},
	}
}
