package scheduler

import (
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/core"
)

// checkItem is a work item that planned and has the own steps arch (blocking) and notes (notes
// only) after its plan step. The steps of a development pipeline stand next to them.
func checkItem(phase core.Phase, next core.StepType, stage string) core.WorkItem {
	w := item(phase, next)
	w.HeadSHA = ""
	w.PlanRounds = 1
	w.StageID = stage
	w.Refining = next == core.StepSessionRead
	w.Own = []core.OwnStage{
		{ID: "arch", After: core.StepPlan, Blocking: true},
		{ID: "notes", After: core.StepPlan},
		{ID: "arch", After: core.StepReview},
	}
	return w
}

func TestAPlanThatEndsEntersTheFirstCheckInsteadOfTheGate(t *testing.T) {
	w := checkItem(core.PhaseRunning, core.StepPlan, "")
	w.PlanRounds = 0
	d := mustApply(t, w, Event{Kind: EventPlanned, Slices: 2, Reason: "two slices"})
	if d.Item.Next != core.StepSessionRead || d.Item.StageID != "arch" || d.Item.Phase != core.PhaseReady || d.Item.PlanRounds != 1 {
		t.Fatalf("item = %+v", d.Item)
	}
	if len(d.Actions) != 0 || d.Item.CardReason != "" {
		t.Fatalf("a card opened before the checks ran: %+v", d.Actions)
	}
}

func TestAPlanWithoutChecksOpensTheGateAsBefore(t *testing.T) {
	w := item(core.PhaseRunning, core.StepPlan)
	d := mustApply(t, w, Event{Kind: EventPlanned, Slices: 1, Reason: "one"})
	if d.Item.CardReason != core.CardPlanGate || d.Item.Phase != core.PhaseWaitingOwner || len(d.Actions) != 1 {
		t.Fatalf("decision = %+v", d)
	}
}

func TestChecksRunInOrderAndTheGateOpensAfterTheLast(t *testing.T) {
	w := checkItem(core.PhaseRunning, core.StepSessionRead, "arch")
	d := mustApply(t, w, Event{Kind: EventStageDone, StageID: "arch", Verdict: VerdictApprove, Slices: 3, PlanSummary: "the plan"})
	if d.Item.StageID != "notes" || d.Item.Next != core.StepSessionRead || d.Item.Phase != core.PhaseReady {
		t.Fatalf("after arch = %+v", d.Item)
	}
	w = d.Item
	w.Phase = core.PhaseRunning
	d = mustApply(t, w, Event{Kind: EventStageDone, StageID: "notes", Slices: 3, PlanSummary: "the plan"})
	if d.Item.Phase != core.PhaseWaitingOwner || d.Item.CardReason != core.CardPlanGate || d.Item.Next != core.StepPlan || d.Item.StageID != "" {
		t.Fatalf("after notes = %+v", d.Item)
	}
	if len(d.Actions) != 1 || !strings.Contains(d.Actions[0].Reason, "plan round 1 of 3, 3 slices: the plan") {
		t.Fatalf("actions = %+v", d.Actions)
	}
}

func TestBlockingFindingsSendThePlanBackWhileRoundsAreLeft(t *testing.T) {
	w := checkItem(core.PhaseRunning, core.StepSessionRead, "arch")
	d := mustApply(t, w, Event{Kind: EventStageDone, StageID: "arch", Verdict: VerdictRework, Reason: "slice a is too large", Slices: 2})
	if d.Item.Next != core.StepPlan || d.Item.Phase != core.PhaseReady || d.Item.StageID != "" || d.Item.PlanRounds != 1 {
		t.Fatalf("item = %+v", d.Item)
	}
	if len(d.Actions) != 0 {
		t.Fatalf("the owner was called: %+v", d.Actions)
	}
	if !strings.Contains(d.Reason, "round 2") || !strings.Contains(d.Reason, "slice a is too large") {
		t.Fatalf("reason = %q", d.Reason)
	}
}

func TestBlockingFindingsAtTheRoundLimitOpenTheGateAnyway(t *testing.T) {
	w := checkItem(core.PhaseRunning, core.StepSessionRead, "arch")
	w.PlanRounds = w.Limits.MaxPlanRounds
	d := mustApply(t, w, Event{Kind: EventStageDone, StageID: "arch", Verdict: VerdictRework, Reason: "still too large", Slices: 2, PlanSummary: "s"})
	// The next check still runs, then the gate opens.
	if d.Item.StageID != "notes" || d.Item.Phase != core.PhaseReady {
		t.Fatalf("item = %+v", d.Item)
	}
	w = d.Item
	w.Phase = core.PhaseRunning
	d = mustApply(t, w, Event{Kind: EventStageDone, StageID: "notes", Slices: 2, PlanSummary: "s"})
	if d.Item.CardReason != core.CardPlanGate || d.Item.PlanRounds != w.Limits.MaxPlanRounds {
		t.Fatalf("item = %+v", d.Item)
	}
}

