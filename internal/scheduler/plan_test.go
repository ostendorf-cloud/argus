package scheduler

import (
	"strings"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/core"
)

func planItem(phase core.Phase) core.WorkItem {
	w := item(phase, core.StepPlan)
	w.HeadSHA = ""
	return w
}

func atGate(rounds int) core.WorkItem {
	w := planItem(core.PhaseWaitingOwner)
	w.CardReason = core.CardPlanGate
	w.PlanRounds = rounds
	return w
}

func TestPlanRoundEndsAtTheGate(t *testing.T) {
	w := planItem(core.PhaseReady)
	d := mustApply(t, w, Event{Kind: EventStepStarted, Time: t0})
	if d.Item.Phase != core.PhaseRunning || d.Item.Next != core.StepPlan {
		t.Fatalf("after start: %s/%s", d.Item.Phase, d.Item.Next)
	}
	d = mustApply(t, d.Item, Event{Kind: EventPlanned, Slices: 3, Reason: "three slices"})
	if d.Item.Phase != core.PhaseWaitingOwner || d.Item.CardReason != core.CardPlanGate || d.Item.PlanRounds != 1 {
		t.Fatalf("after planned: %+v", d.Item)
	}
	if !hasAction(d, ActionOpenCard) {
		t.Fatalf("the gate needs a card, got %+v", d.Actions)
	}
}

func TestPlanApprovedWithOneSliceImplements(t *testing.T) {
	d := mustApply(t, atGate(1), Event{Kind: EventPlanApproved, Slices: 1})
	if d.Item.Phase != core.PhaseReady || d.Item.Next != core.StepImplement || d.Item.CardReason != "" {
		t.Fatalf("got %s/%s card=%q", d.Item.Phase, d.Item.Next, d.Item.CardReason)
	}
}

func TestPlanApprovedWithSeveralSlicesWaitsForChildren(t *testing.T) {
	d := mustApply(t, atGate(1), Event{Kind: EventPlanApproved, Slices: 3})
	if d.Item.Phase != core.PhaseWaitingChildren || d.Item.CardReason != "" {
		t.Fatalf("got %s card=%q", d.Item.Phase, d.Item.CardReason)
	}
	d = mustApply(t, d.Item, Event{Kind: EventChildrenDone, Reason: "3 of 3 slices merged"})
	if d.Item.Phase != core.PhaseDone {
		t.Fatalf("got %s", d.Item.Phase)
	}
}

func TestPlanApprovedNeedsASlice(t *testing.T) {
	mustReject(t, atGate(1), Event{Kind: EventPlanApproved})
}

func TestPlanRejectedStartsTheNextRound(t *testing.T) {
	d := mustApply(t, atGate(1), Event{Kind: EventPlanRejected, Reason: "split it"})
	if d.Item.Phase != core.PhaseReady || d.Item.Next != core.StepPlan || d.Item.CardReason != "" || d.Item.PlanRounds != 1 {
		t.Fatalf("got %+v", d.Item)
	}
}

func TestPlanRejectedAtTheLimitFails(t *testing.T) {
	w := atGate(core.DefaultLimits().MaxPlanRounds)
	_, err := Apply(w, Event{Kind: EventPlanRejected, Reason: "again"})
	if err == nil || !strings.Contains(err.Error(), "round limit") {
		t.Fatalf("got %v", err)
	}
	// The owner can still approve at the limit.
	mustApply(t, w, Event{Kind: EventPlanApproved, Slices: 2})
}

func TestPlanGateEventsNeedTheGate(t *testing.T) {
	for _, phase := range []core.Phase{core.PhaseReady, core.PhaseRunning, core.PhaseWaitingCI, core.PhaseWaitingChildren, core.PhaseTriage} {
		for _, kind := range []EventKind{EventPlanApproved, EventPlanRejected} {
			mustReject(t, planItem(phase), Event{Kind: kind, Slices: 2})
		}
	}
	// A card of another reason is not the gate.
	w := planItem(core.PhaseWaitingOwner)
	w.CardReason = core.CardQuestion
	mustReject(t, w, Event{Kind: EventPlanApproved, Slices: 2})
	mustReject(t, w, Event{Kind: EventPlanRejected})
}

func TestPlannedNeedsARunningPlanStep(t *testing.T) {
	mustReject(t, item(core.PhaseRunning, core.StepImplement), Event{Kind: EventPlanned, Slices: 1})
	mustReject(t, planItem(core.PhaseReady), Event{Kind: EventPlanned, Slices: 1})
	mustReject(t, planItem(core.PhaseRunning), Event{Kind: EventPlanned})
	mustReject(t, planItem(core.PhaseWaitingOwner), Event{Kind: EventPlanned, Slices: 1})
}

