package server

import (
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/github"
)

// A work item with own steps reaches done and queues its learnings step once. The learnings job
// comes only when no step of a work item is due, and its run belongs to no pipeline step.
func TestAWorkItemWithOwnStepsQueuesOneLearningAfterTheLastStep(t *testing.T) {
	e := newEnv(t)
	e.agentRepo(agentFiles())
	e.configRepo(1, nil, map[int]map[string]string{1: validConfigFiles(map[string]string{"pipeline/docs.yaml": docsOwnPipelineFile})})
	e.nameConfigRepo()
	e.activateState(1)
	d := e.enrol("laptop")
	item := e.newItem("Docs")
	e.implemented(d, e.job(d), sha3)

	// The own step is a normal job and comes before any learnings job.
	style := e.job(d)
	if style.Step != "rework" || !style.AllowNoChange {
		t.Fatalf("job = %+v", style)
	}
	e.finish(d, style, api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: sha3, Result: api.RunResult{Summary: "ok", Verdict: "approve"}})
	e.gh.setCI(sha3, github.CIResult{State: github.CIGreen})
	e.ticks(2)
	e.finish(d, e.job(d), api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: sha3, Result: api.RunResult{Summary: "fine", Verdict: "approve"}})
	secrets := e.job(d)
	if secrets.Step != "review" || !strings.Contains(secrets.Prompt, "Look for secrets.") {
		t.Fatalf("job = %+v", secrets)
	}
	e.finish(d, secrets, api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: sha3, Result: api.RunResult{Summary: "clean", Verdict: "approve"}})
	e.ticks(5)
	done := e.state(item.ID, "done", "merge")
	for _, s := range done.PipelineSteps {
		if s.Kind == "learnings" || s.ID == "learnings" {
			t.Fatalf("the learnings step is in the pipeline: %+v", s)
		}
	}

	job := e.learningsJob(d)
	e.learned(d, job, "Nothing.", nil)
	e.ticks(3)
	e.noJob(d)
	queued := 0
	for _, a := range e.detail(item.ID).Audit {
		if a.Event == "learnings_queued" {
			queued++
		}
	}
	if queued != 1 {
		t.Fatalf("learnings queued %d times", queued)
	}
	for _, r := range e.detail(item.ID).Runs {
		if r.Step == "learnings" && r.StepID != "" {
			t.Fatalf("a learnings run has the step id %q", r.StepID)
		}
	}
}
