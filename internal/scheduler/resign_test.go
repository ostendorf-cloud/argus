package scheduler

import (
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/core"
)

func signatureCardItem() core.WorkItem {
	w := item(core.PhaseRunning, core.StepPrecheck)
	return w
}

func optionKeys(d Decision) []string {
	var keys []string
	for _, o := range d.Actions[0].Options {
		keys = append(keys, o.Key)
	}
	return keys
}

func TestSignatureCardOffersResignOnlyWhenTheCallerSaysSo(t *testing.T) {
	plain := mustApply(t, signatureCardItem(), Event{Kind: EventSignatureFailed, SHA: head, Reason: "x"})
	if got := optionKeys(plain); len(got) != 2 || got[0] != core.OptionRecheck || got[1] != core.OptionCancel {
		t.Fatalf("options = %v", got)
	}
	offered := mustApply(t, signatureCardItem(), Event{Kind: EventSignatureFailed, SHA: head, Reason: "x", Resign: true})
	if got := optionKeys(offered); len(got) != 3 || got[0] != core.OptionRecheck || got[1] != core.OptionResign || got[2] != core.OptionCancel {
		t.Fatalf("options = %v", got)
	}
}

func resignCard() core.WorkItem {
	w := item(core.PhaseWaitingOwner, core.StepPrecheck)
	w.CardReason = core.CardSignature
	w.ApprovedSHA = "old"
	return w
}

func TestChoosingResignQueuesTheJob(t *testing.T) {
	d := mustApply(t, resignCard(), Event{Kind: EventOwnerAnswered, Reason: core.ResignLabel})
	if d.Item.Phase != core.PhaseReady || d.Item.Next != core.StepResign || d.Item.CardReason != "" {
		t.Fatalf("item = %+v", d.Item)
	}
	// The job goes to a device like any step that signs.
	devices := []core.Device{{ID: "d1", Slots: 1, Online: true, Repositories: map[string]bool{"r1": true}, SigningKeys: []string{"k1"}}}
	d.Item.SigningKey = "k1"
	if got := Assign([]core.WorkItem{d.Item}, devices, Pauses{}); len(got) != 1 || got[0].Step != core.StepResign {
		t.Fatalf("assignments = %+v", got)
	}
	d.Item.SigningKey = "other"
	if got := Assign([]core.WorkItem{d.Item}, devices, Pauses{}); len(got) != 0 {
		t.Fatalf("a device without the key got the job: %+v", got)
	}
}

func TestOtherAnswersOfASignatureCardStayAsTheyWere(t *testing.T) {
	d := mustApply(t, resignCard(), Event{Kind: EventOwnerAnswered, Reason: "I registered the key, check again"})
	if d.Item.Phase != core.PhaseWaitingCI || d.Item.Next != core.StepPrecheck {
		t.Fatalf("item = %+v", d.Item)
	}
}

func resigning(t *testing.T) core.WorkItem {
	t.Helper()
	w := item(core.PhaseReady, core.StepResign)
	w.ApprovedSHA = "old"
	d := mustApply(t, w, Event{Kind: EventStepStarted, Time: time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)})
	return d.Item
}

func TestResignSuccessMovesTheHead(t *testing.T) {
	w := resigning(t)
	if w.Phase != core.PhaseRunning {
		t.Fatalf("phase = %s", w.Phase)
	}
	d := mustApply(t, w, Event{Kind: EventStepSucceeded, SHA: "d2d2d2d2"})
	if d.Item.HeadSHA != "d2d2d2d2" || d.Item.ApprovedSHA != "" || d.Item.Phase != core.PhaseWaitingCI || d.Item.Next != core.StepPrecheck {
		t.Fatalf("item = %+v", d.Item)
	}
	if d.Msg.Key != "audit.resigned" || d.Msg.Params["old"] != head || d.Msg.Params["new"] != "d2d2d2d" {
		t.Fatalf("audit = %+v", d.Msg)
	}
}

func TestResignFailureCallsTheOwnerWithoutTheOption(t *testing.T) {
	d := mustApply(t, resigning(t), Event{Kind: EventResignFailed, Reason: "the branch moved"})
	if d.Item.Phase != core.PhaseWaitingOwner || d.Item.CardReason != core.CardSignature || d.Item.Next != core.StepPrecheck {
		t.Fatalf("item = %+v", d.Item)
	}
	for _, o := range d.Actions[0].Options {
		if o.Key == core.OptionResign {
			t.Fatalf("the card offers the option again: %+v", d.Actions[0].Options)
		}
	}
	mustReject(t, item(core.PhaseWaitingCI, core.StepPrecheck), Event{Kind: EventResignFailed})
}

func TestAResignThatIsLostGoesBackToTheQueue(t *testing.T) {
	d := mustApply(t, resigning(t), Event{Kind: EventLeaseExpired, Reason: "gone"})
	if d.Item.Phase != core.PhaseReady || d.Item.Next != core.StepResign || d.Item.Attempts != 1 {
		t.Fatalf("item = %+v", d.Item)
	}
}
