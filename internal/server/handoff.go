package server

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/github"
	"github.com/ostendorf-cloud/argus/internal/scheduler"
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

// The limits of a poll, in order: the wait of a long poll (25 s), the end of the whole request
// (35 s), the client timeout of the runner (40 s, api.PollClientTimeout) and the write timeout
// of the HTTP server (60 s). The proxies in front of the server usually idle out at 60 s.
// The order is checked at compile time below.
const (
	longPollBoundDefault     = 25 * time.Second
	longPollHardLimitDefault = 35 * time.Second
	// HTTPWriteTimeout is the write timeout of the HTTP server of the API.
	HTTPWriteTimeout = 60 * time.Second
)

// The array length is negative, and the build fails, when a limit is out of order.
var (
	_ [int64(longPollHardLimitDefault-longPollBoundDefault) - 1]struct{}
	_ [int64(api.PollClientTimeout-longPollHardLimitDefault) - 1]struct{}
	_ [int64(HTTPWriteTimeout-api.PollClientTimeout) - 1]struct{}
)

// longPollBound is the longest a long poll waits. Tests shorten it.
var longPollBound = longPollBoundDefault

// longPollHardLimit is the latest end of a poll request, counted from its start, the concept
// read and the assignment included. A try that a late hint started stops here and the poll
// answers empty, so the answer reaches the runner before its client timeout. Tests shorten it.
var longPollHardLimit = longPollHardLimitDefault

// The end of a pass wakes the waiting polls in batches, so a pass that ends does not make every
// waiting poll read the queue and GitHub at once. Tests change them.
var (
	pollWakeBatch = 8
	pollWakeGap   = 100 * time.Millisecond
)

// The caps of the long polls that wait at one time, per workspace and over all workspaces. A
// poll over a cap is answered at once, as a short poll. Tests lower them.
var (
	maxWaitingPerWorkspace = 64
	maxWaitingPolls        = int64(256)
)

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
	reserved   map[string]reservation
	reserveSeq uint64

	// waitMu guards waiting, the long polls that wait for work, one per device.
	waitMu  sync.Mutex
	waiting map[string]*pollWaiter

	// greenAt maps a work item to the time of its first green result for the head commit. Only
	// the passes of the workspace touch it, one at a time.
	greenAt map[string]time.Time

	// hotUntil is the end of the window with the short poll wait. hotPolls counts the short
	// answers each device got in this window.
	hotMu    sync.Mutex
	hotUntil time.Time
	hotPolls map[string]int
}

// reservation is the claim of a device on a work item while its token is fetched.
type reservation struct {
	deviceID string
	at       time.Time
	// seq tells two reservations of one item apart, so a release drops its own only.
	seq uint64
}

// reservationMaxAge bounds a reservation. A token mint ends after tokenTimeout, so an older
// reservation belongs to a poll that died without releasing it and counts as gone.
const reservationMaxAge = tokenTimeout + 10*time.Second

func newHandoff() handoff {
	return handoff{wakeCh: make(chan struct{}, 1), reserved: map[string]reservation{}, greenAt: map[string]time.Time{},
		hotPolls: map[string]int{}, waiting: map[string]*pollWaiter{}}
}

// pollWaiter is a long poll that waits for work.
type pollWaiter struct {
	// wake holds at most one pending hint that work may be due.
	wake chan struct{}
	// replaced closes when a newer poll of the same device took the place of this one.
	replaced chan struct{}
}

// enlist registers a long poll of a device. A poll of the same device that waits already is
// replaced: its channel closes and it answers empty. It fails when the workspace has too many
// waiting polls of other devices.
func (h *handoff) enlist(deviceID string, limit int) (*pollWaiter, bool) {
	h.waitMu.Lock()
	defer h.waitMu.Unlock()
	old, had := h.waiting[deviceID]
	if !had && len(h.waiting) >= limit {
		return nil, false
	}
	if had {
		close(old.replaced)
	}
	w := &pollWaiter{wake: make(chan struct{}, 1), replaced: make(chan struct{})}
	h.waiting[deviceID] = w
	return w, true
}

