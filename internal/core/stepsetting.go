package core

import (
	"fmt"
	"regexp"
)

// SessionSteps are the steps that run as an agent session, in pipeline order. Each has a
// model and an effort.
var SessionSteps = []StepType{StepPlan, StepImplement, StepRework, StepReview, StepLearnings}

// Efforts are the values of `claude --effort`, verified against `claude --help` (2.1.332).
// The CLI has a default per model, but the settings of Argus always state one explicitly.
var Efforts = []string{"low", "medium", "high", "xhigh", "max"}

// StepSetting is the model and the reasoning effort of one step.
type StepSetting struct {
	Model  string
	Effort string
}

// The default model ids are the ones of the price table of internal/session and of the
// model overview of the Claude documentation. The CLI accepts a full id as well as an alias.
const (
	DefaultModelStrong = "claude-opus-5-5"
	DefaultModelFast   = "claude-sonnet-5-5"
)

// DefaultStepSettings returns what a step uses when nobody has set it: the stronger model
// with high effort for the steps that decide (plan and review), the cheaper one with medium
// effort for the steps that write code. The learnings step is a short check after the merge,
// so it gets the cheaper model with low effort.
func DefaultStepSettings() map[StepType]StepSetting {
	return map[StepType]StepSetting{
		StepPlan:      {Model: DefaultModelStrong, Effort: "high"},
		StepImplement: {Model: DefaultModelFast, Effort: "medium"},
		StepRework:    {Model: DefaultModelFast, Effort: "medium"},
		StepReview:    {Model: DefaultModelStrong, Effort: "high"},
		StepLearnings: {Model: DefaultModelFast, Effort: "low"},
	}
}

var modelRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._\[\]-]{0,63}$`)

// ValidModel accepts an alias (sonnet, opus[1m]) or a full model id. The CLI does not check
// the name up front, so this only keeps odd characters out of the command line.
func ValidModel(model string) error {
	if !modelRE.MatchString(model) {
		return fmt.Errorf("model %q must be 1 to 64 letters, digits, '-', '.', '_', '[' or ']' and start with a letter or digit", model)
	}
	return nil
}

// ValidEffort accepts one of Efforts.
func ValidEffort(effort string) error {
	for _, e := range Efforts {
		if e == effort {
			return nil
		}
	}
	return fmt.Errorf("effort %q must be one of low, medium, high, xhigh, max", effort)
}

// Validate checks both fields.
func (s StepSetting) Validate() error {
	if err := ValidModel(s.Model); err != nil {
		return err
	}
	return ValidEffort(s.Effort)
}
