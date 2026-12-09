package store

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ostendorf-cloud/argus/db"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/precheck"
	"github.com/ostendorf-cloud/argus/internal/scheduler"
	"github.com/ostendorf-cloud/argus/internal/secretbox"
)

const envURL = "ARGUS_TEST_DATABASE_URL"

// missingURLIsFailure reports whether a missing database URL fails the test.
// CI sets the variable CI, and a renamed URL variable must not turn the tests into skips.
func missingURLIsFailure(ci string) bool { return ci != "" }

// newTestStore returns the store of the default workspace of a fresh test database.
func newTestStore(t *testing.T) *Store {
	t.Helper()
	return newTestDB(t).Workspace(DefaultWorkspaceID)
}

// testPool connects to the test database and wipes all data. It does not migrate.
// The database must be disposable: the test drops the public schema.
func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv(envURL)
	if url == "" {
		if missingURLIsFailure(os.Getenv("CI")) {
			t.Fatalf("%s is not set in CI, the PostgreSQL integration tests must run", envURL)
		}
		t.Skipf("%s is not set, skipping the PostgreSQL integration tests", envURL)
	}
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(cfg.ConnConfig.Database, "_test") {
		t.Fatalf("%s names database %q, the tests drop the schema and need a name ending in _test",
			envURL, cfg.ConnConfig.Database)
	}
	ctx := context.Background()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, `DROP SCHEMA public CASCADE; CREATE SCHEMA public`); err != nil {
		t.Fatal(err)
	}
	return pool
}

// DefaultWorkspaceID is the workspace newTestDB creates for the tests. No user belongs to it.
const DefaultWorkspaceID = "default"

