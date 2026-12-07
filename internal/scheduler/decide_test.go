package scheduler

import (
	"testing"

	"github.com/ostendorf-cloud/argus/internal/core"
)

func item(phase core.Phase, next core.StepType) core.WorkItem {
	return core.WorkItem{ID: "w1", RepositoryID: "r1", Phase: phase, Next: next, Limits: core.DefaultLimits()}
}

func mustApply(t *testing.T, w core.WorkItem, e Event) Decision {
	t.Helper()
	d, err := Apply(w, e)
	if err != nil {
		t.Fatalf("Apply(%s in %s/%s): %v", e.Kind, w.Phase, w.Next, err)
	}
	return d
}

func hasAction(d Decision, kind ActionKind) bool {
	for _, a := range d.Actions {
		if a.Kind == kind {
			return true
		}
	}
	return false
}

func TestHappyPathEndsMerged(t *testing.T) {
	w := item(core.PhaseRunning, core.StepImplement)

	d := mustApply(t, w, Event{Kind: EventStepSucceeded})
	if d.Item.Phase != core.PhaseWaitingCI || d.Item.Next != core.StepPrecheck {
		t.Fatalf("after implement: %s/%s", d.Item.Phase, d.Item.Next)
	}

	d = mustApply(t, d.Item, Event{Kind: EventCI, Gate: core.GateGreen})
	if !hasAction(d, ActionRunPrechecks) {
		t.Fatalf("green CI must start the pre-checks, got %+v", d.Actions)
	}

	d = mustApply(t, d.Item, Event{Kind: EventPrecheck, Gate: core.GateGreen})
	if d.Item.Phase != core.PhaseReady || d.Item.Next != core.StepReview {
		t.Fatalf("after pre-checks: %s/%s", d.Item.Phase, d.Item.Next)
	}

	running := d.Item
	running.Phase = core.PhaseRunning
	d = mustApply(t, running, Event{Kind: EventReview, Verdict: VerdictApprove})
	if !hasAction(d, ActionMarkReady) || hasAction(d, ActionMerge) {
		t.Fatalf("approve must mark ready and must not merge yet, got %+v", d.Actions)
	}
	if d.Item.Phase != core.PhaseWaitingCI || d.Item.Next != core.StepMerge {
		t.Fatalf("after approve: %s/%s", d.Item.Phase, d.Item.Next)
	}

	d = mustApply(t, d.Item, Event{Kind: EventCI, Gate: core.GateGreen})
	if !hasAction(d, ActionMerge) {
		t.Fatalf("green CI after approve must merge, got %+v", d.Actions)
	}

	d = mustApply(t, d.Item, Event{Kind: EventMerged})
	if d.Item.Phase != core.PhaseDone {
		t.Fatalf("after merge: %s", d.Item.Phase)
	}
}

func TestRedCIFromCodeGoesToAnAgent(t *testing.T) {
	w := item(core.PhaseWaitingCI, core.StepPrecheck)
	d := mustApply(t, w, Event{Kind: EventCI, Gate: core.GateRed, CIFailure: CIFailureCode, Reason: "go test failed"})
	if d.Item.Phase != core.PhaseReady || d.Item.Next != core.StepRework || d.Item.ReworkRounds != 1 {
		t.Fatalf("got %s/%s rounds=%d", d.Item.Phase, d.Item.Next, d.Item.ReworkRounds)
	}
	if hasAction(d, ActionRerunCI) {
		t.Fatal("a code failure must not be rerun")
	}
}

func TestRedCIFromInfrastructureIsRerunOnceThenFixed(t *testing.T) {
	w := item(core.PhaseWaitingCI, core.StepPrecheck)
	e := Event{Kind: EventCI, Gate: core.GateRed, CIFailure: CIFailureInfrastructure, Reason: "runner lost"}

	d := mustApply(t, w, e)
	if !hasAction(d, ActionRerunCI) || d.Item.Phase != core.PhaseWaitingCI || d.Item.CIReruns != 1 {
		t.Fatalf("first failure: %+v, %s, reruns=%d", d.Actions, d.Item.Phase, d.Item.CIReruns)
	}

	d = mustApply(t, d.Item, e)
	if hasAction(d, ActionRerunCI) || d.Item.Next != core.StepRework || d.Item.Phase != core.PhaseReady {
		t.Fatalf("second failure must go to an agent: %+v, %s/%s", d.Actions, d.Item.Phase, d.Item.Next)
	}
}

func TestRedCIAfterApproveNeverMerges(t *testing.T) {
	w := item(core.PhaseWaitingCI, core.StepMerge)
	d := mustApply(t, w, Event{Kind: EventCI, Gate: core.GateRed, CIFailure: CIFailureCode})
	if hasAction(d, ActionMerge) || d.Item.Next != core.StepRework {
		t.Fatalf("got %+v, next=%s", d.Actions, d.Item.Next)
	}
}

func TestUnavailableCIIsNeitherPassNorFailure(t *testing.T) {
	w := item(core.PhaseWaitingCI, core.StepMerge)
	e := Event{Kind: EventCI, Gate: core.GateUnavailable}

	d := mustApply(t, w, e)
	if hasAction(d, ActionMerge) || d.Item.Phase != core.PhaseWaitingCI || d.Item.ReworkRounds != 0 {
		t.Fatalf("got %+v, %s, rounds=%d", d.Actions, d.Item.Phase, d.Item.ReworkRounds)
	}
	d = mustApply(t, d.Item, e)
	d = mustApply(t, d.Item, e)
	if !hasAction(d, ActionOpenCard) || d.Item.Phase != core.PhaseWaitingOwner {
		t.Fatalf("third unavailable result must call the owner: %+v, %s", d.Actions, d.Item.Phase)
	}
}

