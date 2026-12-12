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
	// EventStepReleased: the server took a job back that it could not hand to the device. The
	// step goes back to ready and no attempt is counted.
	EventStepReleased EventKind = "step_released"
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
	// EventResignFailed: the re-sign job ended without a new head. Nothing was pushed. The
	// owner is called again with the signature card, without the option to sign again.
	EventResignFailed EventKind = "resign_failed"
	// EventConceptStale: docs/concept.md changed in the repository after the owner accepted a
	// change of it, and the work item that carries the file is about to start a step. No run
	// exists yet. The owner drops the concept change or cancels the work item.
	EventConceptStale EventKind = "concept_stale"
	// EventPipelineStale: a pipeline file changed on the default branch after the owner saved
	// the edit that is attached to the work item, which is about to start a step. The card is
	// the one of a stale concept with other options: the owner replaces the newer file or
	// cancels the work item.
	EventPipelineStale EventKind = "pipeline_stale"
	// EventFileUnreadable: the file of the repository that an attached pipeline file is checked
	// against could not be read for a long time, and the work item is about to start a step. The
	// owner tries again or cancels. Reason names the file.
	EventFileUnreadable EventKind = "file_unreadable"
	// EventReview: the review session returned a verdict for the commit in SHA.
	EventReview EventKind = "review"
	// EventStageDone: the session of an own step of the pipeline ended. StageID names the step.
	// SHA is the head commit the step saw, or the new head when a writing step pushed. Verdict
	// and Reason are read for a blocking step only.
	EventStageDone EventKind = "stage_done"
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
	// EventMergeNumberTaken: the merge was held back before it was tried, because a decision
	// record of the pull request takes a number that the default branch uses now. Msg names the
	// number and the file. It leads to a round of rework like EventMergeBlocked.
	EventMergeNumberTaken EventKind = "merge_number_taken"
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
	// EventMergedOutside: somebody else merged the pull request of a work item whose review
	// approved and that Argus does not merge. The work is done.
	EventMergedOutside EventKind = "merged_outside"
	// EventLanded: the branch of a work item without a pull request reached the default branch
	// of the upstream repository. The work is done.
	EventLanded EventKind = "landed"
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
	// StageID names the own step of an EventStageDone.
	StageID string
	// Action names the failed action of an EventActionFailed.
	Action ActionKind
	// Time is when the event happened. Apply never reads the clock, the caller sets it.
	Time time.Time
	// Reason is free text for the audit log, the card and the next brief.
	Reason string
	// Msg is Reason as a message key with parameters, when the caller wrote Reason itself.
	// The web app shows Msg in the language of the owner. Reason stays the English fallback.
	// An empty Msg means Reason is raw text, such as a comment of the owner or an error.
	Msg core.Msg
	// Slices is the number of slices of a plan. Only the plan events read it.
	Slices int
	// PlanSummary is the summary of the plan session, for the card of the plan gate. The caller
	// sets it on the events of an own step that checks a plan: the gate opens when the last one
	// ended, and Slices then holds the number of slices of the plan.
	PlanSummary string
	// Edited is true when the owner changed what an EventPlanApproved approves: the plan, the
	// concept change or an ADR proposal. Apply ignores it. The store reads it to tell a routine
	// approval from a decision.
	Edited bool
	// Options and Recommend are the answers an EventAsked offers. The caller has checked them.
	Options   []string
	Recommend int
	// Resign is true when an EventSignatureFailed card offers to sign the commits again. The
	// caller has checked that the branch qualifies and a device has the key.
	Resign bool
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
	// Msg is Reason as a message key with parameters. It is empty for raw text.
	Msg core.Msg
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
	// Msg is Reason as a message key with parameters, stored beside it.
	Msg core.Msg
}

// msg builds a message. kv are pairs of a parameter name and its value.
func msg(key string, kv ...any) core.Msg { return core.NewMsg(key, kv...) }

// stepMsg names a step as a message, so the web app can translate the step.
func stepMsg(s core.StepType) core.Msg { return msg("step." + string(s)) }