// testBox is the vault key of the tests. It is a fake value.
func testBox(t *testing.T, key byte, old ...byte) *secretbox.Box {
	t.Helper()
	var olds [][]byte
	for _, o := range old {
		olds = append(olds, bytes.Repeat([]byte{o}, 32))
	}
	b, err := secretbox.New(bytes.Repeat([]byte{key}, 32), olds...)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// newTestDB connects to the test database, wipes all data, migrates again and creates the
// workspace DefaultWorkspaceID. The database has a vault key.
func newTestDB(t *testing.T) *DB {
	t.Helper()
	d := NewDB(testPool(t))
	d.SetVault(testBox(t, 1))
	ctx := context.Background()
	if err := d.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	// Like the workspace of an old install: a settings row and no step settings.
	for _, q := range []string{
		`INSERT INTO workspace (id, name) VALUES ('` + DefaultWorkspaceID + `', 'default')`,
		`INSERT INTO settings (workspace_id) VALUES ('` + DefaultWorkspaceID + `')`,
	} {
		if _, err := d.pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	return d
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
	d := newTestDB(t)
	s := d.Workspace(DefaultWorkspaceID)
	ctx := context.Background()
	if err := d.Migrate(ctx); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	migs, err := loadMigrations(db.Migrations, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM schema_migrations`).Scan(&n); err != nil || n != len(migs) {
		t.Fatalf("schema_migrations rows = %d, err = %v, want %d", n, err, len(migs))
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

	// Decide writes every scheduler-owned field back. The expected state comes from Apply.
	ev := scheduler.Event{Kind: scheduler.EventOwnerAnswered, SHA: in.HeadSHA, Time: created.Add(2 * time.Hour)}
	want, err := scheduler.Apply(got, ev)
	if err != nil {
		t.Fatal(err)
	}
	d, err := s.Decide(ctx, "wi-1", ev)
	if err != nil {
		t.Fatal(err)
	}
	assertWorkItem(t, d.Item, want.Item)
	saved, err := s.GetWorkItem(ctx, "wi-1")
	if err != nil {
		t.Fatal(err)
	}
	assertWorkItem(t, saved, want.Item)
	if saved.CardReason != "" || saved.Ready != true || saved.Attempts != 0 {
		t.Errorf("the answer must clear the card reason and keep ready: %+v", saved)
	}
	var event, sha string
	var at time.Time
	if err := s.pool.QueryRow(ctx, `SELECT event, sha, at FROM audit_log WHERE work_item_id = 'wi-1'`).Scan(&event, &sha, &at); err != nil {
		t.Fatal(err)
	}
	if event != "owner_answered" || sha != ev.SHA || !at.Equal(ev.Time) {
		t.Errorf("audit row = %s %q %v", event, sha, at)
	}
}

func TestDecideLogsActionsWithSHA(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	repo, _, _ := fixture(t, s)
	w, err := s.CreateWorkItem(ctx, core.WorkItem{
		RepositoryID: repo, Title: "ci", Phase: core.PhaseWaitingCI, Next: core.StepPrecheck, HeadSHA: "abc",
	})
	if err != nil {
		t.Fatal(err)
	}
	d, err := s.Decide(ctx, w.ID, scheduler.Event{Kind: scheduler.EventCI, Gate: core.GateGreen, SHA: "abc"})
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Actions) != 1 || d.Actions[0].Kind != scheduler.ActionRunPrechecks || d.Actions[0].SHA != "abc" {
		t.Fatalf("actions = %+v", d.Actions)
	}
	var sha string
	if err := s.pool.QueryRow(ctx, `SELECT sha FROM audit_log WHERE work_item_id = $1 AND event = 'action:run_prechecks'`, w.ID).Scan(&sha); err != nil || sha != "abc" {
		t.Fatalf("action audit sha = %q, err = %v", sha, err)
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
	if !got.CreatedAt.Equal(want.CreatedAt) || got.CreatedAt.Location() != time.UTC {
		t.Errorf("created at = %v, want %v in UTC", got.CreatedAt, want.CreatedAt)
	}
	if (got.StartedAt == nil) != (want.StartedAt == nil) || got.StartedAt != nil && !got.StartedAt.Equal(*want.StartedAt) {
		t.Errorf("started at = %v, want %v", got.StartedAt, want.StartedAt)
	}
}

func TestDecideWritesItemCardAndAudit(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	_, _, w := fixture(t, s)

	d, err := s.Decide(ctx, w.ID, scheduler.Event{Kind: scheduler.EventAsked, Reason: "which database?"})
	if err != nil {
		t.Fatal(err)
	}
	if d.Item.Phase != core.PhaseWaitingOwner {
		t.Fatalf("decision phase = %s", d.Item.Phase)
	}
	got, _ := s.GetWorkItem(ctx, w.ID)
	if got.Phase != core.PhaseWaitingOwner || got.CardReason != core.CardQuestion {
		t.Fatalf("stored item = %+v", got)
	}
	var reason, question string
	if err := s.pool.QueryRow(ctx, `SELECT reason, question FROM card WHERE work_item_id = $1`, w.ID).Scan(&reason, &question); err != nil {
		t.Fatal(err)
	}
	if reason != string(core.CardQuestion) || !strings.Contains(question, "which database?") {
		t.Fatalf("card reason = %q, question = %q", reason, question)
	}
	var audit int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE work_item_id = $1 AND event = 'asked'`, w.ID).Scan(&audit); err != nil || audit != 1 {
		t.Fatalf("audit rows = %d, err = %v", audit, err)
	}
	if _, err := s.Decide(ctx, "missing", scheduler.Event{Kind: scheduler.EventAsked}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestDecideReturnsApplyErrorUnchangedAndWritesNothing(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	_, _, w := fixture(t, s)

	// A running item cannot be triaged.
	ev := scheduler.Event{Kind: scheduler.EventTriaged}
	_, want := scheduler.Apply(w, ev)
	if want == nil {
		t.Fatal("test premise: Apply must reject the event")
	}
	_, err := s.Decide(ctx, w.ID, ev)
	if err == nil || err.Error() != want.Error() {
		t.Fatalf("err = %v, want %v", err, want)
	}
	var audit int
	_ = s.pool.QueryRow(ctx, `SELECT count(*) FROM audit_log`).Scan(&audit)
	if audit != 0 {
		t.Fatalf("audit rows = %d, want 0", audit)
	}
}

func TestDecideRollsBackAfterRealWrites(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	_, _, w := fixture(t, s)

	// An open card exists already, so the card insert at the end of Decide violates the
	// unique index. The item update and the audit row before it must disappear.
	if _, err := s.pool.Exec(ctx, `INSERT INTO card (workspace_id, work_item_id, reason, question)
		VALUES ('default', $1, 'question', 'old')`, w.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Decide(ctx, w.ID, scheduler.Event{Kind: scheduler.EventAsked, Reason: "new"}); !errors.Is(err, ErrCardOpen) {
		t.Fatalf("want ErrCardOpen for a second open card, got %v", err)
	}
	got, _ := s.GetWorkItem(ctx, w.ID)
	if got.Phase != w.Phase || got.CardReason != "" {
		t.Fatalf("item changed despite the rollback: %+v", got)
	}
	var audit, cards int
	_ = s.pool.QueryRow(ctx, `SELECT count(*) FROM audit_log`).Scan(&audit)
	_ = s.pool.QueryRow(ctx, `SELECT count(*) FROM card`).Scan(&cards)
	if audit != 0 || cards != 1 {
		t.Fatalf("audit rows = %d, cards = %d, want 0 and 1", audit, cards)
	}
}

func TestDecideLosesNoConcurrentUpdate(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	repo, _, _ := fixture(t, s)

	for i := 0; i < 25; i++ {
		w, err := s.CreateWorkItem(ctx, core.WorkItem{RepositoryID: repo, Title: "race", Phase: core.PhaseRunning, Next: core.StepImplement})
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		errs := make([]error, 2)
		wg.Add(2)
		go func() {
			defer wg.Done()
			errs[0] = s.SetWorkItemPause(ctx, w.ID, true)
		}()
		go func() {
			defer wg.Done()
			_, errs[1] = s.Decide(ctx, w.ID, scheduler.Event{Kind: scheduler.EventAsked, Reason: "q"})
		}()
		wg.Wait()
		if errs[0] != nil || errs[1] != nil {
			t.Fatalf("round %d: pause err = %v, decide err = %v", i, errs[0], errs[1])
		}
		got, _ := s.GetWorkItem(ctx, w.ID)
		if !got.Paused || got.Phase != core.PhaseWaitingOwner {
			t.Fatalf("round %d: lost update, paused = %v, phase = %s", i, got.Paused, got.Phase)
		}
	}

	// Two decisions on one item apply one after the other: the second sees the first.
	w, err := s.CreateWorkItem(ctx, core.WorkItem{RepositoryID: repo, Title: "two", Phase: core.PhaseRunning, Next: core.StepImplement})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, errs[0] = s.Decide(ctx, w.ID, scheduler.Event{Kind: scheduler.EventAsked, Reason: "q"})
	}()
	go func() {
		defer wg.Done()
		_, errs[1] = s.Decide(ctx, w.ID, scheduler.Event{Kind: scheduler.EventCancelled})
	}()
	wg.Wait()
	got, _ := s.GetWorkItem(ctx, w.ID)
	if errs[1] != nil && errs[0] != nil {
		t.Fatalf("both decisions failed: %v, %v", errs[0], errs[1])
	}
	// Cancel is always valid, so it always wins: either it ran last, or it ran first and
	// the question was rejected on the cancelled item.
	if got.Phase != core.PhaseCancelled {
		t.Fatalf("phase = %s, want cancelled (errors %v, %v)", got.Phase, errs[0], errs[1])
	}
}

func TestAuditLogIsAppendOnly(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	_, _, w := fixture(t, s)
	if _, err := s.Decide(ctx, w.ID, scheduler.Event{Kind: scheduler.EventAsked, Reason: "x"}); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{`UPDATE audit_log SET reason = 'changed'`, `DELETE FROM audit_log`, `TRUNCATE audit_log`} {
		_, err := s.pool.Exec(ctx, stmt)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Message != "audit_log is append only" {
			t.Errorf("%s: want the append only trigger error, got %v", stmt, err)
		}
	}
	var n int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM audit_log`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("audit rows = %d, err = %v, want 1", n, err)
	}
}

func TestRunLeaseHeartbeatAndFinish(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	_, device, w := fixture(t, s)

	run, err := s.CreateRun(ctx, w.ID, core.StepImplement, device, "sess-1", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if run.StartedAt.Location() != time.UTC || run.LeaseExpiresAt.Sub(run.StartedAt) < 59*time.Second ||
		run.LeaseExpiresAt.Sub(run.StartedAt) > 61*time.Second {
		t.Fatalf("run times = %v, lease until %v", run.StartedAt, run.LeaseExpiresAt)
	}
	// The scheduler owns the work item: CreateRun leaves StartedAt and the phase alone.
	if got, _ := s.GetWorkItem(ctx, w.ID); got.StartedAt != nil || got.Phase != w.Phase {
		t.Fatalf("CreateRun changed the work item: %+v", got)
	}
	if _, err := s.CreateRun(ctx, "missing", core.StepImplement, device, "", time.Minute); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound for an unknown work item, got %v", err)
	}

	expired, err := s.ExpiredRuns(ctx)
	if err != nil || len(expired) != 0 {
		t.Fatalf("expired too early: %+v, err = %v", expired, err)
	}
	// Write the expiry directly instead of moving a clock.
	setExpiry := func(interval string) {
		t.Helper()
		if _, err := s.pool.Exec(ctx, `UPDATE run SET lease_expires_at = now() + $2::interval WHERE id = $1`, run.ID, interval); err != nil {
			t.Fatal(err)
		}
	}
	setExpiry("-1 minute")
	expired, _ = s.ExpiredRuns(ctx)
	if len(expired) != 1 || expired[0].ID != run.ID {
		t.Fatalf("expired = %+v, want run %s", expired, run.ID)
	}

	// An expired run is not revived, and another device cannot extend a lease.
	if err := s.Heartbeat(ctx, run.ID, device, "", time.Minute); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("heartbeat of an expired run: want ErrNotRunning, got %v", err)
	}
	setExpiry("10 seconds")
	if err := s.Heartbeat(ctx, run.ID, "other-device", "", time.Minute); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("heartbeat of another device: want ErrNotRunning, got %v", err)
	}
	if err := s.Heartbeat(ctx, run.ID, device, "sess-2", time.Hour); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetRun(ctx, run.ID); got.SessionID != "sess-2" || got.LeaseExpiresAt.Before(time.Now().Add(50*time.Minute)) {
		t.Fatalf("heartbeat did not extend the lease: %+v", got)
	}
	expired, _ = s.ExpiredRuns(ctx)
	if len(expired) != 0 {
		t.Fatalf("heartbeat did not extend the lease: %+v", expired)
	}

	// A running run makes its device busy.
	s.OnlineWindow = time.Hour
	if err := s.TouchDevice(ctx, device); err != nil {
		t.Fatal(err)
	}
	devs, err := s.ListDevices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(devs) != 1 || devs[0].Busy != 1 || devs[0].Slots != 2 || !devs[0].Online || devs[0].Free() != 1 {
		t.Fatalf("devices = %+v", devs)
	}

	usage := Usage{InputTokens: 10, OutputTokens: 20, CacheReadTokens: 30, CacheCreationTokens: 40, EstimatedCostUSD: 1.234567, WallSeconds: 12.5, CostKind: CostEstimated}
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
	if err := s.Heartbeat(ctx, run.ID, device, "", time.Minute); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("heartbeat after finish: want ErrNotRunning, got %v", err)
	}
	devs, _ = s.ListDevices(ctx)
	if devs[0].Busy != 0 {
		t.Fatalf("busy = %d after finish, want 0", devs[0].Busy)
	}
}

func TestCreateRunEnforcesOneRunAndFreeSlots(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	repo, device, w := fixture(t, s) // the device has 2 slots
	other, err := s.CreateWorkItem(ctx, core.WorkItem{RepositoryID: repo, Title: "b", Phase: core.PhaseReady})
	if err != nil {
		t.Fatal(err)
	}
	third, err := s.CreateWorkItem(ctx, core.WorkItem{RepositoryID: repo, Title: "c", Phase: core.PhaseReady})
	if err != nil {
		t.Fatal(err)
	}

	first, err := s.CreateRun(ctx, w.ID, core.StepImplement, device, "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateRun(ctx, w.ID, core.StepImplement, device, "", time.Minute); !errors.Is(err, ErrRunExists) {
		t.Fatalf("second run of one item: want ErrRunExists, got %v", err)
	}
	if _, err := s.CreateRun(ctx, other.ID, core.StepImplement, device, "", time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateRun(ctx, third.ID, core.StepImplement, device, "", time.Minute); !errors.Is(err, ErrNoFreeSlot) {
		t.Fatalf("third run on two slots: want ErrNoFreeSlot, got %v", err)
	}
	if _, err := s.CreateRun(ctx, third.ID, core.StepImplement, "missing", "", time.Minute); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown device: want ErrNotFound, got %v", err)
	}
	// A finished run frees both the slot and the item.
	if err := s.FinishRun(ctx, first.ID, RunFailed, Usage{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateRun(ctx, third.ID, core.StepImplement, device, "", time.Minute); err != nil {
		t.Fatalf("after finish: %v", err)
	}
}

func TestCreateRunConcurrentSlots(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	repo, device, _ := fixture(t, s) // 2 slots
	const n = 6
	items := make([]string, n)
	for i := range items {
		w, err := s.CreateWorkItem(ctx, core.WorkItem{RepositoryID: repo, Title: "c", Phase: core.PhaseReady})
		if err != nil {
			t.Fatal(err)
		}
		items[i] = w.ID
	}
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range items {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = s.CreateRun(ctx, items[i], core.StepImplement, device, "", time.Minute)
		}()
	}
	wg.Wait()
	ok := 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case !errors.Is(err, ErrNoFreeSlot):
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if ok != 2 {
		t.Fatalf("%d runs started on a device with 2 slots", ok)
	}
}

func TestDeviceOnlineAndRevoked(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	_, device, w := fixture(t, s)

	devs, _ := s.ListDevices(ctx)
	if devs[0].Online {
		t.Fatal("a device never seen must be offline")
	}
	if err := s.TouchDevice(ctx, device); err != nil {
		t.Fatal(err)
	}
	var seen time.Time
	if err := s.pool.QueryRow(ctx, `SELECT last_seen_at FROM device WHERE id = $1`, device).Scan(&seen); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(seen); d < -time.Minute || d > time.Minute {
		t.Fatalf("last_seen_at = %v is not near the clock", seen)
	}
	devs, _ = s.ListDevices(ctx)
	if !devs[0].Online || devs[0].Repositories == nil || len(devs[0].Repositories) != 1 {
		t.Fatalf("devices = %+v", devs)
	}
	// The comparison runs on the database clock: move the contact time, not a Go clock.
	for interval, want := range map[string]bool{"-30 seconds": true, "-5 minutes": false} {
		if _, err := s.pool.Exec(ctx, `UPDATE device SET last_seen_at = now() + $2::interval WHERE id = $1`, device, interval); err != nil {
			t.Fatal(err)
		}
		if devs, _ = s.ListDevices(ctx); devs[0].Online != want {
			t.Fatalf("seen %s ago: online = %v, want %v", interval, devs[0].Online, want)
		}
	}
	if err := s.RevokeDevice(ctx, device); err != nil {
		t.Fatal(err)
	}
	devs, _ = s.ListDevices(ctx)
	if !devs[0].Revoked || devs[0].Free() != 0 {
		t.Fatalf("devices = %+v", devs)
	}
	if _, err := s.CreateRun(ctx, w.ID, core.StepImplement, device, "", time.Minute); !errors.Is(err, ErrDeviceRevoked) {
		t.Fatalf("run on a revoked device: want ErrDeviceRevoked, got %v", err)
	}
}

func TestAnswerCardStoresDecision(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	_, _, w := fixture(t, s)

	if _, err := s.Decide(ctx, w.ID, scheduler.Event{Kind: scheduler.EventAsked, Reason: "use pgx?"}); err != nil {
		t.Fatal(err)
	}
	cardID := openCardID(t, s, w.ID)
	d, err := s.AnswerCard(ctx, cardID, "yes, pgx v5")
	if err != nil {
		t.Fatal(err)
	}
	if d.Item.Phase != core.PhaseReady {
		t.Fatalf("decision phase = %s, want ready", d.Item.Phase)
	}
	// The answer and the new phase are stored together.
	loaded, _ := s.GetWorkItem(ctx, w.ID)
	if loaded.Phase != core.PhaseReady || loaded.CardReason != "" {
		t.Fatalf("stored item = %+v", loaded)
	}
	var answer, decided string
	if err := s.pool.QueryRow(ctx, `SELECT d.answer, c.answer FROM decision d JOIN card c ON c.id = d.card_id
		WHERE d.card_id = $1`, cardID).Scan(&decided, &answer); err != nil || decided != "yes, pgx v5" || answer != decided {
		t.Fatalf("decision answer = %q, card answer = %q, err = %v", decided, answer, err)
	}
	if _, err := s.AnswerCard(ctx, cardID, "again"); !errors.Is(err, ErrAlreadyAnswered) {
		t.Fatalf("want ErrAlreadyAnswered, got %v", err)
	}
	if _, err := s.AnswerCard(ctx, "missing", "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func openCardID(t *testing.T, s *Store, workItemID string) string {
	t.Helper()
	var id string
	if err := s.pool.QueryRow(context.Background(), `SELECT id FROM card
		WHERE work_item_id = $1 AND answered_at IS NULL AND withdrawn_at IS NULL`, workItemID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestCancelWithdrawsOpenCard(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	_, _, w := fixture(t, s)
	if _, err := s.Decide(ctx, w.ID, scheduler.Event{Kind: scheduler.EventAsked, Reason: "q"}); err != nil {
		t.Fatal(err)
	}
	cardID := openCardID(t, s, w.ID)
	if _, err := s.Decide(ctx, w.ID, scheduler.Event{Kind: scheduler.EventCancelled}); err != nil {
		t.Fatal(err)
	}
	var withdrawn *time.Time
	var answered *time.Time
	if err := s.pool.QueryRow(ctx, `SELECT withdrawn_at, answered_at FROM card WHERE id = $1`, cardID).Scan(&withdrawn, &answered); err != nil {
		t.Fatal(err)
	}
	if withdrawn == nil || answered != nil {
		t.Fatalf("withdrawn = %v, answered = %v", withdrawn, answered)
	}
	var open, decisions int
	_ = s.pool.QueryRow(ctx, `SELECT count(*) FROM card WHERE answered_at IS NULL AND withdrawn_at IS NULL`).Scan(&open)
	_ = s.pool.QueryRow(ctx, `SELECT count(*) FROM decision`).Scan(&decisions)
	if open != 0 || decisions != 0 {
		t.Fatalf("open cards = %d, decisions = %d, want 0 and 0", open, decisions)
	}
	if _, err := s.AnswerCard(ctx, cardID, "late"); !errors.Is(err, ErrCardWithdrawn) {
		t.Fatalf("want ErrCardWithdrawn, got %v", err)
	}
}

func TestAnswerCardOfItemNotWaitingOwner(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	_, _, w := fixture(t, s)
	// An open card on an item that is not waiting for the owner, which Decide never produces.
	var id string
	if err := s.pool.QueryRow(ctx, `INSERT INTO card (workspace_id, work_item_id, reason, question)
		VALUES ('default', $1, 'question', 'old') RETURNING id`, w.ID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AnswerCard(ctx, id, "x"); !errors.Is(err, ErrNotWaitingOwner) {
		t.Fatalf("want ErrNotWaitingOwner, got %v", err)
	}
	var answered *time.Time
	_ = s.pool.QueryRow(ctx, `SELECT answered_at FROM card WHERE id = $1`, id).Scan(&answered)
	if answered != nil {
		t.Fatal("the card must stay open")
	}
}

func TestAnswerAndCancelRace(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	repo, _, _ := fixture(t, s)
	for i := 0; i < 20; i++ {
		w, err := s.CreateWorkItem(ctx, core.WorkItem{RepositoryID: repo, Title: "r", Phase: core.PhaseRunning, Next: core.StepImplement})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Decide(ctx, w.ID, scheduler.Event{Kind: scheduler.EventAsked, Reason: "q"}); err != nil {
			t.Fatal(err)
		}
		cardID := openCardID(t, s, w.ID)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, _ = s.AnswerCard(ctx, cardID, "a")
		}()
		go func() {
			defer wg.Done()
			_, _ = s.Decide(ctx, w.ID, scheduler.Event{Kind: scheduler.EventCancelled})
		}()
		wg.Wait()
		got, _ := s.GetWorkItem(ctx, w.ID)
		if got.Phase != core.PhaseCancelled {
			t.Fatalf("round %d: phase = %s, want cancelled", i, got.Phase)
		}
		// Whatever order won, no card stays open and the decision exists only for an answer.
		var open, decisions int
		_ = s.pool.QueryRow(ctx, `SELECT count(*) FROM card WHERE work_item_id = $1 AND answered_at IS NULL AND withdrawn_at IS NULL`, w.ID).Scan(&open)
		_ = s.pool.QueryRow(ctx, `SELECT count(*) FROM decision WHERE work_item_id = $1`, w.ID).Scan(&decisions)
		var answered bool
		_ = s.pool.QueryRow(ctx, `SELECT answered_at IS NOT NULL FROM card WHERE id = $1`, cardID).Scan(&answered)
		if open != 0 || (decisions == 1) != answered || decisions > 1 {
			t.Fatalf("round %d: open = %d, decisions = %d, answered = %v", i, open, decisions, answered)
		}
	}
}

func TestDecideOwnerAnsweredClosesCardWithAnswer(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	_, _, w := fixture(t, s)
	if _, err := s.Decide(ctx, w.ID, scheduler.Event{Kind: scheduler.EventAsked, Reason: "q"}); err != nil {
		t.Fatal(err)
	}
	cardID := openCardID(t, s, w.ID)
	if _, err := s.Decide(ctx, w.ID, scheduler.Event{Kind: scheduler.EventOwnerAnswered, Reason: "go"}); err != nil {
		t.Fatal(err)
	}
	var answer string
	if err := s.pool.QueryRow(ctx, `SELECT answer FROM decision WHERE card_id = $1`, cardID).Scan(&answer); err != nil || answer != "go" {
		t.Fatalf("decision answer = %q, err = %v", answer, err)
	}
}

func TestConceptBlobAndPauses(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	repo, _, w := fixture(t, s)

	// A repository that was never read has no concept file.
	if blob, err := s.ConceptBlob(ctx, repo); err != nil || blob != "" {
		t.Fatalf("blob = %q, err = %v", blob, err)
	}
	read := RepoKnowledgeWrite{HeadSHA: "head", ConceptBlob: precheck.GitBlobSHA("# Concept"), ConceptText: "# Concept", At: time.Now().UTC()}
	if err := s.ReplaceRepoKnowledge(ctx, repo, read, nil, nil); err != nil {
		t.Fatal(err)
	}
	if blob, _ := s.ConceptBlob(ctx, repo); blob != precheck.GitBlobSHA("# Concept") {
		t.Fatalf("blob = %q", blob)
	}
	if _, err := s.ConceptBlob(ctx, "missing"); !errors.Is(err, ErrNotFound) {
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
