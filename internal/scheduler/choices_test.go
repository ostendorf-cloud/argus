package scheduler

import (
	"slices"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/core"
)

func cardAction(t *testing.T, d Decision) Action {
	t.Helper()
	for _, a := range d.Actions {
		if a.Kind == ActionOpenCard {
			return a
		}
	}
	t.Fatalf("no card action in %+v", d.Actions)
	return Action{}
}

func TestAskedCardCarriesTheOptionsOfTheSession(t *testing.T) {
	d := mustApply(t, item(core.PhaseRunning, core.StepImplement),
		Event{Kind: EventAsked, Reason: "Which?", Options: []string{"A", "B"}, Recommend: 2})
	a := cardAction(t, d)
	if len(a.Options) != 2 || a.Options[0] != (core.CardOption{Label: "A"}) || a.Options[1].Label != "B" || a.Recommend != 2 {
		t.Fatalf("action = %+v", a)
	}
	// A question without options stays free text.
	a = cardAction(t, mustApply(t, item(core.PhaseRunning, core.StepImplement), Event{Kind: EventAsked, Reason: "Which?"}))
	if len(a.Options) != 0 || a.Recommend != 0 {
		t.Fatalf("action = %+v", a)
	}
}

func TestFixedCardsOfTheServerCarryOnlyOptionsTheCodeImplements(t *testing.T) {
	keys := func(r core.CardReason) []string {
		var out []string
		for _, o := range core.FixedOptions(r) {
			out = append(out, o.Key)
		}
		return out
	}
	for _, r := range []core.CardReason{core.CardBudget, core.CardAttempts, core.CardUnavailable, core.CardReworkCap} {
		if got := keys(r); !slices.Equal(got, []string{"continue", "cancel"}) {
			t.Errorf("%s: %v", r, got)
		}
	}
	if got := keys(core.CardSignature); !slices.Equal(got, []string{"recheck", "cancel"}) {
		t.Errorf("signature: %v", got)
	}
	for _, r := range []core.CardReason{core.CardQuestion, core.CardPlanGate} {
		if got := keys(r); got != nil {
			t.Errorf("%s: %v", r, got)
		}
	}
	d := mustApply(t, item(core.PhaseRunning, core.StepImplement), Event{Kind: EventOverBudget, Reason: "x"})
	if got := cardAction(t, d).Options; len(got) != 2 || got[0].Key != "continue" {
		t.Fatalf("budget card options = %+v", got)
	}
}

func TestSubjectFailureCallsTheOwnerWithItsOwnCard(t *testing.T) {
	w := item(core.PhaseRunning, core.StepPrecheck)
	d := mustApply(t, w, Event{Kind: EventSubjectFailed, SHA: head, Reason: "commit abc: no Conventional Commit"})
	if d.Item.Phase != core.PhaseWaitingOwner || d.Item.CardReason != core.CardSubject || d.Item.ReworkRounds != 0 {
		t.Fatalf("item = %+v", d.Item)
	}
	got := cardAction(t, d)
	if len(got.Options) != 2 || got.Options[0].Key != "rewrote" || got.Options[0].Label != "I rewrote the history, check again" || got.Options[1].Key != "cancel" {
		t.Fatalf("options = %+v", got.Options)
	}
	again := mustApply(t, d.Item, Event{Kind: EventOwnerAnswered, Reason: got.Options[0].Label})
	if again.Item.Phase != core.PhaseWaitingCI || again.Item.Next != core.StepPrecheck || again.Item.ReworkRounds != 0 {
		t.Fatalf("after the answer: %+v", again.Item)
	}
	mustReject(t, item(core.PhaseRunning, core.StepReview), Event{Kind: EventSubjectFailed, SHA: head})
	mustReject(t, w, Event{Kind: EventSubjectFailed, SHA: "other"})
}

