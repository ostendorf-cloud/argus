// Package scheduler holds the decisions of the Argus scheduler as pure functions.
// No agent decides order, merge, scope or budget. This package does.
package scheduler

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ostendorf-cloud/argus/internal/core"
)

// EventKind names what happened to a work item.
type EventKind string

const (
	// EventTriaged: the owner accepted a work item from triage.
	EventTriaged EventKind = "triaged"
	// EventStepStarted: a device took the step. The caller sends it for every assignment.
	EventStepStarted EventKind = "step_started"
	// EventStepSucceeded: an implement or rework session finished and its commits are pushed.
	// SHA is the new head commit.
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
	// EventCI: CI reported a result for the commit in SHA.
	EventCI EventKind = "ci"
	// EventPrecheck: the code pre-checks of the diff at SHA finished.
	EventPrecheck EventKind = "precheck"
	// EventSignatureFailed: a commit of the pull request at SHA fails a check no session can
	// fix, such as a signing key GitHub does not know. Reason says what the owner must do.
	// The owner is called without a rework round.
	EventSignatureFailed EventKind = "signature_failed"
	// EventSubjectFailed: a pushed commit of the pull request at SHA has a subject that is no
	// Conventional Commit. Reason names the commits. The owner is called without a rework
	// round, because a session cannot rewrite a pushed commit.
	EventSubjectFailed EventKind = "subject_failed"
	// EventReview: the review session returned a verdict for the commit in SHA.
	EventReview EventKind = "review"
	// EventActionFailed: a pre-check, merge, mark-ready or CI rerun action failed.
	// Action says which.
	EventActionFailed EventKind = "action_failed"
	// EventMarkedReady: the pull request is ready for the commit in SHA.
	EventMarkedReady EventKind = "marked_ready"
	// EventHeadMoved: someone else pushed. SHA is the new head commit.
	EventHeadMoved EventKind = "head_moved"
	// EventMerged: the pull request is merged.
	EventMerged EventKind = "merged"
	// EventMergeBlocked: the merge was refused, for example by a conflict.
	EventMergeBlocked EventKind = "merge_blocked"
	// EventCancelled: the owner stopped the work item.
	EventCancelled EventKind = "cancelled"
	// EventPlanned: a plan session gave a valid plan. Slices is the number of slices.
	// Reason is the summary of the session.
	EventPlanned EventKind = "planned"
	// EventPlanApproved: the owner approved the plan at the gate. Slices is the number of
	// slices of the approved plan. One slice goes on to implement, more become child items.
	EventPlanApproved EventKind = "plan_approved"
	// EventPlanRejected: the owner sent the plan back. Reason is the comment.
	EventPlanRejected EventKind = "plan_rejected"
	// EventChildrenDone: every slice of the work item is finished. Reason says how.
	EventChildrenDone EventKind = "children_done"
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
	// SHA is the commit the event is about.
	SHA string
	// Action names the failed action of an EventActionFailed.
	Action ActionKind
	// Time is when the event happened. Apply never reads the clock, the caller sets it.
	Time time.Time
	// Reason is free text for the audit log, the card and the next brief.
	Reason string
	// Slices is the number of slices of a plan. Only the plan events read it.
	Slices int
	// Options and Recommend are the answers an EventAsked offers. The caller has checked them.
	Options   []string
	Recommend int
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
	Kind ActionKind
	// SHA is the commit the action must act on. The caller refuses it when the head moved.
	SHA    string
	Reason string
	// Options and Recommend belong to an ActionOpenCard: the answers the card offers.
	Options   []core.CardOption
	Recommend int
}

// Decision is the new state of a work item, what to do, and why.
type Decision struct {
	Item    core.WorkItem
	Actions []Action
	// Reason goes into the audit log.
	Reason string
}

