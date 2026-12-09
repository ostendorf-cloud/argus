package scheduler

import (
	"testing"

	"github.com/ostendorf-cloud/argus/internal/core"
)

const (
	keyA = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAaaaa"
	keyB = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIBbbbb"
)

func withKeys(d core.Device, keys ...string) core.Device {
	d.SigningKeys = keys
	return d
}

func keyed(w core.WorkItem, key string) core.WorkItem {
	w.SigningKey = key
	return w
}

func TestAnItemGoesOnlyToADeviceThatOffersItsKey(t *testing.T) {
	items := []core.WorkItem{keyed(ready("a", core.PriorityNormal, 10), keyA)}
	devices := []core.Device{
		withKeys(device("d1", 2, 0, "r1"), keyB),
		withKeys(device("d2", 2, 0, "r1"), keyB, keyA),
		device("d3", 2, 0, "r1"),
	}
	got := Assign(items, devices, Pauses{})
	if len(got) != 1 || got[0].DeviceID != "d2" {
		t.Fatalf("assignments = %+v, want the device that offers the key", got)
	}
}

func TestAnItemWaitsWhenNoDeviceOffersItsKey(t *testing.T) {
	items := []core.WorkItem{keyed(ready("a", core.PriorityNormal, 10), keyA)}
	devices := []core.Device{
		withKeys(device("d1", 2, 0, "r1"), keyB),
		device("d2", 2, 0, "r1"),
	}
	if got := Assign(items, devices, Pauses{}); len(got) != 0 {
		t.Fatalf("assignments = %+v, want none", got)
	}
	// The same result on every pass: nothing is tried again with another device.
	for range 3 {
		if got := Assign(items, devices, Pauses{}); len(got) != 0 {
			t.Fatalf("assignments = %+v, want none", got)
		}
	}
}

func TestAnItemWithoutAKeyGoesToAnyDevice(t *testing.T) {
	items := []core.WorkItem{ready("a", core.PriorityNormal, 10)}
	for name, d := range map[string]core.Device{
		"no key":     device("d1", 1, 0, "r1"),
		"other keys": withKeys(device("d1", 1, 0, "r1"), keyA, keyB),
	} {
		if got := Assign(items, []core.Device{d}, Pauses{}); len(got) != 1 {
			t.Errorf("%s: assignments = %+v", name, got)
		}
	}
}

func TestAKeyDoesNotLetAnItemJumpTheOtherChecks(t *testing.T) {
	items := []core.WorkItem{keyed(ready("a", core.PriorityNormal, 10), keyA)}
	d := withKeys(device("d1", 1, 1, "r1"), keyA) // offers the key, has no free slot
	if got := Assign(items, []core.Device{d}, Pauses{}); len(got) != 0 {
		t.Fatalf("a busy device took the item: %+v", got)
	}
	d = withKeys(device("d1", 1, 0, "other"), keyA) // offers the key, may not work on the repository
	if got := Assign(items, []core.Device{d}, Pauses{}); len(got) != 0 {
		t.Fatalf("a device without the repository took the item: %+v", got)
	}
	d = withKeys(device("d1", 1, 0, "r1"), keyA)
	d.Incompatible = true
	if got := Assign(items, []core.Device{d}, Pauses{}); len(got) != 0 {
		t.Fatalf("an incompatible device took the item: %+v", got)
	}
}

func TestTwoItemsOfDifferentKeysGoToTheirOwnDevices(t *testing.T) {
	items := []core.WorkItem{
		keyed(ready("a", core.PriorityNormal, 20, "a/"), keyA),
		keyed(ready("b", core.PriorityNormal, 10, "b/"), keyB),
	}
	devices := []core.Device{withKeys(device("d1", 1, 0, "r1"), keyA), withKeys(device("d2", 1, 0, "r1"), keyB)}
	got := Assign(items, devices, Pauses{})
	want := map[string]string{"a": "d1", "b": "d2"}
	if len(got) != 2 {
		t.Fatalf("assignments = %+v", got)
	}
	for _, a := range got {
		if want[a.WorkItemID] != a.DeviceID {
			t.Errorf("item %s went to %s, want %s", a.WorkItemID, a.DeviceID, want[a.WorkItemID])
		}
	}
}

func TestDeviceOffers(t *testing.T) {
	d := withKeys(core.Device{}, keyA)
	for key, want := range map[string]bool{"": true, keyA: true, keyB: false} {
		if got := d.Offers(key); got != want {
			t.Errorf("Offers(%q) = %v, want %v", key, got, want)
		}
	}
	if !(core.Device{}).Offers("") || (core.Device{}).Offers(keyA) {
		t.Error("a device without keys offers only the own key")
	}
}
