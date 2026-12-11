package knowledge

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/ostendorf-cloud/argus/internal/core"
)

// ExtraInstructionsMarker is the text of the delimiter of the extra instructions in a brief.
// A step text must not contain it, so it cannot close its own block.
const ExtraInstructionsMarker = "PIPELINE EXTRA INSTRUCTIONS"

// markerRE finds the delimiter without regard to case and to the white space between its words.
var markerRE = regexp.MustCompile(`(?i)PIPELINE\s+EXTRA\s+INSTRUCTIONS`)

// HasExtraInstructionsMarker reports whether a text contains the delimiter, in any case and
// with any white space between the words.
func HasExtraInstructionsMarker(s string) bool { return markerRE.MatchString(s) }

// StripExtraInstructionsMarker replaces every form of the delimiter in a text.
func StripExtraInstructionsMarker(s string) string {
	return markerRE.ReplaceAllString(s, "[delimiter removed]")
}

// DecodePipeline reads a stored pipeline definition and checks it again. The engine runs by a
// definition only after this check passed, whatever the row says.
func DecodePipeline(raw []byte) (Pipeline, error) {
	var p Pipeline
	if err := json.Unmarshal(raw, &p); err != nil {
		return Pipeline{}, fmt.Errorf("the stored pipeline does not parse: %w", err)
	}
	if err := ValidatePipeline(p); err != nil {
		return Pipeline{}, err
	}
	return p, nil
}

// ValidatePipeline checks a pipeline definition as a value: the same rules as the file check,
// for a definition that comes from a store and not from a file.
func ValidatePipeline(p Pipeline) error {
	switch {
	case p.Version != 1:
		return errors.New("the pipeline has an unknown version")
	case !pipelineNameRE.MatchString(p.Name):
		return fmt.Errorf("the pipeline name %q is not valid", p.Name)
	case !in(PipelineKinds, p.Kind):
		return fmt.Errorf("the pipeline kind %q is not known", p.Kind)
	case len(p.Steps) == 0 || len(p.Steps) > MaxPipelineSteps:
		return fmt.Errorf("the pipeline has %d steps, it needs 1 to %d", len(p.Steps), MaxPipelineSteps)
	}
	seen := map[string]bool{}
	pos := map[string]int{}
	for i, st := range p.Steps {
		if !stepIDRE.MatchString(st.ID) || seen[st.ID] {
			return fmt.Errorf("the step id %q is not valid or used twice", st.ID)
		}
		seen[st.ID] = true
		if err := validateStep(st); err != nil {
			return fmt.Errorf("step %s: %w", st.ID, err)
		}
		if st.Kind != KindSession {
			if _, dup := pos[st.Kind]; dup {
				return fmt.Errorf("the step kind %s appears twice", st.Kind)
			}
			pos[st.Kind] = i
		}
	}
	if p.Kind == PipelineRefinement {
		for i, st := range p.Steps {
			if msg := refinementStepProblem(st, pos, i); msg != "" {
				return fmt.Errorf("step %s: %s", st.ID, msg)
			}
		}
		if !hasPos(pos, KindPlan) {
			return errors.New("a refinement pipeline needs the step kind plan")
		}
		return nil
	}
	if hasPos(pos, KindPlan) {
		return errors.New("a development pipeline has no plan step")
	}
	for _, k := range requiredDevelopment {
		if !hasPos(pos, k) {
			return errors.New(missingStepMessage(k))
		}
	}
	impl, pre, rev, merge := pos[KindImplement], pos[KindPrecheck], pos[KindReview], pos[KindMerge]
	if merge != len(p.Steps)-1 || impl >= pre || pre >= rev || rev >= merge {
		return errors.New("the fixed steps must stand in the order implement, precheck, review, merge, and merge is last")
	}
	if i, ok := pos[KindRework]; ok && (i < impl || i > merge) {
		return errors.New("the rework step must stand after implement and before merge")
	}
	for i, st := range p.Steps {
		if st.Kind != KindSession {
			continue
		}
		switch {
		case i < impl || i > merge:
			return fmt.Errorf("the own step %s must stand between implement and merge", st.ID)
		case st.Access == AccessWrite && i > pre:
			return fmt.Errorf("the own step %s writes to the branch after the pre-checks", st.ID)
		}
	}
	return nil
}

func validateStep(st PipelineStep) error {
	if !in(StepKinds, st.Kind) {
		return fmt.Errorf("the kind %q is not known", st.Kind)
	}
	own := st.Kind == KindSession
	if st.Provider != "" && !in(Providers, st.Provider) {
		return fmt.Errorf("the provider %q is not known", st.Provider)
	}
	if st.Model != "" {
		if err := core.ValidModel(st.Model); err != nil {
			return err
		}
	}
	if st.Effort != "" {
		if err := core.ValidEffort(st.Effort); err != nil {
			return err
		}
	}
	if !own && !runsSession(st.Kind) && (st.Provider != "" || st.Model != "" || st.Effort != "" || st.Instructions != "") {
		return errors.New("a step that runs no session takes no provider, model, effort or instructions")
	}
	if len(st.Instructions) > MaxStepInstructions || len(st.Brief) > MaxStepBrief {
		return errors.New("a text is longer than allowed")
	}
	if HasExtraInstructionsMarker(st.Instructions) {
		return errors.New("the instructions contain the delimiter of the instruction block")
	}
	if !own {
		if st.Brief != "" || st.Access != "" || st.Result != "" {
			return errors.New("brief, access and result belong to an own step")
		}
		return nil
	}
	switch {
	case strings.TrimSpace(st.Brief) == "":
		return errors.New("an own step needs a brief")
	case st.Instructions != "":
		return errors.New("an own step has a brief, not instructions")
	case st.Access != AccessRead && st.Access != AccessWrite:
		return errors.New("access must be read or write")
	case st.Result != ResultBlocking && st.Result != ResultNotes:
		return errors.New("result must be blocking or notes")
	}
	return nil
}

// refinementStepProblem says what is wrong with step i of a refinement pipeline, empty when it
// is fine. pos holds the place of each fixed step. The own steps of a refinement pipeline check
// the plan before the owner sees it. They only read: no branch exists yet.
func refinementStepProblem(st PipelineStep, pos map[string]int, i int) string {
	switch {
	case st.Kind == KindSession && st.Access == AccessWrite:
		return "an own step in a refinement pipeline may only read, because it checks a plan and there is no branch to change: use access: read"
	case st.Kind == KindSession:
		if at, ok := pos[KindPlan]; ok && at > i {
			return "an own step in a refinement pipeline must come after the plan step, it checks the plan"
		}
	case st.Kind != KindPlan:
		return fmt.Sprintf("a refinement pipeline takes the step kind plan and own steps, not %s", st.Kind)
	}
	return ""
}

// OwnStages converts the own steps of a validated pipeline to the form of the scheduler. In a
// development pipeline a stage follows the last of implement, precheck and review before it. The
// rework step has no fixed place and does not count. In a refinement pipeline every own step
// follows the plan step.
func OwnStages(p Pipeline) []core.OwnStage {
	after := core.StepImplement
	if p.Kind == PipelineRefinement {
		after = core.StepPlan
	}
	var out []core.OwnStage
	for _, st := range p.Steps {
		switch st.Kind {
		case KindImplement:
			after = core.StepImplement
		case KindPrecheck:
			after = core.StepPrecheck
		case KindReview:
			after = core.StepReview
		case KindSession:
			out = append(out, core.OwnStage{ID: st.ID, After: after, Write: st.Access == AccessWrite,
				Blocking: st.Result == ResultBlocking})
		}
	}
	return out
}