func TestReworkCapCallsTheOwner(t *testing.T) {
	w := item(core.PhaseRunning, core.StepReview)
	w.ReworkRounds = w.Limits.MaxReworkRounds
	d := mustApply(t, w, Event{Kind: EventReview, Verdict: VerdictRework, Reason: "scope"})
	if !hasAction(d, ActionOpenCard) || d.Item.Phase != core.PhaseWaitingOwner {
		t.Fatalf("got %+v, %s", d.Actions, d.Item.Phase)
	}
	if d.Item.ReworkRounds != w.Limits.MaxReworkRounds {
		t.Fatalf("rounds changed to %d", d.Item.ReworkRounds)
	}
}

func TestLostRunIsRetriedThenEscalated(t *testing.T) {
	w := item(core.PhaseRunning, core.StepImplement)
	d := mustApply(t, w, Event{Kind: EventLeaseExpired})
	if d.Item.Phase != core.PhaseReady || d.Item.Attempts != 1 {
		t.Fatalf("first loss: %s attempts=%d", d.Item.Phase, d.Item.Attempts)
	}
	w = d.Item
	w.Phase = core.PhaseRunning
	d = mustApply(t, w, Event{Kind: EventStepFailed})
	w = d.Item
	w.Phase = core.PhaseRunning
	d = mustApply(t, w, Event{Kind: EventStepFailed})
	if !hasAction(d, ActionOpenCard) || d.Item.Phase != core.PhaseWaitingOwner {
		t.Fatalf("third failure must call the owner: %+v, %s", d.Actions, d.Item.Phase)
	}
}

func TestQuestionAndBudgetStopTheWorkItem(t *testing.T) {
	for _, kind := range []EventKind{EventAsked, EventOverBudget} {
		d := mustApply(t, item(core.PhaseRunning, core.StepImplement), Event{Kind: kind, Reason: "x"})
		if !hasAction(d, ActionOpenCard) || d.Item.Phase != core.PhaseWaitingOwner {
			t.Fatalf("%s: %+v, %s", kind, d.Actions, d.Item.Phase)
		}
	}
}

func TestOwnerAnswerResumesTheSameStep(t *testing.T) {
	d := mustApply(t, item(core.PhaseWaitingOwner, core.StepRework), Event{Kind: EventOwnerAnswered})
	if d.Item.Phase != core.PhaseReady || d.Item.Next != core.StepRework {
		t.Fatalf("session step: %s/%s", d.Item.Phase, d.Item.Next)
	}
	d = mustApply(t, item(core.PhaseWaitingOwner, core.StepMerge), Event{Kind: EventOwnerAnswered})
	if d.Item.Phase != core.PhaseWaitingCI || d.Item.Next != core.StepMerge {
		t.Fatalf("scheduler step: %s/%s", d.Item.Phase, d.Item.Next)
	}
}

func TestMergeBlockedGoesToRework(t *testing.T) {
	d := mustApply(t, item(core.PhaseRunning, core.StepMerge), Event{Kind: EventMergeBlocked, Reason: "conflict"})
	if d.Item.Next != core.StepRework || d.Item.Phase != core.PhaseReady {
		t.Fatalf("got %s/%s", d.Item.Phase, d.Item.Next)
	}
}

func TestEventsThatDoNotFitChangeNothing(t *testing.T) {
	cases := []struct {
		name string
		w    core.WorkItem
		e    Event
	}{
		{"merged without approve", item(core.PhaseRunning, core.StepReview), Event{Kind: EventMerged}},
		{"review verdict while implementing", item(core.PhaseRunning, core.StepImplement), Event{Kind: EventReview, Verdict: VerdictApprove}},
		{"review without verdict", item(core.PhaseRunning, core.StepReview), Event{Kind: EventReview}},
		{"CI while a card is open", item(core.PhaseWaitingOwner, core.StepMerge), Event{Kind: EventCI, Gate: core.GateGreen}},
		{"CI while a session runs", item(core.PhaseRunning, core.StepImplement), Event{Kind: EventCI, Gate: core.GateGreen}},
		{"answer without a card", item(core.PhaseReady, core.StepImplement), Event{Kind: EventOwnerAnswered}},
		{"anything after done", item(core.PhaseDone, core.StepMerge), Event{Kind: EventCI, Gate: core.GateGreen}},
		{"anything in triage", item(core.PhaseTriage, core.StepImplement), Event{Kind: EventStepSucceeded}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d, err := Apply(c.w, c.e)
			if err == nil {
				t.Fatal("expected an error")
			}
			if d.Item.Phase != c.w.Phase || d.Item.Next != c.w.Next || len(d.Actions) != 0 {
				t.Fatalf("state changed: %s/%s, %+v", d.Item.Phase, d.Item.Next, d.Actions)
			}
		})
	}
}

func TestCancelWorksInEveryOpenPhase(t *testing.T) {
	for _, p := range []core.Phase{core.PhaseTriage, core.PhaseReady, core.PhaseRunning, core.PhaseWaitingCI, core.PhaseWaitingOwner} {
		d := mustApply(t, item(p, core.StepImplement), Event{Kind: EventCancelled})
		if d.Item.Phase != core.PhaseCancelled {
			t.Fatalf("%s: got %s", p, d.Item.Phase)
		}
	}
}
