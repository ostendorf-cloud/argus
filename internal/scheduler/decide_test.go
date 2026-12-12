package scheduler

import (
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/core"
)

const head = "c1"

func item(phase core.Phase, next core.StepType) core.WorkItem {
	return core.WorkItem{ID: "w1", RepositoryID: "r1", Phase: phase, Next: next, HeadSHA: head, Limits: core.DefaultLimits()}
}

func mustApply(t *testing.T, w core.WorkItem, e Event) Decision {
	t.Helper()
	d, err := Apply(w, e)
	if err != nil {
		t.Fatalf("Apply(%s in %s/%s): %v", e.Kind, w.Phase, w.Next, err)
	}
	return d
}

// mustReject checks that Apply fails and leaves the item and the actions untouched.
func mustReject(t *testing.T, w core.WorkItem, e Event) {
	t.Helper()
	d, err := Apply(w, e)
	if err == nil {
		t.Fatalf("Apply(%s in %s/%s): expected an error", e.Kind, w.Phase, w.Next)
	}
	if d.Item.Phase != w.Phase || d.Item.Next != w.Next || d.Item.HeadSHA != w.HeadSHA ||
		d.Item.ApprovedSHA != w.ApprovedSHA || d.Item.Attempts != w.Attempts || len(d.Actions) != 0 {
		t.Fatalf("state changed: %+v, %+v", d.Item, d.Actions)
	}
}

func hasAction(d Decision, kind ActionKind) bool {
	for _, a := range d.Actions {
		if a.Kind == kind {
			return true
		}
	}
	return false
}

func actionSHA(d Decision, kind ActionKind) string {
	for _, a := range d.Actions {
		if a.Kind == kind {
			return a.SHA
		}
	}
	return ""
}

func TestHappyPathEndsMerged(t *testing.T) {
	w := item(core.PhaseTriage, core.StepImplement)
	w.HeadSHA = ""

	d := mustApply(t, w, Event{Kind: EventTriaged})
	if d.Item.Phase != core.PhaseReady || d.Item.Next != core.StepImplement {
		t.Fatalf("after triage: %s/%s", d.Item.Phase, d.Item.Next)
	}

	at := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	d = mustApply(t, d.Item, Event{Kind: EventStepStarted, Time: at})
	if d.Item.Phase != core.PhaseRunning || d.Item.StartedAt == nil || !d.Item.StartedAt.Equal(at) {
		t.Fatalf("after start: %s, %v", d.Item.Phase, d.Item.StartedAt)
	}

	d = mustApply(t, d.Item, Event{Kind: EventStepSucceeded, SHA: head})
	if d.Item.Phase != core.PhaseWaitingCI || d.Item.Next != core.StepPrecheck || d.Item.HeadSHA != head {
		t.Fatalf("after implement: %s/%s head=%s", d.Item.Phase, d.Item.Next, d.Item.HeadSHA)
	}

	d = mustApply(t, d.Item, Event{Kind: EventCI, Gate: core.GateGreen, SHA: head})
	if !hasAction(d, ActionRunPrechecks) || actionSHA(d, ActionRunPrechecks) != head {
		t.Fatalf("green CI must start the pre-checks on the head, got %+v", d.Actions)
	}

	d = mustApply(t, d.Item, Event{Kind: EventPrecheck, Gate: core.GateGreen, SHA: head})
	if d.Item.Phase != core.PhaseReady || d.Item.Next != core.StepReview {
		t.Fatalf("after pre-checks: %s/%s", d.Item.Phase, d.Item.Next)
	}

	d = mustApply(t, d.Item, Event{Kind: EventStepStarted, Time: at.Add(time.Hour)})
	if !d.Item.StartedAt.Equal(at) {
		t.Fatalf("StartedAt moved to %v", d.Item.StartedAt)
	}

	d = mustApply(t, d.Item, Event{Kind: EventReview, Verdict: VerdictApprove, SHA: head})
	if !hasAction(d, ActionMarkReady) || hasAction(d, ActionMerge) || actionSHA(d, ActionMarkReady) != head {
		t.Fatalf("approve must mark ready and must not merge yet, got %+v", d.Actions)
	}
	if d.Item.Phase != core.PhaseWaitingCI || d.Item.Next != core.StepMerge || d.Item.ApprovedSHA != head {
		t.Fatalf("after approve: %s/%s approved=%s", d.Item.Phase, d.Item.Next, d.Item.ApprovedSHA)
	}

	d = mustApply(t, d.Item, Event{Kind: EventMarkedReady, SHA: head})
	if !d.Item.Ready {
		t.Fatal("marked ready must set Ready")
	}

	d = mustApply(t, d.Item, Event{Kind: EventCI, Gate: core.GateGreen, SHA: head})
	if !hasAction(d, ActionMerge) || actionSHA(d, ActionMerge) != head || d.Item.Phase != core.PhaseRunning {
		t.Fatalf("green CI after approve must merge, got %+v, %s", d.Actions, d.Item.Phase)
	}

	d = mustApply(t, d.Item, Event{Kind: EventMerged, SHA: head})
	if d.Item.Phase != core.PhaseDone {
		t.Fatalf("after merge: %s", d.Item.Phase)
	}
}

