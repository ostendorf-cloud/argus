package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/secretbox"
)

// Workspace states. Only an active workspace is served by the loop and the runner routes.
const (
	// WorkspaceActive is the normal state.
	WorkspaceActive = "active"
	// WorkspaceReauth means the credentials of the workspace need the owner to sign in again.
	WorkspaceReauth = "reauth"
	// WorkspaceSuspended means the workspace is switched off.
	WorkspaceSuspended = "suspended"
)

// Workspace is one row of the workspace table.
type Workspace struct {
	ID   string
	Name string
	// State is one of the Workspace constants above.
	State string
	// StateReason says why the state is not active. It is empty for an active workspace.
	StateReason string
	CreatedAt   time.Time
}

// DB is the connection to PostgreSQL. It holds the few functions that look across workspaces.
// Everything else goes through a Store, which DB.Workspace binds to one workspace. It is safe
// for concurrent use.
type DB struct {
	pool *pgxpool.Pool
	// OnlineWindow is handed to every Store. Zero means DefaultOnlineWindow.
	OnlineWindow time.Duration
	// StepSeed holds the initial step settings of a workspace that LoginUser creates. A step
	// missing in it gets the built in default.
	StepSeed map[core.StepType]core.StepSetting
	// box seals the tokens of the vault. It is nil until SetVault.
	box *secretbox.Box
}

// SetVault gives the database the box that seals and opens the tokens of the users. Call it
// before the first Workspace.
func (d *DB) SetVault(b *secretbox.Box) { d.box = b }

// Limits of the connection pool. A name the URL sets itself keeps the value of the URL.
const (
	// DefaultMaxConns is the size of the pool. The pgx default is the number of CPUs, at least
	// four, which a few devices that poll, the pass of every workspace and the web app outgrow.
	DefaultMaxConns = 12
	// DefaultStatementTimeout ends a statement that runs longer, so one slow query cannot hold a
	// connection and a worker for ever. The migrations run without it.
	DefaultStatementTimeout = "30s"
	// DefaultIdleInTransactionTimeout ends a session that left a transaction open.
	DefaultIdleInTransactionTimeout = "60s"
)

// poolConfig parses the URL and fills the limits it does not set.
func poolConfig(url string) (*pgxpool.Config, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, err
	}
	if !strings.Contains(url, "pool_max_conns") {
		cfg.MaxConns = DefaultMaxConns
	}
	for name, value := range map[string]string{
		"statement_timeout":                   DefaultStatementTimeout,
		"idle_in_transaction_session_timeout": DefaultIdleInTransactionTimeout,
	} {
		if _, ok := cfg.ConnConfig.RuntimeParams[name]; !ok {
			cfg.ConnConfig.RuntimeParams[name] = value
		}
	}
	return cfg, nil
}