// Apply returns the decision for one event. It never performs I/O and never reads the clock.
// An event that does not fit the state of the work item is an error and changes nothing.
func Apply(w core.WorkItem, e Event) (Decision, error) {
	if w.Phase == core.PhaseDone || w.Phase == core.PhaseCancelled {
		return Decision{Item: w}, fmt.Errorf("work item %s is %s, event %s ignored", w.ID, w.Phase, e.Kind)
	}

	switch e.Kind {
	case EventCancelled:
		w.Phase = core.PhaseCancelled
		return Decision{Item: w, Reason: orText(e.Reason, "cancelled by the owner")}, nil

	case EventTriaged:
		if w.Phase != core.PhaseTriage {
			return invalid(w, e)
		}
		w.Phase = core.PhaseReady
		w.Next = core.StepImplement
		return Decision{Item: w, Reason: "triaged, implement follows"}, nil

	case EventOwnerAnswered:
		// A plan gate is answered by approving or sending back, never by free text.
		if w.Phase != core.PhaseWaitingOwner || w.CardReason == core.CardPlanGate {
			return invalid(w, e)
		}
		return answered(w), nil

	case EventPlanApproved:
		if !atPlanGate(w) || e.Slices < 1 {
			return invalid(w, e)
		}
		w.CardReason = ""
		w.Attempts = 0
		if e.Slices == 1 {
			w.Next = core.StepImplement
			w.Phase = core.PhaseReady
			return Decision{Item: w, Reason: "plan approved with one slice, implement follows: " + e.Reason}, nil
		}
		w.Phase = core.PhaseWaitingChildren
		return Decision{Item: w, Reason: fmt.Sprintf("plan approved with %d slices: %s", e.Slices, e.Reason)}, nil

	case EventPlanRejected:
		if !atPlanGate(w) {
			return invalid(w, e)
		}
		if w.PlanRounds >= w.Limits.MaxPlanRounds {
			return Decision{Item: w}, fmt.Errorf("plan round limit of %d reached, approve, edit or cancel instead", w.Limits.MaxPlanRounds)
		}
		w.CardReason = ""
		w.Attempts = 0
		w.Next = core.StepPlan
		w.Phase = core.PhaseReady
		return Decision{Item: w, Reason: "plan sent back, round " + fmt.Sprint(w.PlanRounds+1) + " follows: " + e.Reason}, nil

	case EventChildrenDone:
		if w.Phase != core.PhaseWaitingChildren {
			return invalid(w, e)
		}
		w.Phase = core.PhaseDone
		return Decision{Item: w, Reason: orText(e.Reason, "every slice is finished")}, nil
	}

	if e.Kind == EventHeadMoved {
		return headMoved(w, e)
	}

	if w.Phase == core.PhaseWaitingOwner || w.Phase == core.PhaseTriage || w.Phase == core.PhaseWaitingChildren {
		return invalid(w, e)
	}

	switch e.Kind {
	case EventPlanned:
		if w.Phase != core.PhaseRunning || w.Next != core.StepPlan || e.Slices < 1 {
			return invalid(w, e)
		}
		w.PlanRounds++
		w.Attempts = 0
		return card(w, core.CardPlanGate, fmt.Sprintf("plan round %d of %d, %d slices: %s",
			w.PlanRounds, w.Limits.MaxPlanRounds, e.Slices, e.Reason)), nil

	case EventStepStarted:
		if w.Phase != core.PhaseReady || !w.Next.NeedsSession() {
			return invalid(w, e)
		}
		if e.Time.IsZero() {
			return Decision{Item: w}, errors.New("event step_started needs a time")
		}
		w.Phase = core.PhaseRunning
		// A plan step changes no file, so it gives the item no start position. The start
		// orders the items that hold paths, and it begins with the first step that changes files.
		if w.StartedAt == nil && w.Next != core.StepPlan {
			t := e.Time
			w.StartedAt = &t
		}
		return Decision{Item: w, Reason: "step " + string(w.Next) + " started"}, nil

	case EventAsked:
		if w.Phase != core.PhaseRunning {
			return invalid(w, e)
		}
		d := card(w, core.CardQuestion, "question from the agent: "+e.Reason)
		for _, o := range e.Options {
			d.Actions[0].Options = append(d.Actions[0].Options, core.CardOption{Label: o})
		}
		if len(e.Options) > 0 {
			d.Actions[0].Recommend = e.Recommend
		}
		return d, nil

	case EventSignatureFailed:
		if w.Phase != core.PhaseRunning || w.Next != core.StepPrecheck {
			return invalid(w, e)
		}
		if err := checkHead(w, e); err != nil {
			return Decision{Item: w}, err
		}
		return card(w, core.CardSignature, e.Reason), nil

	case EventSubjectFailed:
		if w.Phase != core.PhaseRunning || w.Next != core.StepPrecheck {
			return invalid(w, e)
		}
		if err := checkHead(w, e); err != nil {
			return Decision{Item: w}, err
		}
		return card(w, core.CardSubject, e.Reason), nil

	case EventOverBudget:
		if w.Phase != core.PhaseRunning {
			return invalid(w, e)
		}
		return card(w, core.CardBudget, "step "+string(w.Next)+" exceeded its budget: "+e.Reason), nil

	case EventStepFailed, EventLeaseExpired:
		if w.Phase != core.PhaseRunning {
			return invalid(w, e)
		}
		return retry(w, core.CardAttempts, fmt.Sprintf("%s in step %s: %s", e.Kind, w.Next, e.Reason)), nil

	case EventStepSucceeded:
		if w.Phase != core.PhaseRunning || (w.Next != core.StepImplement && w.Next != core.StepRework) {
			return invalid(w, e)
		}
		if e.SHA == "" {
			return Decision{Item: w}, errors.New("event step_succeeded needs the new head commit")
		}
		w = newHead(w, e.SHA)
		return Decision{Item: w, Reason: "change pushed, waiting for CI"}, nil

	case EventCI:
		return applyCI(w, e)

	case EventPrecheck:
		if w.Phase != core.PhaseRunning || w.Next != core.StepPrecheck {
			return invalid(w, e)
		}
		if err := checkHead(w, e); err != nil {
			return Decision{Item: w}, err
		}
		switch e.Gate {
		case core.GateGreen:
			w.Next = core.StepReview
			w.Phase = core.PhaseReady
			w.Attempts = 0
			return Decision{Item: w, Reason: "pre-checks green, review follows"}, nil
		case core.GateRed:
			return rework(w, "pre-check failed: "+e.Reason), nil
		default:
			return retry(w, core.CardUnavailable, "pre-checks unavailable: "+e.Reason), nil
		}

	case EventReview:
		if w.Phase != core.PhaseRunning || w.Next != core.StepReview {
			return invalid(w, e)
		}
		if err := checkHead(w, e); err != nil {
			return Decision{Item: w}, err
		}
		switch e.Verdict {
		case VerdictApprove:
			w.ApprovedSHA = e.SHA
			w.Next = core.StepMerge
			w.Phase = core.PhaseWaitingCI
			w.Attempts = 0
			return Decision{
				Item:    w,
				Actions: []Action{{Kind: ActionMarkReady, SHA: w.HeadSHA, Reason: "review approved"}},
				Reason:  "review approved, merge follows when CI is green on the head commit",
			}, nil
		case VerdictRework:
			return rework(w, "review asks for rework: "+e.Reason), nil
		default:
			return invalid(w, e)
		}

	case EventActionFailed:
		return applyActionFailed(w, e)

	case EventMarkedReady:
		if w.Phase != core.PhaseWaitingCI || w.Next != core.StepMerge {
			return invalid(w, e)
		}
		if err := checkHead(w, e); err != nil {
			return Decision{Item: w}, err
		}
		w.Ready = true
		w.Attempts = 0
		return Decision{Item: w, Reason: "pull request ready, merge follows when CI is green on the head commit"}, nil

	case EventMerged:
		if w.Phase != core.PhaseRunning || w.Next != core.StepMerge {
			return invalid(w, e)
		}
		if err := checkHead(w, e); err != nil {
			return Decision{Item: w}, err
		}
		w.Phase = core.PhaseDone
		return Decision{Item: w, Reason: "merged"}, nil

	case EventMergeBlocked:
		if w.Phase != core.PhaseRunning || w.Next != core.StepMerge {
			return invalid(w, e)
		}
		if err := checkHead(w, e); err != nil {
			return Decision{Item: w}, err
		}
		return rework(w, "merge blocked: "+e.Reason), nil
	}

	return invalid(w, e)
}