func TestStepStarted(t *testing.T) {
	at := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	mustReject(t, item(core.PhaseReady, core.StepMerge), Event{Kind: EventStepStarted, Time: at})
	mustReject(t, item(core.PhaseWaitingCI, core.StepPrecheck), Event{Kind: EventStepStarted, Time: at})
	mustReject(t, item(core.PhaseRunning, core.StepImplement), Event{Kind: EventStepStarted, Time: at})
	mustReject(t, item(core.PhaseReady, core.StepImplement), Event{Kind: EventStepStarted})

	w := item(core.PhaseReady, core.StepRework)
	old := at.Add(-time.Hour)
	w.StartedAt = &old
	d := mustApply(t, w, Event{Kind: EventStepStarted, Time: at})
	if d.Item.Phase != core.PhaseRunning || !d.Item.StartedAt.Equal(old) {
		t.Fatalf("rework start: %s, %v", d.Item.Phase, d.Item.StartedAt)
	}
}

func TestTriagedOnlyFromTriage(t *testing.T) {
	mustReject(t, item(core.PhaseReady, core.StepImplement), Event{Kind: EventTriaged})
	mustReject(t, item(core.PhaseWaitingOwner, core.StepImplement), Event{Kind: EventTriaged})
}

func TestRedCIFromCodeGoesToAnAgent(t *testing.T) {
	w := item(core.PhaseWaitingCI, core.StepPrecheck)
	d := mustApply(t, w, Event{Kind: EventCI, SHA: head, Gate: core.GateRed, CIFailure: CIFailureCode, Reason: "go test failed"})
	if d.Item.Phase != core.PhaseReady || d.Item.Next != core.StepRework || d.Item.ReworkRounds != 1 {
		t.Fatalf("got %s/%s rounds=%d", d.Item.Phase, d.Item.Next, d.Item.ReworkRounds)
	}
	if hasAction(d, ActionRerunCI) {
		t.Fatal("a code failure must not be rerun")
	}
}

func TestRedCIFromInfrastructureIsRerunOnceThenFixed(t *testing.T) {
	w := item(core.PhaseWaitingCI, core.StepPrecheck)
	e := Event{Kind: EventCI, SHA: head, Gate: core.GateRed, CIFailure: CIFailureInfrastructure, Reason: "runner lost"}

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
	w.ApprovedSHA = head
	d := mustApply(t, w, Event{Kind: EventCI, SHA: head, Gate: core.GateRed, CIFailure: CIFailureCode})
	if hasAction(d, ActionMerge) || d.Item.Next != core.StepRework || d.Item.ApprovedSHA != "" {
		t.Fatalf("got %+v, next=%s, approved=%q", d.Actions, d.Item.Next, d.Item.ApprovedSHA)
	}
}

func TestUnavailableCIIsNeitherPassNorFailure(t *testing.T) {
	w := item(core.PhaseWaitingCI, core.StepMerge)
	w.ApprovedSHA = head
	e := Event{Kind: EventCI, SHA: head, Gate: core.GateUnavailable}

	d := mustApply(t, w, e)
	if hasAction(d, ActionMerge) || d.Item.Phase != core.PhaseWaitingCI || d.Item.ReworkRounds != 0 {
		t.Fatalf("got %+v, %s, rounds=%d", d.Actions, d.Item.Phase, d.Item.ReworkRounds)
	}
	d = mustApply(t, d.Item, e)
	d = mustApply(t, d.Item, e)
	if !hasAction(d, ActionOpenCard) || d.Item.Phase != core.PhaseWaitingOwner || d.Item.CardReason != core.CardUnavailable {
		t.Fatalf("third unavailable result must call the owner: %+v, %s, %s", d.Actions, d.Item.Phase, d.Item.CardReason)
	}
}

func TestReworkCapCallsTheOwner(t *testing.T) {
	w := item(core.PhaseRunning, core.StepReview)
	w.ReworkRounds = w.Limits.MaxReworkRounds
	d := mustApply(t, w, Event{Kind: EventReview, SHA: head, Verdict: VerdictRework, Reason: "scope"})
	if !hasAction(d, ActionOpenCard) || d.Item.Phase != core.PhaseWaitingOwner || d.Item.CardReason != core.CardReworkCap {
		t.Fatalf("got %+v, %s, %s", d.Actions, d.Item.Phase, d.Item.CardReason)
	}
	if d.Item.ReworkRounds != w.Limits.MaxReworkRounds {
		t.Fatalf("rounds changed to %d", d.Item.ReworkRounds)
	}
}

