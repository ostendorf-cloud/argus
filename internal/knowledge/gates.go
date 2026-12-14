package knowledge

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"
)

// Groups of a gate change. The owner confirms each group apart.
const (
	// GateGroupReview holds the changes to the review step: its extra instructions, its model
	// and its effort.
	GateGroupReview = "review"
	// GateGroupOwnSteps holds the changes to own steps that hold a pipeline or write to a branch.
	GateGroupOwnSteps = "own-steps"
	// GateGroupPipelines holds the pipelines that were added or removed and a new default.
	GateGroupPipelines = "pipelines"
)

// GateGroups lists the groups in the order the app shows them.
var GateGroups = []string{GateGroupReview, GateGroupOwnSteps, GateGroupPipelines}

// Kinds of a gate change.
const (
	GateReviewInstructionsAdded   = "review-instructions-added"
	GateReviewInstructionsChanged = "review-instructions-changed"
	GateReviewInstructionsRemoved = "review-instructions-removed"
	GateReviewModelChanged        = "review-model-changed"
	GateReviewEffortChanged       = "review-effort-changed"
	GateReworkInstructionsAdded   = "rework-instructions-added"
	GateReworkInstructionsChanged = "rework-instructions-changed"
	GateReworkInstructionsRemoved = "rework-instructions-removed"
	GateOwnStepRemoved            = "own-step-removed"
	GateOwnStepNotesOnly          = "own-step-notes-only"
	GateOwnStepBriefChanged       = "own-step-brief-changed"
	GateOwnStepWrites             = "own-step-writes"
	GatePipelineAdded             = "pipeline-added"
	GatePipelineRemoved           = "pipeline-removed"
	GateDefaultChanged            = "default-pipeline-changed"
)

// GateChange is one change of a pipeline that can weaken a gate. Old and New are plain text.
// An empty model or effort means that the step takes the setting of the workspace.
type GateChange struct {
	Group    string `json:"group"`
	Kind     string `json:"kind"`
	Pipeline string `json:"pipeline"`
	Step     string `json:"step,omitempty"`
	Old      string `json:"old"`
	New      string `json:"new"`
}

// gateGroupOf maps a kind to its group.
func gateGroupOf(kind string) string {
	switch kind {
	case GateOwnStepRemoved, GateOwnStepNotesOnly, GateOwnStepBriefChanged, GateOwnStepWrites:
		return GateGroupOwnSteps
	case GatePipelineAdded, GatePipelineRemoved, GateDefaultChanged:
		return GateGroupPipelines
	default:
		return GateGroupReview
	}
}

// builtinDevelopment is the built-in development pipeline as the engine runs it: no model
// and no effort in any step, so every step takes the setting of the workspace.
func builtinDevelopment() Pipeline {
	for _, p := range BuiltinPipelines(nil) {
		if p.Kind == PipelineDevelopment {
			for i := range p.Steps {
				p.Steps[i].Model, p.Steps[i].Effort = "", ""
			}
			return p
		}
	}
	return Pipeline{}
}

