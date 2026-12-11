package store

import (
	"context"
	"os"
	"testing"
)

func TestOpenMigratesAndLimitsTheStatementsOfTheRequests(t *testing.T) {
	testPool(t) // skips without a database and wipes the schema
	ctx := context.Background()
	d, err := Open(ctx, os.Getenv(envURL))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	// Run the migrations again: the connection of the first run went back to the pool.
	if err := d.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	var timeout string
	if err := d.pool.QueryRow(ctx, `SHOW statement_timeout`).Scan(&timeout); err != nil {
		t.Fatal(err)
	}
	if timeout != DefaultStatementTimeout {
		t.Errorf("statement_timeout = %q, want %q", timeout, DefaultStatementTimeout)
	}
	if got := d.pool.Config().MaxConns; got != DefaultMaxConns {
		t.Errorf("MaxConns = %d, want %d", got, DefaultMaxConns)
	}
}

func TestPoolConfigFillsTheLimitsTheURLLeavesOut(t *testing.T) {
	cfg, err := poolConfig("postgres://u@localhost/argus")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MaxConns != DefaultMaxConns {
		t.Errorf("MaxConns = %d, want %d", cfg.MaxConns, DefaultMaxConns)
	}
	if got := cfg.ConnConfig.RuntimeParams["statement_timeout"]; got != DefaultStatementTimeout {
		t.Errorf("statement_timeout = %q", got)
	}
	if got := cfg.ConnConfig.RuntimeParams["idle_in_transaction_session_timeout"]; got != DefaultIdleInTransactionTimeout {
		t.Errorf("idle_in_transaction_session_timeout = %q", got)
	}
}

func TestPoolConfigKeepsWhatTheURLSets(t *testing.T) {
	cfg, err := poolConfig("postgres://u@localhost/argus?pool_max_conns=3&statement_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MaxConns != 3 {
		t.Errorf("MaxConns = %d, want 3", cfg.MaxConns)
	}
	if got := cfg.ConnConfig.RuntimeParams["statement_timeout"]; got != "5000" {
		t.Errorf("statement_timeout = %q, want 5000", got)
	}
}
