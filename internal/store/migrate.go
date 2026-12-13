package store

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/ostendorf-cloud/argus/db"
)

// migrationLockID serialises concurrent starts of several Argus processes.
const migrationLockID int64 = 0x4172677573 // "Argus"

type migration struct {
	Version string // file name without the .sql suffix, for example 0001_init
	SQL     string
}

// loadMigrations reads *.sql files in the root of fsys and returns them in version order.
// Versions must be unique and start with digits so the sort order is the apply order.
func loadMigrations(fsys fs.FS, dir string) ([]migration, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, fmt.Errorf("read migrations: %w", err)
	}
	var out []migration
	seen := map[string]bool{}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".sql") {
			continue
		}
		version := strings.TrimSuffix(name, ".sql")
		if version == "" || version[0] < '0' || version[0] > '9' {
			return nil, fmt.Errorf("migration %q must start with a number", name)
		}
		if seen[version] {
			return nil, fmt.Errorf("duplicate migration %q", version)
		}
		seen[version] = true
		body, err := fs.ReadFile(fsys, path.Join(dir, name))
		if err != nil {
			return nil, fmt.Errorf("read migration %q: %w", name, err)
		}
		out = append(out, migration{Version: version, SQL: string(body)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version < out[j].Version })
	return out, nil
}

// Migrate applies every embedded migration that is not yet recorded in schema_migrations.
// Each migration runs in its own transaction.
func (s *DB) Migrate(ctx context.Context) error {
	migs, err := loadMigrations(db.Migrations, "migrations")
	if err != nil {
		return err
	}
	return s.applyMigrations(ctx, migs)
}

// ErrSchemaMismatch means the migrations recorded in the database differ from the ones of this
// binary, in either direction.
var ErrSchemaMismatch = errors.New("the schema of the database does not match this binary")

// CheckSchema compares the versions in schema_migrations with the embedded migrations and
// changes nothing. A difference in either direction gives an error that wraps
// ErrSchemaMismatch and names the latest version of both sides.
func (s *DB) CheckSchema(ctx context.Context) error {
	migs, err := loadMigrations(db.Migrations, "migrations")
	if err != nil {
		return err
	}
	return s.checkSchema(ctx, migs)
}

func (s *DB) checkSchema(ctx context.Context, migs []migration) error {
	var exists bool
	if err := s.pool.QueryRow(ctx, `SELECT to_regclass('schema_migrations') IS NOT NULL`).Scan(&exists); err != nil {
		return fmt.Errorf("check the schema: %w", err)
	}
	applied := map[string]bool{}
	latestDB := "none"
	if exists {
		rows, err := s.pool.Query(ctx, `SELECT version FROM schema_migrations ORDER BY version`)
		if err != nil {
			return fmt.Errorf("read schema_migrations: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var v string
			if err := rows.Scan(&v); err != nil {
				return err
			}
			applied[v] = true
			latestDB = v
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}
	embedded := map[string]bool{}
	latestBin := "none"
	for _, m := range migs {
		embedded[m.Version] = true
		latestBin = m.Version
	}
	same := len(applied) == len(embedded)
	for v := range embedded {
		same = same && applied[v]
	}
	if same {
		return nil
	}
	return fmt.Errorf("%w: the database has migrations up to %s, this binary has migrations up to %s, use the argus-api binary of the running server",
		ErrSchemaMismatch, latestDB, latestBin)
}

func (s *DB) applyMigrations(ctx context.Context, migs []migration) error {
	// The advisory lock is bound to one connection, so hold one for the whole run.
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("acquire connection: %w", err)
	}
	defer conn.Release()

	// The wait for the lock of another process and the build of an index on a large table may
	// take longer than the statement timeout of the pool. The connection gets its setting back
	// before it returns to the pool, or it is closed.
	if _, err := conn.Exec(ctx, `SET statement_timeout = 0`); err != nil {
		return fmt.Errorf("lift the statement timeout: %w", err)
	}
	defer func() {
		if _, err := conn.Exec(context.WithoutCancel(ctx), `RESET statement_timeout`); err != nil {
			_ = conn.Hijack().Close(context.WithoutCancel(ctx))
		}
	}()

	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, migrationLockID); err != nil {
		return fmt.Errorf("lock migrations: %w", err)
	}
	defer func() {
		// Best effort: closing the connection drops the lock as well.
		_, _ = conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, migrationLockID)
	}()

	if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version    text PRIMARY KEY,
		applied_at timestamptz NOT NULL DEFAULT now()
	)`); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}

	applied := map[string]bool{}
	rows, err := conn.Query(ctx, `SELECT version FROM schema_migrations`)
	if err != nil {
		return fmt.Errorf("read schema_migrations: %w", err)
	}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			rows.Close()
			return err
		}
		applied[v] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	for _, m := range migs {
		if applied[m.Version] {
			continue
		}
		if err := applyOne(ctx, conn, m); err != nil {
			return fmt.Errorf("migration %s: %w", m.Version, err)
		}
	}
	return nil
}

func applyOne(ctx context.Context, conn interface {
	Begin(context.Context) (pgx.Tx, error)
}, m migration) (err error) {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, tx.Rollback(context.WithoutCancel(ctx)))
		}
	}()
	// No arguments means the simple protocol, which allows many statements in one string.
	if _, err = tx.Exec(ctx, m.SQL); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO schema_migrations (version) VALUES ($1)`, m.Version); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
