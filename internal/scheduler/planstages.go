package scheduler

import (
	"errors"
	"fmt"

	"github.com/ostendorf-cloud/argus/internal/core"
)

// The own steps of a refinement pipeline stand after the plan step. They check a plan that
// the planning session proposed, before the owner sees it:
//
//	plan, own steps, plan gate
//
// A step only reads. The result of a step has one of two meanings. Notes are kept and shown at the
// gate. Blocking findings send the plan back to the plan session for one more round, as long as
// the plan round limit allows it. At the limit the gate opens anyway: the owner decides, and the
// findings stay visible. A step that fails never holds the gate closed.

// planGate opens the plan gate. summary is the summary of the plan session, summaryMsg the same as
// a message parameter.
func planGate(w core.WorkItem, slices int, summary string, summaryMsg any) Decision {
	w.Next = core.StepPlan
	w.StageID = ""
	w.Refining = false
	return card(w, core.CardPlanGate, fmt.Sprintf("plan round %d of %d, %d slices: %s",
		w.PlanRounds, w.Limits.MaxPlanRounds, slices, summary),
		msg("card.planRound", "round", w.PlanRounds, "max", w.Limits.MaxPlanRounds, "slices", slices, "summary", summaryMsg))
}

// applyPlanStage handles the end of a session of an own step that checks the plan.
func applyPlanStage(w core.WorkItem, st core.OwnStage, e Event) (Decision, error) {
	if e.StageID != st.ID {
		return Decision{Item: w}, fmt.Errorf("event %s is for the own step %q, work item %s is at %q", e.Kind, e.StageID, w.ID, w.StageID)
	}
	if st.Blocking {
		switch e.Verdict {
		case VerdictRework:
			// The existing limit of plan rounds counts. At the limit no round follows, the next
			// step and then the gate do.
			if w.PlanRounds < w.Limits.MaxPlanRounds {
				w.Next = core.StepPlan
				w.StageID = ""
				w.Refining = false
				w.Phase = core.PhaseReady
				w.Attempts = 0
				return Decision{Item: w, Reason: fmt.Sprintf("own step %s found problems in the plan, round %d follows: %s", st.ID, w.PlanRounds+1, e.Reason),
					Msg: msg("audit.planCheckSentBack", "step", st.ID, "round", w.PlanRounds+1, "reason", reasonOf(e))}, nil
			}
		case VerdictApprove:
		default:
			return Decision{Item: w}, fmt.Errorf("own step %s blocks and gave no verdict, it must be approve or rework", st.ID)
		}
	}
	if e.Slices < 1 {
		return Decision{Item: w}, errors.New("event stage_done of a check of a plan needs the number of slices of the plan")
	}
	return nextPlanStep(w, st, e, "", core.Msg{}), nil
}

// failPlanStage handles a check that did not finish: the session failed, ran out of budget, lost
// its device or asked a question. The failure blocks nothing, so the plan goes on to the next
// step or to the gate. The run of the step records the failure and the gate shows it.
func failPlanStage(w core.WorkItem, st core.OwnStage, e Event) Decision {
	reason := e.Reason
	if e.Kind == EventAsked {
		reason = "the step asked a question, and a check of a plan cannot ask: " + e.Reason
	}
	return nextPlanStep(w, st, e, reason, msg("audit.planStageFailed", "step", st.ID, "reason", reasonOf(e)))
}

// nextPlanStep moves the plan on after a check ended: to the next check, or to the gate. failure
// is the text of a check that did not finish, empty for one that did.
func nextPlanStep(w core.WorkItem, st core.OwnStage, e Event, failure string, failed core.Msg) Decision {
	w.Attempts = 0
	if n, ok := nextStage(w, st); ok {
		w = enterStage(w, n)
		if failure != "" {
			return Decision{Item: w, Reason: fmt.Sprintf("own step %s failed (%s), own step %s follows", st.ID, failure, n.ID),
				Msg: msg("audit.planStageFailedNext", "step", st.ID, "next", n.ID, "why", failed)}
		}
		return Decision{Item: w, Reason: fmt.Sprintf("own step %s done, own step %s follows", st.ID, n.ID),
			Msg: msg("audit.stageNext", "step", st.ID, "next", n.ID)}
	}
	return planGate(w, e.Slices, e.PlanSummary, e.PlanSummary)
}
