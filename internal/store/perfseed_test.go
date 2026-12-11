//go:build perf

package store

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"testing"
)

// Volume of the performance seed. It is a workspace of a few months of use.
// ARGUS_PERF_SCALE multiplies the volume of everything but the repositories and the devices.
// Scale 1 is 300 work items, 5000 runs and 20000 audit rows. The default is ten times that,
// the volume of a busy workspace after a year, so that a missing index shows in the time.
const (
	perfRepositories = 12
	perfDevices      = 4
	defaultPerfScale = 10
)

var (
	perfScale      = scaleFromEnv()
	perfWorkItems  = 300 * perfScale
	perfOpenItems  = 60 * perfScale
	perfRuns       = 5000 * perfScale
	perfAudit      = 20000 * perfScale
	perfDecisions  = 1000 * perfScale
	perfRecords    = 1000 * perfScale
	perfIntake     = 500 * perfScale
	perfDeliveries = 10000 // the cap of the store
)

func scaleFromEnv() int {
	n, err := strconv.Atoi(os.Getenv("ARGUS_PERF_SCALE"))
	if err != nil || n < 1 {
		return defaultPerfScale
	}
	return n
}

// perfSeed holds the ids a perf test needs after the seed.
type perfSeed struct {
	Repositories []string
	Devices      []string
	// OpenItem is a running work item with runs, cards and audit rows.
	OpenItem string
}

