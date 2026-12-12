//go:build unix

package e2e

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
)

// fileExists reports whether a file of the fake agent CLI exists.
func (s *stack) fileExists(name string) bool {
	_, err := os.Stat(filepath.Join(s.fakeDir, name))
	return err == nil
}

// release lets the sessions that hold go on.
func (s *stack) release() {
	s.t.Helper()
	if err := os.WriteFile(filepath.Join(s.fakeDir, "release"), nil, 0o644); err != nil {
		s.t.Fatal(err)
	}
}

// runningRuns lists the runs of the items that are running now.
func runningRuns(ds ...api.WorkItemDetail) []api.Run {
	var out []api.Run
	for _, d := range ds {
		for _, r := range d.Runs {
			if r.Status == "running" {
				out = append(out, r)
			}
		}
	}
	return out
}

// TestTwoDevicesTwoRepositories hands two work items of two repositories to two devices at once,
// then lets two items of one repository with the same planned paths wait for each other.
func TestTwoDevicesTwoRepositories(t *testing.T) {
	s := newStack(t)
	a, b := s.enrol("alpha"), s.enrol("beta")
	pub, err := signingKeyOf(a)
	if err != nil {
		t.Fatal(err)
	}
	s.gh.registerKey(pub)
	pubB, err := signingKeyOf(b)
	if err != nil {
		t.Fatal(err)
	}
	s.gh.registerKey(pubB)
	s.gh.addLib(map[string]string{
		"README.md":                "lib\n",
		"internal/foo/foo.go":      "package foo\n\nfunc Add(a, b int) int { return a + b }\n",
		"internal/foo/foo_test.go": "package foo\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif Add(1, 2) != 3 {\n\t\tt.Fatal(\"add\")\n\t}\n}\n",
	})
	app := s.repo()
	var lib api.Repository
	s.must(http.StatusOK, http.MethodPost, "/api/v1/repositories", api.NewRepository{Name: libRepoName}, &lib)
	setBehaviour(t, s.fakeDir, behaviour{Hold: true})

	first, second := s.newSlice(app.ID, "Name the sum"), s.newSlice(lib.ID, "Name the sum")
	s.start(a)
	s.start(b)
	// Both sessions run now, one on each device, and none is handed out twice.
	s.waitFor("both sessions to run", func() bool { return s.fileExists("held-0") && s.fileExists("held-1") })
	dFirst, dSecond := s.detail(first.ID), s.detail(second.ID)
	running := runningRuns(dFirst, dSecond)
	if len(running) != 2 || running[0].DeviceID == running[1].DeviceID || len(dFirst.Runs) != 1 || len(dSecond.Runs) != 1 {
		t.Fatalf("running runs = %+v\nfirst %+v\nsecond %+v", running, dFirst.Runs, dSecond.Runs)
	}
	s.release()
	s.awaitDone(first.ID)
	s.awaitDone(second.ID)
	for _, id := range []string{first.ID, second.ID} {
		n := 0
		for _, r := range s.detail(id).Runs {
			if r.Step == "implement" {
				n++
			}
		}
		if n != 1 {
			t.Fatalf("work item %s ran %d implement sessions", id, n)
		}
	}
	s.noAgentErrors()
}

// TestOneDeviceOverlappingItems gives one device with two slots three items of the same
// repository. The second is on the paths of the first and waits for it although a slot is free.
// The third is on other paths and starts at once on that slot.
func TestOneDeviceOverlappingItems(t *testing.T) {
	s := newStack(t)
	dev := s.enrolSlots("laptop", 2)
	pub, err := signingKeyOf(dev)
	if err != nil {
		t.Fatal(err)
	}
	s.gh.registerKey(pub)
	repo := s.repo()
	setBehaviour(t, s.fakeDir, behaviour{Hold: true})

	first := s.newSlice(repo.ID, "Name the sum")
	s.start(dev)
	s.waitFor("the first session to run", func() bool { return s.fileExists("held-0") })
	second := s.newSlice(repo.ID, "Name the sum (second)")
	third := s.newSliceAt(repo.ID, "Name the bar", "Add the function Bar to internal/bar and test it.", "internal/bar")
	// The third item takes the free slot and finishes while the first still holds its paths.
	s.awaitDone(third.ID)
	// A slot is free now, and the second item still has no run: it waits for the paths.
	if d := s.detail(second.ID); len(d.Runs) != 0 || d.Phase != "ready" {
		t.Fatalf("the second item = %s/%s, runs %+v", d.Phase, d.NextStep, d.Runs)
	}
	if d := s.detail(first.ID); d.Phase != "running" || len(d.Runs) != 1 || d.Runs[0].Status != "running" {
		t.Fatalf("the first item = %s/%s, runs %+v", d.Phase, d.NextStep, d.Runs)
	}
	s.release()
	done := s.awaitDone(first.ID)
	s.awaitDone(second.ID)
	// The second implement session started after the first one ended.
	var firstEnd, secondStart time.Time
	for _, r := range done.Runs {
		if r.Step == "implement" && r.FinishedAt != nil {
			firstEnd = *r.FinishedAt
		}
	}
	for _, r := range s.detail(second.ID).Runs {
		if r.Step == "implement" {
			secondStart = r.StartedAt
		}
	}
	if firstEnd.IsZero() || secondStart.Before(firstEnd) {
		t.Fatalf("the second implement run started at %s, the first ended at %s", secondStart, firstEnd)
	}
	// Every merge applied its own change to the default branch, so it holds the change of the
	// first item and of the second one, although the third item merged before the first.
	for _, file := range []string{"internal/foo/foo.go", "internal/foo/total.go"} {
		if _, ok := show(t, s.gh.bare, "main", file); !ok {
			t.Errorf("the default branch lacks %s after both items merged", file)
		}
	}
	s.noAgentErrors()
}