func TestChildrenDoneNeedsWaitingChildren(t *testing.T) {
	for _, phase := range []core.Phase{core.PhaseReady, core.PhaseRunning, core.PhaseWaitingOwner, core.PhaseWaitingCI} {
		mustReject(t, planItem(phase), Event{Kind: EventChildrenDone})
	}
}

func TestOwnerAnswerCannotCloseAPlanGate(t *testing.T) {
	mustReject(t, atGate(1), Event{Kind: EventOwnerAnswered, Reason: "fine"})
}

func TestStepSucceededIsInvalidForPlan(t *testing.T) {
	mustReject(t, planItem(core.PhaseRunning), Event{Kind: EventStepSucceeded, SHA: "c2"})
}

func TestPlanStepFailuresComeBackToPlan(t *testing.T) {
	running := planItem(core.PhaseRunning)

	d := mustApply(t, running, Event{Kind: EventStepFailed, Reason: "bad report"})
	if d.Item.Phase != core.PhaseReady || d.Item.Next != core.StepPlan || d.Item.Attempts != 1 {
		t.Fatalf("failed: %s/%s attempts=%d", d.Item.Phase, d.Item.Next, d.Item.Attempts)
	}

	d = mustApply(t, running, Event{Kind: EventOverBudget, Reason: "tokens"})
	if d.Item.CardReason != core.CardBudget {
		t.Fatalf("budget: %+v", d.Item)
	}
	d = mustApply(t, d.Item, Event{Kind: EventOwnerAnswered, Reason: "go on"})
	if d.Item.Phase != core.PhaseReady || d.Item.Next != core.StepPlan {
		t.Fatalf("after budget answer: %s/%s", d.Item.Phase, d.Item.Next)
	}

	d = mustApply(t, running, Event{Kind: EventAsked, Reason: "which db?"})
	if d.Item.CardReason != core.CardQuestion {
		t.Fatalf("asked: %+v", d.Item)
	}
	d = mustApply(t, d.Item, Event{Kind: EventOwnerAnswered, Reason: "postgres"})
	if d.Item.Phase != core.PhaseReady || d.Item.Next != core.StepPlan {
		t.Fatalf("after answer: %s/%s", d.Item.Phase, d.Item.Next)
	}
}

func TestCancelUsesTheGivenReason(t *testing.T) {
	d := mustApply(t, atGate(1), Event{Kind: EventCancelled, Reason: "every slice was cancelled"})
	if d.Item.Phase != core.PhaseCancelled || d.Reason != "every slice was cancelled" {
		t.Fatalf("got %s %q", d.Item.Phase, d.Reason)
	}
	d = mustApply(t, atGate(1), Event{Kind: EventCancelled})
	if d.Reason != "cancelled by the owner" {
		t.Fatalf("got %q", d.Reason)
	}
	w := planItem(core.PhaseWaitingChildren)
	if d := mustApply(t, w, Event{Kind: EventCancelled}); d.Item.Phase != core.PhaseCancelled {
		t.Fatalf("got %s", d.Item.Phase)
	}
}

func TestHeadMovedIsInvalidWhilePlanning(t *testing.T) {
	mustReject(t, atGate(1), Event{Kind: EventHeadMoved, SHA: "c2"})
	mustReject(t, planItem(core.PhaseWaitingChildren), Event{Kind: EventHeadMoved, SHA: "c2"})
}

func TestAssignSkipsAnItemThatWaitsForADependency(t *testing.T) {
	devices := []core.Device{device("mac", 8, 0, "r1")}
	waiting := ready("second", core.PriorityNormal, 20, "api")
	waiting.WaitsFor = []string{"first"}
	free := ready("third", core.PriorityNormal, 10, "web")
	got := Assign([]core.WorkItem{waiting, free}, devices, Pauses{})
	if !equal(ids(got), []string{"third"}) {
		t.Fatalf("got %v", ids(got))
	}
	waiting.WaitsFor = nil
	got = Assign([]core.WorkItem{waiting, free}, devices, Pauses{})
	if !equal(ids(got), []string{"second", "third"}) {
		t.Fatalf("got %v", ids(got))
	}
}

func TestParentAndPlanStepsHoldNoPaths(t *testing.T) {
	devices := []core.Device{device("mac", 8, 0, "r1")}
	parent := started(ready("parent", core.PriorityNormal, 60), 50)
	parent.Phase = core.PhaseWaitingChildren
	parent.Next = core.StepPlan
	child := ready("child", core.PriorityNormal, 30, "api")
	child.ParentID = "parent"
	got := Assign([]core.WorkItem{parent, child}, devices, Pauses{})
	if !equal(ids(got), []string{"child"}) {
		t.Fatalf("a waiting parent blocked its child: %v", ids(got))
	}

	// A plan step that runs holds nothing either.
	planning := started(ready("planning", core.PriorityNormal, 60), 50)
	planning.Phase = core.PhaseRunning
	planning.Next = core.StepPlan
	got = Assign([]core.WorkItem{planning, child}, devices, Pauses{})
	if !equal(ids(got), []string{"child"}) {
		t.Fatalf("a running plan step blocked an item: %v", ids(got))
	}
}

