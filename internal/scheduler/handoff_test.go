package scheduler

import (
	"testing"

	"github.com/ostendorf-cloud/argus/internal/core"
)

func atReview(h core.Handoff) core.WorkItem {
	w := item(core.PhaseRunning, core.StepReview)
	w.Handoff = h
	return w
}

func TestTheDefaultHandoffMarksReadyAndMergesAsBefore(t *testing.T) {
	d := mustApply(t, atReview(core.Handoff{}), Event{Kind: EventReview, Verdict: VerdictApprove, SHA: head})
	if d.Item.Phase != core.PhaseWaitingCI || d.Item.Next != core.StepMerge || !hasAction(d, ActionMarkReady) {
		t.Fatalf("decision = %+v", d)
	}
}

func TestADraftIsNeverMarkedReadyAndNeverMerged(t *testing.T) {
	h := core.Handoff{Mode: core.PullRequestDraft, NoMerge: true}
	d := mustApply(t, atReview(h), Event{Kind: EventReview, Verdict: VerdictApprove, SHA: head})
	if hasAction(d, ActionMarkReady) || d.Item.Phase != core.PhaseWaitingCI || d.Item.ApprovedSHA != head {
		t.Fatalf("decision = %+v", d)
	}
	// Green CI on the approved head changes nothing: no ready, no merge.
	d.Item.Handoff = h
	again := mustApply(t, d.Item, Event{Kind: EventCI, Gate: core.GateGreen, SHA: head})
	if hasAction(again, ActionMarkReady) || hasAction(again, ActionMerge) || again.Item.Phase != core.PhaseWaitingCI {
		t.Fatalf("after green CI = %+v", again)
	}
}

func TestAReadyPullRequestWithoutMergeIsMarkedReadyOnceAndNeverMerged(t *testing.T) {
	h := core.Handoff{Mode: core.PullRequestReady, NoMerge: true}
	d := mustApply(t, atReview(h), Event{Kind: EventReview, Verdict: VerdictApprove, SHA: head})
	if !hasAction(d, ActionMarkReady) {
		t.Fatalf("decision = %+v", d)
	}
	d.Item.Handoff = h
	ready := mustApply(t, d.Item, Event{Kind: EventMarkedReady, SHA: head})
	ready.Item.Handoff = h
	green := mustApply(t, ready.Item, Event{Kind: EventCI, Gate: core.GateGreen, SHA: head})
	if hasAction(green, ActionMerge) || green.Item.Phase != core.PhaseWaitingCI {
		t.Fatalf("after green CI = %+v", green)
	}
}

func TestAMergeBySomebodyElseAfterTheApprovalIsDone(t *testing.T) {
	h := core.Handoff{Mode: core.PullRequestDraft, NoMerge: true}
	d := mustApply(t, atReview(h), Event{Kind: EventReview, Verdict: VerdictApprove, SHA: head})
	d.Item.Handoff = h
	mustReject(t, d.Item, Event{Kind: EventMergedOutside, SHA: "c2"})
	mustReject(t, d.Item, Event{Kind: EventMergedOutside})
	done := mustApply(t, d.Item, Event{Kind: EventMergedOutside, SHA: head})
	if done.Item.Phase != core.PhaseDone {
		t.Fatalf("phase = %s", done.Item.Phase)
	}
	// Before the approval, or when Argus merges, the event does not fit.
	early := item(core.PhaseWaitingCI, core.StepPrecheck)
	early.Handoff = h
	mustReject(t, early, Event{Kind: EventMergedOutside, SHA: head})
	merging := d.Item
	merging.Handoff = core.Handoff{}
	mustReject(t, merging, Event{Kind: EventMergedOutside, SHA: head})
}

func TestWithoutAPullRequestAnApprovalCallsTheOwnerWithTheBranch(t *testing.T) {
	h := core.Handoff{Mode: core.PullRequestNone, NoMerge: true}
	d := mustApply(t, atReview(h), Event{Kind: EventReview, Verdict: VerdictApprove, SHA: head})
	if d.Item.Phase != core.PhaseWaitingOwner || d.Item.CardReason != core.CardBranchReady || d.Item.ApprovedSHA != head {
		t.Fatalf("item = %+v", d.Item)
	}
	if hasAction(d, ActionMarkReady) || hasAction(d, ActionMerge) {
		t.Fatalf("actions = %+v", d.Actions)
	}
	opts := cardAction(t, d).Options
	if len(opts) != 2 || opts[0].Key != core.OptionDone || opts[1].Key != core.OptionCancel {
		t.Fatalf("options = %+v", opts)
	}
	// The owner marks the work done.
	done := mustApply(t, d.Item, Event{Kind: EventOwnerAnswered, Reason: opts[0].Label})
	if done.Item.Phase != core.PhaseDone {
		t.Fatalf("after the answer: %+v", done.Item)
	}
	// The branch that landed upstream ends the work as well.
	landed := mustApply(t, d.Item, Event{Kind: EventLanded, SHA: head})
	if landed.Item.Phase != core.PhaseDone || landed.Item.CardReason != "" {
		t.Fatalf("after landing: %+v", landed.Item)
	}
}

func TestABranchThatMovedAfterTheApprovalIsNeitherDoneNorLanded(t *testing.T) {
	h := core.Handoff{Mode: core.PullRequestNone, NoMerge: true}
	d := mustApply(t, atReview(h), Event{Kind: EventReview, Verdict: VerdictApprove, SHA: head})
	moved := mustApply(t, d.Item, Event{Kind: EventHeadMoved, SHA: "c2"})
	if moved.Item.ApprovedSHA != "" {
		t.Fatalf("approval stays: %+v", moved.Item)
	}
	mustReject(t, moved.Item, Event{Kind: EventLanded, SHA: "c2"})
	// An answer to the old card continues with the checks, it does not finish the work.
	answered := mustApply(t, moved.Item, Event{Kind: EventOwnerAnswered, Reason: "The work is done"})
	if answered.Item.Phase != core.PhaseWaitingCI || answered.Item.Next != core.StepPrecheck {
		t.Fatalf("after the answer: %+v", answered.Item)
	}
}

func TestLandedFitsOnlyTheCardOfABranch(t *testing.T) {
	mustReject(t, item(core.PhaseWaitingOwner, core.StepImplement), Event{Kind: EventLanded})
	w := item(core.PhaseRunning, core.StepReview)
	mustReject(t, w, Event{Kind: EventLanded})
}