func TestAStaleConceptCallsTheOwnerBeforeAnyRunStarts(t *testing.T) {
	w := item(core.PhaseReady, core.StepImplement)
	d := mustApply(t, w, Event{Kind: EventConceptStale, Reason: "docs/concept.md changed"})
	if d.Item.Phase != core.PhaseWaitingOwner || d.Item.CardReason != core.CardConceptStale || d.Item.Next != core.StepImplement {
		t.Fatalf("item = %+v", d.Item)
	}
	got := cardAction(t, d)
	if len(got.Options) != 2 || got.Options[0].Key != "drop" || got.Options[0].Label != core.DropConceptLabel || got.Options[1].Key != "cancel" {
		t.Fatalf("options = %+v", got.Options)
	}
	// Dropping the change answers the card, and the step starts again.
	again := mustApply(t, d.Item, Event{Kind: EventOwnerAnswered, Reason: got.Options[0].Label})
	if again.Item.Phase != core.PhaseReady || again.Item.Next != core.StepImplement || again.Item.CardReason != "" {
		t.Fatalf("after the answer: %+v", again.Item)
	}
	// Only a ready item that is about to push can have it.
	mustReject(t, item(core.PhaseRunning, core.StepImplement), Event{Kind: EventConceptStale})
	mustReject(t, item(core.PhaseReady, core.StepReview), Event{Kind: EventConceptStale})
	mustReject(t, item(core.PhaseReady, core.StepPlan), Event{Kind: EventConceptStale})
}

func TestAnUnreadableFileCallsTheOwnerWithTryAgainAndCancel(t *testing.T) {
	d := mustApply(t, item(core.PhaseReady, core.StepImplement), Event{Kind: EventFileUnreadable, Reason: "pipeline/a.yaml could not be read"})
	if d.Item.Phase != core.PhaseWaitingOwner || d.Item.CardReason != core.CardUnavailable {
		t.Fatalf("item = %+v", d.Item)
	}
	got := cardAction(t, d)
	if len(got.Options) != 2 || got.Options[0].Key != core.OptionContinue || got.Options[1].Key != core.OptionCancel {
		t.Fatalf("options = %+v", got.Options)
	}
	again := mustApply(t, d.Item, Event{Kind: EventOwnerAnswered, Reason: got.Options[0].Label})
	if again.Item.Phase != core.PhaseReady || again.Item.Next != core.StepImplement {
		t.Fatalf("after the answer: %+v", again.Item)
	}
	mustReject(t, item(core.PhaseRunning, core.StepImplement), Event{Kind: EventFileUnreadable})
}

func TestAStalePipelineFileOffersToReplaceTheNewerFile(t *testing.T) {
	w := item(core.PhaseReady, core.StepImplement)
	d := mustApply(t, w, Event{Kind: EventPipelineStale, Reason: "pipeline/a.yaml changed"})
	if d.Item.Phase != core.PhaseWaitingOwner || d.Item.CardReason != core.CardConceptStale || d.Item.Next != core.StepImplement {
		t.Fatalf("item = %+v", d.Item)
	}
	got := cardAction(t, d)
	if len(got.Options) != 2 || got.Options[0].Key != core.OptionReplacePipeline || got.Options[0].Label != core.ReplacePipelineLabel ||
		got.Options[1].Key != core.OptionCancel {
		t.Fatalf("options = %+v", got.Options)
	}
	again := mustApply(t, d.Item, Event{Kind: EventOwnerAnswered, Reason: got.Options[0].Label})
	if again.Item.Phase != core.PhaseReady || again.Item.Next != core.StepImplement || again.Item.CardReason != "" {
		t.Fatalf("after the answer: %+v", again.Item)
	}
	mustReject(t, item(core.PhaseRunning, core.StepImplement), Event{Kind: EventPipelineStale})
	mustReject(t, item(core.PhaseReady, core.StepReview), Event{Kind: EventPipelineStale})
}

func TestSignatureFailureCallsTheOwnerWithoutAReworkRound(t *testing.T) {
	w := item(core.PhaseRunning, core.StepPrecheck)
	d := mustApply(t, w, Event{Kind: EventSignatureFailed, SHA: head, Reason: "commit abc: unknown_key"})
	if d.Item.Phase != core.PhaseWaitingOwner || d.Item.CardReason != core.CardSignature || d.Item.ReworkRounds != 0 {
		t.Fatalf("item = %+v", d.Item)
	}
	if got := cardAction(t, d); len(got.Options) != 2 || got.Options[0].Key != "recheck" {
		t.Fatalf("options = %+v", got.Options)
	}

	// The check again answer goes back to the pre-checks and starts no session.
	again := mustApply(t, d.Item, Event{Kind: EventOwnerAnswered, Reason: "I registered the key, check again"})
	if again.Item.Phase != core.PhaseWaitingCI || again.Item.Next != core.StepPrecheck || again.Item.ReworkRounds != 0 {
		t.Fatalf("after the answer: %+v", again.Item)
	}

	mustReject(t, item(core.PhaseRunning, core.StepReview), Event{Kind: EventSignatureFailed, SHA: head})
	mustReject(t, w, Event{Kind: EventSignatureFailed, SHA: "other"})
}
