package store

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/db"
)

// keyedTables are the tables without a workspace_id column and the condition that selects the
// rows of one user and workspace ($1 is the user id, $2 the workspace id). A table that is in
// neither this map nor in the catalog walk makes snapshot fail, so a new table needs a rule.
var keyedTables = map[string]string{
	"app_user":      `id = $1`,
	"profile":       `user_id = $1`,
	"user_token":    `user_id = $1`,
	"login_session": `user_id = $1`,
	"workspace":     `id = $2`,
	"intake_poll":   `source_id IN (SELECT id FROM intake_source WHERE workspace_id = $2)`,
	// Server wide, so every row counts.
	"server_secret":     `true`,
	"schema_migrations": `true`,
}

// catalogTables lists the base tables of the schema and those that have a workspace_id column.
func catalogTables(t *testing.T, d *DB) (all, withWorkspace []string) {
	t.Helper()
	ctx := context.Background()
	rows, err := d.pool.Query(ctx, `SELECT c.relname, EXISTS (SELECT 1 FROM pg_attribute a WHERE a.attrelid = c.oid
			AND a.attname = 'workspace_id' AND NOT a.attisdropped)
		FROM pg_class c WHERE c.relkind = 'r' AND c.relnamespace = current_schema()::regnamespace ORDER BY c.relname`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var has bool
		if err := rows.Scan(&name, &has); err != nil {
			t.Fatal(err)
		}
		all = append(all, name)
		if has {
			withWorkspace = append(withWorkspace, name)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return all, withWorkspace
}

// snapshot reads every row of one user and workspace of every table, as sorted JSON lines.
func snapshot(t *testing.T, d *DB, u User) map[string][]string {
	t.Helper()
	all, withWS := catalogTables(t, d)
	out := map[string][]string{}
	read := func(table, cond string) {
		// The ids are UUIDs of the test, so they go into the text.
		cond = strings.NewReplacer("$1", "'"+u.ID+"'", "$2", "'"+u.WorkspaceID+"'").Replace(cond)
		rows, err := d.pool.Query(context.Background(),
			`SELECT row_to_json(x)::text FROM `+table+` x WHERE `+cond+` ORDER BY 1`)
		if err != nil {
			t.Fatalf("read %s: %v", table, err)
		}
		defer rows.Close()
		lines := []string{}
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			lines = append(lines, s)
		}
		sort.Strings(lines)
		out[table] = lines
	}
	for _, table := range all {
		switch cond, keyed := keyedTables[table]; {
		case slices.Contains(withWS, table):
			read(table, `workspace_id = $2`)
		case keyed:
			read(table, cond)
		default:
			t.Fatalf("table %s has no workspace_id column and no rule in keyedTables", table)
		}
	}
	return out
}

func nonEmpty(s map[string][]string, skip ...string) []string {
	var names []string
	for table, rows := range s {
		if len(rows) > 0 && !slices.Contains(skip, table) {
			names = append(names, table)
		}
	}
	sort.Strings(names)
	return names
}

// The seed of fill reaches these tables with workspace_id: audit_log, device, enrolment_token,
// intake_source, push_subscription, repository, repository_webhook, run, settings, step_setting,
// user_workspace, work_item, plus webhook_delivery from this test. Not reached by rows: card,
// decision, decision_record, decision_proposal, adr, adr_event, plan, work_item_dependency,
// work_item_file, rate_limit_sample, repo_knowledge, repo_skill, config_state, config_file,
// config_skill, config_repo, config_activation, config_pipeline, learning, skill_proposal,
// intake_item. The catalog walk covers them as far as the schema goes: a row there would be
// found by the same check, and a table added later is walked without an edit.
func TestPurgeDeletesEveryRowOfTheWorkspaceAndNothingOfAnother(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	gone := fill(t, d, UserOIDC, "gone").user
	stays := fill(t, d, UserGitHub, "9").user
	// A webhook delivery row of both, a table the fill does not reach.
	for _, ws := range []string{gone.WorkspaceID, stays.WorkspaceID} {
		if _, err := d.Workspace(ws).RecordWebhookDelivery(ctx, "delivery-"+ws, time.Now()); err != nil {
			t.Fatal(err)
		}
	}

	before := snapshot(t, d, stays)
	goneBefore := snapshot(t, d, gone)
	t.Logf("tables with rows of the purged workspace: %v", nonEmpty(goneBefore, "schema_migrations", "server_secret"))
	if len(nonEmpty(goneBefore)) < 12 {
		t.Fatalf("the seed reaches too few tables: %v", nonEmpty(goneBefore))
	}

	if err := d.CloseUser(ctx, gone.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := d.EraseUser(ctx, gone.ID, true); err != nil {
		t.Fatal(err)
	}

	// (a) The other workspace is the same, row for row, in every table.
	if after := snapshot(t, d, stays); !reflect.DeepEqual(before, after) {
		for table := range before {
			if !reflect.DeepEqual(before[table], after[table]) {
				t.Errorf("table %s changed for the other user:\nbefore %v\nafter  %v", table, before[table], after[table])
			}
		}
		t.FailNow()
	}
	// (b) No table holds a row of the purged workspace, by a walk over the catalog.
	if left := nonEmpty(snapshot(t, d, gone), "schema_migrations", "server_secret"); len(left) > 0 {
		t.Fatalf("the purge left rows in %v", left)
	}
}

func TestAPurgeThatFailsInTheMiddleChangesNothingAndKeepsTheAuditGuard(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	gone := fill(t, d, UserOIDC, "gone").user
	fill(t, d, UserOIDC, "stays")
	if err := d.CloseUser(ctx, gone.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, d, gone)

	// A table the walk does not know points at the audit log. The delete of the audit rows
	// fails while the guard is off.
	for _, q := range []string{
		`CREATE TABLE zz_blocker (a bigint REFERENCES audit_log (id))`,
		`INSERT INTO zz_blocker SELECT id FROM audit_log WHERE workspace_id = '` + gone.WorkspaceID + `' LIMIT 1`,
	} {
		if _, err := d.pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.EraseUser(ctx, gone.ID, true); err == nil {
		t.Fatal("the purge went through a foreign key it does not know")
	}
	// zz_blocker has no rule in keyedTables, so drop it before the walk.
	if _, err := d.pool.Exec(ctx, `DROP TABLE zz_blocker`); err != nil {
		t.Fatal(err)
	}
	if after := snapshot(t, d, gone); !reflect.DeepEqual(before, after) {
		t.Fatal("a failed purge changed rows")
	}
	if n := count(t, d, `SELECT count(*) FROM pg_trigger WHERE tgname = 'audit_log_no_change' AND tgenabled = 'O'`); n != 1 {
		t.Fatal("the guard of the audit log is off after a failed purge")
	}
	if _, err := d.pool.Exec(ctx, `UPDATE audit_log SET reason = 'x'`); err == nil {
		t.Fatal("the audit log accepts an update")
	}
}

func TestACloseWithoutAnEraseIsFinishedByASecondRun(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	f := fill(t, d, UserGitHub, "5")
	// The command died after the first step.
	if err := d.CloseUser(ctx, f.user.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	p, err := d.UserRemovalPlan(ctx, f.user.ID)
	if err != nil || p.Clean || !p.Tombstoned || p.Tokens != 1 || p.Webhooks != 1 {
		t.Fatalf("plan after the first step: %+v, %v", p, err)
	}
	// The second run goes through both steps again.
	if err := d.CloseUser(ctx, f.user.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := d.EraseUser(ctx, f.user.ID, false); err != nil {
		t.Fatal(err)
	}
	p, err = d.UserRemovalPlan(ctx, f.user.ID)
	if err != nil || !p.Clean {
		t.Fatalf("plan after the second run: %+v, %v", p, err)
	}
	for _, q := range []string{
		`SELECT count(*) FROM user_token WHERE user_id = '` + f.user.ID + `'`,
		`SELECT count(*) FROM repository_webhook WHERE workspace_id = '` + f.user.WorkspaceID + `'`,
		`SELECT count(*) FROM push_subscription WHERE workspace_id = '` + f.user.WorkspaceID + `'`,
		`SELECT count(*) FROM intake_source WHERE key_hash IS NOT NULL AND workspace_id = '` + f.user.WorkspaceID + `'`,
		`SELECT count(*) FROM login_session WHERE user_id = '` + f.user.ID + `'`,
	} {
		if n := count(t, d, q); n != 0 {
			t.Fatalf("%s = %d", q, n)
		}
	}
}

func TestCheckSchemaRefusesADifferentSchemaInBothDirections(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	if err := d.CheckSchema(ctx); err != nil {
		t.Fatalf("a matching schema: %v", err)
	}

	// A newer schema: the database knows a version this binary does not.
	if _, err := d.pool.Exec(ctx, `INSERT INTO schema_migrations (version) VALUES ('9999_future')`); err != nil {
		t.Fatal(err)
	}
	err := d.CheckSchema(ctx)
	if !errors.Is(err, ErrSchemaMismatch) || !strings.Contains(err.Error(), "9999_future") || !strings.Contains(err.Error(), "binary of the running server") {
		t.Fatalf("newer schema: %v", err)
	}
	if _, err := d.pool.Exec(ctx, `DELETE FROM schema_migrations WHERE version = '9999_future'`); err != nil {
		t.Fatal(err)
	}

	// An older schema: a migration of this binary is not applied.
	migs, err := loadMigrations(db.Migrations, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	last := migs[len(migs)-1].Version
	if _, err := d.pool.Exec(ctx, `DELETE FROM schema_migrations WHERE version = $1`, last); err != nil {
		t.Fatal(err)
	}
	err = d.CheckSchema(ctx)
	if !errors.Is(err, ErrSchemaMismatch) || !strings.Contains(err.Error(), last) {
		t.Fatalf("older schema: %v", err)
	}
	// The check changed nothing: the missing version is still missing.
	if n := count(t, d, `SELECT count(*) FROM schema_migrations WHERE version = $1`, last); n != 0 {
		t.Fatal("CheckSchema migrated")
	}

	// A database without any migration table counts as older.
	if _, err := d.pool.Exec(ctx, `DROP TABLE schema_migrations`); err != nil {
		t.Fatal(err)
	}
	if err := d.CheckSchema(ctx); !errors.Is(err, ErrSchemaMismatch) {
		t.Fatalf("empty schema: %v", err)
	}
}