// reasonOf is the reason of an event as a message parameter: its keyed form when the
// caller gave one, else the raw text.
func reasonOf(e Event) any {
	if !e.Msg.IsZero() {
		return e.Msg
	}
	return e.Reason
}

// eventMsg is the message of an audit row that shows the reason of the event as it is: the
// keyed form, or blank when the event gave no text, else none. Raw text has no message.
func eventMsg(e Event, blank core.Msg) core.Msg {
	if !e.Msg.IsZero() {
		return e.Msg
	}
	if strings.TrimSpace(e.Reason) == "" {
		return blank
	}
	return core.Msg{}
}

// why pairs an English sentence with the same sentence as a message.
type why struct {
	en string
	m  core.Msg
}

// Apply returns the decision for one event. It never performs I/O and never reads the clock.
// An event that does not fit the state of the work item is an error and changes nothing.
func Apply(w core.WorkItem, e Event) (Decision, error) {
	if w.Phase == core.PhaseDone || w.Phase == core.PhaseCancelled {
		return Decision{Item: w}, fmt.Errorf("work item %s is %s, event %s ignored", w.ID, w.Phase, e.Kind)
	}

	// A pipeline that breaks its invariants stops the item before anything runs by it. The owner
	// can only cancel: continuing meets the same problem again.
	if p := stageProblem(w); p != "" && e.Kind != EventCancelled && w.Phase != core.PhaseWaitingOwner &&
		w.Phase != core.PhaseWaitingChildren && w.Phase != core.PhaseTriage {
		d := card(w, core.CardUnavailable, p, msg("card.pipelineInvalid", "reason", p))
		// Continuing meets the same problem again, so the card offers the cancel only.
		d.Actions[0].Options = []core.CardOption{{Key: core.OptionCancel, Label: core.CancelLabel}}
		return d, nil
	}

	switch e.Kind {
	case EventCancelled:
		w.Phase = core.PhaseCancelled
		return Decision{Item: w, Reason: orText(e.Reason, "cancelled by the owner"),
			Msg: eventMsg(e, msg("audit.cancelledOwner"))}, nil

	case EventTriaged:
		if w.Phase != core.PhaseTriage {
			return invalid(w, e)
		}
		w.Phase = core.PhaseReady
		w.Next = core.StepImplement
		return Decision{Item: w, Reason: "triaged, implement follows", Msg: msg("audit.triaged")}, nil

	case EventOwnerAnswered:
		// A plan gate is answered by approving or sending back, never by free text.
		if w.Phase != core.PhaseWaitingOwner || w.CardReason == core.CardPlanGate {
			return invalid(w, e)
		}
		if w.CardReason == core.CardSignature && strings.TrimSpace(e.Reason) == core.ResignLabel {
			// The server checked that the card offered this and that a device can do it.
			w.CardReason = ""
			w.Attempts = 0
			w.Next = core.StepResign
			w.Phase = core.PhaseReady
			return Decision{Item: w, Reason: "owner asked to sign the commits again",
				Msg: msg("audit.resignChosen")}, nil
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
			return Decision{Item: w, Reason: "plan approved with one slice, implement follows: " + e.Reason,
				Msg: msg("audit.planApprovedOne", "reason", reasonOf(e))}, nil
		}
		w.Phase = core.PhaseWaitingChildren
		return Decision{Item: w, Reason: fmt.Sprintf("plan approved with %d slices: %s", e.Slices, e.Reason),
			Msg: msg("audit.planApprovedMany", "slices", e.Slices, "reason", reasonOf(e))}, nil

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
		return Decision{Item: w, Reason: "plan sent back, round " + fmt.Sprint(w.PlanRounds+1) + " follows: " + e.Reason,
			Msg: msg("audit.planSentBack", "round", w.PlanRounds+1, "reason", reasonOf(e))}, nil

	case EventMergedOutside:
		// Only an approved change that waits for somebody else counts as done. Any other
		// merge outside is a cancel, as the loop decides.
		if w.Phase != core.PhaseWaitingCI || w.Next != core.StepMerge || !w.Handoff.NoMerge || w.ApprovedSHA == "" {
			return invalid(w, e)
		}
		// The merged head must be the approved commit. Anything else was not reviewed.
		if e.SHA != w.ApprovedSHA {
			return Decision{Item: w}, fmt.Errorf("event %s is for commit %q, the approved commit of work item %s is %q, ignored",
				e.Kind, e.SHA, w.ID, w.ApprovedSHA)
		}
		w.Phase = core.PhaseDone
		return Decision{Item: w, Reason: "pull request merged outside Argus, the work is done",
			Msg: msg("audit.mergedOutside")}, nil

	case EventLanded:
		if !atBranchCard(w) {
			return invalid(w, e)
		}
		w.CardReason = ""
		w.Phase = core.PhaseDone
		return Decision{Item: w, Reason: "the branch landed in the default branch of the upstream repository",
			Msg: msg("audit.landed")}, nil

	case EventChildrenDone:
		if w.Phase != core.PhaseWaitingChildren {
			return invalid(w, e)
		}
		w.Phase = core.PhaseDone
		return Decision{Item: w, Reason: orText(e.Reason, "every slice is finished"),
			Msg: eventMsg(e, msg("audit.childrenDone"))}, nil
	}

	if e.Kind == EventHeadMoved {
		return headMoved(w, e)
	}

	if w.Phase == core.PhaseWaitingOwner || w.Phase == core.PhaseTriage || w.Phase == core.PhaseWaitingChildren {
		return invalid(w, e)
	}

	// A check of the plan never holds the plan gate closed: a step that failed, ran out of budget,
	// lost its device or asked a question counts as failed, and the work item goes on.
	// A step that could not even start, because no run was made, counts as failed too.
	if st, ok := w.PlanStage(); ok {
		switch {
		case w.Phase == core.PhaseRunning && (e.Kind == EventStepFailed || e.Kind == EventLeaseExpired || e.Kind == EventOverBudget || e.Kind == EventAsked),
			w.Phase == core.PhaseReady && e.Kind == EventStepFailed:
			return failPlanStage(w, st, e), nil
		}
	}

	switch e.Kind {
	case EventPlanned:
		if w.Phase != core.PhaseRunning || w.Next != core.StepPlan || e.Slices < 1 {
			return invalid(w, e)
		}
		w.PlanRounds++
		w.Attempts = 0
		// The own steps of the refinement pipeline check the plan before the gate opens.
		if first := stagesAfter(w, core.StepPlan); len(first) > 0 {
			w = enterStage(w, first[0])
			w.Refining = true
			return Decision{Item: w, Reason: fmt.Sprintf("plan round %d proposed, own step %s checks it", w.PlanRounds, first[0].ID),
				Msg: msg("audit.planChecked", "round", w.PlanRounds, "step", first[0].ID)}, nil
		}
		return planGate(w, e.Slices, e.Reason, reasonOf(e)), nil

	case EventStepStarted:
		if w.Phase != core.PhaseReady || !w.Next.OnDevice() {
			return invalid(w, e)
		}
		if e.Time.IsZero() {
			return Decision{Item: w}, errors.New("event step_started needs a time")
		}
		w.Phase = core.PhaseRunning
		// A plan step changes no file, so it gives the item no start position. The start
		// orders the items that hold paths, and it begins with the first step that changes files.
		if w.StartedAt == nil && !w.Planning() {
			t := e.Time
			w.StartedAt = &t
		}
		return Decision{Item: w, Reason: "step " + string(w.Next) + " started",
			Msg: msg("audit.stepStarted", "step", stepMsg(w.Next))}, nil

	case EventAsked:
		if w.Phase != core.PhaseRunning {
			return invalid(w, e)
		}
		d := card(w, core.CardQuestion, "question from the agent: "+e.Reason, msg("card.question", "text", reasonOf(e)))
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
		d := card(w, core.CardSignature, e.Reason, e.Msg)
		if e.Resign {
			opts := d.Actions[0].Options
			d.Actions[0].Options = append(append([]core.CardOption{}, opts[:len(opts)-1]...), core.ResignOption(), opts[len(opts)-1])
		}
		return d, nil

	case EventResignFailed:
		if w.Phase != core.PhaseRunning || w.Next != core.StepResign {
			return invalid(w, e)
		}
		// The check that found the signatures runs again when the owner asks, so the item
		// goes back to the step the card interrupted.
		w.Next = core.StepPrecheck
		w.Attempts = 0
		return card(w, core.CardSignature, e.Reason, e.Msg), nil

	case EventSubjectFailed:
		if w.Phase != core.PhaseRunning || w.Next != core.StepPrecheck {
			return invalid(w, e)
		}
		if err := checkHead(w, e); err != nil {
			return Decision{Item: w}, err
		}
		return card(w, core.CardSubject, e.Reason, e.Msg), nil

	case EventConceptStale:
		if w.Phase != core.PhaseReady || !w.Next.Pushes() {
			return invalid(w, e)
		}
		return card(w, core.CardConceptStale, e.Reason, e.Msg), nil

	case EventPipelineStale:
		if w.Phase != core.PhaseReady || !w.Next.Pushes() {
			return invalid(w, e)
		}
		d := card(w, core.CardConceptStale, e.Reason, e.Msg)
		d.Actions[0].Options = []core.CardOption{core.ReplacePipelineOption(), {Key: core.OptionCancel, Label: core.CancelLabel}}
		return d, nil

	case EventFileUnreadable:
		if w.Phase != core.PhaseReady || !w.Next.Pushes() {
			return invalid(w, e)
		}
		return card(w, core.CardUnavailable, e.Reason, e.Msg), nil

	case EventOverBudget:
		if w.Phase != core.PhaseRunning {
			return invalid(w, e)
		}
		return card(w, core.CardBudget, "step "+string(w.Next)+" exceeded its budget: "+e.Reason,
			msg("card.overBudget", "step", stepMsg(w.Next), "reason", reasonOf(e))), nil

	case EventStepReleased:
		if w.Phase != core.PhaseRunning || !w.Next.OnDevice() {
			return invalid(w, e)
		}
		w.Phase = core.PhaseReady
		return Decision{Item: w, Reason: "step " + string(w.Next) + " released: " + e.Reason}, nil

	case EventStepFailed, EventLeaseExpired:
		if w.Phase != core.PhaseRunning {
			return invalid(w, e)
		}
		return retry(w, core.CardAttempts, why{fmt.Sprintf("%s in step %s: %s", e.Kind, w.Next, e.Reason),
			msg("why."+string(e.Kind), "step", stepMsg(w.Next), "reason", reasonOf(e))}), nil

	case EventStepSucceeded:
		if w.Phase != core.PhaseRunning || (w.Next != core.StepImplement && w.Next != core.StepRework && w.Next != core.StepResign) {
			return invalid(w, e)
		}
		if e.SHA == "" {
			return Decision{Item: w}, errors.New("event step_succeeded needs the new head commit")
		}
		if w.Next == core.StepResign {
			// The commits were signed again. The new head starts at the first gate, like any
			// moved head, and the approval of the old one is void.
			old := w.HeadSHA
			w = newHead(w, e.SHA)
			return Decision{Item: w, Reason: "commits signed again, head " + old + " is now " + e.SHA,
				Msg: msg("audit.resigned", "old", short(old), "new", short(e.SHA))}, nil
		}
		w = newHead(w, e.SHA)
		if w.Next.IsOwn() {
			return Decision{Item: w, Reason: "change pushed, own step " + w.StageID + " follows",
				Msg: msg("audit.pushedStage", "step", w.StageID)}, nil
		}
		return Decision{Item: w, Reason: "change pushed, waiting for CI", Msg: msg("audit.pushed")}, nil

	case EventStageDone:
		return applyStage(w, e)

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
			w.Attempts = 0
			if first := stagesAfter(w, core.StepPrecheck); len(first) > 0 {
				w = enterStage(w, first[0])
				return Decision{Item: w, Reason: "pre-checks green, own step " + first[0].ID + " follows",
					Msg: msg("audit.prechecksGreenStage", "step", first[0].ID)}, nil
			}
			w.Next = core.StepReview
			w.Phase = core.PhaseReady
			return Decision{Item: w, Reason: "pre-checks green, review follows", Msg: msg("audit.prechecksGreen")}, nil
		case core.GateRed:
			return rework(w, why{"pre-check failed: " + e.Reason, msg("why.precheckFailed", "reason", reasonOf(e))}), nil
		default:
			return retry(w, core.CardUnavailable, why{"pre-checks unavailable: " + e.Reason,
				msg("why.prechecksUnavailable", "reason", reasonOf(e))}), nil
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
			w.Attempts = 0
			// Own steps after the review hold the approval back until they ended.
			if first := stagesAfter(w, core.StepReview); len(first) > 0 {
				w = enterStage(w, first[0])
				return Decision{Item: w, Reason: "review approved, own step " + first[0].ID + " follows",
					Msg: msg("audit.reviewApprovedStage", "step", first[0].ID)}, nil
			}
			return approved(w), nil
		case VerdictRework:
			return rework(w, why{"review asks for rework: " + e.Reason, msg("why.reviewRework", "reason", reasonOf(e))}), nil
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
		return Decision{Item: w, Reason: "pull request ready, merge follows when CI is green on the head commit",
			Msg: msg("audit.markedReady")}, nil

	case EventMerged:
		if w.Phase != core.PhaseRunning || w.Next != core.StepMerge {
			return invalid(w, e)
		}
		if err := checkHead(w, e); err != nil {
			return Decision{Item: w}, err
		}
		w.Phase = core.PhaseDone
		return Decision{Item: w, Reason: "merged", Msg: msg("audit.merged")}, nil

	case EventMergeBlocked:
		if w.Phase != core.PhaseRunning || w.Next != core.StepMerge {
			return invalid(w, e)
		}
		if err := checkHead(w, e); err != nil {
			return Decision{Item: w}, err
		}
		return rework(w, why{"merge blocked: " + e.Reason, msg("why.mergeBlocked", "reason", reasonOf(e))}), nil

	case EventMergeNumberTaken:
		if w.Phase != core.PhaseRunning || w.Next != core.StepMerge {
			return invalid(w, e)
		}
		if err := checkHead(w, e); err != nil {
			return Decision{Item: w}, err
		}
		m := e.Msg
		if m.IsZero() {
			m = msg("why.mergeNumberTaken", "number", "?", "file", "?")
		}
		return rework(w, why{"merge held back: " + e.Reason, m}), nil
	}

	return invalid(w, e)
}

