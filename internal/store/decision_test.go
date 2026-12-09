package store

import (
	"context"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/db"
	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/scheduler"
)

func TestDecisionKindOfAnEvent(t *testing.T) {
	fixed := []CardOption{{Key: "continue", Label: "Continue"}, {Key: "cancel", Label: "Cancel the work item"}}
	session := []CardOption{{Label: "A"}, {Label: "B"}}
	tests := []struct {
		name    string
		event   scheduler.Event
		options []CardOption
		want    string
	}{
		{"fixed option", scheduler.Event{Kind: scheduler.EventOwnerAnswered, Reason: "Continue"}, fixed, api.DecisionRoutine},
		{"fixed option with spaces", scheduler.Event{Kind: scheduler.EventOwnerAnswered, Reason: " Continue "}, fixed, api.DecisionRoutine},
		{"free text on a fixed card", scheduler.Event{Kind: scheduler.EventOwnerAnswered, Reason: "Continue, but cut the scope"}, fixed, api.DecisionDecision},
		{"option of a session question", scheduler.Event{Kind: scheduler.EventOwnerAnswered, Reason: "A"}, session, api.DecisionDecision},
		{"free text of a question", scheduler.Event{Kind: scheduler.EventOwnerAnswered, Reason: "Use SQLite"}, nil, api.DecisionDecision},
		{"card without stored options", scheduler.Event{Kind: scheduler.EventOwnerAnswered, Reason: "Continue"}, nil, api.DecisionDecision},
		{"plan approved", scheduler.Event{Kind: scheduler.EventPlanApproved, Reason: "Approved"}, nil, api.DecisionRoutine},
		{"plan approved with edits", scheduler.Event{Kind: scheduler.EventPlanApproved, Reason: "Approved with edits", Edited: true}, nil, api.DecisionDecision},
		{"plan sent back", scheduler.Event{Kind: scheduler.EventPlanRejected, Reason: "split it"}, nil, api.DecisionDecision},
	}
	for _, tc := range tests {
		if got := decisionKind(tc.event, tc.options); got != tc.want {
			t.Errorf("%s: kind = %s, want %s", tc.name, got, tc.want)
		}
	}
}

// openCard puts a work item into waiting_owner with a card of the given reason and options.
func openCard(t *testing.T, s *Store, w core.WorkItem, reason core.CardReason, options []core.CardOption) CardInfo {
	t.Helper()
	ctx := context.Background()
	var d scheduler.Decision
	var err error
	switch reason {
	case core.CardQuestion:
		var names []string
		for _, o := range options {
			names = append(names, o.Label)
		}
		d, err = s.Decide(ctx, w.ID, scheduler.Event{Kind: scheduler.EventAsked, Reason: "Which one?", Options: names})
	default:
		d, err = s.Decide(ctx, w.ID, scheduler.Event{Kind: scheduler.EventOverBudget, Reason: "too big"})
	}
	if err != nil || d.Item.Phase != core.PhaseWaitingOwner {
		t.Fatalf("open the card: %+v, %v", d.Item, err)
	}
	cards, err := s.ListCardsOf(ctx, w.ID)
	if err != nil || len(cards) == 0 {
		t.Fatalf("cards: %+v, %v", cards, err)
	}
	return cards[len(cards)-1]
}

