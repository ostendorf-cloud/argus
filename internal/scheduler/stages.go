package scheduler

import (
	"errors"
	"fmt"

	"github.com/ostendorf-cloud/argus/internal/core"
)

// The own session steps of a pipeline are stages. A stage stands after one of the fixed steps
// implement, precheck or review and runs before the next fixed step:
//
//	implement, stages after implement, CI, precheck, stages after precheck, review,
//	stages after review, merge
//
// A change that is pushed enters the first stage after implement. A stage that ends well hands
// the item to the next stage of its place, or to the fixed step that follows.

// stageProblem says what is wrong with the own steps of a work item, empty when they are fine.
// The definition was checked when it was stored and again when it was read. This is the last
// check, so a stage that breaks the invariant never runs: an own step writes only directly after
// implement, so that the head it moves always goes through the pre-checks, the review and the
// approval of that head before the merge.
func stageProblem(w core.WorkItem) string { return StageProblem(w) }

// StageProblem is stageProblem for the caller that hands out work: an item with a problem gets no run.
func StageProblem(w core.WorkItem) string {
	if w.PipelineProblem != "" {
		return "the stored pipeline does not pass its check: " + w.PipelineProblem
	}
	for _, o := range w.Own {
		switch {
		case o.After == core.StepPlan && o.Write:
			return fmt.Sprintf("the own step %s writes before a plan is approved, and there is no branch to write to", o.ID)
		case o.After != core.StepPlan && o.After != core.StepImplement && o.After != core.StepPrecheck && o.After != core.StepReview:
			return fmt.Sprintf("the own step %s stands at a place that does not exist", o.ID)
		case o.Write && o.After != core.StepImplement:
			return fmt.Sprintf("the own step %s writes to the branch after the pre-checks, which would void the checks and the review", o.ID)
		}
	}
	return ""
}

// stagesAfter lists the stages that follow a fixed step, in pipeline order.
func stagesAfter(w core.WorkItem, after core.StepType) []core.OwnStage {
	var out []core.OwnStage
	for _, o := range w.Own {
		if o.After == after {
			out = append(out, o)
		}
	}
	return out
}

// stageByID returns the stage of the development pipeline with the id. A step of the refinement
// pipeline may have the same id, it is found by PlanStage.
func stageByID(w core.WorkItem, id string) (core.OwnStage, bool) {
	for _, o := range w.Own {
		if o.ID == id && o.After != core.StepPlan {
			return o, true
		}
	}
	return core.OwnStage{}, false
}

// nextStage returns the stage that follows st at the same place.
func nextStage(w core.WorkItem, st core.OwnStage) (core.OwnStage, bool) {
	list := stagesAfter(w, st.After)
	for i, o := range list {
		if o.ID == st.ID && i+1 < len(list) {
			return list[i+1], true
		}
	}
	return core.OwnStage{}, false
}

// enterStage puts the work item before a stage: ready for a session of that stage.
func enterStage(w core.WorkItem, st core.OwnStage) core.WorkItem {
	w.Next = st.Step()
	w.StageID = st.ID
	w.Phase = core.PhaseReady
	w.Attempts = 0
	return w
}

// leaveStages clears the stage of the item when a fixed step takes over.
func leaveStages(w core.WorkItem) core.WorkItem {
	w.StageID = ""
	return w
}

// completeStage moves a work item on after a stage ended without findings that block. The
// stage after review ends in the approval that a review without stages gives at once.
func completeStage(w core.WorkItem, st core.OwnStage) Decision {
	if n, ok := nextStage(w, st); ok {
		w = enterStage(w, n)
		return Decision{Item: w, Reason: fmt.Sprintf("own step %s done, own step %s follows", st.ID, n.ID),
			Msg: msg("audit.stageNext", "step", st.ID, "next", n.ID)}
	}
	switch st.After {
	case core.StepImplement:
		w = leaveStages(w)
		w.Next = core.StepPrecheck
		w.Phase = core.PhaseWaitingCI
		w.Attempts = 0
		return Decision{Item: w, Reason: fmt.Sprintf("own step %s done, waiting for CI", st.ID),
			Msg: msg("audit.stageDoneCI", "step", st.ID)}
	case core.StepPrecheck:
		w = leaveStages(w)
		w.Next = core.StepReview
		w.Phase = core.PhaseReady
		w.Attempts = 0
		return Decision{Item: w, Reason: fmt.Sprintf("own step %s done, review follows", st.ID),
			Msg: msg("audit.stageDoneReview", "step", st.ID)}
	}
	return approved(leaveStages(w))
}

// applyStage handles the end of a session of an own step. A read step has no new commit. A
// write step may have pushed one, then SHA is the new head.
func applyStage(w core.WorkItem, e Event) (Decision, error) {
	if w.Phase != core.PhaseRunning || !w.Next.IsOwn() {
		return invalid(w, e)
	}
	if ps, ok := w.PlanStage(); ok {
		return applyPlanStage(w, ps, e)
	}
	st, ok := stageByID(w, w.StageID)
	if !ok || e.StageID != st.ID {
		return Decision{Item: w}, fmt.Errorf("event %s is for the own step %q, work item %s is at %q", e.Kind, e.StageID, w.ID, w.StageID)
	}
	if st.Write {
		if e.SHA == "" {
			return Decision{Item: w}, errors.New("event stage_done of a writing step needs the head commit")
		}
		if e.SHA != w.HeadSHA {
			// A new head voids what belonged to the old one.
			w.HeadSHA = e.SHA
			w.ApprovedSHA = ""
			w.Ready = false
			w.CIReruns = 0
			w.CIUnavailable = 0
		}
	} else if err := checkHead(w, e); err != nil {
		return Decision{Item: w}, err
	}
	if st.Blocking {
		switch e.Verdict {
		case VerdictRework:
			return rework(w, why{fmt.Sprintf("own step %s asks for rework: %s", st.ID, e.Reason),
				msg("why.stageRework", "step", st.ID, "reason", reasonOf(e))}), nil
		case VerdictApprove:
		default:
			return Decision{Item: w}, fmt.Errorf("own step %s blocks and gave no verdict, it must be approve or rework", st.ID)
		}
	}
	return completeStage(w, st), nil
}
