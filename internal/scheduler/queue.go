package scheduler

import (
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
func Assign(items []core.WorkItem, devices []core.Device, pauses Pauses) []Assignment {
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
		if w.Started() {
			holders = append(holders, w)
		}
	}

	var out []Assignment
	for _, w := range Order(items) {
		if w.Phase != core.PhaseReady || w.Paused || !w.Next.NeedsSession() {
			continue
		}
		if pauses.Repositories[w.RepositoryID] {
			continue
		}
		if blocked(w, holders) {
			continue
		}
		device := pick(w, devices, free)
		if device == "" {
			continue
		}
		free[device]--
		if !w.Started() {
			holders = append(holders, w)
		}
		out = append(out, Assignment{WorkItemID: w.ID, DeviceID: device, Step: w.Next})
	}
	return out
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
		if h.Started() && h.StartedAt.Before(*w.StartedAt) {
			return true
		}
	}
	return false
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

// within reports whether path is dir itself or lies below it.
func within(path, dir string) bool {
	path = strings.Trim(path, "/")
	dir = strings.Trim(dir, "/")
	return dir == "" || path == dir || strings.HasPrefix(path, dir+"/")
}

// pick returns the device with the most free slots that can work on the repository.
func pick(w core.WorkItem, devices []core.Device, free map[string]int) string {
	best := ""
	for _, d := range devices {
		if free[d.ID] <= 0 || !d.Repositories[w.RepositoryID] {
			continue
		}
		if best == "" || free[d.ID] > free[best] {
			best = d.ID
		}
	}
	return best
}
