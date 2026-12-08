// Package store keeps the state of Argus in PostgreSQL.
package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// DefaultWorkspaceID is the workspace that migration 0001 creates.
const DefaultWorkspaceID = "default"

// DefaultOnlineWindow is how long a device counts as online after its last contact.
const DefaultOnlineWindow = 90 * time.Second

var (
	// ErrNotFound means the row does not exist in this workspace.
	ErrNotFound = errors.New("not found")
	// ErrNotRunning means the run is unknown or no longer running.
	ErrNotRunning = errors.New("run is not running")
	// ErrNoFreeSlot means the device already runs as many sessions as it has slots.
	ErrNoFreeSlot = errors.New("device has no free slot")
	// ErrRunExists means the work item already has a running run.
	ErrRunExists = errors.New("work item already has a running run")
	// ErrDeviceRevoked means the device is revoked and takes no run.
	ErrDeviceRevoked = errors.New("device is revoked")
	// ErrCardOpen means the work item already has an open card.
	ErrCardOpen = errors.New("work item already has an open card")
	// ErrCardWithdrawn means the card was closed without an answer.
	ErrCardWithdrawn = errors.New("card was withdrawn")
	// ErrNotWaitingOwner means the work item of the card is not waiting for the owner.
	ErrNotWaitingOwner = errors.New("work item is not waiting for the owner")
	// ErrExists means a row with the same unique name or key already exists.
	ErrExists = errors.New("already exists")
	// ErrRepositoryBusy means the repository has a work item that is not done or cancelled.
	ErrRepositoryBusy = errors.New("repository has work items that are not finished")
	// ErrAlreadyAnswered means the card has an answer.
	ErrAlreadyAnswered = errors.New("card is already answered")
)

// Store is the persistence layer. It is safe for concurrent use.
type Store struct {
	pool        *pgxpool.Pool
	workspaceID string
	// OnlineWindow decides when a device counts as online. Zero means DefaultOnlineWindow.
	OnlineWindow time.Duration
	now          func() time.Time
}

// Open connects to PostgreSQL and applies the migrations.
// An empty workspaceID selects the default workspace.
func Open(ctx context.Context, url, workspaceID string) (*Store, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	s := New(pool, workspaceID)
	if err := s.Migrate(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return s, nil
}

// New wraps an existing pool. It does not migrate.
func New(pool *pgxpool.Pool, workspaceID string) *Store {
	if workspaceID == "" {
		workspaceID = DefaultWorkspaceID
	}
	return &Store{pool: pool, workspaceID: workspaceID, now: time.Now}
}

// Close releases the connection pool.
func (s *Store) Close() { s.pool.Close() }

func (s *Store) onlineWindow() time.Duration {
	if s.OnlineWindow > 0 {
		return s.OnlineWindow
	}
	return DefaultOnlineWindow
}

// inTx runs fn in a transaction and commits it, or rolls back on error.
func (s *Store) inTx(ctx context.Context, fn func(pgx.Tx) error) (err error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, tx.Rollback(context.WithoutCancel(ctx)))
		}
	}()
	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// notFound maps pgx.ErrNoRows to ErrNotFound.
func notFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}