func TestPlanStepStartsBesideAnOverlappingHolder(t *testing.T) {
	devices := []core.Device{device("mac", 8, 0, "r1")}
	holder := started(ready("holder", core.PriorityNormal, 60, "api"), 50)
	holder.Phase = core.PhaseRunning
	planning := ready("idea", core.PriorityNormal, 30)
	planning.Next = core.StepPlan
	got := Assign([]core.WorkItem{holder, planning}, devices, Pauses{})
	if !equal(ids(got), []string{"idea"}) || got[0].Step != core.StepPlan {
		t.Fatalf("got %+v", got)
	}
}

func TestTwoPlanStepsStartTogetherAndHoldNothingAfterwards(t *testing.T) {
	devices := []core.Device{device("mac", 8, 0, "r1")}
	a := ready("a", core.PriorityNormal, 30)
	a.Next = core.StepPlan
	b := ready("b", core.PriorityNormal, 20)
	b.Next = core.StepPlan
	impl := ready("impl", core.PriorityNormal, 10, "api")
	got := Assign([]core.WorkItem{a, b, impl}, devices, Pauses{})
	if !equal(ids(got), []string{"a", "b", "impl"}) {
		t.Fatalf("got %v", ids(got))
	}
}

func TestPlanStepGivesNoStartPosition(t *testing.T) {
	d := mustApply(t, planItem(core.PhaseReady), Event{Kind: EventStepStarted, Time: t0})
	if d.Item.StartedAt != nil {
		t.Fatalf("a plan step set StartedAt: %v", d.Item.StartedAt)
	}
	d = mustApply(t, d.Item, Event{Kind: EventPlanned, Slices: 1, Reason: "one"})
	d = mustApply(t, d.Item, Event{Kind: EventPlanApproved, Slices: 1})
	if d.Item.StartedAt != nil {
		t.Fatalf("approval set StartedAt: %v", d.Item.StartedAt)
	}
	// The first step that changes files starts the item.
	d = mustApply(t, d.Item, Event{Kind: EventStepStarted, Time: t0.Add(time.Hour)})
	if d.Item.StartedAt == nil || !d.Item.StartedAt.Equal(t0.Add(time.Hour)) {
		t.Fatalf("implement did not start the item: %v", d.Item.StartedAt)
	}
}

func TestApprovedSliceWaitsForAnItemThatStartedImplementingMeanwhile(t *testing.T) {
	devices := []core.Device{device("mac", 8, 0, "r1")}
	// A began implementing on paths P while B was still planning.
	a := started(ready("a", core.PriorityNormal, 10, "api"), 5)
	a.Phase = core.PhaseRunning
	// B is older and was approved with one slice on overlapping paths. It never started a file step.
	b := ready("b", core.PriorityNormal, 60, "api/handlers")
	got := Assign([]core.WorkItem{a, b}, devices, Pauses{})
	if len(got) != 0 {
		t.Fatalf("B started beside A: %v", ids(got))
	}
	// When A is done B goes on.
	a.Phase = core.PhaseDone
	if got := Assign([]core.WorkItem{b}, devices, Pauses{}); !equal(ids(got), []string{"b"}) {
		t.Fatalf("got %v", ids(got))
	}
}

// A slice with a decision record gets docs/decisions as a planned path. Two such slices never
// run together, so each takes the highest number plus one from a branch that has the other.
func TestTwoSlicesWithRecordsNeverRunTogether(t *testing.T) {
	devices := []core.Device{device("mac", 8, 0, "r1")}
	a := ready("a", core.PriorityNormal, 30, "internal/store", "docs/decisions")
	b := ready("b", core.PriorityNormal, 20, "web/src", "docs/decisions")
	c := ready("c", core.PriorityNormal, 10, "internal/server")
	if got := ids(Assign([]core.WorkItem{a, b, c}, devices, Pauses{})); !equal(got, []string{"a", "c"}) {
		t.Fatalf("got %v, want the second slice with a record to wait", got)
	}
	// Once the first one runs, the second waits for it.
	a = started(a, 1)
	a.Phase = core.PhaseRunning
	if got := ids(Assign([]core.WorkItem{a, b}, devices, Pauses{})); len(got) != 0 {
		t.Fatalf("B started beside A: %v", got)
	}
	a.Phase = core.PhaseDone
	if got := ids(Assign([]core.WorkItem{b}, devices, Pauses{})); !equal(got, []string{"b"}) {
		t.Fatalf("got %v", got)
	}
}