// The review proved that the answer after the cap re-ran the review on the same commit.
func TestOwnerAnswerAfterReworkCapReworks(t *testing.T) {
	w := item(core.PhaseRunning, core.StepReview)
	w.ReworkRounds = w.Limits.MaxReworkRounds
	w.CIReruns = 1
	d := mustApply(t, w, Event{Kind: EventReview, SHA: head, Verdict: VerdictRework})

	d = mustApply(t, d.Item, Event{Kind: EventOwnerAnswered})
	if d.Item.Phase != core.PhaseReady || d.Item.Next != core.StepRework {
		t.Fatalf("got %s/%s", d.Item.Phase, d.Item.Next)
	}
	if d.Item.ReworkRounds != 0 || d.Item.Attempts != 0 || d.Item.CIReruns != 0 || d.Item.CardReason != "" {
		t.Fatalf("counters not reset: %+v", d.Item)
	}

	// The cap card of a CI failure after the approve behaves the same.
	w = item(core.PhaseWaitingCI, core.StepMerge)
	w.ReworkRounds = w.Limits.MaxReworkRounds
	d = mustApply(t, w, Event{Kind: EventCI, SHA: head, Gate: core.GateRed, CIFailure: CIFailureCode})
	d = mustApply(t, d.Item, Event{Kind: EventOwnerAnswered})
	if d.Item.Phase != core.PhaseReady || d.Item.Next != core.StepRework {
		t.Fatalf("after CI cap: %s/%s", d.Item.Phase, d.Item.Next)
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
	if !hasAction(d, ActionOpenCard) || d.Item.Phase != core.PhaseWaitingOwner || d.Item.CardReason != core.CardAttempts {
		t.Fatalf("third failure must call the owner: %+v, %s, %s", d.Actions, d.Item.Phase, d.Item.CardReason)
	}
}

// The review proved that these items ended in ready, a phase Assign skips for them.
func TestFailureInAStepWithoutSessionWaitsForCI(t *testing.T) {
	for _, step := range []core.StepType{core.StepPrecheck, core.StepMerge} {
		for _, kind := range []EventKind{EventStepFailed, EventLeaseExpired} {
			w := item(core.PhaseRunning, step)
			w.ApprovedSHA = head
			d := mustApply(t, w, Event{Kind: kind})
			if d.Item.Phase != core.PhaseWaitingCI || d.Item.Next != step || d.Item.Attempts != 1 {
				t.Fatalf("%s/%s: got %s/%s attempts=%d", step, kind, d.Item.Phase, d.Item.Next, d.Item.Attempts)
			}
		}
	}

	// The next CI poll triggers the step again, and the cap still counts.
	w := item(core.PhaseRunning, core.StepPrecheck)
	for i := 1; i <= 2; i++ {
		d := mustApply(t, w, Event{Kind: EventLeaseExpired})
		if d.Item.Attempts != i {
			t.Fatalf("round %d: attempts=%d", i, d.Item.Attempts)
		}
		d = mustApply(t, d.Item, Event{Kind: EventCI, SHA: head, Gate: core.GateGreen})
		if !hasAction(d, ActionRunPrechecks) || d.Item.Attempts != i {
			t.Fatalf("round %d: %+v attempts=%d", i, d.Actions, d.Item.Attempts)
		}
		w = d.Item
	}
	d := mustApply(t, w, Event{Kind: EventStepFailed})
	if !hasAction(d, ActionOpenCard) || d.Item.CardReason != core.CardAttempts {
		t.Fatalf("cap: %+v, %s", d.Actions, d.Item.CardReason)
	}
}

func TestPrecheckUnavailableRetriesThenCallsTheOwner(t *testing.T) {
	w := item(core.PhaseRunning, core.StepPrecheck)
	e := Event{Kind: EventPrecheck, SHA: head, Gate: core.GateUnavailable}

	d := mustApply(t, w, e)
	if hasAction(d, ActionOpenCard) || d.Item.Phase != core.PhaseWaitingCI || d.Item.Attempts != 1 {
		t.Fatalf("first: %+v, %s, attempts=%d", d.Actions, d.Item.Phase, d.Item.Attempts)
	}
	d = mustApply(t, d.Item, Event{Kind: EventCI, SHA: head, Gate: core.GateGreen})
	if !hasAction(d, ActionRunPrechecks) {
		t.Fatalf("the next CI poll must run the pre-checks again: %+v", d.Actions)
	}
	d = mustApply(t, d.Item, e)
	d = mustApply(t, d.Item, Event{Kind: EventCI, SHA: head, Gate: core.GateGreen})
	d = mustApply(t, d.Item, e)
	if !hasAction(d, ActionOpenCard) || d.Item.CardReason != core.CardUnavailable {
		t.Fatalf("cap: %+v, %s", d.Actions, d.Item.CardReason)
	}

	// After the answer the item waits for CI, which triggers the pre-checks again.
	d = mustApply(t, d.Item, Event{Kind: EventOwnerAnswered})
	if d.Item.Phase != core.PhaseWaitingCI || d.Item.Next != core.StepPrecheck || d.Item.Attempts != 0 {
		t.Fatalf("after answer: %s/%s attempts=%d", d.Item.Phase, d.Item.Next, d.Item.Attempts)
	}
	d = mustApply(t, d.Item, Event{Kind: EventCI, SHA: head, Gate: core.GateGreen})
	if !hasAction(d, ActionRunPrechecks) {
		t.Fatalf("got %+v", d.Actions)
	}
}

func TestQuestionAndBudgetStopTheWorkItem(t *testing.T) {
	want := map[EventKind]core.CardReason{EventAsked: core.CardQuestion, EventOverBudget: core.CardBudget}
	for kind, reason := range want {
		d := mustApply(t, item(core.PhaseRunning, core.StepImplement), Event{Kind: kind, Reason: "x"})
		if !hasAction(d, ActionOpenCard) || d.Item.Phase != core.PhaseWaitingOwner || d.Item.CardReason != reason {
			t.Fatalf("%s: %+v, %s, %s", kind, d.Actions, d.Item.Phase, d.Item.CardReason)
		}
	}
}

func TestOwnerAnswerResumesTheInterruptedStep(t *testing.T) {
	cases := []struct {
		reason core.CardReason
		next   core.StepType
		phase  core.Phase
	}{
		{core.CardQuestion, core.StepImplement, core.PhaseReady},
		{core.CardBudget, core.StepReview, core.PhaseReady},
		{core.CardAttempts, core.StepRework, core.PhaseReady},
		{core.CardAttempts, core.StepMerge, core.PhaseWaitingCI},
		{core.CardUnavailable, core.StepPrecheck, core.PhaseWaitingCI},
		{"", core.StepRework, core.PhaseReady},
	}
	for _, c := range cases {
		w := item(core.PhaseWaitingOwner, c.next)
		w.CardReason = c.reason
		w.Attempts = 2
		w.ReworkRounds = 3
		d := mustApply(t, w, Event{Kind: EventOwnerAnswered})
		if d.Item.Phase != c.phase || d.Item.Next != c.next {
			t.Fatalf("%s/%s: got %s/%s", c.reason, c.next, d.Item.Phase, d.Item.Next)
		}
		if d.Item.Attempts != 0 || d.Item.ReworkRounds != 3 || d.Item.CardReason != "" {
			t.Fatalf("%s/%s: attempts=%d rounds=%d reason=%q", c.reason, c.next, d.Item.Attempts, d.Item.ReworkRounds, d.Item.CardReason)
		}
	}
}

func TestMergeBlockedGoesToRework(t *testing.T) {
	w := item(core.PhaseRunning, core.StepMerge)
	w.Ready, w.ApprovedSHA = true, head
	d := mustApply(t, w, Event{Kind: EventMergeBlocked, SHA: head, Reason: "conflict"})
	if d.Item.Next != core.StepRework || d.Item.Phase != core.PhaseReady || d.Item.Ready || d.Item.ApprovedSHA != "" {
		t.Fatalf("got %+v", d.Item)
	}
	mustReject(t, item(core.PhaseWaitingCI, core.StepMerge), Event{Kind: EventMergeBlocked, SHA: head})
	mustReject(t, item(core.PhaseRunning, core.StepMerge), Event{Kind: EventMergeBlocked, SHA: "old"})
}

// A held back merge goes to rework like a blocked one and names the number and the file.
func TestAHeldBackMergeNamesTheNumberAndTheFile(t *testing.T) {
	w := item(core.PhaseRunning, core.StepMerge)
	w.Ready, w.ApprovedSHA = true, head
	m := core.NewMsg("why.mergeNumberTaken", "number", "0007", "file", "docs/decisions/0007-x.md")
	d := mustApply(t, w, Event{Kind: EventMergeNumberTaken, SHA: head, Reason: "the number is taken", Msg: m})
	if d.Item.Next != core.StepRework || d.Item.Phase != core.PhaseReady || d.Item.ApprovedSHA != "" {
		t.Fatalf("got %+v", d.Item)
	}
	got, ok := d.Msg.Params["why"].(core.Msg)
	if d.Msg.Key != "audit.rework" || !ok || got.Key != "why.mergeNumberTaken" || got.Params["number"] != "0007" || got.Params["file"] != "docs/decisions/0007-x.md" {
		t.Fatalf("message = %+v", d.Msg)
	}
	mustReject(t, item(core.PhaseWaitingCI, core.StepMerge), Event{Kind: EventMergeNumberTaken, SHA: head})
	mustReject(t, item(core.PhaseRunning, core.StepMerge), Event{Kind: EventMergeNumberTaken, SHA: "old"})
}

// The review proved that waiting_ci/merge plus merged gave done.
func TestMergedOnlyWhileTheMergeRuns(t *testing.T) {
	for _, phase := range []core.Phase{core.PhaseReady, core.PhaseWaitingCI, core.PhaseTriage} {
		mustReject(t, item(phase, core.StepMerge), Event{Kind: EventMerged, SHA: head})
	}
	mustReject(t, item(core.PhaseRunning, core.StepReview), Event{Kind: EventMerged, SHA: head})
	// A merge report for another commit does not finish the item.
	mustReject(t, item(core.PhaseRunning, core.StepMerge), Event{Kind: EventMerged, SHA: "old"})
	mustReject(t, item(core.PhaseRunning, core.StepMerge), Event{Kind: EventMerged})
}

func TestActionFailedRetriesThroughCI(t *testing.T) {
	w := item(core.PhaseRunning, core.StepMerge)
	w.ApprovedSHA, w.Ready = head, true
	e := Event{Kind: EventActionFailed, Action: ActionMerge, SHA: head, Reason: "api error"}

	d := mustApply(t, w, e)
	if d.Item.Phase != core.PhaseWaitingCI || d.Item.Attempts != 1 || hasAction(d, ActionOpenCard) {
		t.Fatalf("first: %s attempts=%d %+v", d.Item.Phase, d.Item.Attempts, d.Actions)
	}
	d = mustApply(t, d.Item, Event{Kind: EventCI, SHA: head, Gate: core.GateGreen})
	if !hasAction(d, ActionMerge) {
		t.Fatalf("the next CI poll must merge again: %+v", d.Actions)
	}
	d = mustApply(t, d.Item, e)
	d = mustApply(t, d.Item, Event{Kind: EventCI, SHA: head, Gate: core.GateGreen})
	d = mustApply(t, d.Item, e)
	if !hasAction(d, ActionOpenCard) || d.Item.CardReason != core.CardAttempts {
		t.Fatalf("cap: %+v, %s", d.Actions, d.Item.CardReason)
	}
}

func TestMarkReadyFailureIsRetriedThroughCIThenCapped(t *testing.T) {
	w := item(core.PhaseWaitingCI, core.StepMerge)
	w.ApprovedSHA = head
	e := Event{Kind: EventActionFailed, Action: ActionMarkReady, SHA: head}
	green := Event{Kind: EventCI, SHA: head, Gate: core.GateGreen}

	d := mustApply(t, w, e)
	if d.Item.Phase != core.PhaseWaitingCI || d.Item.Attempts != 1 || len(d.Actions) != 0 {
		t.Fatalf("first: %s attempts=%d %+v", d.Item.Phase, d.Item.Attempts, d.Actions)
	}
	d = mustApply(t, d.Item, green)
	if !hasAction(d, ActionMarkReady) {
		t.Fatalf("the next CI poll must mark ready again: %+v", d.Actions)
	}
	d = mustApply(t, d.Item, e)
	d = mustApply(t, d.Item, green)
	d = mustApply(t, d.Item, e)
	if !hasAction(d, ActionOpenCard) || d.Item.CardReason != core.CardAttempts {
		t.Fatalf("cap: %+v, %s", d.Actions, d.Item.CardReason)
	}
}

// The review proved that after the cap and an answer the merge ran on a draft pull request.
func TestMergeNeverRunsOnADraftAfterMarkReadyFailed(t *testing.T) {
	w := item(core.PhaseWaitingCI, core.StepMerge)
	w.ApprovedSHA = head
	e := Event{Kind: EventActionFailed, Action: ActionMarkReady, SHA: head}
	green := Event{Kind: EventCI, SHA: head, Gate: core.GateGreen}

	d := mustApply(t, w, e)
	d = mustApply(t, d.Item, e)
	d = mustApply(t, d.Item, e)
	d = mustApply(t, d.Item, Event{Kind: EventOwnerAnswered})
	if d.Item.Phase != core.PhaseWaitingCI || d.Item.Ready {
		t.Fatalf("after answer: %s ready=%v", d.Item.Phase, d.Item.Ready)
	}
	d = mustApply(t, d.Item, green)
	if hasAction(d, ActionMerge) || !hasAction(d, ActionMarkReady) || d.Item.Phase != core.PhaseWaitingCI {
		t.Fatalf("a draft must be marked ready first: %+v, %s", d.Actions, d.Item.Phase)
	}
	d = mustApply(t, d.Item, Event{Kind: EventMarkedReady, SHA: head})
	d = mustApply(t, d.Item, green)
	if !hasAction(d, ActionMerge) {
		t.Fatalf("after ready the merge follows: %+v", d.Actions)
	}
}

func TestMarkedReadyIsBoundToTheHead(t *testing.T) {
	w := item(core.PhaseWaitingCI, core.StepMerge)
	w.ApprovedSHA = head
	mustReject(t, w, Event{Kind: EventMarkedReady, SHA: "old"})
	mustReject(t, item(core.PhaseRunning, core.StepMerge), Event{Kind: EventMarkedReady, SHA: head})

	// A new head is a new draft state: Ready does not carry over.
	w.Ready = true
	d := mustApply(t, item(core.PhaseRunning, core.StepRework), Event{Kind: EventStepSucceeded, SHA: "c2"})
	if d.Item.Ready {
		t.Fatal("Ready must be false on a new head")
	}
	w.Phase, w.Next = core.PhaseRunning, core.StepRework
	d = mustApply(t, w, Event{Kind: EventStepSucceeded, SHA: "c2"})
	if d.Item.Ready {
		t.Fatal("Ready must be false on a new head")
	}
}

// The review proved that two unavailable CI results, a green one and one unavailable
// pre-check opened a card.
func TestFailuresOfOneStepDoNotCountAgainstTheNext(t *testing.T) {
	w := item(core.PhaseWaitingCI, core.StepPrecheck)
	unavailable := Event{Kind: EventCI, SHA: head, Gate: core.GateUnavailable}
	d := mustApply(t, w, unavailable)
	d = mustApply(t, d.Item, unavailable)
	d = mustApply(t, d.Item, Event{Kind: EventCI, SHA: head, Gate: core.GateGreen})
	d = mustApply(t, d.Item, Event{Kind: EventPrecheck, SHA: head, Gate: core.GateUnavailable})
	if hasAction(d, ActionOpenCard) || d.Item.Attempts != 1 || d.Item.CIUnavailable != 0 {
		t.Fatalf("got %+v attempts=%d ci=%d", d.Actions, d.Item.Attempts, d.Item.CIUnavailable)
	}

	// Pre-check failures still reach the cap through repeated green CI.
	d = mustApply(t, d.Item, Event{Kind: EventCI, SHA: head, Gate: core.GateGreen})
	d = mustApply(t, d.Item, Event{Kind: EventPrecheck, SHA: head, Gate: core.GateUnavailable})
	d = mustApply(t, d.Item, Event{Kind: EventCI, SHA: head, Gate: core.GateGreen})
	d = mustApply(t, d.Item, Event{Kind: EventPrecheck, SHA: head, Gate: core.GateUnavailable})
	if !hasAction(d, ActionOpenCard) {
		t.Fatalf("cap not reached: %+v attempts=%d", d.Actions, d.Item.Attempts)
	}

	// Moving to the next step or gate resets the counter.
	w = item(core.PhaseWaitingCI, core.StepMerge)
	w.ApprovedSHA, w.Attempts = head, 2
	d = mustApply(t, w, Event{Kind: EventMarkedReady, SHA: head})
	if d.Item.Attempts != 0 {
		t.Fatalf("marked ready: attempts=%d", d.Item.Attempts)
	}
}

func TestHeadMovedRestartsTheGates(t *testing.T) {
	for _, c := range []struct {
		phase core.Phase
		next  core.StepType
	}{
		{core.PhaseWaitingCI, core.StepMerge},
		{core.PhaseReady, core.StepReview},
		{core.PhaseReady, core.StepRework},
		{core.PhaseRunning, core.StepPrecheck},
		{core.PhaseRunning, core.StepMerge},
	} {
		w := item(c.phase, c.next)
		w.ApprovedSHA, w.Ready, w.Attempts, w.CIReruns, w.CIUnavailable, w.ReworkRounds = head, true, 2, 1, 1, 2
		d := mustApply(t, w, Event{Kind: EventHeadMoved, SHA: "c9"})
		i := d.Item
		if i.HeadSHA != "c9" || i.ApprovedSHA != "" || i.Ready || i.Phase != core.PhaseWaitingCI || i.Next != core.StepPrecheck {
			t.Fatalf("%s/%s: %+v", c.phase, c.next, i)
		}
		if i.Attempts != 0 || i.CIReruns != 0 || i.CIUnavailable != 0 || i.ReworkRounds != 2 {
			t.Fatalf("%s/%s counters: %+v", c.phase, c.next, i)
		}
	}
}

func TestHeadMovedKeepsAnOpenCard(t *testing.T) {
	w := item(core.PhaseWaitingOwner, core.StepRework)
	w.CardReason = core.CardQuestion
	d := mustApply(t, w, Event{Kind: EventHeadMoved, SHA: "c9"})
	if d.Item.Phase != core.PhaseWaitingOwner || d.Item.CardReason != core.CardQuestion || d.Item.HeadSHA != "c9" {
		t.Fatalf("got %+v", d.Item)
	}
	d = mustApply(t, d.Item, Event{Kind: EventOwnerAnswered})
	if d.Item.Next != core.StepPrecheck || d.Item.Phase != core.PhaseWaitingCI {
		t.Fatalf("after answer: %s/%s", d.Item.Phase, d.Item.Next)
	}
}

func TestHeadMovedWhileASessionRunsIsAnError(t *testing.T) {
	for _, step := range []core.StepType{core.StepImplement, core.StepRework, core.StepReview} {
		mustReject(t, item(core.PhaseRunning, step), Event{Kind: EventHeadMoved, SHA: "c9"})
	}
	mustReject(t, item(core.PhaseTriage, core.StepImplement), Event{Kind: EventHeadMoved, SHA: "c9"})
	mustReject(t, item(core.PhaseWaitingCI, core.StepPrecheck), Event{Kind: EventHeadMoved, SHA: head})
	mustReject(t, item(core.PhaseWaitingCI, core.StepPrecheck), Event{Kind: EventHeadMoved})
	mustReject(t, item(core.PhaseDone, core.StepMerge), Event{Kind: EventHeadMoved, SHA: "c9"})
}

func TestPushByOthersAfterApproveNeverMerges(t *testing.T) {
	w := item(core.PhaseWaitingCI, core.StepMerge)
	w.ApprovedSHA, w.Ready = head, true
	d := mustApply(t, w, Event{Kind: EventHeadMoved, SHA: "c9"})
	d = mustApply(t, d.Item, Event{Kind: EventCI, SHA: "c9", Gate: core.GateGreen})
	if hasAction(d, ActionMerge) || !hasAction(d, ActionRunPrechecks) {
		t.Fatalf("got %+v", d.Actions)
	}
}

func TestPrecheckActionFailureRetriesThroughCI(t *testing.T) {
	w := item(core.PhaseRunning, core.StepPrecheck)
	e := Event{Kind: EventActionFailed, Action: ActionRunPrechecks, SHA: head}
	green := Event{Kind: EventCI, SHA: head, Gate: core.GateGreen}

	d := mustApply(t, w, e)
	if d.Item.Phase != core.PhaseWaitingCI || d.Item.Attempts != 1 {
		t.Fatalf("first: %s attempts=%d", d.Item.Phase, d.Item.Attempts)
	}
	d = mustApply(t, d.Item, green)
	if !hasAction(d, ActionRunPrechecks) {
		t.Fatalf("got %+v", d.Actions)
	}
	d = mustApply(t, d.Item, e)
	d = mustApply(t, d.Item, green)
	d = mustApply(t, d.Item, e)
	if !hasAction(d, ActionOpenCard) || d.Item.CardReason != core.CardAttempts {
		t.Fatalf("cap: %+v", d.Actions)
	}
	mustReject(t, item(core.PhaseWaitingCI, core.StepPrecheck), e)
}

func TestRerunCIFailureIsRetriedThenCapped(t *testing.T) {
	w := item(core.PhaseWaitingCI, core.StepPrecheck)
	e := Event{Kind: EventActionFailed, Action: ActionRerunCI, SHA: head}

	d := mustApply(t, w, e)
	if d.Item.Phase != core.PhaseWaitingCI || d.Item.Attempts != 1 {
		t.Fatalf("first: %s attempts=%d", d.Item.Phase, d.Item.Attempts)
	}
	d = mustApply(t, d.Item, e)
	d = mustApply(t, d.Item, e)
	if !hasAction(d, ActionOpenCard) || d.Item.Phase != core.PhaseWaitingOwner {
		t.Fatalf("cap: %+v, %s", d.Actions, d.Item.Phase)
	}
}

func TestActionFailedThatDoesNotFit(t *testing.T) {
	mustReject(t, item(core.PhaseWaitingCI, core.StepMerge), Event{Kind: EventActionFailed, Action: ActionMerge, SHA: head})
	mustReject(t, item(core.PhaseRunning, core.StepMerge), Event{Kind: EventActionFailed, Action: ActionMarkReady, SHA: head})
	mustReject(t, item(core.PhaseRunning, core.StepMerge), Event{Kind: EventActionFailed, Action: ActionOpenCard, SHA: head})
	mustReject(t, item(core.PhaseRunning, core.StepMerge), Event{Kind: EventActionFailed, Action: ActionMerge, SHA: "old"})
}

func TestResultsForAnotherCommitAreIgnored(t *testing.T) {
	approved := item(core.PhaseWaitingCI, core.StepMerge)
	approved.ApprovedSHA = head
	mustReject(t, approved, Event{Kind: EventCI, Gate: core.GateGreen, SHA: "old"})
	mustReject(t, approved, Event{Kind: EventCI, Gate: core.GateGreen})
	mustReject(t, item(core.PhaseWaitingCI, core.StepPrecheck), Event{Kind: EventCI, Gate: core.GateRed, SHA: "old"})
	mustReject(t, item(core.PhaseRunning, core.StepPrecheck), Event{Kind: EventPrecheck, Gate: core.GateGreen, SHA: "old"})
	mustReject(t, item(core.PhaseRunning, core.StepReview), Event{Kind: EventReview, Verdict: VerdictApprove, SHA: "old"})
	mustReject(t, item(core.PhaseRunning, core.StepReview), Event{Kind: EventReview, Verdict: VerdictRework, SHA: "old"})
	mustReject(t, item(core.PhaseRunning, core.StepImplement), Event{Kind: EventStepSucceeded})
}

// A late green result of an older commit must not trigger the merge.
func TestLateGreenCIOfAnOlderCommitNeverMerges(t *testing.T) {
	w := item(core.PhaseRunning, core.StepRework)
	w.ApprovedSHA = head
	d := mustApply(t, w, Event{Kind: EventStepSucceeded, SHA: "c2"})
	if d.Item.ApprovedSHA != "" || d.Item.HeadSHA != "c2" {
		t.Fatalf("new push: approved=%q head=%q", d.Item.ApprovedSHA, d.Item.HeadSHA)
	}
	mustReject(t, d.Item, Event{Kind: EventCI, Gate: core.GateGreen, SHA: head})
}

func TestApproveOnAnOldCommitFollowedByANewPushNeverMerges(t *testing.T) {
	// Approve on c1, then CI turns red and an agent pushes c2.
	w := item(core.PhaseRunning, core.StepReview)
	d := mustApply(t, w, Event{Kind: EventReview, Verdict: VerdictApprove, SHA: head})
	d = mustApply(t, d.Item, Event{Kind: EventCI, SHA: head, Gate: core.GateRed, CIFailure: CIFailureCode})
	d = mustApply(t, d.Item, Event{Kind: EventStepStarted, Time: t0})
	d = mustApply(t, d.Item, Event{Kind: EventStepSucceeded, SHA: "c2"})

	// The old approve does not carry over: the item goes through pre-checks and review again.
	d = mustApply(t, d.Item, Event{Kind: EventCI, SHA: "c2", Gate: core.GateGreen})
	if hasAction(d, ActionMerge) || d.Item.Next != core.StepPrecheck {
		t.Fatalf("got %+v, next=%s", d.Actions, d.Item.Next)
	}
	mustReject(t, item(core.PhaseRunning, core.StepReview), Event{Kind: EventReview, Verdict: VerdictApprove, SHA: "c0"})

	// A merge step whose approve does not match the head is refused even with green CI.
	stale := item(core.PhaseWaitingCI, core.StepMerge)
	stale.ApprovedSHA = "c0"
	mustReject(t, stale, Event{Kind: EventCI, Gate: core.GateGreen, SHA: head})
	stale.ApprovedSHA = ""
	mustReject(t, stale, Event{Kind: EventCI, Gate: core.GateGreen, SHA: head})
}

func TestCountersReset(t *testing.T) {
	// A pushed change resets attempts and CI reruns, a green pre-check resets attempts.
	w := item(core.PhaseRunning, core.StepRework)
	w.Attempts, w.CIReruns = 2, 1
	d := mustApply(t, w, Event{Kind: EventStepSucceeded, SHA: "c2"})
	if d.Item.Attempts != 0 || d.Item.CIReruns != 0 {
		t.Fatalf("push: attempts=%d reruns=%d", d.Item.Attempts, d.Item.CIReruns)
	}

	w = item(core.PhaseRunning, core.StepPrecheck)
	w.Attempts = 2
	d = mustApply(t, w, Event{Kind: EventPrecheck, SHA: head, Gate: core.GateGreen})
	if d.Item.Attempts != 0 {
		t.Fatalf("pre-check: attempts=%d", d.Item.Attempts)
	}

	w = item(core.PhaseRunning, core.StepReview)
	w.Attempts = 2
	d = mustApply(t, w, Event{Kind: EventReview, SHA: head, Verdict: VerdictApprove})
	if d.Item.Attempts != 0 {
		t.Fatalf("approve: attempts=%d", d.Item.Attempts)
	}

	// A rework round resets attempts and CI reruns but keeps the round count.
	w = item(core.PhaseRunning, core.StepReview)
	w.Attempts, w.CIReruns = 2, 1
	d = mustApply(t, w, Event{Kind: EventReview, SHA: head, Verdict: VerdictRework})
	if d.Item.Attempts != 0 || d.Item.CIReruns != 0 || d.Item.ReworkRounds != 1 {
		t.Fatalf("rework: %+v", d.Item)
	}

	// A green CI does not hide earlier failed tries from the cap.
	w = item(core.PhaseWaitingCI, core.StepPrecheck)
	w.Attempts = 2
	d = mustApply(t, w, Event{Kind: EventCI, SHA: head, Gate: core.GateGreen})
	if d.Item.Attempts != 2 {
		t.Fatalf("green CI: attempts=%d", d.Item.Attempts)
	}
}

func TestEventsThatDoNotFitChangeNothing(t *testing.T) {
	cases := []struct {
		name string
		w    core.WorkItem
		e    Event
	}{
		{"merged without approve", item(core.PhaseRunning, core.StepReview), Event{Kind: EventMerged}},
		{"review verdict while implementing", item(core.PhaseRunning, core.StepImplement), Event{Kind: EventReview, SHA: head, Verdict: VerdictApprove}},
		{"review without verdict", item(core.PhaseRunning, core.StepReview), Event{Kind: EventReview, SHA: head}},
		{"CI while a card is open", item(core.PhaseWaitingOwner, core.StepMerge), Event{Kind: EventCI, SHA: head, Gate: core.GateGreen}},
		{"CI while a session runs", item(core.PhaseRunning, core.StepImplement), Event{Kind: EventCI, SHA: head, Gate: core.GateGreen}},
		{"answer without a card", item(core.PhaseReady, core.StepImplement), Event{Kind: EventOwnerAnswered}},
		{"anything after done", item(core.PhaseDone, core.StepMerge), Event{Kind: EventCI, SHA: head, Gate: core.GateGreen}},
		{"anything in triage", item(core.PhaseTriage, core.StepImplement), Event{Kind: EventStepSucceeded, SHA: head}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { mustReject(t, c.w, c.e) })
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
