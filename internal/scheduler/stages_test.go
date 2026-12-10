package scheduler

import (
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/core"
)

// stageItem is a work item whose pipeline has the own steps fix (writes, before the checks),
// lint (reads, after the pre-checks, blocking) and notes (reads, after the review, notes only).
func stageItem(phase core.Phase, next core.StepType) core.WorkItem {
	w := item(phase, next)
	w.Own = []core.OwnStage{
		{ID: "fix", After: core.StepImplement, Write: true},
		{ID: "lint", After: core.StepPrecheck, Blocking: true},
		{ID: "notes", After: core.StepReview},
	}
	return w
}

func TestAPushedChangeEntersTheFirstOwnStepBeforeCI(t *testing.T) {
	w := stageItem(core.PhaseRunning, core.StepImplement)
	d := mustApply(t, w, Event{Kind: EventStepSucceeded, SHA: "c2"})
	if d.Item.Next != core.StepSessionWrite || d.Item.StageID != "fix" || d.Item.Phase != core.PhaseReady || d.Item.HeadSHA != "c2" {
		t.Fatalf("item = %+v", d.Item)
	}
}

func TestAWritingStageThatPushesMovesTheHeadAndWaitsForCI(t *testing.T) {
	w := stageItem(core.PhaseRunning, core.StepSessionWrite)
	w.StageID = "fix"
	d := mustApply(t, w, Event{Kind: EventStageDone, StageID: "fix", SHA: "c9"})
	if d.Item.Next != core.StepPrecheck || d.Item.Phase != core.PhaseWaitingCI || d.Item.HeadSHA != "c9" || d.Item.StageID != "" {
		t.Fatalf("item = %+v", d.Item)
	}
}

func TestAWritingStageThatChangesNothingKeepsTheHead(t *testing.T) {
	w := stageItem(core.PhaseRunning, core.StepSessionWrite)
	w.StageID = "fix"
	d := mustApply(t, w, Event{Kind: EventStageDone, StageID: "fix", SHA: head})
	if d.Item.Next != core.StepPrecheck || d.Item.HeadSHA != head {
		t.Fatalf("item = %+v", d.Item)
	}
}

func TestStagesRunInOrderThroughTheWholePipeline(t *testing.T) {
	w := stageItem(core.PhaseRunning, core.StepPrecheck)
	// Pre-checks green: the stage after the pre-checks comes before the review.
	d := mustApply(t, w, Event{Kind: EventPrecheck, Gate: core.GateGreen, SHA: head})
	if d.Item.Next != core.StepSessionRead || d.Item.StageID != "lint" || d.Item.Phase != core.PhaseReady {
		t.Fatalf("after the pre-checks = %+v", d.Item)
	}
	// The stage approves: the review follows.
	w = d.Item
	w.Phase = core.PhaseRunning
	d = mustApply(t, w, Event{Kind: EventStageDone, StageID: "lint", SHA: head, Verdict: VerdictApprove})
	if d.Item.Next != core.StepReview || d.Item.Phase != core.PhaseReady || d.Item.StageID != "" {
		t.Fatalf("after lint = %+v", d.Item)
	}
	// The review approves: the stage after the review holds the approval back.
	w = d.Item
	w.Phase = core.PhaseRunning
	d = mustApply(t, w, Event{Kind: EventReview, Verdict: VerdictApprove, SHA: head})
	if d.Item.StageID != "notes" || d.Item.Phase != core.PhaseReady || hasAction(d, ActionMarkReady) {
		t.Fatalf("after the review = %+v %+v", d.Item, d.Actions)
	}
	// A notes stage blocks nothing, whatever it reports. The approval goes on.
	w = d.Item
	w.Phase = core.PhaseRunning
	d = mustApply(t, w, Event{Kind: EventStageDone, StageID: "notes", SHA: head, Verdict: VerdictRework, Reason: "a note"})
	if d.Item.Next != core.StepMerge || d.Item.Phase != core.PhaseWaitingCI || d.Item.ApprovedSHA != head || !hasAction(d, ActionMarkReady) {
		t.Fatalf("after notes = %+v %+v", d.Item, d.Actions)
	}
}