// approved is the state after the review and every own step after it approved the head
// commit: the merge follows, or the owner hears of the branch, or the pull request waits for
// somebody else, as the settings of the repository say. ApprovedSHA is set already.
func approved(w core.WorkItem) Decision {
	w.Next = core.StepMerge
	w.Attempts = 0
	if w.Handoff.NoPullRequest() {
		// There is no pull request to merge. The owner hears of the branch.
		return card(w, core.CardBranchReady, "the branch is pushed, checked and reviewed",
			msg("card.branchReady"))
	}
	w.Phase = core.PhaseWaitingCI
	if w.Handoff.KeepsDraft() {
		return Decision{Item: w, Reason: "review approved, the pull request stays a draft",
			Msg: msg("audit.reviewApprovedDraft")}
	}
	return Decision{
		Item: w,
		Actions: []Action{{Kind: ActionMarkReady, SHA: w.HeadSHA, Reason: "review approved",
			Msg: msg("action.reviewApproved")}},
		Reason: "review approved, merge follows when CI is green on the head commit",
		Msg:    msg("audit.reviewApproved"),
	}
}

// atPlanGate reports whether the work item waits for the owner's decision on a plan.
func atPlanGate(w core.WorkItem) bool {
	return w.Phase == core.PhaseWaitingOwner && w.CardReason == core.CardPlanGate
}

