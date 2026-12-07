package scheduler

import (
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/core"
)

var t0 = time.Date(2026, 12, 7, 8, 0, 0, 0, time.UTC)

func ready(id string, prio core.Priority, ageMinutes int, paths ...string) core.WorkItem {
	return core.WorkItem{
		ID: id, RepositoryID: "r1", Priority: prio, Phase: core.PhaseReady, Next: core.StepImplement,
		PlannedPaths: paths, CreatedAt: t0.Add(-time.Duration(ageMinutes) * time.Minute), Limits: core.DefaultLimits(),
	}
}

func started(w core.WorkItem, minutesAgo int) core.WorkItem {
	at := t0.Add(-time.Duration(minutesAgo) * time.Minute)
	w.StartedAt = &at
	return w
}

func device(id string, slots, busy int, repos ...string) core.Device {
	m := map[string]bool{}
	for _, r := range repos {
		m[r] = true
	}
	return core.Device{ID: id, Slots: slots, Busy: busy, Repositories: m, Online: true}
}

func ids(as []Assignment) []string {
	out := make([]string, len(as))
	for i, a := range as {
		out[i] = a.WorkItemID
	}
	return out
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestOrderIsPriorityThenStartedThenAge(t *testing.T) {
	items := []core.WorkItem{
		ready("new-normal-old", core.PriorityNormal, 90),
		ready("low-oldest", core.PriorityLow, 500),
		started(ready("started-normal-young", core.PriorityNormal, 10), 5),
		ready("high-young", core.PriorityHigh, 1),
		ready("new-normal-young", core.PriorityNormal, 20),
	}
	var got []string
	for _, w := range Order(items) {
		got = append(got, w.ID)
	}
	want := []string{"high-young", "started-normal-young", "new-normal-old", "new-normal-young", "low-oldest"}
	if !equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestAssignRespectsSlots(t *testing.T) {
	items := []core.WorkItem{
		ready("a", core.PriorityNormal, 30, "api"),
		ready("b", core.PriorityNormal, 20, "web"),
		ready("c", core.PriorityNormal, 10, "charts"),
	}
	got := ids(Assign(items, []core.Device{device("mac", 2, 0, "r1")}, Pauses{}))
	if !equal(got, []string{"a", "b"}) {
		t.Fatalf("got %v", got)
	}
}

func TestAssignSkipsDevicesThatCannotWork(t *testing.T) {
	items := []core.WorkItem{ready("a", core.PriorityNormal, 30, "api")}
	offline := device("offline", 4, 0, "r1")
	offline.Online = false
	revoked := device("revoked", 4, 0, "r1")
	revoked.Revoked = true
	devices := []core.Device{offline, revoked, device("full", 2, 2, "r1"), device("other-repo", 4, 0, "r2")}
	if got := Assign(items, devices, Pauses{}); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
}

func TestAssignPicksTheDeviceWithMostFreeSlots(t *testing.T) {
	items := []core.WorkItem{ready("a", core.PriorityNormal, 30, "api")}
	got := Assign(items, []core.Device{device("small", 2, 1, "r1"), device("big", 8, 2, "r1")}, Pauses{})
	if len(got) != 1 || got[0].DeviceID != "big" {
		t.Fatalf("got %v", got)
	}
}

func TestPauseSwitches(t *testing.T) {
	paused := ready("paused", core.PriorityHigh, 30, "api")
	paused.Paused = true
	other := ready("other", core.PriorityNormal, 30, "web")
	other.RepositoryID = "r2"
	items := []core.WorkItem{paused, ready("a", core.PriorityNormal, 20, "web"), other}
	devices := []core.Device{device("mac", 8, 0, "r1", "r2")}

	if got := Assign(items, devices, Pauses{Global: true}); len(got) != 0 {
		t.Fatalf("global pause: got %v", got)
	}
	got := ids(Assign(items, devices, Pauses{Repositories: map[string]bool{"r2": true}}))
	if !equal(got, []string{"a"}) {
		t.Fatalf("repository and item pause: got %v", got)
	}
}

func TestOverlappingPathsRunOneAfterTheOther(t *testing.T) {
	devices := []core.Device{device("mac", 8, 0, "r1")}

	// Two new items on the same folder: only the first in queue order starts.
	items := []core.WorkItem{
		ready("first", core.PriorityNormal, 30, "internal/api"),
		ready("second", core.PriorityNormal, 20, "internal/api/handler.go"),
		ready("apart", core.PriorityNormal, 10, "web"),
	}
	if got := ids(Assign(items, devices, Pauses{})); !equal(got, []string{"first", "apart"}) {
		t.Fatalf("new items: got %v", got)
	}

	// An item in flight blocks a new one, even while it waits for CI.
	flying := started(ready("flying", core.PriorityLow, 60, "internal/api"), 40)
	flying.Phase = core.PhaseWaitingCI
	items = []core.WorkItem{flying, ready("new", core.PriorityHigh, 5, "internal/api")}
	if got := Assign(items, devices, Pauses{}); len(got) != 0 {
		t.Fatalf("in flight: got %v", got)
	}

	// A started item is never blocked by a new one and goes on with its rework.
	rework := started(ready("rework", core.PriorityNormal, 60, "internal/api"), 40)
	rework.Next = core.StepRework
	items = []core.WorkItem{ready("new", core.PriorityNormal, 90, "internal/api"), rework}
	if got := ids(Assign(items, devices, Pauses{})); !equal(got, []string{"rework"}) {
		t.Fatalf("rework: got %v", got)
	}
}

func TestUnknownPathsOverlapEverything(t *testing.T) {
	items := []core.WorkItem{
		ready("unknown", core.PriorityNormal, 30),
		ready("known", core.PriorityNormal, 20, "web"),
	}
	got := ids(Assign(items, []core.Device{device("mac", 8, 0, "r1")}, Pauses{}))
	if !equal(got, []string{"unknown"}) {
		t.Fatalf("got %v", got)
	}
}

func TestStepsWithoutSessionAreNotAssigned(t *testing.T) {
	w := ready("a", core.PriorityNormal, 30, "api")
	w.Next = core.StepMerge
	if got := Assign([]core.WorkItem{w}, []core.Device{device("mac", 8, 0, "r1")}, Pauses{}); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
}

func TestPathsAreNormalised(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"./internal/api", "internal/api/h.go", true},
		{"internal//api/", "internal/api/h.go", true},
		{"internal/web/../api", "internal/api/h.go", true},
		{"internal/api/**", "internal/api/h.go", true},
		{"internal/api/*", "internal/api/sub/h.go", true},
		{"/internal/api", "internal/api", true},
		{"internal/api/**", "internal/apiary/h.go", false},
		{"internal/api/**", "internal/web", false},
		{".", "internal/web", true},
		{"**", "internal/web", true},
		{"../outside", "outside/x.go", true},
	}
	for _, c := range cases {
		if got := overlap([]string{c.a}, []string{c.b}); got != c.want {
			t.Fatalf("overlap(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

func TestStartedItemIsBlockedByAnOlderStartedItem(t *testing.T) {
	devices := []core.Device{device("mac", 8, 0, "r1")}
	older := started(ready("older", core.PriorityLow, 60, "internal/api"), 50)
	younger := started(ready("younger", core.PriorityHigh, 60, "internal/api"), 10)
	// The older item is in flight, so the younger one waits even though it ranks first.
	older.Phase = core.PhaseWaitingCI
	if got := Assign([]core.WorkItem{older, younger}, devices, Pauses{}); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
	// Once the older item is ready itself, it goes on and the younger one still waits.
	older.Phase = core.PhaseReady
	older.Next = core.StepRework
	if got := ids(Assign([]core.WorkItem{younger, older}, devices, Pauses{})); !equal(got, []string{"older"}) {
		t.Fatalf("got %v", got)
	}
}

func TestEqualStartTimesBreakByID(t *testing.T) {
	devices := []core.Device{device("mac", 8, 0, "r1")}
	a := started(ready("a", core.PriorityNormal, 60, "web"), 10)
	b := started(ready("b", core.PriorityNormal, 60, "web"), 10)
	for _, items := range [][]core.WorkItem{{a, b}, {b, a}} {
		if got := ids(Assign(items, devices, Pauses{})); !equal(got, []string{"a"}) {
			t.Fatalf("got %v", got)
		}
	}
}

func TestAssignThenStartHoldsThePaths(t *testing.T) {
	devices := []core.Device{device("mac", 8, 0, "r1")}
	items := []core.WorkItem{
		ready("first", core.PriorityNormal, 30, "web"),
		ready("second", core.PriorityNormal, 20, "web/app.go"),
	}
	got := Assign(items, devices, Pauses{})
	if len(got) != 1 || got[0].WorkItemID != "first" {
		t.Fatalf("got %v", got)
	}
	d := mustApply(t, items[0], Event{Kind: EventStepStarted, Time: t0})
	items[0] = d.Item
	if got := Assign(items, devices, Pauses{}); len(got) != 0 {
		t.Fatalf("after start: got %v", got)
	}
}

func TestPickTiesBreakByDeviceID(t *testing.T) {
	items := []core.WorkItem{ready("a", core.PriorityNormal, 30, "api")}
	for _, devices := range [][]core.Device{
		{device("b", 4, 0, "r1"), device("a", 4, 0, "r1")},
		{device("a", 4, 0, "r1"), device("b", 4, 0, "r1")},
	} {
		got := Assign(items, devices, Pauses{})
		if len(got) != 1 || got[0].DeviceID != "a" {
			t.Fatalf("got %v", got)
		}
	}
}
