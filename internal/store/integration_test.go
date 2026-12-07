package store

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/scheduler"
)

const envURL = "ARGUS_TEST_DATABASE_URL"

// newTestStore connects to the test database, wipes all data and migrates again.
// The database must be disposable: the test drops the public schema.
func newTestStore(t *testing.T) *Store {
	t.Helper()
	url := os.Getenv(envURL)
	if url == "" {
		t.Skipf("%s is not set, skipping the PostgreSQL integration tests", envURL)
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, `DROP SCHEMA public CASCADE; CREATE SCHEMA public`); err != nil {
		t.Fatal(err)
	}
	s := New(pool, "")
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	return s
}

// fixture creates a repository, a device that may work on it and a ready work item.
func fixture(t *testing.T, s *Store) (repo, device string, w core.WorkItem) {
	t.Helper()
	ctx := context.Background()
	repo, err := s.CreateRepository(ctx, "ostendorf-cloud/argus")
	if err != nil {
		t.Fatal(err)
	}
	device, err = s.CreateDevice(ctx, NewDevice{Name: "mac", PublicKey: []byte("key"), Slots: 2, Repositories: []string{repo}})
	if err != nil {
		t.Fatal(err)
	}
	w, err = s.CreateWorkItem(ctx, core.WorkItem{
		RepositoryID: repo, Title: "first", Priority: core.PriorityHigh,
		Phase: core.PhaseRunning, Next: core.StepImplement, PlannedPaths: []string{"internal/store"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return repo, device, w
}

func TestMigrateIsIdempotent(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	var n int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM schema_migrations`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("schema_migrations rows = %d, err = %v, want 1", n, err)
	}
}

func TestWorkItemRoundTrip(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	_, _, w := fixture(t, s)

	got, err := s.GetWorkItem(ctx, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "first" || got.Priority != core.PriorityHigh || got.Limits != core.DefaultLimits() ||
		len(got.PlannedPaths) != 1 || got.PlannedPaths[0] != "internal/store" || got.WorkspaceID != DefaultWorkspaceID {
		t.Fatalf("unexpected work item: %+v", got)
	}
	if _, err := s.GetWorkItem(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}

	done := w
	done.ID = ""
	done.Phase = core.PhaseDone
	if _, err := s.CreateWorkItem(ctx, done); err != nil {
		t.Fatal(err)
	}
	open, err := s.ListOpenWorkItems(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 1 || open[0].ID != w.ID {
		t.Fatalf("open items = %+v, want only %s", open, w.ID)
	}
}

func TestWorkItemRoundTripAllFields(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	repo, _, _ := fixture(t, s)

	created := time.Date(2026, 12, 7, 8, 0, 0, 0, time.UTC)
	started := created.Add(time.Hour)
	in := core.WorkItem{
		ID: "wi-1", RepositoryID: repo, Title: "all fields", Priority: core.PriorityLow,
		Phase: core.PhaseWaitingOwner, Next: core.StepReview, PlannedPaths: []string{"a", "b/c"},
		ReworkRounds: 2, Attempts: 1, CIReruns: 1, CIUnavailable: 3, Ready: true,
		HeadSHA: "1111111111111111111111111111111111111111", ApprovedSHA: "2222222222222222222222222222222222222222",
		CardReason: core.CardUnavailable, Paused: true, CreatedAt: created, StartedAt: &started,
		Limits: core.Limits{MaxChangedLines: 1, MaxContextTokens: 2, MaxReworkRounds: 3, MaxAttempts: 4, MaxCIReruns: 5},
	}
	created1, err := s.CreateWorkItem(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.GetWorkItem(ctx, "wi-1")
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range []core.WorkItem{created1, got} {
		assertWorkItem(t, g, in)
	}

	// SaveDecision writes every scheduler-owned field back.
	next := got
	next.Phase = core.PhaseReady
	next.Ready = false
	next.CIUnavailable = 0
	next.HeadSHA = "3333333333333333333333333333333333333333"
	next.ApprovedSHA = ""
	next.CardReason = ""
	next.Attempts = 0
	ev := scheduler.Event{Kind: scheduler.EventHeadMoved, SHA: next.HeadSHA, Time: created.Add(2 * time.Hour)}
	d := scheduler.Decision{Item: next, Reason: "head moved", Actions: []scheduler.Action{
		{Kind: scheduler.ActionRunPrechecks, SHA: next.HeadSHA, Reason: "new head"},
	}}
	if _, err := s.SaveDecision(ctx, ev, d); err != nil {
		t.Fatal(err)
	}
	saved, err := s.GetWorkItem(ctx, "wi-1")
	if err != nil {
		t.Fatal(err)
	}
	assertWorkItem(t, saved, next)

	rows, err := s.pool.Query(ctx, `SELECT event, sha, at FROM audit_log WHERE work_item_id = 'wi-1' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var events []string
	for rows.Next() {
		var event, sha string
		var at time.Time
		if err := rows.Scan(&event, &sha, &at); err != nil {
			t.Fatal(err)
		}
		if sha != next.HeadSHA || !at.Equal(ev.Time) {
			t.Errorf("audit %s: sha = %q at = %v", event, sha, at)
		}
		events = append(events, event)
	}
	if len(events) != 2 || events[0] != "head_moved" || events[1] != "action:run_prechecks" {
		t.Fatalf("audit events = %v", events)
	}
}

func assertWorkItem(t *testing.T, got, want core.WorkItem) {
	t.Helper()
	if got.WorkspaceID != DefaultWorkspaceID {
		t.Errorf("workspace = %q", got.WorkspaceID)
	}
	if got.ID != want.ID || got.RepositoryID != want.RepositoryID || got.Title != want.Title ||
		got.Priority != want.Priority || got.Phase != want.Phase || got.Next != want.Next ||
		got.ReworkRounds != want.ReworkRounds || got.Attempts != want.Attempts ||
		got.CIReruns != want.CIReruns || got.CIUnavailable != want.CIUnavailable ||
		got.Ready != want.Ready || got.HeadSHA != want.HeadSHA || got.ApprovedSHA != want.ApprovedSHA ||
		got.CardReason != want.CardReason || got.Paused != want.Paused || got.Limits != want.Limits {
		t.Errorf("work item mismatch:\n got  %+v\n want %+v", got, want)
	}
	if strings.Join(got.PlannedPaths, ",") != strings.Join(want.PlannedPaths, ",") {
		t.Errorf("planned paths = %v, want %v", got.PlannedPaths, want.PlannedPaths)
	}
	if !got.CreatedAt.Equal(want.CreatedAt) {
		t.Errorf("created at = %v, want %v", got.CreatedAt, want.CreatedAt)
	}
	if (got.StartedAt == nil) != (want.StartedAt == nil) || got.StartedAt != nil && !got.StartedAt.Equal(*want.StartedAt) {
		t.Errorf("started at = %v, want %v", got.StartedAt, want.StartedAt)
	}
}

func TestSaveDecisionIsOneTransaction(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	_, _, w := fixture(t, s)

	ev := scheduler.Event{Kind: scheduler.EventAsked, Reason: "which database?"}
	d, err := scheduler.Apply(w, ev)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := s.SaveDecision(ctx, ev, d)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 {
		t.Fatalf("opened %d cards, want 1", len(ids))
	}
	got, _ := s.GetWorkItem(ctx, w.ID)
	if got.Phase != core.PhaseWaitingOwner {
		t.Fatalf("phase = %s, want waiting_owner", got.Phase)
	}
	var question string
	if err := s.pool.QueryRow(ctx, `SELECT question FROM card WHERE id = $1`, ids[0]).Scan(&question); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(question, "which database?") {
		t.Fatalf("question = %q", question)
	}
	var audit int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE work_item_id = $1 AND event = 'asked'`, w.ID).Scan(&audit); err != nil || audit != 1 {
		t.Fatalf("audit rows = %d, err = %v", audit, err)
	}

	// A decision for an unknown item must leave nothing behind.
	bad := d
	bad.Item.ID = "missing"
	if _, err := s.SaveDecision(ctx, ev, bad); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	var cards int
	_ = s.pool.QueryRow(ctx, `SELECT count(*) FROM card`).Scan(&cards)
	if cards != 1 {
		t.Fatalf("cards = %d, want 1", cards)
	}
}

func TestAuditLogIsAppendOnly(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	_, _, w := fixture(t, s)
	if _, err := s.SaveDecision(ctx, scheduler.Event{Kind: scheduler.EventCI}, scheduler.Decision{Item: w, Reason: "x"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, `UPDATE audit_log SET reason = 'changed'`); err == nil {
		t.Fatal("update of audit_log must fail")
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM audit_log`); err == nil {
		t.Fatal("delete from audit_log must fail")
	}
}

func TestRunLeaseHeartbeatAndFinish(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	_, device, w := fixture(t, s)

	base := time.Date(2026, 12, 7, 8, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return base }
	run, err := s.CreateRun(ctx, w.ID, core.StepImplement, device, "sess-1", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if !run.StartedAt.Equal(base) {
		t.Fatalf("run started_at = %v, want %v", run.StartedAt, base)
	}
	// The scheduler owns the work item: CreateRun leaves StartedAt and the phase alone.
	if got, _ := s.GetWorkItem(ctx, w.ID); got.StartedAt != nil || got.Phase != w.Phase {
		t.Fatalf("CreateRun changed the work item: %+v", got)
	}
	if _, err := s.CreateRun(ctx, "missing", core.StepImplement, device, "", time.Minute); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound for an unknown work item, got %v", err)
	}

	expired, _ := s.ExpiredRuns(ctx, base.Add(30*time.Second))
	if len(expired) != 0 {
		t.Fatalf("expired too early: %+v", expired)
	}
	expired, _ = s.ExpiredRuns(ctx, base.Add(2*time.Minute))
	if len(expired) != 1 || expired[0].ID != run.ID {
		t.Fatalf("expired = %+v, want run %s", expired, run.ID)
	}

	s.now = func() time.Time { return base.Add(90 * time.Second) }
	if err := s.Heartbeat(ctx, run.ID, "", time.Minute); err != nil {
		t.Fatal(err)
	}
	expired, _ = s.ExpiredRuns(ctx, base.Add(2*time.Minute))
	if len(expired) != 0 {
		t.Fatalf("heartbeat did not extend the lease: %+v", expired)
	}

	// A running run makes its device busy.
	s.OnlineWindow = time.Hour
	if err := s.TouchDevice(ctx, device); err != nil {
		t.Fatal(err)
	}
	devs, err := s.ListDevices(ctx, base.Add(2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(devs) != 1 || devs[0].Busy != 1 || devs[0].Slots != 2 || !devs[0].Online || devs[0].Free() != 1 {
		t.Fatalf("devices = %+v", devs)
	}

	usage := Usage{InputTokens: 10, OutputTokens: 20, CacheReadTokens: 30, CacheCreationTokens: 40, EstimatedCostUSD: 1.234567, WallSeconds: 12.5}
	if err := s.FinishRun(ctx, run.ID, RunSucceeded, usage); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != RunSucceeded || got.Usage != usage || got.FinishedAt == nil {
		t.Fatalf("run = %+v", got)
	}
	if err := s.FinishRun(ctx, run.ID, RunFailed, Usage{}); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("second finish: want ErrNotRunning, got %v", err)
	}
	if err := s.Heartbeat(ctx, run.ID, "", time.Minute); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("heartbeat after finish: want ErrNotRunning, got %v", err)
	}
	devs, _ = s.ListDevices(ctx, base.Add(2*time.Minute))
	if devs[0].Busy != 0 {
		t.Fatalf("busy = %d after finish, want 0", devs[0].Busy)
	}
}

func TestDeviceOnlineAndRevoked(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	_, device, _ := fixture(t, s)
	now := time.Now()

	devs, _ := s.ListDevices(ctx, now)
	if devs[0].Online {
		t.Fatal("a device never seen must be offline")
	}
	if err := s.TouchDevice(ctx, device); err != nil {
		t.Fatal(err)
	}
	devs, _ = s.ListDevices(ctx, now)
	if !devs[0].Online || devs[0].Repositories == nil || len(devs[0].Repositories) != 1 {
		t.Fatalf("devices = %+v", devs)
	}
	if err := s.RevokeDevice(ctx, device); err != nil {
		t.Fatal(err)
	}
	devs, _ = s.ListDevices(ctx, now)
	if !devs[0].Revoked || devs[0].Free() != 0 {
		t.Fatalf("devices = %+v", devs)
	}
}

func TestAnswerCardStoresDecision(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	_, _, w := fixture(t, s)

	ev := scheduler.Event{Kind: scheduler.EventAsked, Reason: "use pgx?"}
	d, _ := scheduler.Apply(w, ev)
	ids, err := s.SaveDecision(ctx, ev, d)
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.AnswerCard(ctx, ids[0], "yes, pgx v5")
	if err != nil {
		t.Fatal(err)
	}
	if res.WorkItemID != w.ID || res.DecisionID == "" {
		t.Fatalf("result = %+v", res)
	}
	var answer string
	if err := s.pool.QueryRow(ctx, `SELECT answer FROM decision WHERE card_id = $1`, ids[0]).Scan(&answer); err != nil || answer != "yes, pgx v5" {
		t.Fatalf("decision answer = %q, err = %v", answer, err)
	}
	if _, err := s.AnswerCard(ctx, ids[0], "again"); !errors.Is(err, ErrAlreadyAnswered) {
		t.Fatalf("want ErrAlreadyAnswered, got %v", err)
	}
	if _, err := s.AnswerCard(ctx, "missing", "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}

	// The scheduler continues from the stored state.
	loaded, _ := s.GetWorkItem(ctx, w.ID)
	next, err := scheduler.Apply(loaded, scheduler.Event{Kind: scheduler.EventOwnerAnswered})
	if err != nil || next.Item.Phase != core.PhaseReady {
		t.Fatalf("after answer: %+v, err = %v", next.Item.Phase, err)
	}
}

func TestConceptAndPauses(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	repo, _, w := fixture(t, s)

	if text, err := s.GetConcept(ctx, repo); err != nil || text != "" {
		t.Fatalf("concept = %q, err = %v", text, err)
	}
	if err := s.SetConcept(ctx, repo, "# Concept"); err != nil {
		t.Fatal(err)
	}
	if text, _ := s.GetConcept(ctx, repo); text != "# Concept" {
		t.Fatalf("concept = %q", text)
	}
	if err := s.SetConcept(ctx, "missing", "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}

	if err := s.SetGlobalPause(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRepositoryPause(ctx, repo, true); err != nil {
		t.Fatal(err)
	}
	if err := s.SetWorkItemPause(ctx, w.ID, true); err != nil {
		t.Fatal(err)
	}
	p, err := s.Pauses(ctx)
	if err != nil || !p.Global || !p.Repositories[repo] {
		t.Fatalf("pauses = %+v, err = %v", p, err)
	}
	if got, _ := s.GetWorkItem(ctx, w.ID); !got.Paused {
		t.Fatal("work item must be paused")
	}
}