// seedPerf fills the default workspace of a fresh test database with a realistic volume of
// rows. It builds on the test database of the unit tests, so run it with the build tag perf:
//
//	go test -tags perf -run TestPerf ./internal/store
func seedPerf(t *testing.T) (*Store, perfSeed) {
	t.Helper()
	ctx := context.Background()
	s := newTestStore(t)
	var seed perfSeed
	for i := 0; i < perfRepositories; i++ {
		id, err := s.CreateRepository(ctx, fmt.Sprintf("acme/repo-%02d", i))
		if err != nil {
			t.Fatal(err)
		}
		seed.Repositories = append(seed.Repositories, id)
	}
	for i := 0; i < perfDevices; i++ {
		id, err := s.CreateDevice(ctx, NewDevice{Name: fmt.Sprintf("device-%d", i), PublicKey: []byte(fmt.Sprintf("key-%032d", i)), Slots: 2, Repositories: seed.Repositories})
		if err != nil {
			t.Fatal(err)
		}
		seed.Devices = append(seed.Devices, id)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.pool.Exec(ctx, q, args...); err != nil {
			t.Fatalf("seed: %v\n%s", err, q)
		}
	}
	// Work items. The first perfOpenItems are open, spread over the phases that wait or run.
	// The next ones are done with a pull request, the last twenty are cancelled.
	exec(`INSERT INTO work_item (id, workspace_id, repository_id, title, phase, next_step, ready, created_at,
			pr_number, branch, parent_id, max_changed_lines, max_context_tokens, max_rework_rounds, max_attempts, max_ci_reruns)
		SELECT 'w' || n, 'default', ($1::text[])[1 + n % $2], 'Work item ' || n,
			CASE WHEN n <= $3 THEN (ARRAY['triage', 'ready', 'running', 'waiting_ci', 'waiting_owner', 'waiting_children'])[1 + n % 6]
				WHEN n <= $4 THEN 'done' ELSE 'cancelled' END,
			CASE WHEN n <= $3 THEN (ARRAY['plan', 'implement', 'implement', 'precheck', 'merge', 'merge'])[1 + n % 6] ELSE 'merge' END,
			n <= $3 AND n % 6 = 1,
			now() - n * interval '6 hours',
			CASE WHEN n > $3 AND n <= $4 THEN n ELSE 0 END,
			CASE WHEN n <= $3 AND n % 6 IN (2, 3, 4) THEN 'feat/item-' || n ELSE '' END,
			NULL, 400, 100000, 3, 3, 3
		FROM generate_series(1, $5) n`, seed.Repositories, perfRepositories, perfOpenItems, perfWorkItems-20, perfWorkItems)
	// Runs. Most are finished, spread over the last months and the four devices.
	exec(`INSERT INTO run (id, workspace_id, work_item_id, step_type, device_id, status, lease_expires_at, heartbeat_at,
			started_at, finished_at, input_tokens, output_tokens, cache_read_tokens, estimated_cost_usd, wall_seconds,
			model, cost_kind, step_id)
		SELECT 'r' || n, 'default', 'w' || (1 + n % $2), (ARRAY['plan', 'implement', 'review', 'rework', 'precheck'])[1 + n % 5],
			($1::text[])[1 + n % $3], CASE WHEN n % 11 = 0 THEN 'failed' ELSE 'succeeded' END,
			now() - n * interval '20 minutes' + interval '10 minutes', now() - n * interval '20 minutes' + interval '10 minutes',
			now() - n * interval '20 minutes', now() - n * interval '20 minutes' + interval '10 minutes',
			1000 + n, 200 + n % 50, 5000 + n, (n % 100) / 10.0, 600,
			'claude-sonnet', 'reported', (ARRAY['plan', 'implement', 'review', 'rework', 'precheck'])[1 + n % 5]
		FROM generate_series(1, $4) n`, seed.Devices, perfWorkItems, perfDevices, perfRuns)
	// A running run for every running open item, one of them with an expired lease.
	exec(`INSERT INTO run (id, workspace_id, work_item_id, step_type, device_id, status, lease_expires_at, heartbeat_at, started_at)
		SELECT 'rr' || n, 'default', 'w' || n, 'implement', ($1::text[])[1 + n % $2], 'running',
			CASE WHEN n = 8 THEN now() - interval '1 hour' ELSE now() + interval '10 minutes' END, now(), now() - interval '5 minutes'
		FROM generate_series(1, $3) n WHERE n % 6 = 2`, seed.Devices, perfDevices, perfOpenItems)
	seed.OpenItem = "w2"
	exec(`INSERT INTO audit_log (workspace_id, at, work_item_id, event, sha, reason)
		SELECT 'default', now() - n * interval '3 minutes', 'w' || (1 + n % $1),
			(ARRAY['created', 'step_started', 'step_done', 'ci_green', 'merged'])[1 + n % 5], '', 'seed'
		FROM generate_series(1, $2) n`, perfWorkItems, perfAudit)
	// Cards: one answered card with a decision per decision row, one open card per waiting item.
	exec(`INSERT INTO card (id, workspace_id, work_item_id, reason, question, answer, opened_at, answered_at)
		SELECT 'c' || n, 'default', 'w' || ($1 + 1 + n % $2), 'question', 'Question ' || n, 'yes',
			now() - n * interval '2 hours', now() - n * interval '2 hours' + interval '5 minutes'
		FROM generate_series(1, $3) n`, perfOpenItems, perfWorkItems-perfOpenItems-20, perfDecisions)
	exec(`INSERT INTO card (id, workspace_id, work_item_id, reason, question, opened_at)
		SELECT 'co' || n, 'default', 'w' || n, 'question', 'Open question ' || n, now() - n * interval '1 hour'
		FROM generate_series(1, $1) n WHERE n % 6 = 4`, perfOpenItems)
	exec(`INSERT INTO decision (id, workspace_id, repository_id, work_item_id, card_id, question, answer, decided_at, kind)
		SELECT 'd' || n, 'default', c.repo, c.work_item_id, c.id, c.question, 'yes', c.answered_at,
			CASE WHEN n % 4 = 0 THEN 'decision' ELSE 'routine' END
		FROM (SELECT row_number() OVER (ORDER BY c.id) AS n, c.id, c.work_item_id, c.question, c.answered_at, w.repository_id AS repo
			FROM card c JOIN work_item w ON w.id = c.work_item_id WHERE c.answered_at IS NOT NULL) c`)
	exec(`INSERT INTO decision_record (id, workspace_id, repository_id, path, number, slug, title, status, summary, body)
		SELECT 'dr' || n, 'default', ($1::text[])[1 + n % $2], 'docs/adr/' || n || '.md', n, 'slug-' || n, 'Record ' || n, 'accepted',
			'Summary of the record ' || n, repeat('Body text of the record. ', 40)
		FROM generate_series(1, $3) n`, seed.Repositories, perfRepositories, perfRecords)
	exec(`INSERT INTO learning (work_item_id, workspace_id, state)
		SELECT 'w' || n, 'default', CASE WHEN n % 20 = 0 THEN 'proposed' ELSE 'done' END
		FROM generate_series($1 + 1, $1 + 100) n`, perfOpenItems)
	exec(`INSERT INTO intake_source (id, workspace_id, kind, name, mode, state) VALUES ('is1', 'default', 'api', 'perf', 'inbox', 'active')`)
	exec(`INSERT INTO intake_item (id, workspace_id, source_id, repository_id, external_id, title, state, received_at)
		SELECT 'ii' || n, 'default', 'is1', ($1::text[])[1 + n % $2], 'ext-' || n, 'Intake ' || n,
			CASE WHEN n % 10 = 0 THEN 'new' ELSE 'accepted' END, now() - n * interval '30 minutes'
		FROM generate_series(1, $3) n`, seed.Repositories, perfRepositories, perfIntake)
	exec(`INSERT INTO webhook_delivery (delivery_id, workspace_id, received_at)
		SELECT 'del-' || n, 'default', now() - n * interval '1 minute' FROM generate_series(1, $1) n`, perfDeliveries)
	exec(`ANALYZE`)
	return s, seed
}