func TestBlockingFindingsGoToReworkAndCountTowardTheSameLimit(t *testing.T) {
	w := stageItem(core.PhaseRunning, core.StepSessionRead)
	w.StageID = "lint"
	w.ReworkRounds = 2
	d := mustApply(t, w, Event{Kind: EventStageDone, StageID: "lint", SHA: head, Verdict: VerdictRework, Reason: "a finding"})
	if d.Item.Next != core.StepRework || d.Item.ReworkRounds != 3 || d.Item.StageID != "" || d.Item.ApprovedSHA != "" {
		t.Fatalf("item = %+v", d.Item)
	}
	// At the limit the owner is called, as for a review.
	w.ReworkRounds = w.Limits.MaxReworkRounds
	d = mustApply(t, w, Event{Kind: EventStageDone, StageID: "lint", SHA: head, Verdict: VerdictRework, Reason: "a finding"})
	if d.Item.CardReason != core.CardReworkCap {
		t.Fatalf("item = %+v", d.Item)
	}
}

func TestABlockingStageNeedsAVerdict(t *testing.T) {
	w := stageItem(core.PhaseRunning, core.StepSessionRead)
	w.StageID = "lint"
	mustReject(t, w, Event{Kind: EventStageDone, StageID: "lint", SHA: head})
}

func TestAStageResultIsBoundToTheStageAndTheHead(t *testing.T) {
	w := stageItem(core.PhaseRunning, core.StepSessionRead)
	w.StageID = "lint"
	mustReject(t, w, Event{Kind: EventStageDone, StageID: "notes", SHA: head, Verdict: VerdictApprove})
	mustReject(t, w, Event{Kind: EventStageDone, StageID: "lint", SHA: "other", Verdict: VerdictApprove})
	// A stage result for an item that is not at a stage.
	mustReject(t, item(core.PhaseRunning, core.StepReview), Event{Kind: EventStageDone, StageID: "lint", SHA: head, Verdict: VerdictApprove})
}

func TestAReworkRoundRunsTheStagesAgain(t *testing.T) {
	w := stageItem(core.PhaseRunning, core.StepRework)
	d := mustApply(t, w, Event{Kind: EventStepSucceeded, SHA: "c3"})
	if d.Item.StageID != "fix" || d.Item.Next != core.StepSessionWrite {
		t.Fatalf("item = %+v", d.Item)
	}
}

func TestAFailedStageRetriesAndThenCallsTheOwner(t *testing.T) {
	w := stageItem(core.PhaseRunning, core.StepSessionRead)
	w.StageID = "lint"
	d := mustApply(t, w, Event{Kind: EventStepFailed, Reason: "boom"})
	if d.Item.Phase != core.PhaseReady || d.Item.Next != core.StepSessionRead || d.Item.StageID != "lint" || d.Item.Attempts != 1 {
		t.Fatalf("item = %+v", d.Item)
	}
}

// A hand-written snapshot that lets an own step write after the pre-checks or after the review
// never runs: every event stops the item with a card, whatever phase and step it is at.
func TestAWritingStageAfterTheChecksNeverRuns(t *testing.T) {
	for _, after := range []core.StepType{core.StepPrecheck, core.StepReview} {
		w := item(core.PhaseReady, core.StepSessionWrite)
		w.StageID = "bad"
		w.Own = []core.OwnStage{{ID: "bad", After: after, Write: true}}
		d := mustApply(t, w, Event{Kind: EventStepStarted, Time: time.Now()})
		if d.Item.Phase != core.PhaseWaitingOwner || d.Item.CardReason != core.CardUnavailable || len(d.Actions) != 1 || d.Actions[0].Kind != ActionOpenCard {
			t.Fatalf("after %s: item = %+v", after, d.Item)
		}
		if o := d.Actions[0].Options; len(o) != 1 || o[0].Key != core.OptionCancel {
			t.Fatalf("options = %+v", o)
		}
		// The events that would move the item on stop it too.
		for _, e := range []Event{
			{Kind: EventPrecheck, Gate: core.GateGreen, SHA: head},
			{Kind: EventReview, Verdict: VerdictApprove, SHA: head},
			{Kind: EventStageDone, StageID: "bad", SHA: "c9"},
		} {
			run := item(core.PhaseRunning, core.StepPrecheck)
			run.Own = w.Own
			if got := mustApply(t, run, e); got.Item.Phase != core.PhaseWaitingOwner || got.Item.HeadSHA != head {
				t.Fatalf("%s after %s: item = %+v", e.Kind, after, got.Item)
			}
		}
	}
	// A stage at a place that does not exist, and a pipeline that failed its check, stop the item as well.
	w := item(core.PhaseRunning, core.StepImplement)
	w.Own = []core.OwnStage{{ID: "odd", After: core.StepMerge}}
	if d := mustApply(t, w, Event{Kind: EventStepSucceeded, SHA: "c2"}); d.Item.Phase != core.PhaseWaitingOwner {
		t.Fatalf("item = %+v", d.Item)
	}
	w = item(core.PhaseRunning, core.StepImplement)
	w.PipelineProblem = "broken"
	if d := mustApply(t, w, Event{Kind: EventStepSucceeded, SHA: "c2"}); d.Item.Phase != core.PhaseWaitingOwner || d.Item.HeadSHA != head {
		t.Fatalf("item = %+v", d.Item)
	}
	// The owner can still cancel.
	if d := mustApply(t, w, Event{Kind: EventCancelled}); d.Item.Phase != core.PhaseCancelled {
		t.Fatalf("item = %+v", d.Item)
	}
}

