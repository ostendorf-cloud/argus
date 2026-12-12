//go:build unix

package e2e

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
)

// TestRefusals speaks the runner protocol as a device and checks what the server turns down.
func TestRefusals(t *testing.T) {
	s := newStack(t)
	a, b := s.enrol("alpha"), s.enrol("beta")
	keyPath, pub := s.throwawayKey("owner-key")
	s.gh.registerKey(pub)

	// A runner with an older protocol is refused with 426 and told what to update. It gets no job.
	var refusal api.ProtocolRefusal
	for _, old := range []int{0, api.MinRunnerProtocol - 1} {
		s.polls++
		status := s.signed(a, "/runner/v1/poll", api.PollRequest{Inventory: api.Inventory{Protocol: old, CPUCores: s.polls}}, nil)
		if status != http.StatusUpgradeRequired {
			t.Fatalf("poll with protocol %d = %d, want 426", old, status)
		}
		if err := json.Unmarshal(s.lastBody, &refusal); err != nil || refusal.Reason != api.ProtocolRunnerTooOld || refusal.ServerProtocol != api.ProtocolVersion ||
			refusal.MinRunnerProtocol != api.MinRunnerProtocol || refusal.RunnerProtocol != old {
			t.Fatalf("refusal = %+v, %v", refusal, err)
		}
	}

	repo := s.repo()
	item := s.newSlice(repo.ID, "Name the sum")
	// The two devices tie, and the server gives the job to the one with the lower id.
	worker, job := s.pollJob(a, b)
	other := a
	if worker.id == a.id {
		other = b
	}
	if job.Step != "implement" || !job.CreateBranch || job.Branch == "" {
		t.Fatalf("job = %+v", job)
	}

	// The result of a run that runs on another device is refused: the run belongs to the caller
	// that got the job. The run is still running afterwards.
	for name, path := range map[string]string{"finish": "/finish", "heartbeat": "/heartbeat", "token": "/token"} {
		if status := s.signed(other, "/runner/v1/runs/"+job.RunID+path, api.FinishRequest{Outcome: api.OutcomeFailed, Error: "not mine"}, nil); status != http.StatusConflict {
			t.Errorf("%s of a run of another device = %d, want 409", name, status)
		}
	}
	if d := s.detail(item.ID); d.Phase != "running" || d.NextStep != "implement" {
		t.Fatalf("item = %s/%s, a foreign finish must not end the run", d.Phase, d.NextStep)
	}

	// The commits of the branch are signed with a key the account lists.
	head := s.pushCommits(job.Branch, keyPath)
	if status := s.finish(worker, job, api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: head, BranchCreated: true, SessionID: "s1",
		Result: api.RunResult{Summary: "done"}}); status != http.StatusNoContent {
		t.Fatalf("finish = %d: %s", status, s.lastBody)
	}
	// A run that ended takes no second result.
	if status := s.finish(worker, job, api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: head}); status != http.StatusConflict {
		t.Fatalf("second finish = %d, want 409", status)
	}

	// The review of a commit that is not the head of the branch is not taken. The server answers
	// 204, the step counts as failed, and nothing is approved or merged.
	s.awaitState(item.ID, "ready", "review")
	reviewer, review := s.pollJob(a, b)
	if review.Step != "review" || review.HeadSHA != head {
		t.Fatalf("review job = %+v, want head %s", review, head)
	}
	notOnBranch, err := s.gh.head("main")
	if err != nil {
		t.Fatal(err)
	}
	if status := s.finish(reviewer, review, api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: notOnBranch,
		Result: api.RunResult{Summary: "fine", Verdict: "approve"}}); status != http.StatusNoContent {
		t.Fatalf("review of a foreign head = %d: %s", status, s.lastBody)
	}
	d := s.detail(item.ID)
	if merges := s.gh.mergedList(); d.Phase == "done" || len(merges) != 0 {
		t.Fatalf("item = %s/%s, merges %+v", d.Phase, d.NextStep, merges)
	}
	// The item stays at the review, and its timeline says why the verdict did not count.
	if d.Phase != "ready" || d.NextStep != "review" || audited(d, "step_failed", "is for commit") != 1 {
		t.Fatalf("item = %s/%s, audit %+v", d.Phase, d.NextStep, d.Audit)
	}

	// The review of the real head goes through.
	reviewer, again := s.pollJob(a, b)
	if again.Step != "review" || again.HeadSHA != head {
		t.Fatalf("second review job = %+v", again)
	}
	if status := s.finish(reviewer, again, api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: head,
		Result: api.RunResult{Summary: "fine", Verdict: "approve"}}); status != http.StatusNoContent {
		t.Fatalf("review = %d: %s", status, s.lastBody)
	}
	s.awaitDone(item.ID)
	if merges := s.gh.mergedList(); len(merges) != 1 || merges[0].SHA != head {
		t.Fatalf("merges = %+v, want one of %s", merges, head)
	}
}