// awaitDevice waits until a device was seen by the server.
func (s *stack) awaitDevice(name string) {
	s.t.Helper()
	s.waitFor("the device "+name+" to be seen", func() bool {
		var list []api.Device
		s.must(http.StatusOK, http.MethodGet, "/api/v1/devices", nil, &list)
		for _, d := range list {
			if d.Name == name && d.LastSeenAt != nil {
				return true
			}
		}
		return false
	})
}

// TestServerRestartKeepsARunningSession stops the server while a session runs and an idle
// runner waits in its poll, starts a new one on the same database, and finishes the work item.
// The run survives: its lease holds and the result of the session is taken by the new server.
func TestServerRestartKeepsARunningSession(t *testing.T) {
	s := newStack(t)
	a, b := s.enrol("alpha"), s.enrol("beta")
	for _, d := range []device{a, b} {
		pub, err := signingKeyOf(d)
		if err != nil {
			t.Fatal(err)
		}
		s.gh.registerKey(pub)
	}
	repo := s.repo()
	setBehaviour(t, s.fakeDir, behaviour{Hold: true})
	item := s.newSlice(repo.ID, "Name the sum")
	s.start(a)
	s.waitFor("the session to run", func() bool { return s.fileExists("held-0") })
	// The second runner has nothing to do and waits in its poll.
	s.start(b)
	s.awaitDevice("beta")

	s.stopServer()
	// While no server runs, the runners get a 503. The database holds the run.
	if status := s.api(http.MethodGet, "/api/v1/work-items", nil, nil); status != http.StatusServiceUnavailable {
		t.Fatalf("a stopped server answers %d", status)
	}
	s.startServer()
	// The cookie of the owner is signed with a key of the workspace, so it works again.
	if d := s.detail(item.ID); d.Phase != "running" || len(d.Runs) != 1 || d.Runs[0].Status != "running" {
		t.Fatalf("after the restart: %s/%s runs %+v", d.Phase, d.NextStep, d.Runs)
	}
	s.release()
	done := s.awaitDone(item.ID)
	implement := 0
	for _, r := range done.Runs {
		if r.Step == "implement" {
			implement++
			if r.Status != "succeeded" {
				t.Fatalf("the implement run is %s: %+v", r.Status, r)
			}
		}
	}
	if implement != 1 {
		t.Fatalf("%d implement runs after the restart", implement)
	}
	s.noAgentErrors()
}

// TestServerRestartExpiresASilentRun hands a job to a device that never answers, restarts the
// server, and sees the lease expire, the run lost, and the step run again by the other device.
func TestServerRestartExpiresASilentRun(t *testing.T) {
	s := newStack(t)
	// The silent device is the one with the lower id. With equal free slots the old rule gave the
	// item to the lowest id, so the item would have waited for it until it counted as offline.
	silent, worker := s.enrol("alpha"), s.enrol("beta")
	silentName, workerName := "alpha", "beta"
	if worker.id < silent.id {
		silent, worker = worker, silent
		silentName, workerName = workerName, silentName
	}
	t.Logf("silent device %s (%s) has a lower id than %s (%s)", silentName, silent.id, workerName, worker.id)
	for _, d := range []device{silent, worker} {
		pub, err := signingKeyOf(d)
		if err != nil {
			t.Fatal(err)
		}
		s.gh.registerKey(pub)
	}
	// A short lease for the server that starts the run: the lease is stored with the run.
	s.stopServer()
	s.cfg.Lease = 8 * time.Second
	s.startServer()
	repo := s.repo()
	item := s.newSlice(repo.ID, "Name the sum")
	// One device takes the job and then says nothing. It stays online for a while, whatever its id.
	_, job := s.pollJob(silent)
	if job.Step != "implement" || job.WorkItemID != item.ID || job.LeaseSeconds != 8 {
		t.Fatalf("job = %+v", job)
	}
	// The runner of the other device waits in its poll while the server is replaced. When the
	// lease ends, the item goes to the device that asks, not to the silent one.
	s.start(worker)
	s.awaitDevice(workerName)
	s.restartServer()

	// The lease ends, the run is lost, and the step goes on with the runner.
	s.waitFor("the silent run to be lost", func() bool {
		for _, r := range s.detail(item.ID).Runs {
			if r.ID == job.RunID && r.Status == "lost" {
				return true
			}
		}
		return false
	})
	t.Logf("%s: the run is lost", time.Since(s.began).Round(time.Millisecond))
	done := s.awaitDone(item.ID)
	var lost, succeeded int
	var lostAt, startedAt time.Time
	for _, r := range done.Runs {
		if r.Step != "implement" {
			continue
		}
		switch r.Status {
		case "lost":
			lost++
			if r.ID != job.RunID || !strings.Contains(r.Error, "lease") {
				t.Fatalf("the lost run = %+v", r)
			}
			if r.FinishedAt != nil {
				lostAt = *r.FinishedAt
			}
		case "succeeded":
			succeeded++
			startedAt = r.StartedAt
			if r.DeviceName != workerName {
				t.Fatalf("the second run was on %s", r.DeviceName)
			}
		}
	}
	// The old rule held the item for the silent device with the lower id until it counted as
	// offline, about 90 seconds. The device that asks takes it within a poll.
	if gap := startedAt.Sub(lostAt); lostAt.IsZero() || gap > 45*time.Second {
		t.Fatalf("the step started %s after the run was lost", gap)
	}
	if lost != 1 || succeeded != 1 {
		t.Fatalf("lost %d, succeeded %d, runs %+v", lost, succeeded, done.Runs)
	}
	s.noAgentErrors()
}
