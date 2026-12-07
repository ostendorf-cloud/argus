// Package scheduler holds the decisions of the Argus scheduler as pure functions.
// No agent decides order, merge, scope or budget. This package does.
package scheduler

import (
	"fmt"

	"github.com/ostendorf-cloud/argus/internal/core"
)

// EventKind names what happened to a work item.
type EventKind string

const (
	// EventStepSucceeded: an implement or rework session finished and its commits are pushed.
	EventStepSucceeded EventKind = "step_succeeded"
	// EventStepFailed: a session ended with an error.
	EventStepFailed EventKind = "step_failed"
	// EventLeaseExpired: the device went silent while it held the run.
	EventLeaseExpired EventKind = "lease_expired"
	// EventOverBudget: the runner stopped a session at its token or time limit.
	EventOverBudget EventKind = "over_budget"
	// EventAsked: the agent asked the owner a question.
	EventAsked EventKind = "asked"
	// EventOwnerAnswered: the owner answered the open card.
	EventOwnerAnswered EventKind = "owner_answered"
	// EventCI: CI reported a result for the head commit.
	EventCI EventKind = "ci"
	// EventPrecheck: the code pre-checks of the diff finished.
	EventPrecheck EventKind = "precheck"
	// EventReview: the review session returned a verdict.
	EventReview EventKind = "review"
	// EventMerged: the pull request is merged.
	EventMerged EventKind = "merged"
	// EventMergeBlocked: the merge was refused, for example by a conflict.
	EventMergeBlocked EventKind = "merge_blocked"
	// EventCancelled: the owner stopped the work item.
	EventCancelled EventKind = "cancelled"
)

// CIFailure classifies a red CI run.
type CIFailure string

const (
	// CIFailureCode: a test, a build or a linter failed. An agent has to change code.
	CIFailureCode CIFailure = "code"
	// CIFailureInfrastructure: the run failed for a reason outside the change, such as a
	// lost runner or a network error. A rerun is worth trying first.
	CIFailureInfrastructure CIFailure = "infrastructure"
)

// Verdict is the result of a review.
type Verdict string

const (
	VerdictApprove Verdict = "approve"
	VerdictRework  Verdict = "rework"
)

// Event is one thing that happened to a work item.
type Event struct {
	Kind      EventKind
	Gate      core.Gate
	CIFailure CIFailure
	Verdict   Verdict
	// Reason is free text for the audit log, the card and the next brief.
	Reason string
}

// ActionKind names what the scheduler does next.
type ActionKind string

const (
	// ActionRerunCI starts the failed CI run again.
	ActionRerunCI ActionKind = "rerun_ci"
	// ActionRunPrechecks runs the code pre-checks on the diff.
	ActionRunPrechecks ActionKind = "run_prechecks"
	// ActionMarkReady turns the draft pull request into a ready one.
	ActionMarkReady ActionKind = "mark_ready"
	// ActionMerge merges the pull request.
	ActionMerge ActionKind = "merge"
	// ActionOpenCard puts a card into the owner's inbox.
	ActionOpenCard ActionKind = "open_card"
)

// Action is one side effect the caller has to carry out.
type Action struct {
	Kind   ActionKind
	Reason string
}

// Decision is the new state of a work item, what to do, and why.
type Decision struct {
	Item    core.WorkItem
	Actions []Action
	// Reason goes into the audit log.
	Reason string
}

