package scheduler

import (
	"path"
	"sort"
	"strings"

	"github.com/ostendorf-cloud/argus/internal/core"
)

// Pauses holds the pause switches above a single work item.
type Pauses struct {
	Global       bool
	Repositories map[string]bool
}

// Assignment gives one work item to one device.
type Assignment struct {
	WorkItemID string
	DeviceID   string
	Step       core.StepType
	// SigningKey is the key the device was checked for: the signing key of the work item at
	// the time of the decision. Empty when the item needs none.
	SigningKey string
}

// Order returns the work items in the order they should start:
// priority first, then started before new, then age.
func Order(items []core.WorkItem) []core.WorkItem {
	out := make([]core.WorkItem, len(items))
	copy(out, items)
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Priority != b.Priority {
			return a.Priority > b.Priority
		}
		if a.Started() != b.Started() {
			return a.Started()
		}
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.Before(b.CreatedAt)
		}
		return a.ID < b.ID
	})
	return out
}

// Assign decides which work items start now and where.
// items are all work items that are not done or cancelled.
// Assign changes nothing. The caller must apply EventStepStarted for every assignment
// before it calls Assign again. Until then the item is still ready, holds no path
// and its device slot is still free.
func Assign(items []core.WorkItem, devices []core.Device, pauses Pauses) []Assignment {
	return AssignTo(items, devices, pauses, "")
}

// AssignTo is Assign for the poll of one device. The device that asks takes every item it is
// eligible for, in the order of the queue, until its slots are full. A device that is not
// polling is never preferred over the one that is: its silence would hold the item back until
// it counts as offline. Only an item the asker cannot take goes to another device, by the rule
// of Assign. An empty asker applies that rule to all items.
func AssignTo(items []core.WorkItem, devices []core.Device, pauses Pauses, asker string) []Assignment {
	if pauses.Global {
		return nil
	}

	free := make(map[string]int, len(devices))
	for _, d := range devices {
		free[d.ID] = d.Free()
	}

	// Work items in flight hold their paths. An item that starts in this pass joins them.
	var holders []core.WorkItem
	for _, w := range items {
		if holds(w) {
			holders = append(holders, w)
		}
	}

	var out []Assignment
	for _, w := range Order(items) {
		if w.Phase != core.PhaseReady || w.Paused || !w.Next.OnDevice() {
			continue
		}
		if pauses.Repositories[w.RepositoryID] {
			continue
		}
		// A slice waits until the slices it depends on are merged.
		if len(w.WaitsFor) > 0 {
			continue
		}
		// A plan session and a check of the plan change no file, so no other item can collide with them.
		if !w.Planning() && blocked(w, holders) {
			continue
		}
		device := pick(w, devices, free, asker)
		if device == "" {
			continue
		}
		free[device]--
		if !w.Started() && !w.Planning() {
			holders = append(holders, w)
		}
		out = append(out, Assignment{WorkItemID: w.ID, DeviceID: device, Step: w.Next, SigningKey: w.SigningKey})
	}
	return out
}

// holds reports whether a work item holds its planned paths. A plan step and the check of a plan
// change no file, and a parent that waits for its slices has handed its work to them. None of
// them blocks anyone.
func holds(w core.WorkItem) bool {
	return w.Started() && !w.Planning() && w.Phase != core.PhaseWaitingChildren
}

// blocked reports whether another work item in the same repository holds overlapping paths.
// Between two started items the one that started first goes on.
func blocked(w core.WorkItem, holders []core.WorkItem) bool {
	for _, h := range holders {
		if h.ID == w.ID || h.RepositoryID != w.RepositoryID || !overlap(w.PlannedPaths, h.PlannedPaths) {
			continue
		}
		if !w.Started() {
			return true
		}
		if h.Started() && startedFirst(h, w) {
			return true
		}
	}
	return false
}

// startedFirst reports whether a started before b. Equal start times break by ID,
// so exactly one of two overlapping items goes on.
func startedFirst(a, b core.WorkItem) bool {
	if !a.StartedAt.Equal(*b.StartedAt) {
		return a.StartedAt.Before(*b.StartedAt)
	}
	return a.ID < b.ID
}

// overlap reports whether two path sets can touch the same files.
// An empty set means unknown and overlaps everything.
func overlap(a, b []string) bool {
	if len(a) == 0 || len(b) == 0 {
		return true
	}
	for _, x := range a {
		for _, y := range b {
			if within(x, y) || within(y, x) {
				return true
			}
		}
	}
	return false
}

// within reports whether p is dir itself or lies below it.
func within(p, dir string) bool {
	p, dir = normalise(p), normalise(dir)
	return dir == "" || p == dir || strings.HasPrefix(p, dir+"/")
}

// normalise turns a planned path into a clean path relative to the repository root.
// A trailing /** or /* names the directory. The repository root is the empty string.
func normalise(p string) string {
	p = strings.TrimSpace(p)
	for {
		trimmed := strings.TrimSuffix(strings.TrimSuffix(p, "/"), "/**")
		trimmed = strings.TrimSuffix(trimmed, "/*")
		if trimmed == p {
			break
		}
		p = trimmed
	}
	if p == "**" || p == "*" {
		return ""
	}
	// Cleaning a rooted path also drops any ".." above the root.
	return strings.Trim(path.Clean("/"+p), "/")
}

// pick returns the device with the most free slots that can work on the repository and offers
// the signing key of the work item.
// Devices with equal free slots tie on the lowest device ID, so the result does not
// depend on the order of the slice.
//
// The asker, the device whose poll is being served, wins when it is eligible: it is awake, and
// another device that is online but silent would hold the item until it counts as offline.
func pick(w core.WorkItem, devices []core.Device, free map[string]int, asker string) string {
	best := ""
	for _, d := range devices {
		// A device takes only work whose key it can sign with.
		if free[d.ID] <= 0 || !d.Repositories[w.RepositoryID] || !d.Offers(w.SigningKey) {
			continue
		}
		if asker != "" && d.ID == asker {
			return d.ID
		}
		if best == "" || free[d.ID] > free[best] || (free[d.ID] == free[best] && d.ID < best) {
			best = d.ID
		}
	}
	return best
}
