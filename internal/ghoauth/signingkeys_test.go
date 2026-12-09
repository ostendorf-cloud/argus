package ghoauth

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const (
	testKey1 = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"
	testKey2 = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIGuBIlYk1aJYe9WRXAHxFYFNWRlr0YpzZ8pTzWWhRfT0"
)

func has(scopes []string, want string) bool {
	for _, s := range scopes {
		if s == want {
			return true
		}
	}
	return false
}

func (f *fakeGitHub) listKeysRoute(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !has(f.keyScopes, ScopeReadSigningKey) && !has(f.keyScopes, ScopeSigningKey) && !has(f.keyScopes, ScopeAdminSigningKey) {
		http.NotFound(w, r)
		return
	}
	_ = json.NewEncoder(w).Encode(f.keys)
}

func (f *fakeGitHub) addKeyRoute(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !has(f.keyScopes, ScopeSigningKey) && !has(f.keyScopes, ScopeAdminSigningKey) {
		http.NotFound(w, r)
		return
	}
	var body map[string]string
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	if f.keyRefusal != "" {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"message":"Validation Failed","errors":[{"resource":"SshSigningKey","code":"custom","message":"` + f.keyRefusal + `"}]}`))
		return
	}
	f.keyPosts = append(f.keyPosts, body)
	f.keys = append(f.keys, SigningKey{ID: int64(len(f.keys) + 1), Key: body["key"], Title: body["title"]})
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]any{"id": len(f.keys), "key": body["key"], "title": body["title"]})
}

func TestSigningKeysListsTheKeysOfTheAccount(t *testing.T) {
	f := newFakeGitHub(t)
	f.keyScopes = []string{ScopeReadSigningKey}
	f.keys = []SigningKey{{ID: 1, Key: testKey1 + " comment", Title: "laptop"}}
	got, err := f.client(nil, nil).SigningKeys(t.Context(), "gho_fake")
	if err != nil || len(got) != 1 || got[0].Title != "laptop" || got[0].Key != testKey1+" comment" {
		t.Fatalf("keys = %+v, err = %v", got, err)
	}
}

func TestSigningKeysWithoutTheScopeIsAnErrorThatSaysSo(t *testing.T) {
	f := newFakeGitHub(t)
	f.keys = []SigningKey{{ID: 1, Key: testKey1}}
	_, err := f.client(nil, nil).SigningKeys(t.Context(), "gho_fake")
	if !errors.Is(err, ErrNoSigningKeyScope) {
		t.Fatalf("err = %v, want ErrNoSigningKeyScope", err)
	}
}

func TestAddSigningKeySendsKeyAndTitleOnly(t *testing.T) {
	f := newFakeGitHub(t)
	f.keyScopes = []string{ScopeSigningKey}
	if err := f.client(nil, nil).AddSigningKey(t.Context(), "gho_fake", "Work", testKey2); err != nil {
		t.Fatal(err)
	}
	if len(f.keyPosts) != 1 || len(f.keyPosts[0]) != 2 || f.keyPosts[0]["title"] != "Work" || f.keyPosts[0]["key"] != testKey2 {
		t.Fatalf("posts = %+v", f.keyPosts)
	}
	// The write scope includes the read scope: the list shows the new key.
	got, err := f.client(nil, nil).SigningKeys(t.Context(), "gho_fake")
	if err != nil || len(got) != 1 || got[0].Key != testKey2 {
		t.Fatalf("keys = %+v, err = %v", got, err)
	}
}

func TestAddSigningKeyReportsTheReasonOfAnRefusal(t *testing.T) {
	f := newFakeGitHub(t)
	f.keyScopes = []string{ScopeSigningKey}
	// The text goes into the JSON of the fake as it is: the backslash n is a line break there.
	f.keyRefusal = `Key is already in use\nby another account`
	err := f.client(nil, nil).AddSigningKey(t.Context(), "gho_fake", "Work", testKey2)
	var refused *RefusedError
	if !errors.As(err, &refused) {
		t.Fatalf("err = %v, want a refusal", err)
	}
	// The text is one clean line.
	if refused.Reason != "Key is already in use by another account" || strings.ContainsAny(refused.Reason, "\n\r") {
		t.Fatalf("reason = %q", refused.Reason)
	}
}

func TestAddSigningKeyWithoutTheWriteScope(t *testing.T) {
	f := newFakeGitHub(t)
	f.keyScopes = []string{ScopeReadSigningKey}
	err := f.client(nil, nil).AddSigningKey(t.Context(), "gho_fake", "Work", testKey2)
	if !errors.Is(err, ErrNoSigningKeyScope) {
		t.Fatalf("err = %v", err)
	}
	if len(f.keyPosts) != 0 {
		t.Fatalf("posts = %+v", f.keyPosts)
	}
}

// newStatusServer answers every request with the status and returns its URL.
func newStatusServer(t *testing.T, status int) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestSigningKeyCallsMapTheOtherStatuses(t *testing.T) {
	// A token GitHub does not accept.
	srv := newStatusServer(t, http.StatusUnauthorized)
	bad, _ := New(Config{ClientID: "i", ClientSecret: "s", WebBase: srv, APIBase: srv}, nil)
	if _, err := bad.SigningKeys(t.Context(), "x"); !errors.Is(err, ErrBadToken) {
		t.Fatalf("401: %v", err)
	}
	if err := bad.AddSigningKey(t.Context(), "x", "t", testKey1); !errors.Is(err, ErrBadToken) {
		t.Fatalf("401 on add: %v", err)
	}
	down := newStatusServer(t, http.StatusBadGateway)
	broken, _ := New(Config{ClientID: "i", ClientSecret: "s", WebBase: down, APIBase: down}, nil)
	if _, err := broken.SigningKeys(t.Context(), "x"); !errors.Is(err, ErrTemporary) {
		t.Fatalf("502: %v", err)
	}
	if err := broken.AddSigningKey(t.Context(), "x", "t", testKey1); !errors.Is(err, ErrTemporary) {
		t.Fatalf("502 on add: %v", err)
	}
}

func TestSigningKeyScopes(t *testing.T) {
	for _, tc := range []struct {
		scopes    []string
		list, add bool
	}{
		{nil, false, false},
		{[]string{"repo", "user:email"}, false, false},
		{[]string{ScopeReadSigningKey}, true, false},
		{[]string{ScopeSigningKey}, true, true},
		{[]string{ScopeAdminSigningKey}, true, true},
	} {
		if got := CanListSigningKeys(tc.scopes); got != tc.list {
			t.Errorf("CanListSigningKeys(%v) = %v", tc.scopes, got)
		}
		if got := CanAddSigningKey(tc.scopes); got != tc.add {
			t.Errorf("CanAddSigningKey(%v) = %v", tc.scopes, got)
		}
	}
}