// Apply returns the decision for one event. It never performs I/O.
// An event that does not fit the state of the work item is an error and changes nothing.
func Apply(w core.WorkItem, e Event) (Decision, error) {
	if w.Phase == core.PhaseDone || w.Phase == core.PhaseCancelled {
		return Decision{Item: w}, fmt.Errorf("work item %s is %s, event %s ignored", w.ID, w.Phase, e.Kind)
	}

	switch e.Kind {
	case EventCancelled:
		w.Phase = core.PhaseCancelled
		return Decision{Item: w, Reason: "cancelled by the owner"}, nil

	case EventOwnerAnswered:
		if w.Phase != core.PhaseWaitingOwner {
			return invalid(w, e)
		}
		w.Phase = core.PhaseReady
		w.Attempts = 0
		if !w.Next.NeedsSession() {
			// The card interrupted a step the scheduler does itself. It starts again with CI.
			w.Phase = core.PhaseWaitingCI
		}
		return Decision{Item: w, Reason: "owner answered, " + string(w.Next) + " continues"}, nil
	}

	if w.Phase == core.PhaseWaitingOwner || w.Phase == core.PhaseTriage {
		return invalid(w, e)
	}

	switch e.Kind {
	case EventAsked:
		if w.Phase != core.PhaseRunning {
			return invalid(w, e)
		}
		return card(w, "question from the agent: "+e.Reason), nil

	case EventOverBudget:
		if w.Phase != core.PhaseRunning {
			return invalid(w, e)
		}
		return card(w, "step "+string(w.Next)+" exceeded its budget: "+e.Reason), nil

	case EventStepFailed, EventLeaseExpired:
		if w.Phase != core.PhaseRunning {
			return invalid(w, e)
		}
		w.Attempts++
		if w.Attempts >= w.Limits.MaxAttempts {
			return card(w, fmt.Sprintf("step %s failed %d times: %s", w.Next, w.Attempts, e.Reason)), nil
		}
		w.Phase = core.PhaseReady
		return Decision{Item: w, Reason: fmt.Sprintf("%s, attempt %d of %d follows", e.Kind, w.Attempts+1, w.Limits.MaxAttempts)}, nil

	case EventStepSucceeded:
		if w.Phase != core.PhaseRunning || (w.Next != core.StepImplement && w.Next != core.StepRework) {
			return invalid(w, e)
		}
		w.Next = core.StepPrecheck
		w.Phase = core.PhaseWaitingCI
		w.Attempts = 0
		w.CIReruns = 0
		return Decision{Item: w, Reason: "change pushed, waiting for CI"}, nil

	case EventCI:
		return applyCI(w, e)

	case EventPrecheck:
		if w.Phase != core.PhaseRunning || w.Next != core.StepPrecheck {
			return invalid(w, e)
		}
		switch e.Gate {
		case core.GateGreen:
			w.Next = core.StepReview
			w.Phase = core.PhaseReady
			return Decision{Item: w, Reason: "pre-checks green, review follows"}, nil
		case core.GateRed:
			return rework(w, "pre-check failed: "+e.Reason), nil
		default:
			return card(w, "pre-checks unavailable: "+e.Reason), nil
		}

	case EventReview:
		if w.Phase != core.PhaseRunning || w.Next != core.StepReview {
			return invalid(w, e)
		}
		switch e.Verdict {
		case VerdictApprove:
			w.Next = core.StepMerge
			w.Phase = core.PhaseWaitingCI
			w.Attempts = 0
			return Decision{
				Item:    w,
				Actions: []Action{{Kind: ActionMarkReady, Reason: "review approved"}},
				Reason:  "review approved, merge follows when CI is green on the head commit",
			}, nil
		case VerdictRework:
			return rework(w, "review asks for rework: "+e.Reason), nil
		default:
			return invalid(w, e)
		}

	case EventMerged:
		if w.Next != core.StepMerge {
			return invalid(w, e)
		}
		w.Phase = core.PhaseDone
		return Decision{Item: w, Reason: "merged"}, nil

	case EventMergeBlocked:
		if w.Next != core.StepMerge {
			return invalid(w, e)
		}
		return rework(w, "merge blocked: "+e.Reason), nil
	}

	return invalid(w, e)
}

// applyCI handles a CI result. CI matters twice: before the pre-checks and before the merge.
func applyCI(w core.WorkItem, e Event) (Decision, error) {
	if w.Phase != core.PhaseWaitingCI {
		return invalid(w, e)
	}
	switch e.Gate {
	case core.GateGreen:
		w.Phase = core.PhaseRunning
		w.Attempts = 0
		if w.Next == core.StepMerge {
			return Decision{
				Item:    w,
				Actions: []Action{{Kind: ActionMerge, Reason: "approve verdict and green CI on the head commit"}},
				Reason:  "CI green, merging",
			}, nil
		}
		return Decision{
			Item:    w,
			Actions: []Action{{Kind: ActionRunPrechecks}},
			Reason:  "CI green, running pre-checks",
		}, nil

	case core.GateRed:
		// A failure outside the change gets a rerun first. A failure in the change, or a
		// second failure, goes to an agent that fixes the code.
		if e.CIFailure == CIFailureInfrastructure && w.CIReruns < w.Limits.MaxCIReruns {
			w.CIReruns++
			return Decision{
				Item:    w,
				Actions: []Action{{Kind: ActionRerunCI, Reason: e.Reason}},
				Reason:  fmt.Sprintf("CI failed outside the change, rerun %d of %d", w.CIReruns, w.Limits.MaxCIReruns),
			}, nil
		}
		return rework(w, "CI failed: "+e.Reason), nil

	default:
		w.Attempts++
		if w.Attempts >= w.Limits.MaxAttempts {
			return card(w, "CI result unavailable: "+e.Reason), nil
		}
		return Decision{Item: w, Reason: "CI result unavailable, checking again"}, nil
	}
}

// rework sends the work item back to an agent, or to the owner when the cap is reached.
func rework(w core.WorkItem, reason string) Decision {
	if w.ReworkRounds >= w.Limits.MaxReworkRounds {
		return card(w, fmt.Sprintf("rework cap of %d rounds reached, last reason: %s", w.Limits.MaxReworkRounds, reason))
	}
	w.ReworkRounds++
	w.Next = core.StepRework
	w.Phase = core.PhaseReady
	w.Attempts = 0
	w.CIReruns = 0
	return Decision{Item: w, Reason: fmt.Sprintf("rework round %d of %d: %s", w.ReworkRounds, w.Limits.MaxReworkRounds, reason)}
}

// card stops the work item and calls the owner.
func card(w core.WorkItem, reason string) Decision {
	w.Phase = core.PhaseWaitingOwner
	return Decision{
		Item:    w,
		Actions: []Action{{Kind: ActionOpenCard, Reason: reason}},
		Reason:  "owner called: " + reason,
	}
}

func invalid(w core.WorkItem, e Event) (Decision, error) {
	return Decision{Item: w}, fmt.Errorf("event %s does not fit work item %s in phase %s with step %s", e.Kind, w.ID, w.Phase, w.Next)
}
