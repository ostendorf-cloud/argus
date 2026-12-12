package scheduler

import (
	"testing"

	"github.com/ostendorf-cloud/argus/internal/core"
)

func TestTheAskingDeviceTakesAnItemOverASilentOneWithALowerID(t *testing.T) {
	items := []core.WorkItem{ready("a", core.PriorityNormal, 30, "api")}
	devices := []core.Device{device("a-silent", 2, 0, "r1"), device("z-asking", 2, 0, "r1")}
	if got := Assign(items, devices, Pauses{}); len(got) != 1 || got[0].DeviceID != "a-silent" {
		t.Fatalf("without an asker the lowest id wins, got %+v", got)
	}
	got := AssignTo(items, devices, Pauses{}, "z-asking")
	if len(got) != 1 || got[0].DeviceID != "z-asking" {
		t.Fatalf("got %+v, want the device that asks", got)
	}
}

func TestTheAskingDeviceTakesAnItemOverOneWithMoreFreeSlots(t *testing.T) {
	items := []core.WorkItem{ready("a", core.PriorityNormal, 30, "api")}
	devices := []core.Device{device("big", 8, 0, "r1"), device("small", 1, 0, "r1")}
	got := AssignTo(items, devices, Pauses{}, "small")
	if len(got) != 1 || got[0].DeviceID != "small" {
		t.Fatalf("got %+v", got)
	}
}

func TestTheAskingDeviceStillNeedsASlotTheKeyAndTheRepository(t *testing.T) {
	items := []core.WorkItem{keyed(ready("a", core.PriorityNormal, 30, "api"), keyA)}
	other := withKeys(device("other", 2, 0, "r1"), keyA)
	for name, asker := range map[string]core.Device{
		"full":       withKeys(device("asker", 1, 1, "r1"), keyA),
		"no key":     withKeys(device("asker", 2, 0, "r1"), keyB),
		"other repo": withKeys(device("asker", 2, 0, "r2"), keyA),
	} {
		got := AssignTo(items, []core.Device{asker, other}, Pauses{}, "asker")
		if len(got) != 1 || got[0].DeviceID != "other" {
			t.Errorf("%s: got %+v, want the other device", name, got)
		}
	}
	offline := device("asker", 2, 0, "r1")
	offline.Online = false
	if got := AssignTo(items, []core.Device{withKeys(offline, keyA)}, Pauses{}, "asker"); len(got) != 0 {
		t.Fatalf("an offline asker got %+v", got)
	}
}

func TestTheAskingDeviceKeepsTheOrderOfTheQueueAndItsSlots(t *testing.T) {
	items := []core.WorkItem{
		ready("old", core.PriorityNormal, 30, "api"),
		ready("mid", core.PriorityNormal, 20, "web"),
		ready("new", core.PriorityNormal, 10, "charts"),
	}
	devices := []core.Device{device("a", 4, 0, "r1"), device("b", 2, 0, "r1")}
	got := AssignTo(items, devices, Pauses{}, "b")
	// The asker fills its two slots in queue order. The last item goes to the other device.
	want := map[string]string{"old": "b", "mid": "b", "new": "a"}
	if len(got) != 3 {
		t.Fatalf("got %+v", got)
	}
	for _, as := range got {
		if want[as.WorkItemID] != as.DeviceID {
			t.Errorf("%s went to %s, want %s", as.WorkItemID, as.DeviceID, want[as.WorkItemID])
		}
	}
}

func TestTheAskingDeviceDoesNotBreakAPathHold(t *testing.T) {
	holder := started(ready("holder", core.PriorityNormal, 40, "api"), 30)
	holder.Phase = core.PhaseRunning
	items := []core.WorkItem{holder, ready("waits", core.PriorityNormal, 20, "api")}
	devices := []core.Device{device("a", 2, 1, "r1"), device("b", 2, 0, "r1")}
	if got := AssignTo(items, devices, Pauses{}, "b"); len(got) != 0 {
		t.Fatalf("got %+v, want the item to wait for the path", got)
	}
}

func TestTheAskingDeviceGetsNothingWhenItCannotTakeWork(t *testing.T) {
	items := []core.WorkItem{ready("a", core.PriorityNormal, 30, "api")}
	revoked := device("asker", 2, 0, "r1")
	revoked.Revoked = true
	incompatible := device("asker", 2, 0, "r1")
	incompatible.Incompatible = true
	for name, asker := range map[string]core.Device{"revoked": revoked, "incompatible protocol": incompatible} {
		// Another device stays free, so the item is handed out, but never to the asker.
		got := AssignTo(items, []core.Device{asker, device("other", 2, 0, "r1")}, Pauses{}, "asker")
		if len(got) != 1 || got[0].DeviceID != "other" {
			t.Errorf("%s: got %+v, want the item for the other device", name, got)
		}
		if got := AssignTo(items, []core.Device{asker}, Pauses{}, "asker"); len(got) != 0 {
			t.Errorf("%s: the asker got %+v", name, got)
		}
	}
}

func TestTheAskingDeviceGetsNothingFromAPausedRepositoryOrAGlobalPause(t *testing.T) {
	items := []core.WorkItem{ready("a", core.PriorityNormal, 30, "api")}
	devices := []core.Device{device("asker", 2, 0, "r1")}
	if got := AssignTo(items, devices, Pauses{Repositories: map[string]bool{"r1": true}}, "asker"); len(got) != 0 {
		t.Fatalf("a paused repository: got %+v", got)
	}
	if got := AssignTo(items, devices, Pauses{Global: true}, "asker"); len(got) != 0 {
		t.Fatalf("a global pause: got %+v", got)
	}
}
