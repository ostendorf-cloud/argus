package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/store"
)

// panicGitHub is a GitHub client whose every call panics. The embedded interface is nil.
type panicGitHub struct{ GitHub }

func TestAPanicInOneWorkspaceTickDoesNotStopTheOthers(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	// The workspace "bad" has an item that waits for CI. Reading its pull request panics.
	if err := e.db.CreateWorkspace(ctx, "bad", "bad", nil); err != nil {
		t.Fatal(err)
	}
	bad := e.db.Workspace("bad")
	repo, err := bad.CreateRepository(ctx, "acme/bad")
	if err != nil {
		t.Fatal(err)
	}
	badItem, err := bad.CreateWorkItem(ctx, core.WorkItem{RepositoryID: repo, Title: "Bad work", Phase: core.PhaseWaitingCI,
		Next: core.StepPrecheck, HeadSHA: "abc", PlannedPaths: []string{"internal/foo"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := bad.SetBranch(ctx, badItem.ID, "argus/bad"); err != nil {
		t.Fatal(err)
	}
	foreign, good := e.otherWorkspace()
	e.srv.githubFor = func(_ context.Context, id string) (GitHub, error) {
		if id == "bad" {
			return panicGitHub{}, nil
		}
		return e.gh, nil
	}

	// A run with an expired lease in the other workspace is marked lost by its pass.
	grepo, err := good.CreateRepository(ctx, "acme/good")
	if err != nil {
		t.Fatal(err)
	}
	item, err := good.CreateWorkItem(ctx, core.WorkItem{RepositoryID: grepo, Title: "Good work", Phase: core.PhaseReady,
		Next: core.StepImplement, PlannedPaths: []string{"internal/foo"}})
	if err != nil {
		t.Fatal(err)
	}
	run, err := good.CreateRun(ctx, item.ID, core.StepImplement, foreign.id, "", time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)

	e.tick()

	if got, err := good.GetRun(ctx, run.ID); err != nil || got.Status != store.RunLost {
		t.Fatalf("the pass of the other workspace did not run: %+v, err = %v", got, err)
	}
	// Other goroutines log too, for example the read of repository files, which logs a stack
	// on purpose. Only the line of the tick counts here.
	var line string
	for _, l := range strings.Split(e.logs.String(), "\n") {
		if strings.Contains(l, "tick: the pass of a workspace panicked") {
			line = l
		}
	}
	if line == "" || !strings.Contains(line, "workspace=bad") {
		t.Fatalf("the panic of the tick was not logged with its workspace: %s", e.logs.String())
	}
	if strings.Contains(line, "goroutine ") || strings.Contains(line, "stack") {
		t.Errorf("the line of the tick carries a stack: %s", line)
	}
}