// atBranchCard reports whether the work item waits for the owner on the card of a pushed
// branch that the review approved at the head commit.
func atBranchCard(w core.WorkItem) bool {
	return w.Phase == core.PhaseWaitingOwner && w.CardReason == core.CardBranchReady &&
		w.ApprovedSHA != "" && w.ApprovedSHA == w.HeadSHA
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
	case reason == core.CardBranchReady && w.ApprovedSHA != "" && w.ApprovedSHA == w.HeadSHA:
		// The owner took the branch and marks the work done.
		w.Phase = core.PhaseDone
		return Decision{Item: w, Reason: "owner marked the work done", Msg: msg("audit.branchDone")}
	case reason == core.CardReworkCap:
		// The owner granted more rounds. Continuing with the same gate would only repeat the
		// verdict on the same commit, so an agent reworks.
		w.ReworkRounds = 0
		w.CIReruns = 0
		w.Next = core.StepRework
		w.StageID = ""
		w.Phase = core.PhaseReady
	case w.Next.OnDevice():
		w.Phase = core.PhaseReady
	default:
		// The card interrupted a step the scheduler does itself. It starts again with CI.
		w.Phase = core.PhaseWaitingCI
	}
	return Decision{Item: w, Reason: "owner answered, " + string(w.Next) + " continues",
		Msg: msg("audit.ownerAnswered", "step", stepMsg(w.Next))}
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
			if w.Handoff.NoMerge && (w.Ready || w.Handoff.KeepsDraft()) {
				// Somebody else merges. The loop notices the merge or the close.
				return Decision{Item: w, Reason: "CI green, waiting for the pull request to be merged or closed",
					Msg: msg("audit.waitingOutside")}, nil
			}
			if !w.Ready {
				// A draft pull request cannot merge. The ready event comes back before the merge.
				return Decision{
					Item: w,
					Actions: []Action{{Kind: ActionMarkReady, SHA: w.HeadSHA, Reason: "approved and CI green, pull request is still a draft",
						Msg: msg("action.markReadyDraft")}},
					Reason: "CI green, marking the pull request ready",
					Msg:    msg("audit.ciGreenMarkReady"),
				}, nil
			}
			w.Phase = core.PhaseRunning
			return Decision{
				Item: w,
				Actions: []Action{{Kind: ActionMerge, SHA: w.HeadSHA, Reason: "approve verdict and green CI on the head commit",
					Msg: msg("action.merge")}},
				Reason: "CI green, merging",
				Msg:    msg("audit.ciGreenMerging"),
			}, nil
		case core.StepPrecheck:
			w.Phase = core.PhaseRunning
			return Decision{
				Item:    w,
				Actions: []Action{{Kind: ActionRunPrechecks, SHA: w.HeadSHA, Msg: msg("action.runPrechecks")}},
				Reason:  "CI green, running pre-checks",
				Msg:     msg("audit.ciGreenPrechecks"),
			}, nil
		}
		return invalid(w, e)

	case core.GateRed:
		// A failure outside the change gets a rerun first. A failure in the change, or a
		// second failure, goes to an agent that fixes the code.
		if e.CIFailure == CIFailureInfrastructure && w.CIReruns < w.Limits.MaxCIReruns {
			w.CIReruns++
			return Decision{
				Item: w,
				Actions: []Action{{Kind: ActionRerunCI, SHA: w.HeadSHA, Reason: e.Reason,
					Msg: msg("action.rerunCI", "reason", reasonOf(e))}},
				Reason: fmt.Sprintf("CI failed outside the change, rerun %d of %d", w.CIReruns, w.Limits.MaxCIReruns),
				Msg:    msg("audit.ciRerun", "n", w.CIReruns, "max", w.Limits.MaxCIReruns),
			}, nil
		}
		return rework(w, why{"CI failed: " + e.Reason, msg("why.ciFailed", "reason", reasonOf(e))}), nil

	default:
		w.CIUnavailable++
		if w.CIUnavailable >= w.Limits.MaxAttempts {
			return card(w, core.CardUnavailable, fmt.Sprintf("CI result unavailable %d times: %s", w.CIUnavailable, e.Reason),
				msg("card.ciUnavailable", "n", w.CIUnavailable, "reason", reasonOf(e))), nil
		}
		return Decision{Item: w, Reason: "CI result unavailable, checking again", Msg: msg("audit.ciUnavailable")}, nil
	}
}

