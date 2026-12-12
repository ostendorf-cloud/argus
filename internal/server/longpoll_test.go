package server

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
)

// longPoll is the poll of a runner that asks the server to hold it.
var longPoll = api.PollRequest{Inventory: api.Inventory{Protocol: api.ProtocolVersion}, LongPoll: true}

// longPollAsync sends a long poll of a device in the background and returns its answer.
func (e *env) longPollAsync(d device) <-chan api.PollResponse {
	out := make(chan api.PollResponse, 1)
	go func() {
		var resp api.PollResponse
		e.runner(d, "/runner/v1/poll", longPoll, &resp)
		out <- resp
	}()
	return out
}

// waiting returns how many long polls wait in the workspace of the environment.
func (e *env) waiting() int {
	m := e.srv.memoryOf(e.store.WorkspaceID())
	m.waitMu.Lock()
	defer m.waitMu.Unlock()
	return len(m.waiting)
}

// awaitWaiting returns once n long polls wait. The limit only keeps a broken test from hanging.
func (e *env) awaitWaiting(n int) {
	e.t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for e.waiting() != n {
		if time.Now().After(deadline) {
			e.t.Fatalf("%d long polls wait, want %d", e.waiting(), n)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func TestALongPollTakesTheJobAtTheMomentThePlanIsApproved(t *testing.T) {
	e := newEnv(t)
	d := e.enrol("laptop")
	item, gate := e.toGate(d, testPlan(testSlice("a")))
	poll := e.longPollAsync(d)
	e.awaitWaiting(1)
	if status := e.approve(item.ID, api.PlanApproval{Round: gate.Plan.Round}); status != 200 {
		t.Fatalf("approve = %d", status)
	}
	got := pollResult(t, poll)
	if got.Job == nil || got.Job.Step != "implement" || got.Waited {
		t.Fatalf("the waiting poll got %+v, want the implement job", got)
	}
	if e.waiting() != 0 {
		t.Fatalf("%d polls still wait", e.waiting())
	}
}

func TestALongPollThatFindsNothingAnswersAfterTheBoundAndIsToldApart(t *testing.T) {
	old := longPollBound
	longPollBound = 50 * time.Millisecond
	t.Cleanup(func() { longPollBound = old })
	e := newEnv(t)
	d := e.enrol("laptop")
	got := pollResult(t, e.longPollAsync(d))
	if got.Job != nil || !got.Waited || got.WaitSeconds != 0 {
		t.Fatalf("poll = %+v, want an empty answer of a long poll", got)
	}
	var out bytes.Buffer
	if err := e.srv.metrics.Write(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	// The test handler does not report the pattern of the route, so only the mark is checked.
	if !strings.Contains(out.String(), longPollSuffix+`"}`) {
		t.Fatalf("the metrics hold no route of a long poll:\n%s", out.String())
	}
}

func TestAPollWithoutTheRequestAnswersAtOnceAsBefore(t *testing.T) {
	e := newEnv(t)
	d := e.enrol("laptop")
	var resp api.PollResponse
	e.runner(d, "/runner/v1/poll", currentPoll, &resp)
	if resp.Job != nil || resp.Waited || resp.WaitSeconds == 0 {
		t.Fatalf("poll = %+v, want the short answer with a wait", resp)
	}
}

func TestASecondLongPollOfADeviceEndsTheFirst(t *testing.T) {
	e := newEnv(t)
	d := e.enrol("laptop")
	first := e.longPollAsync(d)
	e.awaitWaiting(1)
	second := e.longPollAsync(d)
	got := pollResult(t, first)
	if got.Job != nil || got.Waited || got.WaitSeconds == 0 {
		t.Fatalf("the replaced poll got %+v, want the normal empty answer", got)
	}
	// The second one still waits and is the one that gets the work.
	e.awaitWaiting(1)
	e.newIdea("Make it faster", "The service is slow.")
	e.srv.memoryOf(e.store.WorkspaceID()).notifyPolls()
	if got := pollResult(t, second); got.Job == nil {
		t.Fatalf("the second poll got %+v, want the plan job", got)
	}
}

func TestTheCapOfWaitingPollsAnswersTheRestAtOnce(t *testing.T) {
	old := maxWaitingPerWorkspace
	maxWaitingPerWorkspace = 1
	t.Cleanup(func() { maxWaitingPerWorkspace = old })
	e := newEnv(t)
	a, b := e.enrol("a"), e.enrol("b")
	stop := make(chan struct{})
	done := runUntilAsync(e, stop, 5*time.Second)
	first := e.longPollAsync(a)
	e.awaitWaiting(1)
	got := pollResult(t, e.longPollAsync(b))
	if got.Job != nil || got.Waited || got.WaitSeconds == 0 {
		t.Fatalf("the poll over the cap got %+v, want the short answer", got)
	}
	select {
	case <-first:
		t.Fatal("the poll under the cap ended")
	default:
	}
	// The stop of the loop ends the poll under the cap.
	close(stop)
	if got := pollResult(t, first); got.Job != nil || got.Waited {
		t.Fatalf("the poll at the stop got %+v", got)
	}
	if err := <-done; err != nil {
		t.Fatalf("RunUntil = %v", err)
	}
}

func TestTheStopOfTheLoopEndsEveryWaitingPollAtOnce(t *testing.T) {
	e := newEnv(t)
	a, b := e.enrol("a"), e.enrol("b")
	stop := make(chan struct{})
	done := runUntilAsync(e, stop, 5*time.Second)
	pa, pb := e.longPollAsync(a), e.longPollAsync(b)
	e.awaitWaiting(2)
	close(stop)
	for _, c := range []<-chan api.PollResponse{pa, pb} {
		if got := pollResult(t, c); got.Job != nil || got.Waited || got.WaitSeconds == 0 {
			t.Fatalf("a poll at the stop got %+v, want the normal empty answer", got)
		}
	}
	if err := <-done; err != nil {
		t.Fatalf("RunUntil = %v", err)
	}
	// After the stop a poll does not wait.
	if got := pollResult(t, e.longPollAsync(a)); got.Waited {
		t.Fatalf("a poll after the stop waited: %+v", got)
	}
}

func TestAReleaseDropsOnlyItsOwnReservation(t *testing.T) {
	h := newHandoff()
	releaseA := h.reserve("item", "a")
	// The reservation of a expired and b took the item.
	delete(h.reserved, "item")
	releaseB := h.reserve("item", "b")
	releaseA()
	if r, ok := h.reserved["item"]; !ok || r.deviceID != "b" {
		t.Fatalf("a late release dropped the reservation of another device: %+v", h.reserved)
	}
	releaseB()
	if len(h.reserved) != 0 {
		t.Fatalf("the own release left %+v", h.reserved)
	}
}

// waiters of several polls do not race with the notification.
func TestNotifyAndEnlistDoNotRace(t *testing.T) {
	h := newHandoff()
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			id := string(rune('a' + i))
			w, ok := h.enlist(id, 100)
			if !ok {
				t.Error("enlist failed")
				return
			}
			h.notifyPolls()
			h.delist(id, w)
		})
	}
	wg.Wait()
	if len(h.waiting) != 0 {
		t.Fatalf("%d waiting left", len(h.waiting))
	}
}