// atPlanGate reports whether the work item waits for the owner's decision on a plan.
func atPlanGate(w core.WorkItem) bool {
	return w.Phase == core.PhaseWaitingOwner && w.CardReason == core.CardPlanGate
}

// orText returns s, or def when s is blank.
func orText(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}

// answered continues a work item after the owner answered its card.
func answered(w core.WorkItem) Decision {
	reason := w.CardReason
	w.CardReason = ""
	w.Attempts = 0
	w.CIUnavailable = 0
	switch {
	case reason == core.CardReworkCap:
		// The owner granted more rounds. Continuing with the same gate would only repeat the
		// verdict on the same commit, so an agent reworks.
		w.ReworkRounds = 0
		w.CIReruns = 0
		w.Next = core.StepRework
		w.Phase = core.PhaseReady
	case w.Next.NeedsSession():
		w.Phase = core.PhaseReady
	default:
		// The card interrupted a step the scheduler does itself. It starts again with CI.
		w.Phase = core.PhaseWaitingCI
	}
	return Decision{Item: w, Reason: "owner answered, " + string(w.Next) + " continues"}
}

// checkHead rejects a result for a commit that is not the head.
func checkHead(w core.WorkItem, e Event) error {
	if e.SHA != w.HeadSHA {
		return fmt.Errorf("event %s is for commit %q, head of work item %s is %q, ignored", e.Kind, e.SHA, w.ID, w.HeadSHA)
	}
	return nil
}

