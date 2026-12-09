// Package store keeps the state of Argus in PostgreSQL.
package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ostendorf-cloud/argus/internal/secretbox"
)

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
	// ErrDeviceActive means the device is not revoked and cannot be removed.
	ErrDeviceActive = errors.New("device is not revoked")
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
	// ErrRepositoryIsConfig means the repository is the configuration repository of the workspace.
	ErrRepositoryIsConfig = errors.New("repository is the configuration repository")
	// ErrAlreadyAnswered means the card has an answer.
	ErrAlreadyAnswered = errors.New("card is already answered")
)

// Store is the persistence layer of one workspace. Every method reads and writes only the rows
// of that workspace. Only DB.Workspace makes a Store, so no call can forget the workspace.
// It is safe for concurrent use.
type Store struct {
	pool        *pgxpool.Pool
	workspaceID string
	// OnlineWindow decides when a device counts as online. Zero means DefaultOnlineWindow.
	OnlineWindow time.Duration
	now          func() time.Time
	// box seals and opens the token of the vault. Nil means the vault is off.
	box *secretbox.Box
}

// newStore binds a pool to one workspace. An empty workspaceID is a bug of the caller and
// panics: a store never falls back to another workspace.
func newStore(pool *pgxpool.Pool, workspaceID string) *Store {
	if workspaceID == "" {
		panic("store: a store needs a workspace id")
	}
	return &Store{pool: pool, workspaceID: workspaceID, now: time.Now}
}

// WorkspaceID returns the workspace the store is bound to.
func (s *Store) WorkspaceID() string { return s.workspaceID }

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