// delist removes a long poll, unless a newer poll of the device took its place.
func (h *handoff) delist(deviceID string, w *pollWaiter) {
	h.waitMu.Lock()
	defer h.waitMu.Unlock()
	if h.waiting[deviceID] == w {
		delete(h.waiting, deviceID)
	}
}

// notifyPolls tells every waiting long poll of the workspace that work may be due. It never
// blocks. A poll that is woken runs the normal assignment and goes back to waiting when it
// gets nothing.
func (h *handoff) notifyPolls() {
	h.waitMu.Lock()
	defer h.waitMu.Unlock()
	for _, w := range h.waiting {
		select {
		case w.wake <- struct{}{}:
		default:
		}
	}
}

// notifyPollsStaggered wakes the waiting long polls in batches of pollWakeBatch, one batch per
// pollWakeGap. It never blocks. A hint to a poll that left meanwhile is dropped.
func (h *handoff) notifyPollsStaggered() {
	h.waitMu.Lock()
	list := make([]*pollWaiter, 0, len(h.waiting))
	for _, w := range h.waiting {
		list = append(list, w)
	}
	h.waitMu.Unlock()
	hint := func(w *pollWaiter) {
		select {
		case w.wake <- struct{}{}:
		default:
		}
	}
	for i, w := range list {
		if batch := i / max(pollWakeBatch, 1); batch == 0 {
			hint(w)
		} else {
			time.AfterFunc(time.Duration(batch)*pollWakeGap, func() { hint(w) })
		}
	}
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

// openWakes lets the server serve wakes under ctx. Run and RunUntil both call it first, so the
// two loops cannot differ. A pass that a wake started ends with ctx.
func (s *Server) openWakes(ctx context.Context) {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	s.runCtx = ctx
	s.wakeStop = make(chan struct{})
	if s.pollsEnded {
		s.pollStop, s.pollsEnded = make(chan struct{}), false
	}
}

// pollStopChan returns the channel that closes when the loop stops. It is closed already
// after the stop, so a poll that arrives during the drain does not wait.
func (s *Server) pollStopChan() <-chan struct{} {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	return s.pollStop
}

// closeWakes stops new woken passes and lets the idle servers of the wakes return. A pass that
// runs now goes on until it ends or its context does. The caller waits for it with waitWakers.
// It is safe to call twice.
func (s *Server) closeWakes() {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	s.runCtx = nil
	// Every waiting poll answers now, so the drain of the HTTP server is not held up.
	if !s.pollsEnded && s.pollStop != nil {
		close(s.pollStop)
		s.pollsEnded = true
	}
	if s.wakeStop != nil {
		close(s.wakeStop)
		s.wakeStop = nil
	}
}

// waitWakers returns a channel that closes when every woken pass has ended. Call closeWakes first.
func (s *Server) waitWakers() <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.wakers.Wait()
	}()
	return done
}

// wakesOpen reports whether a woken pass may start now.
func (s *Server) wakesOpen() bool {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	return s.runCtx != nil && s.runCtx.Err() == nil
}

