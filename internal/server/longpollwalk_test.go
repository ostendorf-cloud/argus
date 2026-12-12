package server

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/github"
)

// TestAWalkWithLongPollsHandsTheJobOnAtTheMomentOfTheDecision plays one work item with a runner
// that long polls and a timer that never fires. The owner approves the plan while the runner
// waits on the server. The marks show the gap from the approval to the hand-out of the next job.
func TestAWalkWithLongPollsHandsTheJobOnAtTheMomentOfTheDecision(t *testing.T) {
	e := newEnvWith(t, func(c *Config) { c.Tick = time.Hour })
	d := e.enrol("laptop")
	old := greenRecheck
	greenRecheck = 5 * time.Second / walkScale
	t.Cleanup(func() { greenRecheck = old })
	ctx, stop := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	defer wg.Wait()
	defer stop()
	wg.Go(func() { e.srv.Run(ctx) })

	l := &walkLog{start: time.Now()}
	item := e.newIdea("Make it faster", "The service is slow.")
	wg.Go(func() { l.observe(ctx, e, item.ID) })
	l.mark("created")

	// The runner: one long poll after the other, every session finishes at once.
	wg.Go(func() {
		for ctx.Err() == nil {
			var resp api.PollResponse
			if status := e.runner(d, "/runner/v1/poll", longPoll, &resp); status != 200 {
				if ctx.Err() == nil {
					t.Errorf("poll = %d", status)
				}
				return
			}
			j := resp.Job
			if j == nil {
				continue
			}
			l.mark("job %s handed out", j.Step)
			switch core.StepType(j.Step) {
			case core.StepPlan:
				e.planned(d, *j, testPlan(testSlice("a")))
			case core.StepImplement:
				e.implemented(d, *j, sha3)
				e.gh.setCI(sha3, github.CIResult{State: github.CIGreen})
			case core.StepReview:
				e.finish(d, *j, api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: sha3,
					Result: api.RunResult{Summary: "fine", Verdict: "approve"}})
			default:
				t.Errorf("unexpected step %q", j.Step)
				return
			}
			l.mark("job %s finished", j.Step)
		}
	})

	// The owner approves the plan once the gate is there and the runner waits on the server.
	deadline := time.Now().Add(60 * time.Second)
	for {
		got := e.detail(item.ID)
		if got.Phase == "waiting_owner" && got.NextStep == "plan" && e.waiting() == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the work item did not reach the plan gate")
		}
		time.Sleep(2 * time.Millisecond)
	}
	if status := e.approve(item.ID, api.PlanApproval{Round: 1}); status != 200 {
		t.Fatalf("approve = %d", status)
	}
	l.mark("owner approved the plan")
	for e.detail(item.ID).Phase != "done" {
		if time.Now().After(deadline) {
			t.Fatal("the work item did not finish")
		}
		time.Sleep(5 * time.Millisecond)
	}
	l.mark("done")
	l.assertOrder(t)

	l.mu.Lock()
	var approved time.Duration
	var gap time.Duration = -1
	for _, m := range l.marks {
		switch {
		case m.what == "owner approved the plan":
			approved = m.at
		case strings.HasPrefix(m.what, "job implement handed out") && approved != 0:
			gap = m.at - approved
		}
	}
	l.mu.Unlock()
	t.Logf("gap from the plan approval to the hand-out of the implement job: %s", gap.Round(time.Millisecond))
	// The bound of a long poll is 25 seconds, so a wake that fails shows as a gap near it.
	if gap < 0 || gap > 5*time.Second {
		t.Fatalf("gap = %s, want a few milliseconds", gap)
	}
}