func TestANoteStepNeverSendsThePlanBack(t *testing.T) {
	w := checkItem(core.PhaseRunning, core.StepSessionRead, "notes")
	d := mustApply(t, w, Event{Kind: EventStageDone, StageID: "notes", Verdict: VerdictRework, Reason: "ignored", Slices: 1, PlanSummary: "s"})
	if d.Item.CardReason != core.CardPlanGate {
		t.Fatalf("item = %+v", d.Item)
	}
}

func TestABlockingCheckWithoutAVerdictIsRefused(t *testing.T) {
	w := checkItem(core.PhaseRunning, core.StepSessionRead, "arch")
	mustReject(t, w, Event{Kind: EventStageDone, StageID: "arch", Slices: 1})
}

func TestACheckForAnotherStepIsRefused(t *testing.T) {
	w := checkItem(core.PhaseRunning, core.StepSessionRead, "arch")
	mustReject(t, w, Event{Kind: EventStageDone, StageID: "notes", Verdict: VerdictApprove, Slices: 1})
}

func TestAFailedCheckNeverHoldsTheGateClosed(t *testing.T) {
	for _, kind := range []EventKind{EventStepFailed, EventLeaseExpired, EventOverBudget, EventAsked} {
		t.Run(string(kind), func(t *testing.T) {
			// The first check fails: the second one follows, with no retry and no card.
			w := checkItem(core.PhaseRunning, core.StepSessionRead, "arch")
			d := mustApply(t, w, Event{Kind: kind, Reason: "boom", Slices: 2, PlanSummary: "s"})
			if d.Item.StageID != "notes" || d.Item.Phase != core.PhaseReady || d.Item.Attempts != 0 || len(d.Actions) != 0 {
				t.Fatalf("after the first = %+v, %+v", d.Item, d.Actions)
			}
			// The last check fails: the gate opens.
			w = checkItem(core.PhaseRunning, core.StepSessionRead, "notes")
			d = mustApply(t, w, Event{Kind: kind, Reason: "boom", Slices: 2, PlanSummary: "s"})
			if d.Item.CardReason != core.CardPlanGate || d.Item.Next != core.StepPlan {
				t.Fatalf("after the last = %+v", d.Item)
			}
		})
	}
}

// A step that could not start, for example without a token, counts as failed. Other events need a run.
func TestACheckThatCouldNotStartCountsAsFailed(t *testing.T) {
	w := checkItem(core.PhaseReady, core.StepSessionRead, "arch")
	d := mustApply(t, w, Event{Kind: EventStepFailed, Reason: "no token", Slices: 1, PlanSummary: "s"})
	if d.Item.StageID != "notes" || d.Item.Phase != core.PhaseReady {
		t.Fatalf("item = %+v", d.Item)
	}
	mustReject(t, w, Event{Kind: EventLeaseExpired, Reason: "x"})
}

func TestAStartedCheckDoesNotStartTheWorkItem(t *testing.T) {
	w := checkItem(core.PhaseReady, core.StepSessionRead, "arch")
	d := mustApply(t, w, Event{Kind: EventStepStarted, Time: t0})
	if d.Item.Phase != core.PhaseRunning || d.Item.StartedAt != nil {
		t.Fatalf("item = %+v", d.Item)
	}
}

func TestAnotherWorkItemNeverBlocksACheckOfAPlan(t *testing.T) {
	holder := started(ready("holder", core.PriorityNormal, 10, "internal"), 5)
	holder.Phase = core.PhaseRunning
	check := checkItem(core.PhaseReady, core.StepSessionRead, "arch")
	check.ID, check.CreatedAt = "check", t0
	got := ids(Assign([]core.WorkItem{holder, check}, []core.Device{device("mac", 4, 0, "r1")}, Pauses{}))
	if !equal(got, []string{"check"}) {
		t.Fatalf("assigned %v", got)
	}
	// And a check holds no paths itself, even when it has a start time.
	running := started(check, 3)
	running.Phase = core.PhaseRunning
	other := ready("other", core.PriorityNormal, 1, "internal")
	got = ids(Assign([]core.WorkItem{running, other}, []core.Device{device("mac", 4, 0, "r1")}, Pauses{}))
	if !equal(got, []string{"other"}) {
		t.Fatalf("assigned %v", got)
	}
}

func TestACheckThatWritesIsAProblemOfThePipeline(t *testing.T) {
	w := checkItem(core.PhaseReady, core.StepSessionRead, "arch")
	w.Own[0].Write = true
	if StageProblem(w) == "" {
		t.Fatal("a writing check of a plan passed")
	}
	if StageProblem(checkItem(core.PhaseReady, core.StepSessionRead, "arch")) != "" {
		t.Fatal("a reading check of a plan was refused")
	}
}

