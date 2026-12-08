package server

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/auth"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/store"
)

// otherWorkspace creates the workspace "other" and enrols a device in it with a token of
// that workspace. The device is what the runner of that workspace looks like to the server.
func (e *env) otherWorkspace() (device, *store.Store) {
	e.t.Helper()
	ctx := context.Background()
	if err := e.db.CreateWorkspace(ctx, "other", "other", nil); err != nil {
		e.t.Fatal(err)
	}
	st := e.db.Workspace("other")
	if err := st.CreateEnrolmentToken(ctx, hashToken("token-of-other"), e.clock.Now().Add(time.Hour)); err != nil {
		e.t.Fatal(err)
	}
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		e.t.Fatal(err)
	}
	var resp api.EnrolResponse
	if status := e.call(e.anon, http.MethodPost, "/runner/v1/enrol",
		api.EnrolRequest{Token: "token-of-other", Name: "other-mac", PublicKey: pub,
			Inventory: api.Inventory{Protocol: api.ProtocolVersion, OS: "darwin"}}, &resp, nil); status != http.StatusOK {
		e.t.Fatalf("enrol in the other workspace = %d", status)
	}
	if _, err := st.GetDeviceInfo(ctx, resp.DeviceID); err != nil {
		e.t.Fatalf("the device joined the wrong workspace: %v", err)
	}
	return device{id: resp.DeviceID, key: key}, st
}

func TestADeviceOfOneWorkspaceCannotTouchARunOfAnother(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	mine := e.enrol("mac")
	item := e.newItem("Own work")
	job := e.job(mine)
	foreign, _ := e.otherWorkspace()

	// The run belongs to a device of the default workspace. The device of "other" signs
	// correctly and still gets nothing.
	for _, tc := range []struct {
		name, path string
		body       any
	}{
		{"heartbeat", "/runner/v1/runs/" + job.RunID + "/heartbeat", api.HeartbeatRequest{SessionID: "stolen"}},
		{"token", "/runner/v1/runs/" + job.RunID + "/token", nil},
		{"finish", "/runner/v1/runs/" + job.RunID + "/finish", api.FinishRequest{Outcome: api.OutcomeCancelled}},
	} {
		var out map[string]any
		status := e.runner(foreign, tc.path, tc.body, &out)
		if status != http.StatusNotFound && status != http.StatusConflict {
			t.Errorf("%s of a foreign run = %d %v, want 404 or 409", tc.name, status, out)
		}
		if _, ok := out["token"]; ok {
			t.Errorf("%s of a foreign run handed out a token", tc.name)
		}
	}
	run, err := e.store.GetRun(ctx, job.RunID)
	if err != nil || run.Status != store.RunRunning || run.SessionID != "" {
		t.Fatalf("the run of the default workspace changed: %+v, err = %v", run, err)
	}
	e.state(item.ID, "running", "implement")

	// The owner of the run still reaches it.
	if status := e.runner(mine, "/runner/v1/runs/"+job.RunID+"/heartbeat", api.HeartbeatRequest{SessionID: "mine"}, nil); status != http.StatusOK {
		t.Fatalf("heartbeat of the own run = %d", status)
	}
	// The foreign device gets none of the work of the default workspace.
	e.noJob(foreign)
}

