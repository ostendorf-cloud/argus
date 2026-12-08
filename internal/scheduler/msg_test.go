package scheduler

import (
	"encoding/json"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/core"
)

func TestPlanGateCardCarriesAMessage(t *testing.T) {
	d := mustApply(t, planItem(core.PhaseRunning), Event{Kind: EventPlanned, Slices: 1, Reason: "One slice adds a mode."})
	card := d.Actions[0]
	if card.Msg.Key != "card.planRound" {
		t.Fatalf("card message = %+v", card.Msg)
	}
	want := map[string]any{"round": 1, "max": core.DefaultLimits().MaxPlanRounds, "slices": 1, "summary": "One slice adds a mode."}
	for k, v := range want {
		if card.Msg.Params[k] != v {
			t.Errorf("param %s = %v, want %v", k, card.Msg.Params[k], v)
		}
	}
	// The English text stays beside the key, as the fallback.
	if card.Reason != "plan round 1 of 3, 1 slices: One slice adds a mode." {
		t.Errorf("fallback text = %q", card.Reason)
	}
	// The audit row wraps the card message.
	if d.Msg.Key != "audit.ownerCalled" || d.Msg.Params["card"].(core.Msg).Key != "card.planRound" {
		t.Errorf("audit message = %+v", d.Msg)
	}
}