func startedItem(t *testing.T, s *Store, repo string) core.WorkItem {
	t.Helper()
	started := time.Now().UTC()
	w, err := s.CreateWorkItem(context.Background(), core.WorkItem{
		RepositoryID: repo, Title: "item", Phase: core.PhaseRunning, Next: core.StepImplement,
		StartedAt: &started, Limits: core.DefaultLimits(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func TestAnsweredCardsBecomeDecisionsOfTheRightKind(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	repo, _, _ := fixture(t, s)

	budget := startedItem(t, s, repo)
	card := openCard(t, s, budget, core.CardBudget, nil)
	if _, err := s.AnswerCard(ctx, card.ID, "Continue"); err != nil {
		t.Fatal(err)
	}

	typed := startedItem(t, s, repo)
	card = openCard(t, s, typed, core.CardBudget, nil)
	if _, err := s.AnswerCard(ctx, card.ID, "Continue, but cut the scope"); err != nil {
		t.Fatal(err)
	}

	chosen := startedItem(t, s, repo)
	card = openCard(t, s, chosen, core.CardQuestion, []core.CardOption{{Label: "SQLite"}, {Label: "PostgreSQL"}})
	if _, err := s.AnswerCard(ctx, card.ID, "PostgreSQL"); err != nil {
		t.Fatal(err)
	}

	all, err := s.ListDecisions(ctx, DecisionFilter{})
	if err != nil || len(all) != 3 {
		t.Fatalf("decisions: %+v, %v", all, err)
	}
	kinds := map[string]string{}
	for _, d := range all {
		kinds[d.Answer] = d.Kind
		if d.RepositoryID != repo {
			t.Errorf("repository of %q = %q", d.Answer, d.RepositoryID)
		}
	}
	want := map[string]string{
		"Continue":                    api.DecisionRoutine,
		"Continue, but cut the scope": api.DecisionDecision,
		"PostgreSQL":                  api.DecisionDecision,
	}
	for answer, kind := range want {
		if kinds[answer] != kind {
			t.Errorf("kind of %q = %q, want %q", answer, kinds[answer], kind)
		}
	}

	routine, err := s.ListDecisions(ctx, DecisionFilter{Kinds: []string{api.DecisionRoutine}})
	if err != nil || len(routine) != 1 || routine[0].Answer != "Continue" || routine[0].CardReason != string(core.CardBudget) {
		t.Fatalf("routine decisions: %+v, %v", routine, err)
	}
	real, err := s.ListDecisions(ctx, DecisionFilter{Kinds: []string{api.DecisionDecision, api.DecisionADR}, Query: "postgresql"})
	if err != nil || len(real) != 1 || real[0].Answer != "PostgreSQL" {
		t.Fatalf("decisions of the decision kind: %+v, %v", real, err)
	}
	other, err := s.ListDecisions(ctx, DecisionFilter{RepositoryID: "missing"})
	if err != nil || len(other) != 0 {
		t.Fatalf("decisions of another repository: %+v, %v", other, err)
	}

	// The card knows the kind of its decision. The brief reads it.
	cards, err := s.ListCardsOf(ctx, budget.ID)
	if err != nil || len(cards) != 1 || cards[0].DecisionKind != api.DecisionRoutine {
		t.Fatalf("cards of the budget item: %+v, %v", cards, err)
	}
}

func TestPlanEditsMakeTheApprovalADecision(t *testing.T) {
	f := newPlanFix(t)
	ctx := context.Background()
	p := planOf(slice("a"))
	f.planned(t, p)
	// The owner accepted an edited concept: not routine, though the slices are untouched.
	if _, err := f.s.ApprovePlan(ctx, f.item.ID, PlanDecision{Round: 1, Plan: p, Bodies: bodiesOf(p), Rewrote: true}); err != nil {
		t.Fatal(err)
	}
	decisions, err := f.s.ListDecisions(ctx, DecisionFilter{})
	if err != nil || len(decisions) != 1 || decisions[0].Kind != api.DecisionDecision || decisions[0].Answer != "Approved with edits" {
		t.Fatalf("decisions: %+v, %v", decisions, err)
	}
}

// indexOfMigration returns the index of the migration whose number is prefix.
func indexOfMigration(t *testing.T, migs []migration, prefix string) int {
	t.Helper()
	for i, m := range migs {
		if m.Version[:4] == prefix {
			return i
		}
	}
	t.Fatalf("no migration %s", prefix)
	return -1
}

// beforeUsers returns the migrations up to 0013. Migration 0014 deletes all data, so a test of
// an older migration with data stops in front of it.
func beforeUsers(t *testing.T, migs []migration) []migration {
	t.Helper()
	return migs[:indexOfMigration(t, migs, "0014")]
}

func TestMigrationBackfillsTheKindOfOldDecisions(t *testing.T) {
	d := newTestDB(t)
	s := d.Workspace(DefaultWorkspaceID)
	ctx := context.Background()
	if _, err := s.pool.Exec(ctx, `DROP SCHEMA public CASCADE; CREATE SCHEMA public`); err != nil {
		t.Fatal(err)
	}
	migs, err := loadMigrations(db.Migrations, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	last := indexOfMigration(t, migs, "0012")
	if err := d.applyMigrations(ctx, migs[:last]); err != nil {
		t.Fatal(err)
	}
	// Not CreateRepository: it names columns of later migrations.
	var repo string
	if err := s.pool.QueryRow(ctx, `INSERT INTO repository (workspace_id, name) VALUES ($1, 'ostendorf-cloud/argus') RETURNING id`,
		DefaultWorkspaceID).Scan(&repo); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, `INSERT INTO work_item (id, workspace_id, repository_id, title, phase, next_step,
			max_changed_lines, max_context_tokens, max_rework_rounds, max_attempts, max_ci_reruns)
		VALUES ('old', 'default', $1, 'old item', 'ready', 'implement', 5000, 150000, 5, 3, 1)`, repo); err != nil {
		t.Fatal(err)
	}
	const fixed = `[{"key":"continue","label":"Continue"},{"key":"cancel","label":"Cancel the work item"}]`
	rows := []struct {
		id, reason, options, answer string
	}{
		{"c1", "budget", fixed, "Continue"},
		{"c2", "budget", "[]", "Continue"},
		{"c3", "budget", fixed, "Continue, with a smaller plan"},
		{"c4", "question", `[{"key":"","label":"A"}]`, "A"},
		{"c5", "question", "[]", "Use SQLite"},
		{"c6", "plan_gate", "[]", "Approved"},
		{"c7", "plan_gate", "[]", "Approved with edits"},
		{"c8", "plan_gate", "[]", "split the plan"},
		{"c9", "commit_signature", `[{"key":"recheck","label":"I registered the key, check again"}]`, "I registered the key, check again"},
		{"c10", "question", "[]", "Continue"},
	}
	for _, r := range rows {
		if _, err := s.pool.Exec(ctx, `INSERT INTO card (id, workspace_id, work_item_id, reason, question, options, answer, answered_at)
			VALUES ($1, 'default', 'old', $2, 'q', $3::jsonb, $4, now())`, r.id, r.reason, r.options, r.answer); err != nil {
			t.Fatalf("card %s: %v", r.id, err)
		}
		if _, err := s.pool.Exec(ctx, `INSERT INTO decision (id, workspace_id, repository_id, work_item_id, card_id, question, answer)
			VALUES ('d-' || $1, 'default', $2, 'old', $1, 'q', $3)`, r.id, repo, r.answer); err != nil {
			t.Fatalf("decision %s: %v", r.id, err)
		}
	}
	if err := d.applyMigrations(ctx, beforeUsers(t, migs)); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"c1": api.DecisionRoutine, "c2": api.DecisionRoutine, "c3": api.DecisionDecision, "c4": api.DecisionDecision,
		"c5": api.DecisionDecision, "c6": api.DecisionRoutine, "c7": api.DecisionDecision, "c8": api.DecisionDecision,
		"c9": api.DecisionRoutine,
		// A question card that happens to be answered "Continue" is a free text answer.
		"c10": api.DecisionDecision,
	}
	for _, r := range rows {
		var kind string
		if err := s.pool.QueryRow(ctx, `SELECT kind FROM decision WHERE id = 'd-' || $1`, r.id).Scan(&kind); err != nil {
			t.Fatal(err)
		}
		if kind != want[r.id] {
			t.Errorf("%s (%s, %q): kind = %s, want %s", r.id, r.reason, r.answer, kind, want[r.id])
		}
	}
}