// applyCI handles a CI result. CI matters twice: before the pre-checks and before the merge.
func applyCI(w core.WorkItem, e Event) (Decision, error) {
	if w.Phase != core.PhaseWaitingCI {
		return invalid(w, e)
	}
	if err := checkHead(w, e); err != nil {
		return Decision{Item: w}, err
	}
	switch e.Gate {
	case core.GateGreen:
		// Attempts stays: a pre-check or merge that failed before must still count to the cap,
		// or an unavailable pre-check would loop through CI forever.
		w.CIUnavailable = 0
		switch w.Next {
		case core.StepMerge:
			if w.ApprovedSHA == "" || w.ApprovedSHA != w.HeadSHA {
				return Decision{Item: w}, fmt.Errorf("work item %s has no approve on head commit %q, no merge", w.ID, w.HeadSHA)
			}
			if !w.Ready {
				// A draft pull request cannot merge. The ready event comes back before the merge.
				return Decision{
					Item:    w,
					Actions: []Action{{Kind: ActionMarkReady, SHA: w.HeadSHA, Reason: "approved and CI green, pull request is still a draft"}},
					Reason:  "CI green, marking the pull request ready",
				}, nil
			}
			w.Phase = core.PhaseRunning
			return Decision{
				Item:    w,
				Actions: []Action{{Kind: ActionMerge, SHA: w.HeadSHA, Reason: "approve verdict and green CI on the head commit"}},
				Reason:  "CI green, merging",
			}, nil
		case core.StepPrecheck:
			w.Phase = core.PhaseRunning
			return Decision{
				Item:    w,
				Actions: []Action{{Kind: ActionRunPrechecks, SHA: w.HeadSHA}},
				Reason:  "CI green, running pre-checks",
			}, nil
		}
		return invalid(w, e)

	case core.GateRed:
		// A failure outside the change gets a rerun first. A failure in the change, or a
		// second failure, goes to an agent that fixes the code.
		if e.CIFailure == CIFailureInfrastructure && w.CIReruns < w.Limits.MaxCIReruns {
			w.CIReruns++
			return Decision{
				Item:    w,
				Actions: []Action{{Kind: ActionRerunCI, SHA: w.HeadSHA, Reason: e.Reason}},
				Reason:  fmt.Sprintf("CI failed outside the change, rerun %d of %d", w.CIReruns, w.Limits.MaxCIReruns),
			}, nil
		}
		return rework(w, "CI failed: "+e.Reason), nil

	default:
		w.CIUnavailable++
		if w.CIUnavailable >= w.Limits.MaxAttempts {
			return card(w, core.CardUnavailable, fmt.Sprintf("CI result unavailable %d times: %s", w.CIUnavailable, e.Reason)), nil
		}
		return Decision{Item: w, Reason: "CI result unavailable, checking again"}, nil
	}
}

// newHead records a new head commit. Approval and readiness belonged to the old one,
// and the new one starts at the first gate with fresh counters.
func newHead(w core.WorkItem, sha string) core.WorkItem {
	w.HeadSHA = sha
	w.ApprovedSHA = ""
	w.Ready = false
	w.Next = core.StepPrecheck
	w.Phase = core.PhaseWaitingCI
	w.Attempts = 0
	w.CIReruns = 0
	w.CIUnavailable = 0
	return w
}

