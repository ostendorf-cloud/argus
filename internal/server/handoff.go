package server

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/github"
	"github.com/ostendorf-cloud/argus/internal/store"
)

// The handoff: a step that ends makes the next one due, and nobody should wait for the tick of
// the loop or the poll interval of a runner to notice. A decision that makes work due wakes the
// pass of its workspace and tells the next polls of the runners to come back soon.

const (
	// hotPollWaitSeconds is the wait of a runner without a job while work is expected.
	hotPollWaitSeconds = 1
	// hotWindow is how long after a decision the polls get the short wait.
	hotWindow = 10 * time.Second
	// maxHotPolls caps the short answers one device gets in a row inside one window, so an
	// expectation that no device can serve never turns into a busy loop.
	maxHotPolls = 8
)

// greenRecheck is the pause before the second look at a green CI result. CI may read green
// while later jobs are not registered yet, so the second look waits a little. Tests shorten it.
var greenRecheck = 5 * time.Second

// handoff is what the server keeps per workspace to hand a work item on without delay.
type handoff struct {
	// tickMu makes sure the passes of one workspace never overlap, whether the timer or a wake
	// started them: the memory of the loop belongs to one pass at a time.
	tickMu sync.Mutex
	// wakeCh holds at most one pending wake. A burst of decisions coalesces into one pass.
	wakeCh chan struct{}
	// waker is set once the goroutine that serves wakeCh runs.
	waker atomic.Bool

	// reserved maps a work item that is about to get a run to the device that takes it. It is
	// guarded by assignMu and makes the scheduler skip the item while the token is fetched.
	reserved map[string]string

	// hotUntil is the end of the window with the short poll wait. hotPolls counts the short
	// answers each device got in this window.
	hotMu    sync.Mutex
	hotUntil time.Time
	hotPolls map[string]int
}

func newHandoff() handoff {
	return handoff{wakeCh: make(chan struct{}, 1), reserved: map[string]string{}, hotPolls: map[string]int{}}
}

// markDue records that work is expected: the next polls of the devices get the short wait.
func (h *handoff) markDue() {
	h.hotMu.Lock()
	defer h.hotMu.Unlock()
	h.hotUntil = time.Now().Add(hotWindow)
	clear(h.hotPolls)
}

// pollWait returns the wait of a runner that got no job. It is the short wait while work is
// expected and the device has not used up its short answers, the normal wait otherwise.
func (h *handoff) pollWait(deviceID string) int {
	h.hotMu.Lock()
	defer h.hotMu.Unlock()
	if !time.Now().Before(h.hotUntil) || h.hotPolls[deviceID] >= maxHotPolls {
		return pollWaitSeconds
	}
	h.hotPolls[deviceID]++
	return hotPollWaitSeconds
}

// gotJob ends the streak of short answers of a device.
func (h *handoff) gotJob(deviceID string) {
	h.hotMu.Lock()
	defer h.hotMu.Unlock()
	delete(h.hotPolls, deviceID)
}

// wake asks for a pass of the workspace right now and returns at once. Wakes that arrive while
// a pass runs or is pending coalesce into one more pass. Nothing happens before Run started.
func (s *Server) wake(workspaceID string) {
	m := s.memoryOf(workspaceID)
	m.markDue()
	select {
	case m.wakeCh <- struct{}{}:
	default:
	}
	s.startWaker(workspaceID, m)
}

// startWaker starts the goroutine that serves the wakes of a workspace, once.
func (s *Server) startWaker(workspaceID string, m *wsMemory) {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	if s.runCtx == nil || s.runCtx.Err() != nil || !m.waker.CompareAndSwap(false, true) {
		return
	}
	ctx := s.runCtx
	s.wakers.Go(func() {
		defer m.waker.Store(false)
		for {
			select {
			case <-ctx.Done():
				return
			case <-m.wakeCh:
				s.wokenPass(ctx, workspaceID)
			}
		}
	})
}

