package store

import (
	"context"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/db"
)

// newTestDBBefore connects to a fresh test database and applies the migrations before the one
// with the given number. It returns the migrations, so the test can apply the rest.
func newTestDBBefore(t *testing.T, number string) (*DB, []migration) {
	t.Helper()
	migs, err := loadMigrations(db.Migrations, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	d := NewDB(testPool(t))
	if err := d.applyMigrations(context.Background(), migs[:indexOfMigration(t, migs, number)]); err != nil {
		t.Fatal(err)
	}
	return d, migs
}

// rowCounts counts the rows of every table except the list of applied migrations.
func rowCounts(t *testing.T, d *DB) map[string]int {
	t.Helper()
	ctx := context.Background()
	rows, err := d.pool.Query(ctx, `SELECT table_name FROM information_schema.tables
		WHERE table_schema = current_schema() AND table_type = 'BASE TABLE' AND table_name <> 'schema_migrations'`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, name)
	}
	rows.Close()
	out := map[string]int{}
	for _, name := range tables {
		var n int
		if err := d.pool.QueryRow(ctx, `SELECT count(*) FROM "`+name+`"`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		out[name] = n
	}
	return out
}

func TestWorkspaceMigrationOnADatabaseFilledAtTheLastMigration(t *testing.T) {
	d, migs := newTestDBBefore(t, "0013")
	ctx := context.Background()
	// Two workspaces with a row in every table the store fills.
	a := newIsoWS(t, d, DefaultWorkspaceID, "isoa", "de-DE")
	b := newIsoWS(t, d, "other", "isob", "en-GB")
	if err := a.s.SeedStepSettings(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Secret(ctx, "cookie_key", func() ([]byte, error) { return []byte("k"), nil }); err != nil {
		t.Fatal(err)
	}
	before := rowCounts(t, d)
	for table, n := range before {
		// step_definition is the one table no code fills yet.
		if n == 0 && table != "step_definition" {
			t.Errorf("the fixture left %s empty, the migration test would not cover it", table)
		}
	}
	snapA, snapB := a.snapshot(t), b.snapshot(t)

	if err := d.applyMigrations(ctx, migs); err != nil {
		t.Fatalf("migration 0013 on a filled database: %v", err)
	}

	if after := rowCounts(t, d); !equalCounts(before, after) {
		t.Fatalf("row counts changed: before %v, after %v", before, after)
	}
	if got := a.snapshot(t); got != snapA {
		t.Fatalf("workspace A changed:\n%s", firstDifference(snapA, got))
	}
	if got := b.snapshot(t); got != snapB {
		t.Fatalf("workspace B changed:\n%s", firstDifference(snapB, got))
	}
	list, err := d.Workspaces(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("workspaces = %+v, err = %v", list, err)
	}
	for _, w := range list {
		if w.State != WorkspaceActive || w.StateReason != "" {
			t.Errorf("workspace %s has state %q (%q), want active", w.ID, w.State, w.StateReason)
		}
	}

	// The new keys refuse a row that points into another workspace, for every kind of reference.
	ids := strings.NewReplacer("{repo}", "'"+a.repo+"'", "{item}", "'"+a.item.ID+"'", "{device}", "'"+a.device+"'")
	for name, stmt := range map[string]string{
		"work item to repository": `INSERT INTO work_item (workspace_id, repository_id, title, phase, next_step,
			max_changed_lines, max_context_tokens, max_rework_rounds, max_attempts, max_ci_reruns)
			VALUES ('other', {repo}, 't', 'ready', 'implement', 1, 1, 1, 1, 1)`,
		"run to work item": `INSERT INTO run (workspace_id, work_item_id, step_type, device_id, lease_expires_at, heartbeat_at, started_at, status, finished_at)
			VALUES ('other', {item}, 'implement', {device}, now(), now(), now(), 'succeeded', now())`,
		"card to work item": `INSERT INTO card (workspace_id, work_item_id, reason, question)
			VALUES ('other', {item}, 'question', 'q')`,
		"audit row to work item": `INSERT INTO audit_log (workspace_id, work_item_id, event) VALUES ('other', {item}, 'e')`,
		"rate sample to device": `INSERT INTO rate_limit_sample (workspace_id, device_id, window_name, sampled_at, utilization)
			VALUES ('other', {device}, 'seven_day', now(), 0.1)`,
		"adr to repository": `INSERT INTO adr (workspace_id, repository_id, number, title, status, decision)
			VALUES ('other', {repo}, 99, 't', 'accepted', 'd')`,
		"enrolment token to device": `INSERT INTO enrolment_token (workspace_id, token_hash, expires_at, device_id)
			VALUES ('other', 'x', now(), {device})`,
	} {
		_, err := d.pool.Exec(ctx, ids.Replace(stmt))
		if err == nil || !strings.Contains(err.Error(), "violates foreign key constraint") {
			t.Errorf("%s: want a foreign key violation, got %v", name, err)
		}
	}
	// The same rows in their own workspace are fine.
	if _, err := d.pool.Exec(ctx, `INSERT INTO card (workspace_id, work_item_id, reason, question)
		VALUES ('other', $1, 'question', 'q')`, b.item.ID); err != nil {
		t.Fatalf("a card of the own workspace: %v", err)
	}
	if _, err := d.pool.Exec(ctx, `UPDATE workspace SET state = 'gone'`); err == nil {
		t.Fatal("the database must refuse an unknown workspace state")
	}
}

func TestWorkspaceMigrationFailsOnARowThatPointsIntoAnotherWorkspace(t *testing.T) {
	d, migs := newTestDBBefore(t, "0013")
	ctx := context.Background()
	a := newIsoWS(t, d, DefaultWorkspaceID, "isoa", "de-DE")
	if err := d.CreateWorkspace(ctx, "other", "other", nil); err != nil {
		t.Fatal(err)
	}
	// Nothing stopped this row before 0013.
	if _, err := d.pool.Exec(ctx, `INSERT INTO work_item (workspace_id, repository_id, title, phase, next_step,
			max_changed_lines, max_context_tokens, max_rework_rounds, max_attempts, max_ci_reruns)
		VALUES ('other', $1, 'crossed', 'ready', 'implement', 1, 1, 1, 1, 1)`, a.repo); err != nil {
		t.Fatal(err)
	}
	err := d.applyMigrations(ctx, migs)
	if err == nil || !strings.Contains(err.Error(), "work_item_repository_ws_fkey") {
		t.Fatalf("want the migration to fail on the crossed work item, got %v", err)
	}
	// The migration ran in one transaction: nothing of it is left.
	var n int
	if err := d.pool.QueryRow(ctx, `SELECT count(*) FROM schema_migrations WHERE version LIKE '0013%'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("0013 recorded: %d, err = %v", n, err)
	}
	if err := d.pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = 'workspace' AND column_name = 'state'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("workspace.state exists after a failed migration: %d, err = %v", n, err)
	}
}

func equalCounts(a, b map[string]int) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}