// A head that moves after the approval is never merged: the item goes back to the pre-checks
// on the new head, and a merge of any other commit than the approved head is refused.
func TestAMovedHeadAfterTheApprovalNeverMerges(t *testing.T) {
	w := stageItem(core.PhaseWaitingCI, core.StepMerge)
	w.ApprovedSHA = head
	w.Ready = true
	d := mustApply(t, w, Event{Kind: EventHeadMoved, SHA: "c7"})
	if d.Item.ApprovedSHA != "" || d.Item.Ready || d.Item.HeadSHA != "c7" || d.Item.Next != core.StepSessionWrite {
		t.Fatalf("item = %+v", d.Item)
	}
	// No own steps: the pre-checks follow, and CI green on the new head runs them, not the merge.
	plain := item(core.PhaseWaitingCI, core.StepMerge)
	plain.ApprovedSHA = head
	plain.Ready = true
	d = mustApply(t, plain, Event{Kind: EventHeadMoved, SHA: "c7"})
	if d.Item.Next != core.StepPrecheck || d.Item.ApprovedSHA != "" {
		t.Fatalf("item = %+v", d.Item)
	}
	d = mustApply(t, d.Item, Event{Kind: EventCI, Gate: core.GateGreen, SHA: "c7"})
	if hasAction(d, ActionMerge) || !hasAction(d, ActionRunPrechecks) {
		t.Fatalf("actions = %+v", d.Actions)
	}
	// A merge event for a commit that was not approved is refused.
	run := item(core.PhaseRunning, core.StepMerge)
	run.ApprovedSHA = head
	mustReject(t, run, Event{Kind: EventMerged, SHA: "c7"})
	// A green CI result on a head that is not the approved one does not start a merge.
	other := item(core.PhaseWaitingCI, core.StepMerge)
	other.HeadSHA, other.ApprovedSHA = "c7", head
	if d, err := Apply(other, Event{Kind: EventCI, Gate: core.GateGreen, SHA: "c7"}); err == nil && hasAction(d, ActionMerge) {
		t.Fatal("a merge starts on an unapproved head")
	}
}

func TestAnItemWithoutStagesKeepsTodaysFlow(t *testing.T) {
	d := mustApply(t, item(core.PhaseRunning, core.StepImplement), Event{Kind: EventStepSucceeded, SHA: "c2"})
	if d.Item.Next != core.StepPrecheck || d.Item.Phase != core.PhaseWaitingCI {
		t.Fatalf("item = %+v", d.Item)
	}
	d = mustApply(t, item(core.PhaseRunning, core.StepReview), Event{Kind: EventReview, Verdict: VerdictApprove, SHA: head})
	if d.Item.Next != core.StepMerge || d.Item.Phase != core.PhaseWaitingCI || !hasAction(d, ActionMarkReady) {
		t.Fatalf("item = %+v", d.Item)
	}
}

func TestTheApprovalAfterOwnStepsStillFollowsTheRepositoryPolicy(t *testing.T) {
	w := stageItem(core.PhaseRunning, core.StepSessionRead)
	w.StageID = "notes"
	w.ApprovedSHA = head
	w.Handoff = core.Handoff{Mode: core.PullRequestNone}
	d := mustApply(t, w, Event{Kind: EventStageDone, StageID: "notes", SHA: head, Verdict: VerdictApprove})
	if d.Item.CardReason != core.CardBranchReady || d.Item.Phase != core.PhaseWaitingOwner {
		t.Fatalf("item = %+v", d.Item)
	}
}