// Open connects to PostgreSQL and applies the migrations.
func Open(ctx context.Context, url string) (*DB, error) {
	cfg, err := poolConfig(url)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	d := NewDB(pool)
	if err := d.Migrate(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return d, nil
}

// OpenReadOnlySchema connects to PostgreSQL and never migrates. It is for operator commands:
// they run next to a server that may be of another version, so they must not change the
// schema. Call CheckSchema before the first query.
func OpenReadOnlySchema(ctx context.Context, url string) (*DB, error) {
	cfg, err := poolConfig(url)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	return NewDB(pool), nil
}

// NewDB wraps an existing pool. It does not migrate.
func NewDB(pool *pgxpool.Pool) *DB { return &DB{pool: pool} }

// Close releases the connection pool.
func (d *DB) Close() { d.pool.Close() }

// Workspace returns the store of one workspace. An empty id panics, so a caller that lost the
// workspace fails closed and never works in another one. It does not check that the workspace
// exists: a store of a missing workspace finds no rows.
func (d *DB) Workspace(id string) *Store {
	s := newStore(d.pool, id)
	s.OnlineWindow = d.OnlineWindow
	s.box = d.box
	return s
}

// Workspaces lists every workspace, oldest first.
func (d *DB) Workspaces(ctx context.Context) ([]Workspace, error) {
	rows, err := d.pool.Query(ctx, `SELECT id, name, state, state_reason, created_at FROM workspace
		ORDER BY created_at, id`)
	out, err := collect(rows, err, func(row pgx.Row) (Workspace, error) {
		var w Workspace
		err := row.Scan(&w.ID, &w.Name, &w.State, &w.StateReason, &w.CreatedAt)
		w.CreatedAt = w.CreatedAt.UTC()
		return w, err
	})
	if err != nil {
		return nil, fmt.Errorf("list workspaces: %w", err)
	}
	return out, nil
}

// GetWorkspace loads one workspace, or ErrNotFound.
func (d *DB) GetWorkspace(ctx context.Context, id string) (Workspace, error) {
	var w Workspace
	err := d.pool.QueryRow(ctx, `SELECT id, name, state, state_reason, created_at FROM workspace WHERE id = $1`, id).
		Scan(&w.ID, &w.Name, &w.State, &w.StateReason, &w.CreatedAt)
	if err != nil {
		return Workspace{}, fmt.Errorf("get workspace %s: %w", id, notFound(err))
	}
	w.CreatedAt = w.CreatedAt.UTC()
	return w, nil
}

// CreateWorkspace adds an active workspace with its settings row and the step settings from
// seed, in one transaction. A step missing in seed gets the built in default. An id or a name
// that exists gets ErrExists.
func (d *DB) CreateWorkspace(ctx context.Context, id, name string, seed map[core.StepType]core.StepSetting) error {
	if id == "" {
		return errors.New("create workspace: the id is empty")
	}
	s := newStore(d.pool, id)
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO workspace (id, name) VALUES ($1, $2)`, id, name); err != nil {
			if isUnique(err) {
				return ErrExists
			}
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO settings (workspace_id) VALUES ($1)`, id); err != nil {
			return err
		}
		return seedStepSettings(ctx, tx, id, seed)
	})
	if err != nil {
		return fmt.Errorf("create workspace %s: %w", id, err)
	}
	return nil
}

