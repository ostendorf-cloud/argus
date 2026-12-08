package store

import (
	"context"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/scheduler"
)

func TestOwnerLocaleIsEmptyUntilTheOwnerChoosesOne(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	if got, err := s.OwnerLocale(ctx); err != nil || got != "" {
		t.Fatalf("owner locale = %q, err = %v, want none", got, err)
	}
	if err := s.SetOwnerLocale(ctx, "de-DE"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.OwnerLocale(ctx); err != nil || got != "de-DE" {
		t.Fatalf("owner locale = %q, err = %v", got, err)
	}
	// The pause switch shares the row and keeps the language.
	if err := s.SetGlobalPause(ctx, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.OwnerLocale(ctx); got != "de-DE" {
		t.Fatalf("the pause switch changed the language to %q", got)
	}
}

func TestDatabaseRefusesALocaleThatIsNoLanguageAndRegion(t *testing.T) {
	s := newTestStore(t)
	for _, tag := range []string{"de", "de-de", "German", "de-DE\n", "x"} {
		if err := s.SetOwnerLocale(context.Background(), tag); err == nil {
			t.Errorf("tag %q was stored", tag)
		}
	}
}

func TestMessagesOfCardsAndAuditRowsRoundTrip(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	_, _, w := fixture(t, s)

	// A card that asks carries its message beside the English question.
	if _, err := s.Decide(ctx, w.ID, scheduler.Event{Kind: scheduler.EventAsked, Reason: "Tabs or spaces?"}); err != nil {
		t.Fatal(err)
	}
	cards, err := s.ListCards(ctx, false)
	if err != nil || len(cards) != 1 {
		t.Fatalf("cards = %+v, err = %v", cards, err)
	}
	if m := cards[0].Msg; m == nil || m.Key != "card.question" || m.Params["text"] != "Tabs or spaces?" ||
		cards[0].Question != "question from the agent: Tabs or spaces?" {
		t.Errorf("card = %+v", cards[0])
	}

	// Nested messages and lists survive the audit log.
	if err := s.AppendAudit(ctx, w.ID, "cleanup", "", "branch x deleted",
		core.NewMsg("audit.cleanup", "done", []any{core.NewMsg("cleanup.branchDeleted", "branch", "x")})); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendAudit(ctx, w.ID, "cleanup", "", "raw text", core.Msg{}); err != nil {
		t.Fatal(err)
	}
	audit, err := s.ListAudit(ctx, w.ID)
	if err != nil || len(audit) < 2 {
		t.Fatalf("audit = %+v, err = %v", audit, err)
	}
	withMsg, without := audit[len(audit)-2], audit[len(audit)-1]
	list, _ := withMsg.Msg.Params["done"].([]any)
	if withMsg.Msg == nil || len(list) != 1 || list[0].(map[string]any)["key"] != "cleanup.branchDeleted" {
		t.Errorf("message = %+v", withMsg.Msg)
	}
	if without.Msg != nil || without.Reason != "raw text" {
		t.Errorf("a row without a message = %+v", without)
	}
}
