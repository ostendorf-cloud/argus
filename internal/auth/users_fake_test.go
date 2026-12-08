package auth

import (
	"context"
	"encoding/hex"
	"fmt"
	"sync"
	"time"

	"github.com/ostendorf-cloud/argus/internal/store"
)

// memUsers is Users in memory.
type memUsers struct {
	mu       sync.Mutex
	users    map[string]*store.User // by kind, issuer and subject
	removed  map[string]bool        // by user id
	sessions map[string]memSession  // by hex of the id hash
	// failLogin makes LoginUser fail, sessionErr makes SessionUser fail.
	failLogin  error
	sessionErr error
	// deleteErr makes DeleteSession fail.
	deleteErr error
	// githubLogins records what Sign in with GitHub stored.
	githubLogins []store.GitHubLogin
}

type memSession struct {
	userID  string
	expires time.Time
}

func newMemUsers() *memUsers {
	return &memUsers{users: map[string]*store.User{}, removed: map[string]bool{}, sessions: map[string]memSession{}}
}

func (m *memUsers) LoginUser(_ context.Context, in store.Identity, _ time.Time) (store.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failLogin != nil {
		return store.User{}, m.failLogin
	}
	key := in.Kind + "|" + in.Issuer + "|" + in.Subject
	u, ok := m.users[key]
	if !ok {
		n := len(m.users) + 1
		u = &store.User{ID: fmt.Sprintf("user-%d", n), Kind: in.Kind, Issuer: in.Issuer, Subject: in.Subject,
			WorkspaceID: fmt.Sprintf("ws-%d", n)}
		m.users[key] = u
	}
	if m.removed[u.ID] {
		return store.User{}, store.ErrUserRemoved
	}
	u.DisplayName = in.DisplayName
	return *u, nil
}

// LoginGitHub is GitHubUsers. Like the database it brings a removed user back.
func (m *memUsers) LoginGitHub(_ context.Context, in store.GitHubLogin, _ time.Time) (store.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failLogin != nil {
		return store.User{}, m.failLogin
	}
	m.githubLogins = append(m.githubLogins, in)
	key := in.Identity.Kind + "|" + in.Identity.Issuer + "|" + in.Identity.Subject
	u, ok := m.users[key]
	if !ok {
		n := len(m.users) + 1
		u = &store.User{ID: fmt.Sprintf("user-%d", n), Kind: in.Identity.Kind, Subject: in.Identity.Subject,
			WorkspaceID: fmt.Sprintf("ws-%d", n)}
		m.users[key] = u
	}
	delete(m.removed, u.ID)
	u.DisplayName = in.Identity.DisplayName
	return *u, nil
}

func (m *memUsers) CreateSession(_ context.Context, userID string, idHash []byte, expires time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessions[hex.EncodeToString(idHash)] = memSession{userID: userID, expires: expires}
	return nil
}

func (m *memUsers) SessionUser(_ context.Context, idHash []byte, now time.Time) (store.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sessionErr != nil {
		return store.User{}, m.sessionErr
	}
	s, ok := m.sessions[hex.EncodeToString(idHash)]
	if !ok || !now.Before(s.expires) || m.removed[s.userID] {
		return store.User{}, store.ErrNotFound
	}
	for _, u := range m.users {
		if u.ID == s.userID {
			return *u, nil
		}
	}
	return store.User{}, store.ErrNotFound
}

func (m *memUsers) DeleteSession(_ context.Context, idHash []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.deleteErr != nil {
		return m.deleteErr
	}
	delete(m.sessions, hex.EncodeToString(idHash))
	return nil
}

// remove marks a user removed, as the database does.
func (m *memUsers) remove(userID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.removed[userID] = true
}

// count returns the number of users.
func (m *memUsers) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.users)
}

// sessionCount returns the number of session rows.
func (m *memUsers) sessionCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sessions)
}
