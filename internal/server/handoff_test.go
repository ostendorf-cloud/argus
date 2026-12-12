package server

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/github"
)

// walkScale shrinks the waits of the walk: a wait of ten seconds takes ten seconds divided by
// walkScale, and so does the tick of the loop. A reported time is multiplied by walkScale again.
const walkScale = 50

// walkMark is one point in time of a walk.
type walkMark struct {
	at   time.Duration
	what string
}

// walkLog collects the marks of a walk from the runner and the observer.
type walkLog struct {
	mu    sync.Mutex
	start time.Time
	marks []walkMark
}

func (l *walkLog) mark(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.marks = append(l.marks, walkMark{at: time.Since(l.start), what: fmt.Sprintf(format, args...)})
}

func (l *walkLog) report(t *testing.T) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var b strings.Builder
	var last time.Duration
	for _, m := range l.marks {
		fmt.Fprintf(&b, "\n  %7.1fs  +%6.1fs  %s", (m.at * walkScale).Seconds(), ((m.at - last) * walkScale).Seconds(), m.what)
		last = m.at
	}
	t.Logf("walk, times scaled by %d to the production waits:%s", walkScale, b.String())
}

// observe records every change of phase and next step of a work item until ctx ends.
func (l *walkLog) observe(ctx context.Context, e *env, id string) {
	var prev string
	for ctx.Err() == nil {
		if item, err := e.store.GetWorkItem(ctx, id); err == nil {
			state := fmt.Sprintf("state %s/%s", item.Phase, item.Next)
			if state != prev {
				l.mark("%s", state)
				prev = state
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// walk plays one work item through plan, gate approval, implement, CI, pre-checks, review and
// merge with a runner that finishes every session at once and a GitHub that answers at once. A
// poll that finds no job waits as long as the server asks, scaled down. The owner approves the
// plan in the middle of such a wait. hook, when set, is the path and the secret of the webhook:
// the fake GitHub then sends a check run event when CI is green. It returns the log.
func walk(t *testing.T, e *env, o walkOpts, deadline time.Duration) *walkLog {
	t.Helper()
	hookPath, hookSecret := o.hookPath, o.hookSecret
	d := e.enrol("laptop")
	old := greenRecheck
	greenRecheck = 5 * time.Second / walkScale
	t.Cleanup(func() { greenRecheck = old })
	ctx, stop := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	defer wg.Wait()
	defer stop()
	if o.graceful {
		// The loop as main.go runs it. The test ends it through the stop channel.
		stopLoop := make(chan struct{})
		var once sync.Once
		endLoop := func() { once.Do(func() { close(stopLoop) }) }
		defer endLoop()
		wg.Go(func() {
			if err := e.srv.RunUntil(stopLoop, 5*time.Second); err != nil {
				t.Errorf("RunUntil = %v", err)
			}
		})
	} else {
		wg.Go(func() { e.srv.Run(ctx) })
	}

	l := &walkLog{start: time.Now()}
	item := e.newIdea("Make it faster", "The service is slow.")
	wg.Go(func() { l.observe(ctx, e, item.ID) })
	l.mark("created")

	approved := false
	for time.Since(l.start) < deadline {
		var resp api.PollResponse
		if status := e.runner(d, "/runner/v1/poll", currentPoll, &resp); status != 200 {
			t.Fatalf("poll = %d", status)
		}
		if j := resp.Job; j != nil {
			l.mark("job %s handed out", j.Step)
			switch core.StepType(j.Step) {
			case core.StepPlan:
				e.planned(d, *j, testPlan(testSlice("a")))
			case core.StepImplement:
				e.implemented(d, *j, sha3)
				e.gh.setCI(sha3, github.CIResult{State: github.CIGreen})
				if hookPath != "" {
					e.signed(hookPath, hookSecret, "check_run", map[string]any{"check_run": map[string]any{"head_sha": sha3}})
				}
			case core.StepReview:
				e.finish(d, *j, api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: sha3,
					Result: api.RunResult{Summary: "fine", Verdict: "approve"}})
			default:
				t.Fatalf("unexpected step %q", j.Step)
			}
			l.mark("job %s finished", j.Step)
			// The runner polls again at once when its session ends.
			continue
		}
		wait := time.Duration(resp.WaitSeconds) * time.Second / walkScale
		time.Sleep(wait / 2)
		got := e.detail(item.ID)
		if got.Phase == "waiting_owner" && got.NextStep == "plan" && !approved {
			if status := e.approve(item.ID, api.PlanApproval{Round: 1}); status != 200 {
				t.Fatalf("approve = %d", status)
			}
			approved = true
			l.mark("owner approved the plan")
		}
		if got.Phase == "done" {
			l.mark("done seen by the runner")
			l.report(t)
			l.assertOrder(t)
			if o.noTimer {
				// The timer never fired, so the passes that did the work were wakes.
				e.inspectMu.Lock()
				ticks := e.allowlistChecks
				e.inspectMu.Unlock()
				if ticks != 0 {
					t.Fatalf("the timer ran %d passes, want none", ticks)
				}
				// Server steps (pre-checks, merge) and the looks at CI each need a wake.
				if n := e.srv.wokenPasses.Load(); n < 3 {
					t.Fatalf("%d woken passes, want at least 3", n)
				}
			}
			return l
		}
		time.Sleep(wait / 2)
	}
	l.report(t)
	t.Fatalf("the work item did not finish in %s", deadline)
	return l
}

// hookedWalkEnv is an environment with a verified webhook, so waiting items are polled slowly
// and an event wakes them.
func hookedWalkEnv(t *testing.T, tick time.Duration) (e *env, path, secret string) {
	t.Helper()
	e = newEnvWith(t, func(c *Config) {
		c.WebhookURL = hookBase
		c.Tick = tick
		c.CIGrace = 10 * time.Minute
	})
	path, secret = e.verifiedHook(e.repo().ID)
	return e, path, secret
}

// walkOpts says how a walk runs.
type walkOpts struct {
	// hookPath and hookSecret are the webhook of the repository, empty for none.
	hookPath, hookSecret string
	// graceful runs the loop as main.go does, with RunUntil.
	graceful bool
	// noTimer says that the timer never fires: the walk then asserts that no pass of the timer
	// ran and that wakes did the work.
	noTimer bool
}

// assertOrder checks that the jobs came in the order plan, implement, review and that the item
// went through the states a walk must pass. The observer samples the state, so a short state may
// be missing. The listed ones last long enough to be seen.
func (l *walkLog) assertOrder(t *testing.T) {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	var jobs, states []string
	for _, m := range l.marks {
		if step, ok := strings.CutPrefix(m.what, "job "); ok && strings.HasSuffix(step, " handed out") {
			jobs = append(jobs, strings.TrimSuffix(step, " handed out"))
		}
		if s, ok := strings.CutPrefix(m.what, "state "); ok {
			states = append(states, s)
		}
	}
	if strings.Join(jobs, ",") != "plan,implement,review" {
		t.Fatalf("jobs in order %v, want plan, implement, review", jobs)
	}
	want := []string{"waiting_owner/plan", "ready/implement", "running/implement", "waiting_ci/precheck", "running/review"}
	i := 0
	for _, s := range states {
		if i < len(want) && s == want[i] {
			i++
		}
	}
	if i != len(want) {
		t.Fatalf("states %v do not contain %v in order", states, want)
	}
}

// The timer of these walks never fires. Every step after a session ends is carried by a wake
// or by the short poll wait, so a walk that finishes proves the handoff.

// TestAWorkItemWalksToTheMergeWithoutTheTimer is a walk of a repository without a webhook. The
// looks at CI come from the wake of a new wait and the second look of a green result.
func TestAWorkItemWalksToTheMergeWithoutTheTimer(t *testing.T) {
	e := newEnvWith(t, func(c *Config) { c.Tick = time.Hour })
	walk(t, e, walkOpts{noTimer: true}, 60*time.Second)
}

// TestAWorkItemWalksToTheMergeWithAWebhook is a walk of a repository whose webhook works: the
// event of the check run wakes the pass, the timer would poll only every ten minutes.
func TestAWorkItemWalksToTheMergeWithAWebhook(t *testing.T) {
	e, path, secret := hookedWalkEnv(t, time.Hour)
	walk(t, e, walkOpts{hookPath: path, hookSecret: secret, noTimer: true}, 60*time.Second)
}

// The same two walks under the loop of main.go. RunUntil must serve the wakes too.

func TestAWorkItemWalksToTheMergeWithoutTheTimerUnderTheGracefulLoop(t *testing.T) {
	e := newEnvWith(t, func(c *Config) { c.Tick = time.Hour })
	walk(t, e, walkOpts{noTimer: true, graceful: true}, 60*time.Second)
}

func TestAWorkItemWalksToTheMergeWithAWebhookUnderTheGracefulLoop(t *testing.T) {
	e, path, secret := hookedWalkEnv(t, time.Hour)
	walk(t, e, walkOpts{hookPath: path, hookSecret: secret, noTimer: true, graceful: true}, 60*time.Second)
}

// TestAWalkWithTheTimerOnlyShowsTheGaps logs the walk with a timer of fifteen seconds, scaled
// down. It measures and asserts nothing about time.
func TestAWalkWithTheTimerOnlyShowsTheGaps(t *testing.T) {
	e := newEnvWith(t, func(c *Config) { c.Tick = 15 * time.Second / walkScale })
	walk(t, e, walkOpts{}, 60*time.Second)
}

// ---- the graceful stop with a woken pass ----------------------------------------------

// blockWokenPass makes the next pass block at its bind, which the refresh hook of the fake
// reaches. It arms after the setup, so no request blocks. entered gets a value when a pass is in.
// release lets the passes go. A pass also leaves when its context ends and does not when ignore.
func blockWokenPass(e *env, ignore bool) (entered <-chan struct{}, release func()) {
	in, out := make(chan struct{}, 8), make(chan struct{})
	var armed atomic.Bool
	e.inspectMu.Lock()
	e.freshenFn = func(ctx context.Context, _ string) error {
		if !armed.Load() {
			return nil
		}
		select {
		case in <- struct{}{}:
		default:
		}
		if ignore {
			<-out
			return nil
		}
		select {
		case <-out:
		case <-ctx.Done():
		}
		return nil
	}
	e.inspectMu.Unlock()
	armed.Store(true)
	var once sync.Once
	return in, func() { once.Do(func() { close(out) }) }
}

func runUntilAsync(e *env, stop <-chan struct{}, grace time.Duration) <-chan error {
	out := make(chan error, 1)
	go func() { out <- e.srv.RunUntil(stop, grace) }()
	return out
}

// waitForPass waits until a woken pass is in. The limit only keeps a broken test from hanging.
func waitForPass(t *testing.T, entered <-chan struct{}, e *env, wsID string) {
	t.Helper()
	// The loop may not have opened the wakes yet when the first wake comes. A wake is a mark in
	// a channel, so it is repeated until a pass is in.
	deadline := time.After(30 * time.Second)
	for {
		e.srv.wake(wsID)
		select {
		case <-entered:
			return
		case <-time.After(20 * time.Millisecond):
		case <-deadline:
			t.Fatal("no woken pass started")
		}
	}
}

func TestAStopWaitsForAWokenPassWithinTheGrace(t *testing.T) {
	e := newEnvWith(t, func(c *Config) { c.Tick = time.Hour })
	wsID := e.store.WorkspaceID()
	entered, release := blockWokenPass(e, false)
	defer release()
	stop := make(chan struct{})
	result := runUntilAsync(e, stop, 30*time.Second)
	waitForPass(t, entered, e, wsID)
	close(stop)
	select {
	case err := <-result:
		t.Fatalf("RunUntil returned %v while a woken pass runs inside the grace", err)
	case <-time.After(100 * time.Millisecond):
	}
	release()
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("RunUntil = %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("RunUntil did not return after the pass ended")
	}
	// The loop is closed: a wake starts no pass any more.
	before := e.srv.wokenPasses.Load()
	e.srv.wake(wsID)
	time.Sleep(50 * time.Millisecond)
	if after := e.srv.wokenPasses.Load(); after != before {
		t.Fatalf("a pass started after the stop: %d then %d", before, after)
	}
}

func TestAStopCancelsAWokenPassAfterTheGrace(t *testing.T) {
	e := newEnvWith(t, func(c *Config) { c.Tick = time.Hour })
	wsID := e.store.WorkspaceID()
	entered, release := blockWokenPass(e, false)
	defer release()
	stop := make(chan struct{})
	result := runUntilAsync(e, stop, 100*time.Millisecond)
	waitForPass(t, entered, e, wsID)
	close(stop)
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("RunUntil = %v, want the cancelled pass to end it", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("RunUntil did not return")
	}
}

func TestAStopGivesUpOnAWokenPassThatIgnoresItsContext(t *testing.T) {
	e := newEnvWith(t, func(c *Config) { c.Tick = time.Hour })
	wsID := e.store.WorkspaceID()
	entered, release := blockWokenPass(e, true)
	defer release()
	stop := make(chan struct{})
	result := runUntilAsync(e, stop, 50*time.Millisecond)
	waitForPass(t, entered, e, wsID)
	close(stop)
	select {
	case err := <-result:
		if !errors.Is(err, ErrTickStuck) {
			t.Fatalf("RunUntil = %v, want ErrTickStuck", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("RunUntil did not return")
	}
}

// TestAPanicInAWokenPassEndsThatWakeOnly makes the refresh hook panic once. The server serves
// the next wake.
func TestAPanicInAWokenPassEndsThatWakeOnly(t *testing.T) {
	e := newEnvWith(t, func(c *Config) { c.Tick = time.Hour })
	wsID := e.store.WorkspaceID()
	var armed, panicked atomic.Bool
	e.inspectMu.Lock()
	e.freshenFn = func(context.Context, string) error {
		if armed.Load() && panicked.CompareAndSwap(false, true) {
			panic("boom")
		}
		return nil
	}
	e.inspectMu.Unlock()
	armed.Store(true)
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); e.srv.Run(ctx) }()
	defer func() { stop(); <-done }()
	for e.srv.wokenPasses.Load() < 2 {
		e.srv.wake(wsID)
		time.Sleep(10 * time.Millisecond)
		select {
		case <-done:
			t.Fatal("the loop ended")
		default:
		}
	}
	if !panicked.Load() {
		t.Fatal("the hook did not panic")
	}
}

// TestAReservationEndsWithItsRelease and the bound: an old reservation counts as gone.
func TestAReservationEndsWithItsRelease(t *testing.T) {
	h := newHandoff()
	func() {
		release := h.reserve("item", "dev")
		defer release()
		if !h.isReserved("item") {
			t.Fatal("the item is not reserved")
		}
		// The deferred release runs on a panic too.
	}()
	if h.isReserved("item") {
		t.Fatal("the reservation outlived its release")
	}
	h.reserved["old"] = reservation{deviceID: "dev", at: time.Now().Add(-reservationMaxAge - time.Second)}
	if h.isReserved("old") {
		t.Fatal("an expired reservation still holds the item")
	}
	devices := []core.Device{{ID: "dev", Slots: 2}}
	h.overlayReserved(nil, devices)
	if devices[0].Busy != 0 || len(h.reserved) != 0 {
		t.Fatalf("an expired reservation took a slot: busy %d, left %d", devices[0].Busy, len(h.reserved))
	}
}

// TestAWokenPassBeforeTheSecondLookWaitsForThePause delivers an event for a green result right
// after the first look. The event must not count as the second look.
func TestAWokenPassBeforeTheSecondLookWaitsForThePause(t *testing.T) {
	old := greenRecheck
	greenRecheck = time.Hour
	t.Cleanup(func() { greenRecheck = old })
	e := newEnvWith(t, func(c *Config) { c.Tick = time.Hour })
	d := e.enrol("laptop")
	item := e.newItem("First")
	e.implemented(d, e.job(d), sha3)
	e.gh.setCI(sha3, github.CIResult{State: github.CIGreen})
	// The first look by a woken pass.
	ctx := context.Background()
	w, err := e.db.GetWorkspace(ctx, e.store.WorkspaceID())
	if err != nil {
		t.Fatal(err)
	}
	pass := func() {
		ws, err := e.srv.bind(ctx, w)
		if err != nil {
			t.Fatal(err)
		}
		ws.woken = true
		ws.poke(item.ID)
		e.srv.safeTick(ctx, ws)
	}
	pass()
	e.state(item.ID, "waiting_ci", "precheck")
	// An event pokes the item again at once. The pause is an hour, so it must not count.
	pass()
	e.state(item.ID, "waiting_ci", "precheck")
	// A pass of the timer is a tick apart by itself and counts.
	e.tick()
	e.state(item.ID, "ready", "review")
}

// ---- the token outside the lock -----------------------------------------------------

// slowToken makes the first mint of a git token wait until release is closed. entered closes
// when that mint started.
func slowToken(e *env) (entered <-chan struct{}, release func()) {
	in, out := make(chan struct{}), make(chan struct{})
	var first, done sync.Once
	e.gh.set(func(f *fakeGitHub) {
		f.tokenWait = func() {
			slow := false
			first.Do(func() { slow = true })
			if slow {
				close(in)
				<-out
			}
		}
	})
	return in, func() { done.Do(func() { close(out) }) }
}

// pollAsync sends a poll of a device in the background and returns its answer.
func (e *env) pollAsync(d device) <-chan api.PollResponse {
	out := make(chan api.PollResponse, 1)
	go func() {
		var resp api.PollResponse
		e.runner(d, "/runner/v1/poll", currentPoll, &resp)
		out <- resp
	}()
	return out
}

// answer waits for a background poll. The limit only keeps a broken lock from hanging the test.
func pollResult(t *testing.T, c <-chan api.PollResponse) api.PollResponse {
	t.Helper()
	select {
	case resp := <-c:
		return resp
	case <-time.After(30 * time.Second):
		t.Fatal("a poll did not answer")
		return api.PollResponse{}
	}
}

// otherItem creates a ready slice on internal/bar, so it does not collide with newItem.
func (e *env) otherItem(title string) api.WorkItem {
	e.t.Helper()
	var item api.WorkItem
	e.must(200, "POST", "/api/v1/work-items", api.NewWorkItem{RepositoryID: e.repo().ID, Title: title,
		Body: "Another change.", ReadySlice: true, CommitType: "feat", PlannedPaths: []string{"internal/bar"}}, &item)
	return item
}

func TestASlowTokenDoesNotHoldUpThePollOfAnotherDevice(t *testing.T) {
	e := newEnv(t)
	a, b := e.enrol("a"), e.enrol("b")
	first, second := e.newItem("First"), e.otherItem("Second")
	entered, release := slowToken(e)
	defer release()

	slow := e.pollAsync(a)
	<-entered
	// The token of the first poll is out. The second device must not wait for it, and it must
	// not get the item that is reserved.
	got := pollResult(t, e.pollAsync(b))
	if got.Job == nil {
		t.Fatal("the second device got no job while the first waits for its token")
	}
	release()
	held := pollResult(t, slow)
	if held.Job == nil {
		t.Fatal("the first device got no job after its token came")
	}
	if held.Job.WorkItemID == got.Job.WorkItemID {
		t.Fatalf("both devices got the work item %s", held.Job.WorkItemID)
	}
	ids := map[string]bool{first.ID: true, second.ID: true}
	if !ids[held.Job.WorkItemID] || !ids[got.Job.WorkItemID] {
		t.Fatalf("jobs for %s and %s, want the two items", held.Job.WorkItemID, got.Job.WorkItemID)
	}
	if n := len(e.runs()); n != 2 {
		t.Fatalf("%d runs, want 2", n)
	}
}

func TestAnItemThatWaitsForItsTokenIsNotHandedToAnotherDevice(t *testing.T) {
	e := newEnv(t)
	a, b := e.enrol("a"), e.enrol("b")
	// Two items on the same paths: while the first waits for its token the second must wait too.
	e.newItem("First")
	e.newItem("Second")
	entered, release := slowToken(e)
	defer release()

	slow := e.pollAsync(a)
	<-entered
	if got := pollResult(t, e.pollAsync(b)); got.Job != nil {
		t.Fatalf("the second device got %s while the first waits for its token", got.Job.WorkItemID)
	}
	release()
	held := pollResult(t, slow)
	if held.Job == nil {
		t.Fatal("the first device got no job after its token came")
	}
	e.noJob(b)
	if n := len(e.runs()); n != 1 {
		t.Fatalf("%d runs, want 1", n)
	}
}

func TestAnItemThatChangesWhileItsTokenIsFetchedGetsNoRun(t *testing.T) {
	e := newEnv(t)
	a := e.enrol("a")
	item := e.newItem("First")
	entered, release := slowToken(e)
	defer release()

	slow := e.pollAsync(a)
	<-entered
	e.must(200, "POST", "/api/v1/work-items/"+item.ID+"/cancel", nil, nil)
	release()
	if got := pollResult(t, slow); got.Job != nil {
		t.Fatalf("a cancelled item was handed out: %+v", got.Job)
	}
	if n := len(e.runs()); n != 0 {
		t.Fatalf("%d runs for a cancelled item", n)
	}
	e.noJob(a)
}

func TestAPollAfterADecisionGetsTheShortWait(t *testing.T) {
	e := newEnv(t)
	a := e.enrol("a")
	e.noJob(a)
	var resp api.PollResponse
	e.runner(a, "/runner/v1/poll", currentPoll, &resp)
	if resp.WaitSeconds != pollWaitSeconds {
		t.Fatalf("idle wait = %d, want %d", resp.WaitSeconds, pollWaitSeconds)
	}
	// A decision that makes a step due shortens the wait, but only for a few polls in a row.
	e.newIdea("Make it faster", "The service is slow.")
	e.job(a)
	e.srv.wake(e.store.WorkspaceID())
	short := 0
	for range 3 * maxHotPolls {
		e.runner(a, "/runner/v1/poll", currentPoll, &resp)
		if resp.WaitSeconds == hotPollWaitSeconds {
			short++
		}
	}
	if short != maxHotPolls {
		t.Fatalf("%d short answers in a row, want %d", short, maxHotPolls)
	}
}
