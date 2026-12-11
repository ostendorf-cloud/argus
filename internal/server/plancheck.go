package server

import (
	"context"
	"errors"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/knowledge"
	"github.com/ostendorf-cloud/argus/internal/store"
)

// refineIDPrefix starts the step id of a run of an own step of a refinement pipeline.
const refineIDPrefix = "refine:"

// planChecks lists the own steps of the refinement pipeline of a work item for one round of its
// plan, in the order of the pipeline. The runs hold what each step did: a step has the state of its
// last run after the plan run of the round and before the plan run of the next one. A step without
// such a run is pending, or skipped when the round is decided and an earlier step sent it back.
func planChecks(item core.WorkItem, row store.PlanRow, runs []api.Run) []api.PlanCheck {
	out := []api.PlanCheck{}
	var stages []core.OwnStage
	for _, o := range item.Own {
		if o.After == core.StepPlan {
			stages = append(stages, o)
		}
	}
	if len(stages) == 0 {
		return out
	}
	// The runs of the round: after its plan run, up to the next plan run.
	var window []api.Run
	in := false
	for _, r := range runs {
		switch {
		case r.ID == row.RunID:
			in = true
		case in && r.Step == string(core.StepPlan):
			in = false
		case in:
			window = append(window, r)
		}
	}
	for _, st := range stages {
		c := api.PlanCheck{StepID: st.ID, State: api.CheckPending, Blocking: st.Blocking, Findings: []string{}}
		if row.State != "proposed" {
			c.State = api.CheckSkipped
		}
		for _, r := range window {
			if r.Step != string(core.StepSessionRead) || r.StepID != refineIDPrefix+st.ID {
				continue
			}
			c.RunID, c.Error = r.ID, r.Error
			switch r.Status {
			case "running":
				c.State = api.CheckRunning
			case "succeeded":
				c.State = api.CheckDone
				c.Summary, c.Verdict = r.Result.Summary, r.Result.Verdict
				c.Findings = append([]string{}, r.Result.Findings...)
			default:
				c.State = api.CheckFailed
				c.Summary, c.Verdict, c.Findings = "", "", []string{}
			}
		}
		// The checks are over and this one has no run: it could not start, for example without a token.
		if c.RunID == "" && row.State == "proposed" && !item.Refining {
			c.State, c.Error = api.CheckFailed, "the step could not start"
		}
		out = append(out, c)
	}
	return out
}

// refinementDetail adds the own steps of the refinement pipeline a work item plans by to its
// detail. The definition is read again from the stored form and checked, like every other read.
func (s *wsCtx) refinementDetail(ctx context.Context, itemID string, d *api.WorkItemDetail) error {
	d.RefinementSteps = []api.PipelineStep{}
	snap, err := s.store.GetRefinement(ctx, itemID)
	if errors.Is(err, store.ErrNoPipeline) {
		return nil
	}
	if err != nil {
		return err
	}
	// A definition that does not pass its check shows no steps. The scheduler stops the item.
	p, err := knowledge.DecodePipeline(snap.Definition)
	if err != nil {
		return nil
	}
	for _, st := range p.Steps {
		if st.Kind == knowledge.KindSession {
			d.RefinementSteps = append(d.RefinementSteps, api.PipelineStep(st))
		}
	}
	return nil
}