// A single slice item whose refinement pipeline and development pipeline both name a step arch
// runs through the whole flow. Each phase finds its own step, and the second one never reopens the gate.
func TestASingleSliceItemWithTheSameStepIDInBothPipelinesRunsThroughTheWholeFlow(t *testing.T) {
	w := checkItem(core.PhaseRunning, core.StepPlan, "")
	w.PlanRounds = 0
	w.StageID = ""
	w.Refining = false

	// Refinement phase: arch and notes check the plan, then the gate opens.
	d := mustApply(t, w, Event{Kind: EventPlanned, Slices: 1, Reason: "one"})
	w = d.Item
	if st, ok := w.PlanStage(); !ok || st.After != core.StepPlan || !w.Refining {
		t.Fatalf("after the plan = %+v", w)
	}
	w.Phase = core.PhaseRunning
	w = mustApply(t, w, Event{Kind: EventStageDone, StageID: "arch", Verdict: VerdictApprove, Slices: 1}).Item
	w.Phase = core.PhaseRunning
	d = mustApply(t, w, Event{Kind: EventStageDone, StageID: "notes", Slices: 1, PlanSummary: "one"})
	w = d.Item
	if w.CardReason != core.CardPlanGate || w.Refining {
		t.Fatalf("gate = %+v", w)
	}
	if _, ok := w.PlanStage(); ok {
		t.Fatal("a check of the plan is next at the gate")
	}

	// Approval, then implement and the checks.
	w = mustApply(t, w, Event{Kind: EventPlanApproved, Slices: 1, Reason: "ok"}).Item
	if w.Next != core.StepImplement || w.Refining {
		t.Fatalf("after the approval = %+v", w)
	}
	w = mustApply(t, w, Event{Kind: EventStepStarted, Time: t0}).Item
	w = mustApply(t, w, Event{Kind: EventStepSucceeded, SHA: "c2"}).Item
	w = mustApply(t, w, Event{Kind: EventCI, Gate: core.GateGreen, SHA: "c2"}).Item
	w = mustApply(t, w, Event{Kind: EventPrecheck, Gate: core.GateGreen, SHA: "c2"}).Item
	w = mustApply(t, w, Event{Kind: EventStepStarted, Time: t0}).Item
	w = mustApply(t, w, Event{Kind: EventReview, Verdict: VerdictApprove, SHA: "c2"}).Item

	// The development step arch follows the review. It is not taken for the check of the plan.
	if w.Next != core.StepSessionRead || w.StageID != "arch" || w.Phase != core.PhaseReady {
		t.Fatalf("after the review = %+v", w)
	}
	if _, ok := w.PlanStage(); ok || w.Planning() {
		t.Fatal("a development step is taken for a check of the plan")
	}
	if st, ok := stageByID(w, "arch"); !ok || st.After != core.StepReview {
		t.Fatalf("development stage = %+v, %v", st, ok)
	}
	w = mustApply(t, w, Event{Kind: EventStepStarted, Time: t0}).Item
	if !holds(started(w, 1)) {
		t.Fatal("the development step does not hold its paths")
	}
	d = mustApply(t, w, Event{Kind: EventStageDone, StageID: "arch", Verdict: VerdictApprove, SHA: "c2"})
	if d.Item.Next != core.StepMerge || d.Item.ApprovedSHA != "c2" || d.Item.CardReason == core.CardPlanGate {
		t.Fatalf("after arch = %+v", d.Item)
	}
}

// Once the plan is approved, no event of an own step can open the plan gate again.
func TestAnApprovedPlanNeverGetsItsGateReopenedByAnOwnStepEvent(t *testing.T) {
	approved := checkItem(core.PhaseRunning, core.StepSessionRead, "arch")
	approved.Refining = false
	approved.HeadSHA = head
	for _, kind := range []EventKind{EventStepFailed, EventLeaseExpired, EventOverBudget, EventAsked, EventStageDone} {
		for _, phase := range []core.Phase{core.PhaseRunning, core.PhaseReady} {
			w := approved
			w.Phase = phase
			d, err := Apply(w, Event{Kind: kind, StageID: "arch", Verdict: VerdictApprove, SHA: head, Slices: 3, PlanSummary: "s", Reason: "x"})
			if err == nil && (d.Item.CardReason == core.CardPlanGate || d.Item.Refining) {
				t.Errorf("%s in %s reopened the gate: %+v", kind, phase, d.Item)
			}
			for _, a := range d.Actions {
				if strings.Contains(a.Reason, "plan round") {
					t.Errorf("%s in %s opened a plan card: %+v", kind, phase, a)
				}
			}
		}
	}
}
