package server

import (
	"bytes"
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
)

func TestAPassEndWakesTheWaitingPollsOnlyForAReadyDeviceStep(t *testing.T) {
	e := newEnv(t)
	mem := e.srv.memoryOf(e.store.WorkspaceID())
	waiter, ok := mem.enlist("device", 10)
	if !ok {
		t.Fatal("enlist failed")
	}
	ctx := context.Background()
	w, err := e.db.GetWorkspace(ctx, e.store.WorkspaceID())
	if err != nil {
		t.Fatal(err)
	}
	ws, err := e.srv.bind(ctx, w)
	if err != nil {
		t.Fatal(err)
	}
	ws.notifyPollsAfterPass(ctx)
	if len(waiter.wake) != 0 {
		t.Fatal("a pass end without a ready step woke a poll")
	}
	e.newIdea("Make it faster", "The service is slow.")
	ws.notifyPollsAfterPass(ctx)
	select {
	case <-waiter.wake:
	case <-time.After(10 * time.Second):
		t.Fatal("a pass end with a ready step woke nobody")
	}
}

func TestAPassEndWakesTheWaitingPollsInBatches(t *testing.T) {
	oldBatch, oldGap := pollWakeBatch, pollWakeGap
	pollWakeBatch, pollWakeGap = 2, 20*time.Millisecond
	t.Cleanup(func() { pollWakeBatch, pollWakeGap = oldBatch, oldGap })
	h := newHandoff()
	var waiters []*pollWaiter
	for i := range 5 {
		w, ok := h.enlist("d"+strconv.Itoa(i), 10)
		if !ok {
			t.Fatal("enlist failed")
		}
		waiters = append(waiters, w)
	}
	h.notifyPollsStaggered()
	// Only the first batch is woken at once. The rest comes later, so the count right after the
	// call is at most the batch size however slow the later timers are.
	if n := woken(waiters); n != 2 {
		t.Fatalf("%d polls woken at once, want 2", n)
	}
	for _, w := range waiters {
		select {
		case <-w.wake:
		case <-time.After(10 * time.Second):
			t.Fatal("a poll was never woken")
		}
	}
}

func woken(ws []*pollWaiter) int {
	n := 0
	for _, w := range ws {
		n += len(w.wake)
	}
	return n
}

func TestALateTryOfALongPollAnswersEmptyAtTheHardLimit(t *testing.T) {
	oldLimit := longPollHardLimit
	longPollHardLimit = 100 * time.Millisecond
	t.Cleanup(func() { longPollHardLimit = oldLimit })
	e := newEnv(t)
	d := e.enrol("laptop")
	mem := e.srv.memoryOf(e.store.WorkspaceID())
	poll := e.longPollAsync(d)
	e.awaitWaiting(1)
	// The late try passes the hard limit while it runs, so it must not hand out the job.
	mem.afterAssign = func() {
		mem.afterAssign = nil
		time.Sleep(3 * longPollHardLimit)
	}
	e.newIdea("Make it faster", "The service is slow.")
	mem.notifyPolls()
	got := pollResult(t, poll)
	if got.Job != nil || !got.Waited {
		t.Fatalf("the late poll got %+v, want the empty answer of a long poll", got)
	}
	// Under load the limit may pass before the hook runs. The hook must not hit the next poll.
	mem.afterAssign = nil
	var again api.PollResponse
	e.runner(d, "/runner/v1/poll", currentPoll, &again)
	if again.Job == nil {
		t.Fatalf("the job did not stay in the queue: %+v", again)
	}
}

func TestASlowShortPollAnswersEmptyAndLeavesTheStepInTheQueue(t *testing.T) {
	oldLimit := longPollHardLimit
	longPollHardLimit = 100 * time.Millisecond
	t.Cleanup(func() { longPollHardLimit = oldLimit })
	e := newEnv(t)
	d := e.enrol("laptop")
	item := e.newIdea("Make it faster", "The service is slow.")
	// The token fetch outlasts the limit, so the request must not hand the step out.
	e.gh.set(func(f *fakeGitHub) { f.tokenWait = func() { time.Sleep(3 * longPollHardLimit) } })
	e.noJob(d)
	e.gh.set(func(f *fakeGitHub) { f.tokenWait = nil })
	if got := e.detail(item.ID); got.Attempts != 0 || len(got.Runs) != 0 {
		t.Fatalf("the slow poll left attempts %d, runs %d", got.Attempts, len(got.Runs))
	}
	if job := e.job(d); job.WorkItemID != item.ID {
		t.Fatalf("job for %s, want %s", job.WorkItemID, item.ID)
	}
}

func TestAJobThatCannotBeDeliveredIsReleasedWithoutAnAttempt(t *testing.T) {
	e := newEnv(t)
	d := e.enrol("laptop")
	item := e.newIdea("Make it faster", "The service is slow.")
	job := e.job(d)
	ctx := context.Background()
	w, err := e.db.GetWorkspace(ctx, e.store.WorkspaceID())
	if err != nil {
		t.Fatal(err)
	}
	ws, err := e.srv.bind(ctx, w)
	if err != nil {
		t.Fatal(err)
	}
	ws.releaseHandout(&job)
	got := e.detail(item.ID)
	if got.Phase != "ready" || got.Attempts != 0 {
		t.Fatalf("after the release: phase %s, attempts %d", got.Phase, got.Attempts)
	}
	if again := e.job(d); again.WorkItemID != item.ID || again.RunID == job.RunID {
		t.Fatalf("the next poll got %+v, want a new run of the item", again)
	}
}

func TestTheLimitsOfAPollStayInOrder(t *testing.T) {
	if longPollBoundDefault >= longPollHardLimitDefault || longPollHardLimitDefault >= api.PollClientTimeout || api.PollClientTimeout >= HTTPWriteTimeout {
		t.Fatalf("limits out of order: %v %v %v %v", longPollBoundDefault, longPollHardLimitDefault, api.PollClientTimeout, HTTPWriteTimeout)
	}
}

func TestTheMetricsCountWaitingPollsAndWakes(t *testing.T) {
	m := NewMetrics("test")
	m.pollWaiting(1)
	m.pollWoken()
	var out bytes.Buffer
	if err := m.Write(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"argus_long_polls_waiting 1\n", "argus_long_poll_wakes_total 1\n"} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("the metrics lack %q", line)
		}
	}
}