// startWaker starts the goroutine that serves the wakes of a workspace, once.
func (s *Server) startWaker(workspaceID string, m *wsMemory) {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	if s.runCtx == nil || s.runCtx.Err() != nil || !m.waker.CompareAndSwap(false, true) {
		return
	}
	ctx, stop := s.runCtx, s.wakeStop
	s.wakers.Go(func() {
		defer m.waker.Store(false)
		for {
			select {
			case <-ctx.Done():
				return
			case <-stop:
				return
			case <-m.wakeCh:
				// No pass starts after the loop closed, whatever woke it.
				if !s.wakesOpen() {
					return
				}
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
	// A panic anywhere in the body ends this wake only. The goroutine goes on serving.
	defer func() {
		if r := recover(); r != nil {
			s.log.Error("wake: the pass of a workspace panicked", "workspace", workspaceID, "panic", fmt.Sprint(r))
		}
	}()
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
	s.wokenPasses.Add(1)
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
	now := time.Now()
	for id, r := range h.reserved {
		if now.Sub(r.at) > reservationMaxAge {
			delete(h.reserved, id)
			continue
		}
		for j := range devices {
			if devices[j].ID == r.deviceID {
				devices[j].Busy++
			}
		}
		for i := range items {
			if items[i].ID != id {
				continue
			}
			items[i].Phase = core.PhaseRunning
			if items[i].StartedAt == nil {
				items[i].StartedAt = &now
			}
		}
	}
}

// reserve claims a work item for a device. The caller holds assignMu. It returns the release,
// which is safe to call twice and belongs in a defer, so a panic leaks nothing.
//
// The release drops only the reservation it made. A holder that comes late finds a newer
// reservation of the item, made after its own one expired or was cleared, and leaves it alone.
func (h *handoff) reserve(itemID, deviceID string) (release func()) {
	h.reserveSeq++
	seq := h.reserveSeq
	h.reserved[itemID] = reservation{deviceID: deviceID, at: time.Now(), seq: seq}
	return func() {
		if r, ok := h.reserved[itemID]; ok && r.seq == seq && r.deviceID == deviceID {
			delete(h.reserved, itemID)
		}
	}
}

// isReserved reports whether a live reservation holds the item. The caller holds assignMu.
func (h *handoff) isReserved(itemID string) bool {
	r, ok := h.reserved[itemID]
	return ok && time.Since(r.at) <= reservationMaxAge
}

// stillAssigned reports whether the work item is still due for the step of the assignment. The
// caller holds assignMu again after the token came. A change of the item or a pause in between
// ends the assignment without a run. The item stays in the queue and the next poll decides again.
//
// It repeats what the first decision looked at: the item and its pipeline, the pauses, the
// device and its key, and the concept file. A concept that went stale in between ends in
// errItemSkipped, as in the first decision.
func (s *wsCtx) stillAssigned(ctx context.Context, item store.WorkItemInfo, repo store.Repository, step core.StepType, deviceID, key string) (bool, error) {
	cur, err := s.store.GetWorkItemInfo(ctx, item.ID)
	if err != nil {
		return false, err
	}
	if cur.Phase != core.PhaseReady || cur.Next != step || cur.StageID != item.StageID || cur.Paused ||
		scheduler.StageProblem(cur.WorkItem) != "" {
		return false, nil
	}
	pauses, err := s.store.Pauses(ctx)
	if err != nil {
		return false, err
	}
	if pauses.Global || pauses.Repositories[cur.RepositoryID] {
		return false, nil
	}
	dev, err := s.store.GetDeviceInfo(ctx, deviceID)
	if err != nil {
		return false, err
	}
	if dev.Revoked {
		return false, nil
	}
	if step.Signs() {
		if err := s.deviceOffers(ctx, deviceID, key); err != nil {
			return false, nil
		}
	}
	if step.Pushes() && !cur.BranchCreated {
		stale, err := s.conceptStale(ctx, cur, repo)
		if err != nil {
			return false, err
		}
		if stale {
			return false, errItemSkipped
		}
	}
	return true, nil
}

// handoffAfter looks at a stored decision and wakes whatever the new state of the item needs.
func (s *wsCtx) handoffAfter(before, item core.WorkItem) {
	switch {
	case item.Phase == core.PhaseRunning && (item.Next == core.StepPrecheck || item.Next == core.StepMerge):
		// A step of the server itself is due.
		s.wake(s.id)
	case item.Phase == core.PhaseReady && item.Next.OnDevice():
		// A step for a runner is due. The next polls come back soon, and the polls that wait
		// try now. The decision is stored, so a woken poll finds the item.
		s.markDue()
		s.notifyPolls()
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