// newHead records a new head commit. Approval and readiness belonged to the old one,
// and the new one starts at the first gate with fresh counters.
func newHead(w core.WorkItem, sha string) core.WorkItem {
	w.HeadSHA = sha
	w.ApprovedSHA = ""
	w.Ready = false
	w.Attempts = 0
	w.CIReruns = 0
	w.CIUnavailable = 0
	w.StageID = ""
	// The own steps after implement run before CI and the pre-checks.
	if first := stagesAfter(w, core.StepImplement); len(first) > 0 {
		return enterStage(w, first[0])
	}
	w.Next = core.StepPrecheck
	w.Phase = core.PhaseWaitingCI
	return w
}

// headMoved handles a push by someone else. While a session step runs, the session owns
// the branch and reports its own head, so the event is an error then.
func headMoved(w core.WorkItem, e Event) (Decision, error) {
	if w.Phase == core.PhaseTriage || w.Phase == core.PhaseWaitingChildren || w.Planning() ||
		(w.Phase == core.PhaseRunning && w.Next.OnDevice()) {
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
	return Decision{Item: w, Reason: "head moved to " + e.SHA + ", waiting for CI", Msg: msg("audit.headMoved", "sha", e.SHA)}, nil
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
	return retry(w, core.CardAttempts, why{fmt.Sprintf("action %s failed: %s", e.Action, e.Reason),
		msg("why.actionFailed", "action", msg("action.name."+string(e.Action)), "reason", reasonOf(e))}), nil
}

// retry counts one failed try of the current step. A session step goes back to ready.
// A step without a session goes back to waiting_ci, so the next CI poll triggers it again.
// At the cap the owner is called with the given reason kind.
func retry(w core.WorkItem, kind core.CardReason, y why) Decision {
	w.Attempts++
	if w.Attempts >= w.Limits.MaxAttempts {
		return card(w, kind, fmt.Sprintf("step %s failed %d times: %s", w.Next, w.Attempts, y.en),
			msg("card.attempts", "step", stepMsg(w.Next), "n", w.Attempts, "why", y.m))
	}
	w.Phase = core.PhaseWaitingCI
	if w.Next.OnDevice() {
		w.Phase = core.PhaseReady
	}
	return Decision{Item: w, Reason: fmt.Sprintf("%s, attempt %d of %d follows", y.en, w.Attempts+1, w.Limits.MaxAttempts),
		Msg: msg("audit.retry", "why", y.m, "attempt", w.Attempts+1, "max", w.Limits.MaxAttempts)}
}

// rework sends the work item back to an agent, or to the owner when the cap is reached.
func rework(w core.WorkItem, y why) Decision {
	reason := y.en
	if w.ReworkRounds >= w.Limits.MaxReworkRounds {
		return card(w, core.CardReworkCap, fmt.Sprintf("rework cap of %d rounds reached, last reason: %s", w.Limits.MaxReworkRounds, reason),
			msg("card.reworkCap", "max", w.Limits.MaxReworkRounds, "why", y.m))
	}
	w.ReworkRounds++
	w.Next = core.StepRework
	w.StageID = ""
	w.Phase = core.PhaseReady
	w.Attempts = 0
	w.CIReruns = 0
	w.CIUnavailable = 0
	w.ApprovedSHA = ""
	w.Ready = false
	return Decision{Item: w, Reason: fmt.Sprintf("rework round %d of %d: %s", w.ReworkRounds, w.Limits.MaxReworkRounds, reason),
		Msg: msg("audit.rework", "round", w.ReworkRounds, "max", w.Limits.MaxReworkRounds, "why", y.m)}
}

// card stops the work item and calls the owner. The kind decides how the answer continues.
// m is the text of the card as a message, empty for raw text.
func card(w core.WorkItem, kind core.CardReason, reason string, m core.Msg) Decision {
	w.Phase = core.PhaseWaitingOwner
	w.CardReason = kind
	d := Decision{
		Item:    w,
		Actions: []Action{{Kind: ActionOpenCard, Reason: reason, Msg: m, Options: core.FixedOptions(kind)}},
		Reason:  "owner called: " + reason,
	}
	if !m.IsZero() {
		d.Msg = msg("audit.ownerCalled", "card", m)
	}
	return d
}

func invalid(w core.WorkItem, e Event) (Decision, error) {
	return Decision{Item: w}, fmt.Errorf("event %s does not fit work item %s in phase %s with step %s", e.Kind, w.ID, w.Phase, w.Next)
}
