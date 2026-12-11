package server

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/scheduler"
	"github.com/ostendorf-cloud/argus/internal/store"
)

// FuzzOutcome reads the answer a session reports at the end of a run. The answer decides the
// next step of a work item, so a malformed one must end as a failed step and never as an
// approval, a plan or a question.
func FuzzOutcome(f *testing.F) {
	seed := func(step core.StepType, req api.FinishRequest) {
		b, _ := json.Marshal(req)
		f.Add(string(step), b, 5000)
	}
	seed(core.StepReview, api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: "abc", Result: api.RunResult{Verdict: "approve", Summary: "ok"}})
	seed(core.StepReview, api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: "abc", Result: api.RunResult{Verdict: "Approve"}})
	seed(core.StepReview, api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: "abc", Result: api.RunResult{Verdict: "rework", Findings: []string{"x"}}})
	seed(core.StepReview, api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: "abc"})
	seed(core.StepPlan, api.FinishRequest{Outcome: api.OutcomeSucceeded})
	seed(core.StepImplement, api.FinishRequest{Outcome: api.OutcomeSucceeded})
	seed(core.StepImplement, api.FinishRequest{Outcome: api.OutcomeAsked, Result: api.RunResult{Question: "q", Options: []string{"a", "A"}}})
	seed(core.StepImplement, api.FinishRequest{Outcome: api.OutcomeAsked, Result: api.RunResult{Question: "q", Options: []string{"a", "b"}, Recommend: 3}})
	seed(core.StepResign, api.FinishRequest{Outcome: api.OutcomeSucceeded})
	seed(core.StepLearnings, api.FinishRequest{Outcome: "bogus"})
	f.Add("refine-check", []byte(`{"outcome":"succeeded","head_sha":"abc","result":{"verdict":"APPROVE"}}`), 1)
	f.Add("review", []byte(`{"outcome":"succeeded","result":{"verdict":"approve\u0000"}}`), 0)
	f.Fuzz(func(t *testing.T, step string, raw []byte, maxLines int) {
		var req api.FinishRequest
		if json.Unmarshal(raw, &req) != nil {
			return
		}
		st := core.StepType(step)
		status, e, _, ok := outcome(st, req, maxLines)
		if st == core.StepResign {
			return
		}
		known := map[string]bool{api.OutcomeSucceeded: true, api.OutcomeAsked: true, api.OutcomeOverBudget: true,
			api.OutcomeFailed: true, api.OutcomeCancelled: true}
		if ok != known[req.Outcome] {
			t.Fatalf("outcome %q: ok=%v", req.Outcome, ok)
		}
		if !ok {
			return
		}
		if e.Verdict == scheduler.VerdictApprove && req.Result.Verdict != "approve" {
			t.Fatalf("approval from the verdict %q", req.Result.Verdict)
		}
		if e.Verdict != "" && string(e.Verdict) != req.Result.Verdict {
			t.Fatalf("verdict %q became %q", req.Result.Verdict, e.Verdict)
		}
		if status == store.RunSucceeded && req.Outcome != api.OutcomeSucceeded && req.Outcome != api.OutcomeAsked {
			t.Fatalf("run succeeded for the outcome %q", req.Outcome)
		}
		switch e.Kind {
		case scheduler.EventReview:
			if st != core.StepReview || req.Outcome != api.OutcomeSucceeded ||
				(req.Result.Verdict != "approve" && req.Result.Verdict != "rework") {
				t.Fatalf("review event for step %q verdict %q", st, req.Result.Verdict)
			}
		case scheduler.EventPlanned:
			if st != core.StepPlan || req.Result.Plan == nil || req.Result.Plan.Validate(maxLines) != nil {
				t.Fatal("planned event without a valid plan")
			}
		case scheduler.EventAsked:
			if req.Outcome != api.OutcomeAsked || strings.TrimSpace(req.Result.Question) == "" {
				t.Fatal("asked event without a question")
			}
			seen := map[string]bool{}
			for _, o := range e.Options {
				if o == "" || seen[strings.ToLower(o)] {
					t.Fatalf("options %q", e.Options)
				}
				seen[strings.ToLower(o)] = true
			}
			if len(e.Options) == 0 && e.Recommend != 0 || e.Recommend < 0 || e.Recommend > len(e.Options) {
				t.Fatalf("recommend %d of %d options", e.Recommend, len(e.Options))
			}
		case scheduler.EventStageDone, scheduler.EventStepSucceeded:
			if req.Outcome != api.OutcomeSucceeded || req.HeadSHA == "" {
				t.Fatalf("step done without a head: outcome %q head %q", req.Outcome, req.HeadSHA)
			}
		}
		if req.Outcome == api.OutcomeSucceeded && st == core.StepPlan && e.Kind != scheduler.EventPlanned && e.Kind != scheduler.EventStepFailed {
			t.Fatalf("plan step gave %s", e.Kind)
		}
		if req.Outcome == api.OutcomeSucceeded && st == core.StepReview && e.Kind != scheduler.EventReview && e.Kind != scheduler.EventStepFailed {
			t.Fatalf("review step gave %s", e.Kind)
		}
	})
}
