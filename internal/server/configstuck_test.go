package server

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestACheckThatRunsTooLongIsGivenUpWithAClearError(t *testing.T) {
	old := configSyncStuck
	t.Cleanup(func() { configSyncStuck = old })
	e := newEnv(t)
	ctx := context.Background()
	block, entered := make(chan struct{}), make(chan struct{}, 4)
	var once sync.Once
	release := func() { once.Do(func() { close(block) }) }
	t.Cleanup(release)
	e.gh.editConfig("acme/slow", func(r *fakeConfigRepo) {
		r.block, r.entered = block, entered
		r.head = fakeSHA(1)
		r.trees[fakeSHA(1)] = validConfigFiles(nil)
	})
	if err := e.store.SetConfigRepo(ctx, "acme/slow", ""); err != nil {
		t.Fatal(err)
	}
	e.tick()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the check never started")
	}
	first := e.overview()
	if !first.Syncing || first.SyncStartedAt == nil || first.CheckError != "" {
		t.Fatalf("overview during the check = %+v", first)
	}
	// A check younger than the bound is left alone.
	e.clock.Add(time.Hour)
	e.tick()
	if ov := e.overview(); ov.CheckError != "" || !ov.SyncStartedAt.Equal(*first.SyncStartedAt) {
		t.Fatalf("a young check was disturbed: %+v", ov)
	}
	// Past the bound it is given up: the reason is stored and a new check takes its place.
	configSyncStuck = time.Nanosecond
	e.tick()
	waitFor(t, "the new check", func() bool {
		ov := e.overview()
		return ov.SyncStartedAt != nil && ov.SyncStartedAt.After(*first.SyncStartedAt)
	})
	if ov := e.overview(); !strings.Contains(ov.CheckError, "did not end") {
		t.Fatalf("check error = %q, want the reason of the given up check", ov.CheckError)
	}
	release()
	e.srv.Wait()
	waitFor(t, "the checks to end", func() bool { return !e.overview().Syncing })
}