// wokenPass runs the pass of one workspace after a wake. It waits for a pass that runs now, so
// two passes of one workspace never overlap. It does only what a decision made due: server
// side steps, the end of a wait for children and the observation of poked items. The upkeep of
// the tick stays with the tick.
func (s *Server) wokenPass(ctx context.Context, workspaceID string) {
	w, err := s.db.GetWorkspace(ctx, workspaceID)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn("wake: read the workspace", "workspace", workspaceID, "error", err)
		}
		return
	}
	if w.State != store.WorkspaceActive {
		return
	}
	ws, err := s.bind(ctx, w)
	if err != nil {
		s.log.Warn("wake: workspace skipped", "workspace", workspaceID, "error", err)
		return
	}
	ws.woken = true
	s.safeTick(ctx, ws)
}

// repoTokenUnlocked mints a git token while the caller's hold on assignMu is released, and
// takes the lock again before it returns, also when the call panics. The caller must hold
// assignMu and must check its decision again afterwards.
func (s *wsCtx) repoTokenUnlocked(ctx context.Context, repo string, write bool) (github.Token, error) {
	s.assignMu.Unlock()
	defer s.assignMu.Lock()
	tokenCtx, cancel := context.WithTimeout(ctx, tokenTimeout)
	defer cancel()
	return s.gh.RepoToken(tokenCtx, repo, write)
}

// overlayReserved shows the scheduler the reservations of the assignments that wait for their
// token: the item is started and running, and the device has one slot less. The caller holds
// assignMu. Without it a second poll would hand the same item out again, or give an item that
// overlaps its paths to another device.
func (h *handoff) overlayReserved(items []core.WorkItem, devices []core.Device) {
	if len(h.reserved) == 0 {
		return
	}
	now := time.Now()
	for i := range items {
		deviceID, ok := h.reserved[items[i].ID]
		if !ok {
			continue
		}
		items[i].Phase = core.PhaseRunning
		if items[i].StartedAt == nil {
			items[i].StartedAt = &now
		}
		for j := range devices {
			if devices[j].ID == deviceID {
				devices[j].Busy++
			}
		}
	}
}

// stillAssigned reports whether the work item is still due for the step of the assignment. The
// caller holds assignMu again after the token came. A change of the item or a pause in between
// ends the assignment without a run. The item stays in the queue and the next poll decides again.
func (s *wsCtx) stillAssigned(ctx context.Context, item store.WorkItemInfo, step core.StepType) (bool, error) {
	cur, err := s.store.GetWorkItemInfo(ctx, item.ID)
	if err != nil {
		return false, err
	}
	if cur.Phase != core.PhaseReady || cur.Next != step || cur.StageID != item.StageID || cur.Paused {
		return false, nil
	}
	pauses, err := s.store.Pauses(ctx)
	if err != nil {
		return false, err
	}
	return !pauses.Global && !pauses.Repositories[cur.RepositoryID], nil
}

// handoffAfter looks at a stored decision and wakes whatever the new state of the item needs.
func (s *wsCtx) handoffAfter(before, item core.WorkItem) {
	switch {
	case item.Phase == core.PhaseRunning && (item.Next == core.StepPrecheck || item.Next == core.StepMerge):
		// A step of the server itself is due.
		s.wake(s.id)
	case item.Phase == core.PhaseReady && item.Next.OnDevice():
		// A step for a runner is due. The next polls come back soon.
		s.markDue()
	case item.Phase == core.PhaseWaitingCI && (before.Phase != core.PhaseWaitingCI || item.Ready && !before.Ready):
		// A new wait starts with a look, whatever the pace of its repository. So does a pull
		// request that just left the draft state: its checks may start again.
		s.poke(item.ID)
		s.wake(s.id)
	case item.ParentID != "" && before.Phase != item.Phase && (item.Phase == core.PhaseDone || item.Phase == core.PhaseCancelled):
		// The parent may be complete now.
		s.wake(s.id)
	}
}

// recheckSoon asks for the second look at a green result after a short pause.
func (s *wsCtx) recheckSoon(itemID string) {
	id := s.id
	time.AfterFunc(greenRecheck, func() {
		s.poke(itemID)
		s.wake(id)
	})
}
