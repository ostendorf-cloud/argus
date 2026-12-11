package server

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/knowledge"
	"github.com/ostendorf-cloud/argus/internal/store"
)

// This file holds how the engine reads the pipeline definitions of the active state of the
// configuration repository: which pipeline a slice runs by, which one refines an idea, and
// which model, effort and extra instructions a step gets.
//
// Snapshot: a slice keeps the resolved definition of the pipeline in its work item row from
// the approval of its plan. Activating a new state changes nothing for a slice in flight.
// The definition, not the state and the name, is stored, because the state of a repository
// that is rolled back or forgotten must not change a slice that runs.

// pipelineSet is the pipelines of the active state, or the built-in ones of a kind that the
// state does not define.
type pipelineSet struct {
	// Dev are the development pipelines sorted by name.
	Dev []knowledge.Pipeline
	// Refinement are the refinement pipelines sorted by name.
	Refinement []knowledge.Pipeline
}

// loadPipelines reads the pipelines of the active state. A kind the state does not define is
// filled with the built-in pipeline, so the sets are never empty.
func (s *wsCtx) loadPipelines(ctx context.Context) (pipelineSet, error) {
	rows, err := s.store.ActiveConfigPipelines(ctx)
	if err != nil {
		return pipelineSet{}, err
	}
	var set pipelineSet
	for _, row := range rows {
		// The definition is checked again: nothing runs by a row that does not pass.
		p, err := knowledge.DecodePipeline(row.Definition)
		if err != nil {
			return pipelineSet{}, fmt.Errorf("the pipeline %s of the active state is not valid: %w", row.Name, err)
		}
		if p.Kind == knowledge.PipelineRefinement {
			set.Refinement = append(set.Refinement, p)
		} else {
			set.Dev = append(set.Dev, p)
		}
	}
	for _, p := range builtinSnapshots() {
		if p.Kind == knowledge.PipelineRefinement && len(set.Refinement) == 0 {
			set.Refinement = append(set.Refinement, p)
		}
		if p.Kind == knowledge.PipelineDevelopment && len(set.Dev) == 0 {
			set.Dev = append(set.Dev, p)
		}
	}
	return set, nil
}

// builtinSnapshots are the built-in pipelines as the engine runs them: without a model and an
// effort in any step, so every step takes the live setting of the workspace.
func builtinSnapshots() []knowledge.Pipeline {
	out := knowledge.BuiltinPipelines(nil)
	for i := range out {
		for j := range out[i].Steps {
			out[i].Steps[j].Model, out[i].Steps[j].Effort = "", ""
		}
	}
	return out
}

// DefaultName is the name of the pipeline that a slice without a choice runs by: the one named
// default when the state defines it, else the first development pipeline by name, else the
// built-in default.
func (ps pipelineSet) defaultDev() knowledge.Pipeline {
	for _, p := range ps.Dev {
		if p.Name == "default" {
			return p
		}
	}
	return ps.Dev[0]
}

// dev returns the development pipeline of the name. An empty or unknown name gives the default.
// known says whether the name was a pipeline of the set.
func (ps pipelineSet) dev(name string) (p knowledge.Pipeline, known bool) {
	for _, p := range ps.Dev {
		if p.Name == name {
			return p, true
		}
	}
	return ps.defaultDev(), false
}

// refinement returns the pipeline that refines an idea: the one named refinement when the
// state defines it, else the first one by name, else the built-in one.
func (ps pipelineSet) refinement() knowledge.Pipeline {
	for _, p := range ps.Refinement {
		if p.Name == "refinement" {
			return p
		}
	}
	return ps.Refinement[0]
}

// choosable reports whether a plan can choose between development pipelines.
func (ps pipelineSet) choosable() bool { return len(ps.Dev) > 1 }

// snapshotOf is the stored form of a pipeline: the definition once. The own steps are derived
// from it when it is read.
func snapshotOf(p knowledge.Pipeline) store.PipelineSnapshot {
	return store.PipelineSnapshot{Name: p.Name, Definition: mustJSON(p)}
}

// resolveSlicePipelines gives every slice of a plan the name of the development pipeline it runs
// by. An empty or unknown name becomes the default. It returns the names that were unknown.
func resolveSlicePipelines(p *api.Plan, set pipelineSet) (unknown []string) {
	seen := map[string]bool{}
	for i := range p.Slices {
		name := strings.TrimSpace(p.Slices[i].Pipeline)
		pl, known := set.dev(name)
		if name != "" && !known && !seen[name] {
			seen[name] = true
			unknown = append(unknown, name)
		}
		p.Slices[i].Pipeline = pl.Name
	}
	return unknown
}

// planSnapshots returns the pipeline of each slice by its key, resolved from the set.
func planSnapshots(p api.Plan, set pipelineSet) map[string]store.PipelineSnapshot {
	out := make(map[string]store.PipelineSnapshot, len(p.Slices))
	for _, sl := range p.Slices {
		pl, _ := set.dev(sl.Pipeline)
		out[sl.Key] = snapshotOf(pl)
	}
	return out
}