// effectiveDevelopment returns the development pipelines a state runs by, sorted by name: the
// ones it defines, or the built-in one when it defines none.
func effectiveDevelopment(ps []Pipeline) []Pipeline {
	var out []Pipeline
	for _, p := range ps {
		if p.Kind == PipelineDevelopment {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return []Pipeline{builtinDevelopment()}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// defaultDevelopment is the pipeline a slice without a choice runs by: the one named default,
// else the first by name. The engine chooses the same way.
func defaultDevelopment(dev []Pipeline) Pipeline {
	for _, p := range dev {
		if p.Name == "default" {
			return p
		}
	}
	return dev[0]
}

// stepOf returns the first step of a fixed kind, or the zero step.
func stepOf(p Pipeline, kind string) PipelineStep {
	for _, st := range p.Steps {
		if st.Kind == kind {
			return st
		}
	}
	return PipelineStep{}
}

func reviewOf(p Pipeline) (PipelineStep, bool) {
	for _, st := range p.Steps {
		if st.Kind == KindReview {
			return st, true
		}
	}
	return PipelineStep{}, false
}

func ownSteps(p Pipeline) map[string]PipelineStep {
	m := map[string]PipelineStep{}
	for _, st := range p.Steps {
		if st.Kind == KindSession {
			m[st.ID] = st
		}
	}
	return m
}

// GateChanges lists the changes between the pipelines of the active state and those of a
// candidate that can weaken a gate. Both lists hold every pipeline of the state, the
// refinement pipelines too, which are ignored: the plan step is not a gate. A state without a
// development pipeline runs by the built-in one, so a first activation compares with it.
//
// A change weakens a gate when the engine takes it into the review or into a step that holds
// or alters a slice. The engine reads these fields:
//
//   - instructions of a review step go into the brief of the review session after the fixed
//     rules, so they can steer the verdict that the merge needs;
//   - instructions of a rework step go into the brief of the rework session. A rework that is
//     told to do less weakens the same gate, so they are listed in the review group. The
//     instructions of an implement step are not: the pre-checks and the review judge its result;
//   - model and effort of a review step decide how well the review reads the change;
//   - an own step with the result blocking holds the pipeline until it has no finding. Removing
//     it, setting it to notes, or changing its brief changes what it holds back;
//   - an own step with write access pushes commits to the branch;
//   - a development pipeline that is added is one a plan can choose, one that is removed
//     changes the choice, and the default is what every slice without a choice runs by.
//
// A pipeline that is added is compared with the pipeline of the same name in the active
// state, or with the default of the active state when there is none.
func GateChanges(active, next []Pipeline) []GateChange {
	was, now := effectiveDevelopment(active), effectiveDevelopment(next)
	wasBy := map[string]Pipeline{}
	for _, p := range was {
		wasBy[p.Name] = p
	}
	nowBy := map[string]Pipeline{}
	for _, p := range now {
		nowBy[p.Name] = p
	}
	wasDefault := defaultDevelopment(was)
	var out []GateChange
	for _, p := range now {
		old, ok := wasBy[p.Name]
		if !ok {
			out = append(out, GateChange{Kind: GatePipelineAdded, Pipeline: p.Name, New: p.Description})
			old = wasDefault
		}
		out = append(out, comparePipeline(old, p)...)
	}
	for _, p := range was {
		if _, ok := nowBy[p.Name]; !ok {
			out = append(out, GateChange{Kind: GatePipelineRemoved, Pipeline: p.Name, Old: p.Description})
		}
	}
	if nd := defaultDevelopment(now); nd.Name != wasDefault.Name {
		out = append(out, GateChange{Kind: GateDefaultChanged, Old: wasDefault.Name, New: nd.Name})
	}
	for i := range out {
		out[i].Group = gateGroupOf(out[i].Kind)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Group != b.Group {
			return groupRank(a.Group) < groupRank(b.Group)
		}
		if a.Pipeline != b.Pipeline {
			return a.Pipeline < b.Pipeline
		}
		if a.Step != b.Step {
			return a.Step < b.Step
		}
		return a.Kind < b.Kind
	})
	return out
}

func groupRank(g string) int {
	for i, v := range GateGroups {
		if v == g {
			return i
		}
	}
	return len(GateGroups)
}

// comparePipeline compares two definitions of one development pipeline.
func comparePipeline(old, next Pipeline) []GateChange {
	var out []GateChange
	add := func(kind, step, o, n string) {
		out = append(out, GateChange{Kind: kind, Pipeline: next.Name, Step: step, Old: o, New: n})
	}
	or, oOK := reviewOf(old)
	nr, nOK := reviewOf(next)
	if oOK && nOK {
		oi, ni := strings.TrimSpace(or.Instructions), strings.TrimSpace(nr.Instructions)
		switch {
		case oi == "" && ni != "":
			add(GateReviewInstructionsAdded, nr.ID, "", ni)
		case oi != "" && ni == "":
			add(GateReviewInstructionsRemoved, nr.ID, oi, "")
		case oi != ni:
			add(GateReviewInstructionsChanged, nr.ID, oi, ni)
		}
		if or.Model != nr.Model {
			add(GateReviewModelChanged, nr.ID, or.Model, nr.Model)
		}
		if or.Effort != nr.Effort {
			add(GateReviewEffortChanged, nr.ID, or.Effort, nr.Effort)
		}
	}
	// A rework that is told to do less weakens the same gate as a lenient review. A pipeline
	// without a rework step has no instructions for it.
	ow, nw := stepOf(old, KindRework), stepOf(next, KindRework)
	if oi, ni := strings.TrimSpace(ow.Instructions), strings.TrimSpace(nw.Instructions); oi != ni {
		id := nw.ID
		if id == "" {
			id = ow.ID
		}
		switch {
		case oi == "":
			add(GateReworkInstructionsAdded, id, "", ni)
		case ni == "":
			add(GateReworkInstructionsRemoved, id, oi, "")
		default:
			add(GateReworkInstructionsChanged, id, oi, ni)
		}
	}
	oldOwn, nextOwn := ownSteps(old), ownSteps(next)
	ids := make([]string, 0, len(oldOwn))
	for id := range oldOwn {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		o := oldOwn[id]
		n, still := nextOwn[id]
		switch {
		case o.Result == ResultBlocking && !still:
			add(GateOwnStepRemoved, id, o.Brief, "")
		case o.Result == ResultBlocking && n.Result != ResultBlocking:
			add(GateOwnStepNotesOnly, id, o.Result, n.Result)
		case o.Result == ResultBlocking && strings.TrimSpace(o.Brief) != strings.TrimSpace(n.Brief):
			add(GateOwnStepBriefChanged, id, o.Brief, n.Brief)
		}
	}
	ids = ids[:0]
	for id := range nextOwn {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		n := nextOwn[id]
		if n.Access != AccessWrite {
			continue
		}
		if o, had := oldOwn[id]; !had || o.Access != AccessWrite {
			add(GateOwnStepWrites, id, "", n.Brief)
		}
	}
	return out
}

// GateTokens returns one token per group that has changes. A token binds a confirmation to the
// exact list of its group that the owner saw. It is the lower case hexadecimal SHA-256 of the
// JSON of the list of that group. A group without changes has no token.
func GateTokens(items []GateChange) map[string]string {
	out := map[string]string{}
	for _, g := range GateGroups {
		var part []GateChange
		for _, it := range items {
			if it.Group == g {
				part = append(part, it)
			}
		}
		if len(part) > 0 {
			out[g] = gateToken(part)
		}
	}
	return out
}

func gateToken(items []GateChange) string {
	b, err := json.Marshal(items)
	if err != nil {
		panic("knowledge: marshal gate changes: " + err.Error())
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
