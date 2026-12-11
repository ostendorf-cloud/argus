//go:build unix

package e2e

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const refinementPipeline = `version: 1
name: refinement
description: Plans an idea and notes what the slices touch.
kind: refinement
steps:
  - id: plan
    kind: plan
  - id: notes
    kind: session
    brief: ` + taskNotes + `
    access: read
    result: notes
`

const codePipeline = `version: 1
name: code
description: Use for code changes.
kind: development
steps:
  - id: implement
    kind: implement
  - id: checks
    kind: precheck
  - id: review
    kind: review
  - id: merge
    kind: merge
`

const docsPipeline = `version: 1
name: docs
description: Use for slices that come with notes.
kind: development
steps:
  - id: write
    kind: implement
  - id: notes-file
    kind: session
    brief: ` + taskWrite + `
    access: write
    result: notes
  - id: checks
    kind: precheck
  - id: review
    kind: review
  - id: blocker
    kind: session
    brief: ` + taskBlocker + `
    access: read
    result: blocking
  - id: merge
    kind: merge
`

// TestPipelineFromTheConfigurationRepository runs an idea by the pipelines of the configuration
// repository: an own step before the plan gate, a writing own step before the pre-checks and a
// blocking own step after the review that asks for one rework round.
func TestPipelineFromTheConfigurationRepository(t *testing.T) {
	s := newStack(t)
	dev := s.enrol("laptop")
	pub, err := signingKeyOf(dev)
	if err != nil {
		t.Fatal(err)
	}
	s.gh.registerKey(pub)
	repo := s.repo()
	s.activateConfig(fakeSHA(2), configFiles(map[string]string{
		"pipeline/refinement.yaml": refinementPipeline,
		"pipeline/code.yaml":       codePipeline,
		"pipeline/docs.yaml":       docsPipeline,
	}))
	// The plan names the pipeline of its slice.
	if err := os.WriteFile(filepath.Join(s.fakeDir, "plan-pipeline"), []byte("docs"), 0o644); err != nil {
		t.Fatal(err)
	}

	item := s.newIdea(repo.ID, "Name the sum", "Add a function that sums two numbers")
	s.start(dev)

	// The own step of the refinement pipeline runs before the gate, and its notes show above the plan.
	gate := s.awaitState(item.ID, "waiting_owner", "plan")
	if gate.Plan == nil || len(gate.Plan.Checks) != 1 || gate.Plan.Checks[0].StepID != "notes" || gate.Plan.Checks[0].Summary != "The slice is small." ||
		gate.Plan.Checks[0].Blocking {
		t.Fatalf("plan = %+v", gate.Plan)
	}
	if got := gate.Plan.Slices[0].Pipeline; got != "docs" {
		t.Fatalf("slice pipeline = %q", got)
	}
	s.approvePlan(item.ID, gate.Plan.Round)

	done := s.awaitDone(item.ID)
	if done.Pipeline != "docs" || done.ReworkRounds != 1 {
		t.Fatalf("pipeline = %q, rework rounds = %d", done.Pipeline, done.ReworkRounds)
	}

	// The sessions in the order the runner got the jobs, and the step ids the server put on the runs.
	ids := stepIDs(done)
	type played struct{ kind, step string }
	var got []played
	for _, ses := range s.sessions() {
		got = append(got, played{ses.Kind, ids[ses.Run]})
	}
	want := []played{
		{kindPlan, "plan"}, {kindPlanCheck, "refine:notes"},
		{kindImplement, "write"}, {kindOwnWrite, "notes-file"}, {kindReview, "review"}, {kindOwnRead, "blocker"},
		{kindImplement, "write"}, {kindOwnWrite, "notes-file"}, {kindReview, "review"}, {kindOwnRead, "blocker"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("sessions = %v\nwant       %v", got, want)
	}
	tasks := []string{}
	for _, ses := range s.sessions() {
		if ses.Task != "" {
			tasks = append(tasks, ses.Task)
		}
	}
	if strings.Join(tasks, "|") != strings.Join([]string{taskNotes, taskWrite, taskBlocker, taskWrite, taskBlocker}, "|") {
		t.Fatalf("tasks = %q", tasks)
	}

	// The first blocking round sent the change back with its finding, and the rework brief carried it.
	rework := false
	for _, a := range done.Audit {
		if strings.Contains(a.Reason, "Name the tests of Sum in the notes.") {
			rework = true
		}
	}
	if !rework {
		t.Fatalf("no audit entry holds the finding of the blocking step: %+v", done.Audit)
	}
	// The own writing step committed to the branch, and the commit is the owner's and signed.
	commits, err := s.gh.commits("main", done.Branch)
	if err != nil || len(commits) < 3 {
		t.Fatalf("commits of %s = %+v, %v", done.Branch, commits, err)
	}
	foundNotes := false
	for _, c := range commits {
		if !c.Verified || !signedOff(c.Message) || c.AuthorEmail != identity.Email {
			t.Errorf("commit %s: %+v", c.SHA, c)
		}
		foundNotes = foundNotes || strings.HasPrefix(c.Message, "docs: add notes")
	}
	if !foundNotes {
		t.Fatalf("no commit of the writing own step: %+v", commits)
	}
	s.noAgentErrors()
}