// headMoved handles a push by someone else. While a session step runs, the session owns
// the branch and reports its own head, so the event is an error then.
func headMoved(w core.WorkItem, e Event) (Decision, error) {
	if w.Phase == core.PhaseTriage || w.Phase == core.PhaseWaitingChildren || w.Next == core.StepPlan ||
		(w.Phase == core.PhaseRunning && w.Next.NeedsSession()) {
		return invalid(w, e)
	}
	if e.SHA == "" || e.SHA == w.HeadSHA {
		return Decision{Item: w}, fmt.Errorf("event %s needs a commit that differs from the head %q", e.Kind, w.HeadSHA)
	}
	phase := w.Phase
	w = newHead(w, e.SHA)
	if phase == core.PhaseWaitingOwner {
		// The card stays open. The answer continues with CI on the new head.
		w.Phase = core.PhaseWaitingOwner
	}
	return Decision{Item: w, Reason: "head moved to " + e.SHA + ", waiting for CI"}, nil
}

// applyActionFailed retries a failed action through the next CI poll, up to the attempt cap.
func applyActionFailed(w core.WorkItem, e Event) (Decision, error) {
	switch e.Action {
	case ActionMerge:
		if w.Phase != core.PhaseRunning || w.Next != core.StepMerge {
			return invalid(w, e)
		}
	case ActionMarkReady:
		if w.Phase != core.PhaseWaitingCI || w.Next != core.StepMerge {
			return invalid(w, e)
		}
	case ActionRunPrechecks:
		if w.Phase != core.PhaseRunning || w.Next != core.StepPrecheck {
			return invalid(w, e)
		}
	case ActionRerunCI:
		if w.Phase != core.PhaseWaitingCI {
			return invalid(w, e)
		}
	default:
		return invalid(w, e)
	}
	if err := checkHead(w, e); err != nil {
		return Decision{Item: w}, err
	}
	return retry(w, core.CardAttempts, fmt.Sprintf("action %s failed: %s", e.Action, e.Reason)), nil
}

// retry counts one failed try of the current step. A session step goes back to ready.
// A step without a session goes back to waiting_ci, so the next CI poll triggers it again.
// At the cap the owner is called with the given reason kind.
func retry(w core.WorkItem, kind core.CardReason, why string) Decision {
	w.Attempts++
	if w.Attempts >= w.Limits.MaxAttempts {
		return card(w, kind, fmt.Sprintf("step %s failed %d times: %s", w.Next, w.Attempts, why))
	}
	w.Phase = core.PhaseWaitingCI
	if w.Next.NeedsSession() {
		w.Phase = core.PhaseReady
	}
	return Decision{Item: w, Reason: fmt.Sprintf("%s, attempt %d of %d follows", why, w.Attempts+1, w.Limits.MaxAttempts)}
}

// rework sends the work item back to an agent, or to the owner when the cap is reached.
func rework(w core.WorkItem, reason string) Decision {
	if w.ReworkRounds >= w.Limits.MaxReworkRounds {
		return card(w, core.CardReworkCap, fmt.Sprintf("rework cap of %d rounds reached, last reason: %s", w.Limits.MaxReworkRounds, reason))
	}
	w.ReworkRounds++
	w.Next = core.StepRework
	w.Phase = core.PhaseReady
	w.Attempts = 0
	w.CIReruns = 0
	w.CIUnavailable = 0
	w.ApprovedSHA = ""
	w.Ready = false
	return Decision{Item: w, Reason: fmt.Sprintf("rework round %d of %d: %s", w.ReworkRounds, w.Limits.MaxReworkRounds, reason)}
}

// card stops the work item and calls the owner. The kind decides how the answer continues.
func card(w core.WorkItem, kind core.CardReason, reason string) Decision {
	w.Phase = core.PhaseWaitingOwner
	w.CardReason = kind
	return Decision{
		Item:    w,
		Actions: []Action{{Kind: ActionOpenCard, Reason: reason, Options: core.FixedOptions(kind)}},
		Reason:  "owner called: " + reason,
	}
}

func invalid(w core.WorkItem, e Event) (Decision, error) {
	return Decision{Item: w}, fmt.Errorf("event %s does not fit work item %s in phase %s with step %s", e.Kind, w.ID, w.Phase, w.Next)
}