// runPipeline returns the development pipeline a work item runs by, checked again. An item
// that has none yet and starts its first session step, such as one accepted from triage, gets the
// default of the active state and keeps it. An item that ran steps already, such as a slice that
// was in flight before the pipelines, gets the built-in pipeline: no own step may start in the
// middle of a run. runID is the run that asks, which does not count as an earlier one.
func (s *wsCtx) runPipeline(ctx context.Context, itemID, runID string) (knowledge.Pipeline, error) {
	snap, err := s.store.GetPipeline(ctx, itemID)
	if errors.Is(err, store.ErrNoPipeline) {
		runs, err := s.store.ListRuns(ctx, itemID)
		if err != nil {
			return knowledge.Pipeline{}, err
		}
		started := false
		for _, r := range runs {
			started = started || (r.ID != runID && r.Step != core.StepPlan)
		}
		def := builtinSnapshots()[0]
		if !started {
			set, err := s.loadPipelines(ctx)
			if err != nil {
				return knowledge.Pipeline{}, err
			}
			def = set.defaultDev()
		}
		snap = snapshotOf(def)
		if err := s.store.SetPipeline(ctx, itemID, snap); err != nil {
			return knowledge.Pipeline{}, err
		}
	} else if err != nil {
		return knowledge.Pipeline{}, err
	}
	p, err := knowledge.DecodePipeline(snap.Definition)
	if err != nil {
		return knowledge.Pipeline{}, fmt.Errorf("the pipeline of work item %s does not pass its check: %w", itemID, err)
	}
	return p, nil
}

// planPipeline returns the refinement pipeline a work item plans by, checked again. An item that
// has none yet and starts its first plan session gets the refinement pipeline of the active state
// and keeps it, so a later state changes nothing for a plan in flight. An item that ran a session
// already, such as one in flight before the own steps of a refinement pipeline, gets the built-in
// pipeline: no own step starts in the middle of a plan. runID is the run that asks, which does
// not count as an earlier one.
func (s *wsCtx) planPipeline(ctx context.Context, itemID, runID string) (knowledge.Pipeline, error) {
	snap, err := s.store.GetRefinement(ctx, itemID)
	if errors.Is(err, store.ErrNoPipeline) {
		runs, err := s.store.ListRuns(ctx, itemID)
		if err != nil {
			return knowledge.Pipeline{}, err
		}
		started := false
		for _, r := range runs {
			started = started || r.ID != runID
		}
		var def knowledge.Pipeline
		for _, p := range builtinSnapshots() {
			if p.Kind == knowledge.PipelineRefinement {
				def = p
			}
		}
		if !started {
			set, err := s.loadPipelines(ctx)
			if err != nil {
				return knowledge.Pipeline{}, err
			}
			def = set.refinement()
		}
		snap = snapshotOf(def)
		if err := s.store.SetRefinement(ctx, itemID, snap); err != nil {
			return knowledge.Pipeline{}, err
		}
	} else if err != nil {
		return knowledge.Pipeline{}, err
	}
	p, err := knowledge.DecodePipeline(snap.Definition)
	if err != nil {
		return knowledge.Pipeline{}, fmt.Errorf("the refinement pipeline of work item %s does not pass its check: %w", itemID, err)
	}
	return p, nil
}

// stepPlan is what a pipeline says about one session step of a run.
type stepPlan struct {
	// ID is the id of the pipeline step, empty when the pipeline names none for the run.
	ID string
	// Setting is the model and the effort.
	Setting core.StepSetting
	// Instructions are the extra instructions of the fixed step.
	Instructions string
	// Own is the own step, nil for a fixed step.
	Own *knowledge.PipelineStep
}

// resolveStep finds the step of a run in the pipeline. A model or an effort that the step
// leaves out comes from the settings of the workspace. An own step falls back to the setting
// of implement. A rework round without a rework step uses the implement step.
func resolveStep(p knowledge.Pipeline, step core.StepType, stageID string, settings map[core.StepType]core.StepSetting) stepPlan {
	find := func(match func(knowledge.PipelineStep) bool) *knowledge.PipelineStep {
		for i := range p.Steps {
			if match(p.Steps[i]) {
				return &p.Steps[i]
			}
		}
		return nil
	}
	kind := func(k string) func(knowledge.PipelineStep) bool {
		return func(s knowledge.PipelineStep) bool { return s.Kind == k }
	}
	base := settings[step]
	var st *knowledge.PipelineStep
	switch {
	case step.IsOwn():
		base = settings[core.StepImplement]
		st = find(func(s knowledge.PipelineStep) bool { return s.Kind == knowledge.KindSession && s.ID == stageID })
	case step == core.StepRework:
		if st = find(kind(knowledge.KindRework)); st == nil {
			base = settings[core.StepImplement]
			st = find(kind(knowledge.KindImplement))
		}
	default:
		st = find(kind(string(step)))
	}
	out := stepPlan{Setting: base}
	if st == nil {
		return out
	}
	out.ID, out.Instructions = st.ID, strings.TrimSpace(st.Instructions)
	if st.Model != "" {
		out.Setting.Model = st.Model
	}
	if st.Effort != "" {
		out.Setting.Effort = st.Effort
	}
	if st.Kind == knowledge.KindSession {
		out.Own = st
	}
	return out
}

// runnerStep is the step name the runner knows for a step of the server. An own step runs
// like a review when it only reads and like a rework when it may push. The runner enforces
// the same limits on both: the read only checkout, the floor, the sandbox, the signed push.
func runnerStep(step core.StepType) string {
	switch step {
	case core.StepSessionRead:
		return string(core.StepReview)
	case core.StepSessionWrite:
		return string(core.StepRework)
	}
	return string(step)
}
