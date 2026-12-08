package server

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/github"
	"github.com/ostendorf-cloud/argus/internal/store"
)

func TestThePushTokenIsServedOnlyForAnActiveWorkspace(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	dev := e.enrol("mac")
	e.newItem("Pushes")
	job := e.job(dev)
	path := "/runner/v1/runs/" + job.RunID + "/token"

	var token api.GitToken
	if status := e.runner(dev, path, nil, &token); status != http.StatusOK || token.Token == "" {
		t.Fatalf("active workspace: status %d", status)
	}
	for state, want := range map[string]int{store.WorkspaceReauth: http.StatusConflict, store.WorkspaceSuspended: http.StatusForbidden} {
		if err := e.db.SetWorkspaceState(ctx, e.store.WorkspaceID(), state, "test"); err != nil {
			t.Fatal(err)
		}
		var got api.GitToken
		if status := e.runner(dev, path, nil, &got); status != want || got.Token != "" {
			t.Fatalf("state %s: status %d, token %q, want %d and no token", state, status, got.Token, want)
		}
	}
	if err := e.db.SetWorkspaceState(ctx, e.store.WorkspaceID(), store.WorkspaceActive, ""); err != nil {
		t.Fatal(err)
	}
	if status := e.runner(dev, path, nil, nil); status != http.StatusOK {
		t.Fatalf("active again: status %d", status)
	}
}

func TestARejectionOfAnOldTokenDoesNotBreakTheNewOne(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id := e.store.WorkspaceID()
	stale, err := e.srv.wsOf(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	// The user stores a new token while a call with the old one is on its way.
	e.must(http.StatusOK, http.MethodPut, "/api/v1/profile/token", api.TokenUpload{Token: "ghp_fake_new"}, nil)
	e.gh.set(func(f *fakeGitHub) { f.prErr = fmt.Errorf("status 401: %w", github.ErrUnauthorized) })
	if _, err := stale.gh.GetPR(ctx, "acme/app", 1); err == nil {
		t.Fatal("the fake did not fail")
	}
	if w, _ := e.db.GetWorkspace(ctx, id); w.State != store.WorkspaceActive {
		t.Fatalf("a rejection of the old token set the state %s", w.State)
	}
	// A client made after the new token counts.
	fresh, err := e.srv.wsOf(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fresh.gh.GetPR(ctx, "acme/app", 1); err == nil {
		t.Fatal("the fake did not fail")
	}
	if w, _ := e.db.GetWorkspace(ctx, id); w.State != store.WorkspaceReauth {
		t.Fatalf("state = %s, want reauth", w.State)
	}
}

func TestExpiredSessionsArePurgedAtMostOncePerHour(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	count := func() int {
		var n int
		if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM login_session WHERE expires_at < $1`, e.clock.Now()).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	add := func(hash string) {
		if err := e.db.CreateSession(ctx, e.userID(), []byte(hash), e.clock.Now().Add(-time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	add("old-1")
	e.tick()
	if n := count(); n != 0 {
		t.Fatalf("expired sessions after the first pass = %d", n)
	}
	// The valid session of the owner stays.
	e.must(http.StatusOK, http.MethodGet, "/api/v1/me", nil, nil)

	add("old-2")
	e.tick()
	if n := count(); n != 1 {
		t.Fatalf("a second pass within the hour purged: %d left", n)
	}
	e.clock.Add(time.Hour)
	e.tick()
	if n := count(); n != 0 {
		t.Fatalf("after an hour %d are left", n)
	}
}

// userID is the id of the logged in owner.
func (e *env) userID() string {
	e.t.Helper()
	var id string
	if err := e.pool.QueryRow(context.Background(), `SELECT user_id FROM user_workspace WHERE workspace_id = $1`, e.store.WorkspaceID()).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	return id
}

func TestApprovingAPlanNeedsTheSetup(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item, _ := e.toGate(dev, testPlan(testSlice("a"), testSlice("b", "a")))

	if err := e.store.DeleteToken(context.Background()); err != nil {
		t.Fatal(err)
	}
	if status := e.approve(item.ID, api.PlanApproval{Round: 1}); status != http.StatusConflict {
		t.Fatalf("approve without a token = %d, want 409", status)
	}
	if d := e.detail(item.ID); len(d.Children) != 0 {
		t.Fatalf("the refused approval created %d children", len(d.Children))
	}
	if err := e.store.SaveToken(context.Background(), "ghp_fake_back", store.TokenRecord{Kind: "classic", GitHubLogin: "x", GitHubID: 1}); err != nil {
		t.Fatal(err)
	}
	if status := e.approve(item.ID, api.PlanApproval{Round: 1}); status != http.StatusOK {
		t.Fatalf("approve with the setup done = %d", status)
	}
}