func TestWorkspaceThatIsNotActiveGetsNoJobAndNoPass(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	foreign, st := e.otherWorkspace()
	repo, err := st.CreateRepository(ctx, "acme/other")
	if err != nil {
		t.Fatal(err)
	}
	item, err := st.CreateWorkItem(ctx, core.WorkItem{RepositoryID: repo, Title: "Other work", Phase: core.PhaseReady,
		Next: core.StepImplement, PlannedPaths: []string{"internal/foo"}})
	if err != nil {
		t.Fatal(err)
	}

	if err := e.db.SetWorkspaceState(ctx, "other", store.WorkspaceReauth, "sign in again"); err != nil {
		t.Fatal(err)
	}
	e.noJob(foreign)

	// A run whose lease has ended is not touched while the workspace is not active.
	run, err := st.CreateRun(ctx, item.ID, core.StepImplement, foreign.id, "", time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	e.tick()
	if got, err := st.GetRun(ctx, run.ID); err != nil || got.Status != store.RunRunning {
		t.Fatalf("a workspace in state reauth got a pass of the loop: %+v, err = %v", got, err)
	}

	if err := e.db.SetWorkspaceState(ctx, "other", store.WorkspaceActive, ""); err != nil {
		t.Fatal(err)
	}
	e.tick()
	if got, err := st.GetRun(ctx, run.ID); err != nil || got.Status != store.RunLost {
		t.Fatalf("the active workspace got no pass of the loop: %+v, err = %v", got, err)
	}
}

func TestTheLoopMemoryIsPrunedPerWorkspace(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	_, st := e.otherWorkspace()
	def := e.srv.memoryOf(store.DefaultWorkspaceID)
	other := e.srv.memoryOf("other")
	def.greenSeen["gone-default"] = "sha"
	other.greenSeen["gone-other"] = "sha"
	other.failingSince["gone-other"] = time.Now()

	// The pass of "other" ends early, because of its global pause. The pass of the default
	// workspace runs to the end and prunes only its own memory.
	if err := st.SetGlobalPause(ctx, true); err != nil {
		t.Fatal(err)
	}
	e.tick()
	if _, ok := def.greenSeen["gone-default"]; ok {
		t.Error("the memory of the default workspace was not pruned")
	}
	if _, ok := other.greenSeen["gone-other"]; !ok || len(other.failingSince) != 1 {
		t.Errorf("the early pass of one workspace changed the memory of another pass: %v %v", other.greenSeen, other.failingSince)
	}

	if err := st.SetGlobalPause(ctx, false); err != nil {
		t.Fatal(err)
	}
	e.tick()
	if len(other.greenSeen) != 0 || len(other.failingSince) != 0 {
		t.Errorf("the finished pass left memory behind: %v %v", other.greenSeen, other.failingSince)
	}
}

func TestLocksArePerWorkspace(t *testing.T) {
	e := newEnv(t)
	def, other := e.srv.memoryOf(store.DefaultWorkspaceID), e.srv.memoryOf("other")
	if def == other || e.srv.memoryOf("other") != other {
		t.Fatal("every workspace has one memory of its own")
	}
	def.assignMu.Lock()
	def.reachable.mu.Lock()
	defer def.assignMu.Unlock()
	defer def.reachable.mu.Unlock()
	if !other.assignMu.TryLock() || !other.reachable.mu.TryLock() {
		t.Fatal("a lock of one workspace holds up another workspace")
	}
	other.assignMu.Unlock()
	other.reachable.mu.Unlock()
}

func TestAUserWithoutAWorkspaceGetsNone(t *testing.T) {
	e := newEnv(t)
	reached := false
	h := e.srv.inWorkspace(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached = true
		if got := ws(r).id; got != store.DefaultWorkspaceID {
			t.Errorf("workspace of the request = %q", got)
		}
	}))
	for _, tc := range []struct {
		name string
		user auth.User
		want int
	}{
		{"no workspace id", auth.User{Subject: "u"}, http.StatusForbidden},
		{"unknown workspace", auth.User{Subject: "u", WorkspaceID: "ghost"}, http.StatusForbidden},
		{"default workspace", auth.User{Subject: "u", WorkspaceID: store.DefaultWorkspaceID}, http.StatusOK},
	} {
		reached = false
		req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
		req = req.WithContext(auth.WithUser(req.Context(), tc.user))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.want || reached != (tc.want == http.StatusOK) {
			t.Errorf("%s: status %d, handler reached %v, want %d", tc.name, rec.Code, reached, tc.want)
		}
	}
	// A request without any user is not logged in.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/me", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("no user: status %d", rec.Code)
	}
}

func TestOwnerRequestsRunInTheWorkspaceOfTheUser(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	_, st := e.otherWorkspace()
	if _, err := st.CreateRepository(ctx, "acme/other"); err != nil {
		t.Fatal(err)
	}
	// The owner is in the default workspace and sees none of the repositories of "other".
	var repos []api.Repository
	e.must(http.StatusOK, http.MethodGet, "/api/v1/repositories", nil, &repos)
	if len(repos) != 0 {
		t.Fatalf("repositories of the default workspace = %+v", repos)
	}
	repo := e.repo()
	if _, err := st.GetRepository(ctx, repo.ID); err == nil {
		t.Fatal("a repository created by the owner shows up in another workspace")
	}
}
