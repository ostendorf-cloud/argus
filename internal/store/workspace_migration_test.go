package store

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/ostendorf-cloud/argus/db"
	"github.com/ostendorf-cloud/argus/internal/core"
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

// fillBefore0013 puts one row into every table the store fills, in the schema before 0013. It
// uses SQL of that schema and fixed ids: the store code of this build already knows the columns
// of 0013. The ids end in the tag, for example repo-a. The workspace "default" exists already.
func fillBefore0013(t *testing.T, d *DB, workspace, tag string) {
	t.Helper()
	ctx := context.Background()
	fill := strings.NewReplacer("{ws}", workspace, "{t}", tag)
	var stmts []string
	if workspace != DefaultWorkspaceID {
		stmts = append(stmts,
			`INSERT INTO workspace (id, name) VALUES ('{ws}', '{ws}')`,
			`INSERT INTO settings (workspace_id) VALUES ('{ws}')`)
	}
	stmts = append(stmts,
		`INSERT INTO step_setting (workspace_id, step_type, model, effort) VALUES ('{ws}', 'plan', 'claude-sonnet-5-5', 'medium')`,
		`INSERT INTO repository (id, workspace_id, name) VALUES ('repo-{t}', '{ws}', 'org/{t}')`,
		`INSERT INTO device (id, workspace_id, name, public_key) VALUES ('dev-{t}', '{ws}', 'dev-{t}', convert_to('key-{t}', 'UTF8'))`,
		`INSERT INTO enrolment_token (workspace_id, token_hash, expires_at, device_id)
			VALUES ('{ws}', convert_to('tok-{t}', 'UTF8'), now() + interval '1 hour', 'dev-{t}')`,
		`INSERT INTO work_item (id, workspace_id, repository_id, title, phase, next_step,
				max_changed_lines, max_context_tokens, max_rework_rounds, max_attempts, max_ci_reruns)
			VALUES ('item-{t}', '{ws}', 'repo-{t}', 'item', 'ready', 'implement', 5000, 150000, 5, 3, 1),
				('child-{t}', '{ws}', 'repo-{t}', 'child', 'ready', 'implement', 5000, 150000, 5, 3, 1)`,
		`UPDATE work_item SET parent_id = 'item-{t}' WHERE id = 'child-{t}'`,
		`INSERT INTO work_item_dependency (work_item_id, depends_on_id) VALUES ('child-{t}', 'item-{t}')`,
		`INSERT INTO run (id, workspace_id, work_item_id, step_type, device_id, lease_expires_at, heartbeat_at, started_at,
				status, finished_at)
			VALUES ('run-{t}', '{ws}', 'item-{t}', 'implement', 'dev-{t}', now(), now(), now(), 'succeeded', now())`,
		`INSERT INTO card (id, workspace_id, work_item_id, reason, question, answer, answered_at)
			VALUES ('card-{t}', '{ws}', 'item-{t}', 'question', 'q', 'a', now())`,
		`INSERT INTO decision (id, workspace_id, repository_id, work_item_id, card_id, question, answer)
			VALUES ('dec-{t}', '{ws}', 'repo-{t}', 'item-{t}', 'card-{t}', 'q', 'a')`,
		`INSERT INTO plan (id, workspace_id, work_item_id, round, run_id, text, slices)
			VALUES ('plan-{t}', '{ws}', 'item-{t}', 1, 'run-{t}', 'p', '[]')`,
		`INSERT INTO adr (id, workspace_id, repository_id, number, title, status, decision, work_item_id, decision_id)
			VALUES ('adr-{t}', '{ws}', 'repo-{t}', 1, 't', 'accepted', 'd', 'item-{t}', 'dec-{t}')`,
		`INSERT INTO adr_event (adr_id, status) VALUES ('adr-{t}', 'accepted')`,
		`INSERT INTO audit_log (workspace_id, work_item_id, event) VALUES ('{ws}', 'item-{t}', 'e')`,
		`INSERT INTO rate_limit_sample (workspace_id, device_id, window_name, sampled_at, utilization)
			VALUES ('{ws}', 'dev-{t}', 'seven_day', now(), 0.1)`,
		`INSERT INTO push_subscription (workspace_id, endpoint, p256dh, auth) VALUES ('{ws}', 'https://push.example/{t}', 'k', 'a')`,
		`INSERT INTO server_secret (workspace_id, name, value) VALUES ('{ws}', 'secret', convert_to('v', 'UTF8'))`,
	)
	for _, stmt := range stmts {
		if _, err := d.pool.Exec(ctx, fill.Replace(stmt)); err != nil {
			t.Fatalf("fill workspace %s: %v\n%s", workspace, err, stmt)
		}
	}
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
	// Two workspaces with a row in every table.
	fillBefore0013(t, d, DefaultWorkspaceID, "a")
	fillBefore0013(t, d, "other", "b")
	before := rowCounts(t, d)
	for table, n := range before {
		// step_definition is the one table no code fills yet.
		if n == 0 && table != "step_definition" {
			t.Errorf("the fixture left %s empty, the migration test would not cover it", table)
		}
	}

	if err := d.applyMigrations(ctx, beforeUsers(t, migs)); err != nil {
		t.Fatalf("migration 0013 on a filled database: %v", err)
	}

	if after := rowCounts(t, d); !equalCounts(before, after) {
		t.Fatalf("row counts changed: before %v, after %v", before, after)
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
	// The query of a work item names a column of a later migration, which also empties the
	// tables of this fixture. The column alone is added, so the store can read the old rows.
	for _, stmt := range []string{
		`ALTER TABLE work_item ADD COLUMN knowledge_skills text[] NOT NULL DEFAULT '{}'`,
		`ALTER TABLE work_item ADD COLUMN knowledge_decisions text[] NOT NULL DEFAULT '{}'`,
		`ALTER TABLE work_item ADD COLUMN knowledge_references jsonb NOT NULL DEFAULT '[]'`,
		`ALTER TABLE work_item ADD COLUMN plan_references jsonb NOT NULL DEFAULT '[]'`,
		`ALTER TABLE work_item ADD COLUMN stage_id text NOT NULL DEFAULT ''`,
		`ALTER TABLE work_item ADD COLUMN pipeline jsonb`,
		`ALTER TABLE work_item ADD COLUMN pipeline_name text NOT NULL DEFAULT ''`,
		`ALTER TABLE work_item ADD COLUMN refinement jsonb`,
		`ALTER TABLE work_item ADD COLUMN refining boolean NOT NULL DEFAULT false`,
		// The query also counts the open proposals of the learnings step, a table of a later migration.
		`CREATE TABLE learning (work_item_id text, state text, records jsonb, skills jsonb)`,
		// It also asks whether the item carries a pipeline file, a table of a later migration.
		`CREATE TABLE work_item_file (work_item_id text, workspace_id text, kind text)`,
	} {
		if _, err := d.pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	// The store of this build reads the migrated rows, and the two tables that got a
	// workspace_id carry the one of their parent row.
	if ws, err := d.Workspace("other").ListChildren(ctx, "item-b"); err != nil || len(ws) != 1 || ws[0].ID != "child-b" {
		t.Errorf("children of item-b = %+v, err = %v", ws, err)
	}
	if deps, err := d.Workspace(DefaultWorkspaceID).ListDependencies(ctx, "child-a"); err != nil || len(deps) != 1 || deps[0].ID != "item-a" {
		t.Errorf("dependencies of child-a = %+v, err = %v", deps, err)
	}
	// The tables of the records are gone in this build, so the rows are read in SQL.
	for id, want := range map[string]struct {
		workspace string
		events    int
	}{"adr-a": {DefaultWorkspaceID, 1}, "adr-b": {"other", 1}} {
		var workspace string
		var events int
		err := d.pool.QueryRow(ctx, `SELECT a.workspace_id, (SELECT count(*) FROM adr_event e WHERE e.adr_id = a.id AND e.workspace_id = a.workspace_id)
			FROM adr a WHERE a.id = $1`, id).Scan(&workspace, &events)
		if err != nil || workspace != want.workspace || events != want.events {
			t.Errorf("%s: workspace %q with %d events, err = %v, want %+v", id, workspace, events, err, want)
		}
	}
	for _, q := range []string{
		`SELECT count(*) FROM work_item_dependency d JOIN work_item w ON w.id = d.work_item_id
			WHERE d.workspace_id <> w.workspace_id`,
		`SELECT count(*) FROM adr_event e JOIN adr a ON a.id = e.adr_id WHERE e.workspace_id <> a.workspace_id`,
	} {
		var bad int
		if err := d.pool.QueryRow(ctx, q).Scan(&bad); err != nil || bad != 0 {
			t.Errorf("backfill: %d rows differ from their parent, err = %v, query %s", bad, err, q)
		}
	}

	// The new keys refuse a row that points into another workspace, for every kind of reference.
	ids := strings.NewReplacer("{repo}", "'repo-a'", "{item}", "'item-a'", "{child}", "'child-a'", "{device}", "'dev-a'",
		"{adr}", "'adr-a'", "{bitem}", "'item-b'", "{badr}", "'adr-b'")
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
		"dependency between two work items of another workspace": `INSERT INTO work_item_dependency (workspace_id, work_item_id, depends_on_id)
			VALUES ('other', {item}, {child})`,
		"dependency with one work item of another workspace": `INSERT INTO work_item_dependency (workspace_id, work_item_id, depends_on_id)
			VALUES ('other', {bitem}, {item})`,
		"dependency with the other end in another workspace": `INSERT INTO work_item_dependency (workspace_id, work_item_id, depends_on_id)
			VALUES ('other', {item}, {bitem})`,
		"adr event to adr": `INSERT INTO adr_event (workspace_id, adr_id, status) VALUES ('other', {adr}, 'accepted')`,
		"enrolment token to device": `INSERT INTO enrolment_token (workspace_id, token_hash, expires_at, device_id)
			VALUES ('other', 'x', now(), {device})`,
	} {
		_, err := d.pool.Exec(ctx, ids.Replace(stmt))
		if err == nil || !strings.Contains(err.Error(), "violates foreign key constraint") {
			t.Errorf("%s: want a foreign key violation, got %v", name, err)
		}
	}
	// The same kind of rows in their own workspace are fine.
	for _, stmt := range []string{
		`INSERT INTO adr_event (workspace_id, adr_id, status) VALUES ('other', {badr}, 'accepted')`,
		`INSERT INTO work_item_dependency (workspace_id, work_item_id, depends_on_id) VALUES ('other', {bitem}, 'child-b')`,
		`INSERT INTO card (workspace_id, work_item_id, reason, question) VALUES ('other', {bitem}, 'question', 'q')`,
	} {
		if _, err := d.pool.Exec(ctx, ids.Replace(stmt)); err != nil {
			t.Fatalf("a row of the own workspace: %v\n%s", err, stmt)
		}
	}
	if _, err := d.pool.Exec(ctx, `UPDATE workspace SET state = 'gone'`); err == nil {
		t.Fatal("the database must refuse an unknown workspace state")
	}
}

// TestConceptFileMigrationDropsTheStoredConcept checks migration 0025: the concept text and the
// bases of the concept leave the schema, a repository keeps its row, and a card can have the
// reason concept_stale.
func TestConceptFileMigrationDropsTheStoredConcept(t *testing.T) {
	d, migs := newTestDBBefore(t, "0025")
	ctx := context.Background()
	columns := func(table string) map[string]bool {
		rows, err := d.pool.Query(ctx, `SELECT column_name FROM information_schema.columns WHERE table_schema = 'public' AND table_name = $1`, table)
		got, err := collect(rows, err, func(row pgx.Row) (string, error) {
			var c string
			err := row.Scan(&c)
			return c, err
		})
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, c := range got {
			out[c] = true
		}
		return out
	}
	if !columns("repository")["concept"] || !columns("run")["concept_base"] || !columns("plan")["concept_base"] {
		t.Fatal("the old schema lacks the concept columns, the test checks nothing")
	}
	if _, err := d.pool.Exec(ctx, `INSERT INTO workspace (id, name) VALUES ($1, 'default') ON CONFLICT DO NOTHING`, DefaultWorkspaceID); err != nil {
		t.Fatal(err)
	}
	var repo string
	if err := d.pool.QueryRow(ctx, `INSERT INTO repository (workspace_id, name, concept) VALUES ($1, 'org/app', '# Old concept') RETURNING id`,
		DefaultWorkspaceID).Scan(&repo); err != nil {
		t.Fatal(err)
	}
	if err := d.applyMigrations(ctx, migs[indexOfMigration(t, migs, "0025"):]); err != nil {
		t.Fatalf("migration 0025: %v", err)
	}
	for table, gone := range map[string][]string{
		"repository": {"concept", "concept_updated_at"}, "run": {"concept_base"}, "plan": {"concept_base"},
	} {
		have := columns(table)
		for _, c := range gone {
			if have[c] {
				t.Errorf("%s.%s is still there", table, c)
			}
		}
	}
	if !columns("plan")["concept_base_blob"] || !columns("work_item_file")["base_blob"] || !columns("work_item_file")["blob_sha"] {
		t.Fatal("the new columns are missing")
	}
	var name string
	if err := d.pool.QueryRow(ctx, `SELECT name FROM repository WHERE id = $1`, repo).Scan(&name); err != nil || name != "org/app" {
		t.Fatalf("the repository did not survive: %q, %v", name, err)
	}
	// The card reason of the new card is allowed, an unknown one is not.
	s := d.Workspace(DefaultWorkspaceID)
	item, err := s.CreateWorkItem(ctx, core.WorkItem{RepositoryID: repo, Title: "t", Phase: core.PhaseReady, Next: core.StepImplement, Limits: core.DefaultLimits()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.pool.Exec(ctx, `UPDATE work_item SET card_reason = 'concept_stale' WHERE id = $1`, item.ID); err != nil {
		t.Fatalf("concept_stale: %v", err)
	}
	if _, err := d.pool.Exec(ctx, `UPDATE work_item SET card_reason = 'other' WHERE id = $1`, item.ID); err == nil {
		t.Fatal("an unknown card reason was accepted")
	}
}

func TestWorkspaceMigrationFailsOnARowThatPointsIntoAnotherWorkspace(t *testing.T) {
	for name, tc := range map[string]struct{ stmt, constraint string }{
		"work item": {`INSERT INTO work_item (workspace_id, repository_id, title, phase, next_step,
				max_changed_lines, max_context_tokens, max_rework_rounds, max_attempts, max_ci_reruns)
			VALUES ('other', 'repo-a', 'crossed', 'ready', 'implement', 1, 1, 1, 1, 1)`, "work_item_repository_ws_fkey"},
		"dependency": {`INSERT INTO work_item_dependency (work_item_id, depends_on_id) VALUES ('item-a', 'item-b')`,
			"work_item_dependency_on_ws_fkey"},
	} {
		t.Run(name, func(t *testing.T) {
			d, migs := newTestDBBefore(t, "0013")
			ctx := context.Background()
			fillBefore0013(t, d, DefaultWorkspaceID, "a")
			fillBefore0013(t, d, "other", "b")
			// Nothing stopped this row before 0013.
			if _, err := d.pool.Exec(ctx, tc.stmt); err != nil {
				t.Fatal(err)
			}
			err := d.applyMigrations(ctx, beforeUsers(t, migs))
			if err == nil || !strings.Contains(err.Error(), tc.constraint) {
				t.Fatalf("want the migration to fail on %s, got %v", tc.constraint, err)
			}
			// The migration ran in one transaction: nothing of it is left.
			var n int
			if err := d.pool.QueryRow(ctx, `SELECT count(*) FROM schema_migrations WHERE version LIKE '0013%'`).Scan(&n); err != nil || n != 0 {
				t.Fatalf("0013 recorded: %d, err = %v", n, err)
			}
			if err := d.pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
				WHERE table_schema = current_schema() AND column_name = 'state' AND table_name = 'workspace'`).Scan(&n); err != nil || n != 0 {
				t.Fatalf("workspace.state exists after a failed migration: %d, err = %v", n, err)
			}
		})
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
