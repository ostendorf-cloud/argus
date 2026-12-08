package runner

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
)

func TestPlanReportsSlices(t *testing.T) {
	e := newEnv(t, "plan")
	// A device without a signing key can still plan: nothing is signed or pushed.
	if err := os.Remove(filepath.Join(e.state, signingKeyFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := SigningKey(e.state); err == nil {
		t.Fatal("the test device still has a signing key")
	}
	before := e.remoteHead("main")
	job := e.job(stepPlan)
	fin := e.runJob(job)
	if fin.Outcome != api.OutcomeSucceeded || fin.HeadSHA != before {
		t.Fatalf("finish = %+v", fin)
	}
	p := fin.Result.Plan
	if fin.Result.Summary != "two slices" || p == nil || p.Text != "Plan text." || len(p.Slices) != 2 ||
		p.Slices[1].Key != "b" || len(p.Slices[1].DependsOn) != 1 || p.Slices[1].DependsOn[0] != "a" || p.ConceptChange != nil {
		t.Fatalf("result = %+v", fin.Result)
	}
	if s := e.server.snapshot(); s.tokenRequests != 0 {
		t.Fatal("a plan step requested a push token")
	}
	if e.remoteHead("main") != before || e.remoteHas("argus/wi-1") {
		t.Fatal("a plan step changed the remote")
	}
	if env := e.read(filepath.Join(e.fakeDir, "env")); !strings.Contains(env, "ARGUS_MAX_CHANGED_LINES=5000") {
		t.Fatalf("the session does not know the size limit:\n%s", env)
	}
	// The session starts detached on the default branch.
	if log := e.read(e.gitLog); strings.Contains(log, "argus/wi-1") || strings.Contains(log, "push") {
		t.Fatalf("git log of a plan step:\n%s", log)
	}
	e.checkClean()
}

func TestPlanCarriesAConceptChange(t *testing.T) {
	e := newEnv(t, "plan-concept")
	fin := e.runJob(e.job(stepPlan))
	c := fin.Result.Plan.ConceptChange
	if fin.Outcome != api.OutcomeSucceeded || c == nil || c.Reason != "New part." || c.Text != "# Concept\n\nNew part.\n" {
		t.Fatalf("finish = %+v", fin)
	}
	e.checkClean()
}

func TestPlanFailures(t *testing.T) {
	tests := []struct {
		mode      string
		wantError string
	}{
		{"plan-commit", "plan made a commit"},
		{"plan-edit", "plan changed tracked files"},
		{"plan-none", "plan gave no plan"},
		{"none", "plan gave no plan"},
		{"plan-rejected-by-cli", "plan gave no plan"},
		{"plan-bypass", "plan report is invalid: slice \"a\" estimates 900000 changed lines"},
	}
	for _, tt := range tests {
		t.Run(tt.mode, func(t *testing.T) {
			e := newEnv(t, tt.mode)
			before := e.remoteHead("main")
			fin := e.runJob(e.job(stepPlan))
			if fin.Outcome != api.OutcomeFailed || !strings.HasPrefix(fin.Error, tt.wantError) {
				t.Fatalf("finish = %+v", fin)
			}
			if e.remoteHead("main") != before {
				t.Fatal("the plan step moved the remote")
			}
			e.checkClean()
		})
	}
}

func TestPlanCLIRefusesACycleAndSaysWhy(t *testing.T) {
	e := newEnv(t, "plan-rejected-by-cli")
	e.runJob(e.job(stepPlan))
	if msg := e.read(filepath.Join(e.fakeDir, "cli-error")); !strings.Contains(msg, "depends on itself") {
		t.Fatalf("the session got no reason: %q", msg)
	}
}

func TestPlanJobNeedsNoBranch(t *testing.T) {
	e := newEnv(t, "plan")
	job := e.job(stepPlan)
	if err := validateJob(job); err != nil {
		t.Fatal(err)
	}
	job.Branch = ""
	job.HeadSHA = ""
	if err := validateJob(job); err != nil {
		t.Fatalf("a plan job has no branch and no commit: %v", err)
	}
	job.Prompt = ""
	if err := validateJob(job); err == nil {
		t.Fatal("a plan job needs a prompt")
	}
}

func TestAgentCLIReportsAPlan(t *testing.T) {
	out := t.TempDir()
	t.Setenv("ARGUS_OUT", out)
	t.Setenv("ARGUS_MAX_CHANGED_LINES", "200")
	run := func(args ...string) (int, string) {
		var stdout, stderr bytes.Buffer
		return AgentCLI(args, &stdout, &stderr), stderr.String()
	}
	good := `{"plan":"Text.","slices":[{"key":"a","type":"feat","branch":"slice-a","title":"A","description":"Do.","acceptance":["ok"],"depends_on":[],"estimated_lines":100,"planned_paths":["src"],"generated_paths":[]}]}`
	write := func(name, content string) string {
		path := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}

	if code, stderr := run("report", "--summary", "planned", "--plan", write("plan.json", good)); code != 0 {
		t.Fatalf("good plan: code %d, stderr %q", code, stderr)
	}
	res, ok := readReport(out)
	if !ok || res.Plan == nil || len(res.Plan.Slices) != 1 || res.Summary != "planned" {
		t.Fatalf("report = %+v", res)
	}

	tooBig := strings.Replace(good, `"estimated_lines":100`, `"estimated_lines":201`, 1)
	for name, args := range map[string][]string{
		"missing file":  {"report", "--summary", "s", "--plan", filepath.Join(out, "nope.json")},
		"not JSON":      {"report", "--summary", "s", "--plan", write("a.json", "not json")},
		"unknown field": {"report", "--summary", "s", "--plan", write("b.json", `{"plan":"x","slices":[],"extra":1}`)},
		"two values":    {"report", "--summary", "s", "--plan", write("c.json", good+good)},
		"no slices":     {"report", "--summary", "s", "--plan", write("d.json", `{"plan":"x","slices":[]}`)},
		"over the size": {"report", "--summary", "s", "--plan", write("e.json", tooBig)},
		"huge file":     {"report", "--summary", "s", "--plan", write("f.json", strings.Repeat(" ", api.MaxPlanBytes+1))},
	} {
		if code, stderr := run(args...); code != 1 || stderr == "" {
			t.Fatalf("%s: code %d, stderr %q", name, code, stderr)
		}
	}
	// A rejected plan does not replace the stored report.
	if res, _ := readReport(out); res.Summary != "planned" || res.Plan == nil {
		t.Fatalf("report = %+v", res)
	}
}