// SetWorkspaceState sets the state of a workspace and the reason for it. An unknown workspace
// gets ErrNotFound. The database refuses a state outside the Workspace constants.
func (d *DB) SetWorkspaceState(ctx context.Context, id, state, reason string) error {
	tag, err := d.pool.Exec(ctx, `UPDATE workspace SET state = $2, state_reason = $3 WHERE id = $1`,
		id, state, reason)
	if err != nil {
		return fmt.Errorf("set state of workspace %s: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("set state of workspace %s: %w", id, ErrNotFound)
	}
	return nil
}

// SetWorkspaceStateIf sets the state and the reason only while the workspace is in state from.
// It reports whether it changed the row. A suspended workspace so never comes back by accident.
func (d *DB) SetWorkspaceStateIf(ctx context.Context, id, from, to, reason string) (bool, error) {
	tag, err := d.pool.Exec(ctx, `UPDATE workspace SET state = $3, state_reason = $4 WHERE id = $1 AND state = $2`,
		id, from, to, reason)
	if err != nil {
		return false, fmt.Errorf("set state of workspace %s: %w", id, err)
	}
	return tag.RowsAffected() == 1, nil
}

// MarkTokenRejected moves an active workspace to the state reauth, but only while the stored
// token still has the given version. A rejection of a token that was replaced in the meantime
// changes nothing. An empty version means the caller knows no version and the condition is
// the state alone. It reports whether it changed the row.
func (d *DB) MarkTokenRejected(ctx context.Context, id, version, reason string) (bool, error) {
	tag, err := d.pool.Exec(ctx, `UPDATE workspace SET state = $4, state_reason = $5
		WHERE id = $1 AND state = $6
		AND ($2 = '' OR EXISTS (SELECT 1 FROM user_token t JOIN user_workspace w ON w.user_id = t.user_id
			WHERE w.workspace_id = $1 AND t.version = $3))`,
		id, version, version, WorkspaceReauth, reason, WorkspaceActive)
	if err != nil {
		return false, fmt.Errorf("mark the token of workspace %s as rejected: %w", id, err)
	}
	return tag.RowsAffected() == 1, nil
}

// DeviceByID finds a device in any workspace and returns it with the workspace it belongs to.
// The runner routes start here: a device names its workspace by existing in it.
func (d *DB) DeviceByID(ctx context.Context, id string) (DeviceInfo, string, error) {
	var workspaceID string
	err := d.pool.QueryRow(ctx, `SELECT workspace_id FROM device WHERE id = $1`, id).Scan(&workspaceID)
	if err != nil {
		return DeviceInfo{}, "", fmt.Errorf("get device %s: %w", id, notFound(err))
	}
	info, err := d.Workspace(workspaceID).GetDeviceInfo(ctx, id)
	if err != nil {
		return DeviceInfo{}, "", err
	}
	return info, workspaceID, nil
}

// Enrol registers a device with an enrolment token and marks the token used, in one
// transaction. The token is looked up by its hash in every workspace, and the device joins the
// workspace of the token. A token that is unknown, used or expired at now gets ErrNotFound. A
// device name or key that exists gets ErrExists and leaves the token unused.
func (d *DB) Enrol(ctx context.Context, tokenHash []byte, nd NewDevice, inventory []byte, now time.Time) (string, error) {
	if nd.Slots <= 0 {
		nd.Slots = 1
	}
	if len(inventory) == 0 {
		inventory = []byte("{}")
	}
	var id string
	// The store only lends its transaction helper: the token names the workspace.
	s := newStore(d.pool, "enrol")
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var tokenID, workspaceID string
		if err := tx.QueryRow(ctx, `SELECT id, workspace_id FROM enrolment_token
			WHERE token_hash = $1 AND used_at IS NULL AND expires_at > $2 FOR UPDATE`,
			tokenHash, now).Scan(&tokenID, &workspaceID); err != nil {
			return notFound(err)
		}
		err := tx.QueryRow(ctx, `INSERT INTO device (workspace_id, name, public_key, slots, inventory)
			VALUES ($1, $2, $3, $4, $5::jsonb) RETURNING id`,
			workspaceID, nd.Name, nd.PublicKey, nd.Slots, string(inventory)).Scan(&id)
		if isUnique(err) {
			return ErrExists
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE enrolment_token SET used_at = $2, device_id = $3
			WHERE id = $1 AND workspace_id = $4`, tokenID, now, id, workspaceID)
		return err
	})
	if err != nil {
		return "", fmt.Errorf("enrol device %s: %w", nd.Name, err)
	}
	return id, nil
}

// Secret returns the named server secret. The secrets belong to the server and to no
// workspace. On first use it stores what create returns. Two servers that start at once end
// up with the same value.
func (d *DB) Secret(ctx context.Context, name string, create func() ([]byte, error)) ([]byte, error) {
	read := func() ([]byte, error) {
		var value []byte
		err := d.pool.QueryRow(ctx, `SELECT value FROM server_secret WHERE name = $1`, name).Scan(&value)
		return value, err
	}
	value, err := read()
	if err == nil {
		return value, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("read secret %s: %w", name, err)
	}
	if value, err = create(); err != nil {
		return nil, fmt.Errorf("create secret %s: %w", name, err)
	}
	if _, err := d.pool.Exec(ctx, `INSERT INTO server_secret (name, value) VALUES ($1, $2)
		ON CONFLICT DO NOTHING`, name, value); err != nil {
		return nil, fmt.Errorf("store secret %s: %w", name, err)
	}
	if value, err = read(); err != nil {
		return nil, fmt.Errorf("read secret %s: %w", name, err)
	}
	return value, nil
}