func TestADecisionWithAReasonCarriesAMessage(t *testing.T) {
	waitingCI := func(next core.StepType) core.WorkItem { return item(core.PhaseWaitingCI, next) }
	running := func(next core.StepType) core.WorkItem { return item(core.PhaseRunning, next) }
	withCard := func(reason core.CardReason) core.WorkItem {
		w := item(core.PhaseWaitingOwner, core.StepImplement)
		w.CardReason = reason
		return w
	}
	approved := running(core.StepMerge)
	approved.ApprovedSHA = head
	cases := []struct {
		name string
		w    core.WorkItem
		e    Event
		key  string
	}{
		{"triaged", item(core.PhaseTriage, core.StepImplement), Event{Kind: EventTriaged}, "audit.triaged"},
		{"cancelled", running(core.StepImplement), Event{Kind: EventCancelled}, "audit.cancelledOwner"},
		{"started", item(core.PhaseReady, core.StepImplement), Event{Kind: EventStepStarted, Time: t0}, "audit.stepStarted"},
		{"pushed", running(core.StepImplement), Event{Kind: EventStepSucceeded, SHA: "c2"}, "audit.pushed"},
		{"ci green", waitingCI(core.StepPrecheck), Event{Kind: EventCI, Gate: core.GateGreen, SHA: head}, "audit.ciGreenPrechecks"},
		{"ci unavailable", waitingCI(core.StepPrecheck), Event{Kind: EventCI, Gate: core.GateUnavailable, SHA: head}, "audit.ciUnavailable"},
		{"ci red", waitingCI(core.StepPrecheck), Event{Kind: EventCI, Gate: core.GateRed, SHA: head, Reason: "lint"}, "audit.rework"},
		{"prechecks green", running(core.StepPrecheck), Event{Kind: EventPrecheck, Gate: core.GateGreen, SHA: head}, "audit.prechecksGreen"},
		{"review approve", running(core.StepReview), Event{Kind: EventReview, Verdict: VerdictApprove, SHA: head}, "audit.reviewApproved"},
		{"review rework", running(core.StepReview), Event{Kind: EventReview, Verdict: VerdictRework, SHA: head, Reason: "x"}, "audit.rework"},
		{"merged", approved, Event{Kind: EventMerged, SHA: head}, "audit.merged"},
		{"merge blocked", approved, Event{Kind: EventMergeBlocked, SHA: head, Reason: "conflict"}, "audit.rework"},
		{"step failed", running(core.StepImplement), Event{Kind: EventStepFailed, Reason: "boom"}, "audit.retry"},
		{"lease expired", running(core.StepImplement), Event{Kind: EventLeaseExpired, Reason: "gone"}, "audit.retry"},
		{"action failed", approved, Event{Kind: EventActionFailed, Action: ActionMerge, SHA: head, Reason: "502"}, "audit.retry"},
		{"asked", running(core.StepImplement), Event{Kind: EventAsked, Reason: "which?"}, "audit.ownerCalled"},
		{"over budget", running(core.StepImplement), Event{Kind: EventOverBudget, Reason: "tokens"}, "audit.ownerCalled"},
		{"owner answered", withCard(core.CardQuestion), Event{Kind: EventOwnerAnswered, Reason: "yes"}, "audit.ownerAnswered"},
		{"plan approved", atGate(1), Event{Kind: EventPlanApproved, Slices: 2, Reason: "ok"}, "audit.planApprovedMany"},
		{"plan sent back", atGate(1), Event{Kind: EventPlanRejected, Reason: "smaller"}, "audit.planSentBack"},
		{"head moved", withCard(core.CardQuestion), Event{Kind: EventHeadMoved, SHA: "c9"}, "audit.headMoved"},
	}
	for _, tc := range cases {
		d, err := Apply(tc.w, tc.e)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if d.Msg.Key != tc.key {
			t.Errorf("%s: message key = %q, want %q (reason %q)", tc.name, d.Msg.Key, tc.key, d.Reason)
		}
		if d.Reason == "" {
			t.Errorf("%s: the English fallback is empty", tc.name)
		}
		for _, a := range d.Actions {
			if a.Msg.IsZero() && a.Kind != ActionOpenCard {
				t.Errorf("%s: action %s has no message", tc.name, a.Kind)
			}
			if a.Kind == ActionOpenCard && a.Msg.IsZero() && tc.e.Kind != EventSignatureFailed {
				t.Errorf("%s: the card has no message", tc.name)
			}
		}
		// A message must survive JSON, nested messages and lists included.
		if _, err := json.Marshal(d.Msg); err != nil {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
}

func TestRawReasonsHaveNoMessageOfTheirOwn(t *testing.T) {
	// A cancel with a text that the caller wrote and did not key stays raw.
	d := mustApply(t, item(core.PhaseRunning, core.StepImplement), Event{Kind: EventCancelled, Reason: "stop it"})
	if !d.Msg.IsZero() || d.Reason != "stop it" {
		t.Errorf("got message %+v, reason %q", d.Msg, d.Reason)
	}
	// A reason with a message of the caller goes through as it is.
	d = mustApply(t, item(core.PhaseRunning, core.StepImplement),
		Event{Kind: EventCancelled, Reason: "cancelled with w9", Msg: core.NewMsg("reason.cancelledWith", "id", "w9")})
	if d.Msg.Key != "reason.cancelledWith" {
		t.Errorf("message = %+v", d.Msg)
	}
}

func TestNestedMessagesCarryTheReasonOfTheEvent(t *testing.T) {
	e := Event{Kind: EventCI, Gate: core.GateRed, SHA: head, Reason: "lint failed", Msg: core.NewMsg("reason.x")}
	d := mustApply(t, item(core.PhaseWaitingCI, core.StepPrecheck), e)
	why := d.Msg.Params["why"].(core.Msg)
	if why.Key != "why.ciFailed" {
		t.Fatalf("why = %+v", why)
	}
	if inner, ok := why.Params["reason"].(core.Msg); !ok || inner.Key != "reason.x" {
		t.Errorf("the keyed reason of the event must nest, got %+v", why.Params["reason"])
	}
	e.Msg = core.Msg{}
	d = mustApply(t, item(core.PhaseWaitingCI, core.StepPrecheck), e)
	why = d.Msg.Params["why"].(core.Msg)
	if why.Params["reason"] != "lint failed" {
		t.Errorf("a raw reason must stay text, got %+v", why.Params["reason"])
	}
}
