package store

import (
	"testing"
	"testing/fstest"
	"time"

	"github.com/ostendorf-cloud/argus/db"
)

func TestLoadMigrationsOrdersByVersion(t *testing.T) {
	fsys := fstest.MapFS{
		"m/0010_later.sql":  {Data: []byte("SELECT 10;")},
		"m/0002_second.sql": {Data: []byte("SELECT 2;")},
		"m/0001_first.sql":  {Data: []byte("SELECT 1;")},
		"m/README.md":       {Data: []byte("ignored")},
	}
	got, err := loadMigrations(fsys, "m")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"0001_first", "0002_second", "0010_later"}
	if len(got) != len(want) {
		t.Fatalf("got %d migrations, want %d", len(got), len(want))
	}
	for i, m := range got {
		if m.Version != want[i] {
			t.Errorf("position %d: got %s, want %s", i, m.Version, want[i])
		}
	}
}

func TestLoadMigrationsRejectsUnnumberedFile(t *testing.T) {
	fsys := fstest.MapFS{"m/init.sql": {Data: []byte("SELECT 1;")}}
	if _, err := loadMigrations(fsys, "m"); err == nil {
		t.Fatal("want an error for a file without a leading number")
	}
}

func TestEmbeddedMigrationsStartWithInit(t *testing.T) {
	got, err := loadMigrations(db.Migrations, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) == 0 || got[0].Version != "0001_init" {
		t.Fatalf("first migration must be 0001_init, got %+v", got)
	}
	if got[0].SQL == "" {
		t.Fatal("0001_init is empty")
	}
}

func TestMissingURLIsFailureInCI(t *testing.T) {
	if !missingURLIsFailure("true") {
		t.Error("a missing database URL must fail when CI is set")
	}
	if missingURLIsFailure("") {
		t.Error("a missing database URL must skip outside CI")
	}
}

func TestOnlineWindowDefault(t *testing.T) {
	s := &Store{}
	if s.onlineWindow() != DefaultOnlineWindow {
		t.Errorf("window = %v, want %v", s.onlineWindow(), DefaultOnlineWindow)
	}
	s.OnlineWindow = time.Minute
	if s.onlineWindow() != time.Minute {
		t.Errorf("window = %v, want 1m", s.onlineWindow())
	}
}

func TestRunStatusFinished(t *testing.T) {
	if RunRunning.Finished() {
		t.Error("running must not count as finished")
	}
	for _, s := range []RunStatus{RunSucceeded, RunFailed, RunLost, RunOverBudget, RunCancelled} {
		if !s.Finished() {
			t.Errorf("%s must count as finished", s)
		}
	}
	if RunStatus("bogus").Finished() {
		t.Error("an unknown status must not count as finished")
	}
}
