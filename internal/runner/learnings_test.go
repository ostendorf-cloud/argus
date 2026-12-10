package runner

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
)

func TestLearningsReportProposalsAndTouchNothing(t *testing.T) {
	e := newEnv(t, "learnings")
	// Like a plan, the step signs and pushes nothing, so a device without a key may run it.
	if err := os.Remove(filepath.Join(e.state, signingKeyFile)); err != nil {
		t.Fatal(err)
	}
	before := e.remoteHead("main")
	fin := e.runJob(e.job(stepLearnings))
	l := fin.Result.Learnings
	if fin.Outcome != api.OutcomeSucceeded || fin.HeadSHA != before || fin.Result.Summary != "one how-to" || l == nil ||
		len(l.GlobalSkills) != 1 || l.GlobalSkills[0].Name != "passkey-login" || len(l.ADRs) != 1 || l.ADRs[0].Title != "Passkeys come first" {
		t.Fatalf("finish = %+v", fin)
	}
	if e.server.snapshot().tokenRequests != 0 {
		t.Fatal("a learnings step requested a push token")
	}
	if e.remoteHead("main") != before || e.remoteHas("argus/wi-1") {
		t.Fatal("a learnings step changed the remote")
	}
	if log := e.read(e.gitLog); strings.Contains(log, "argus/wi-1") || strings.Contains(log, "push") {
		t.Fatalf("git log of a learnings step:\n%s", log)
	}
	e.checkClean()
}

func TestLearningsMayFindNothing(t *testing.T) {
	e := newEnv(t, "learnings-none")
	fin := e.runJob(e.job(stepLearnings))
	if fin.Outcome != api.OutcomeSucceeded || fin.Result.Summary != "nothing reusable" || fin.Result.Learnings != nil {
		t.Fatalf("finish = %+v", fin)
	}
	e.checkClean()
}

func TestLearningsFailures(t *testing.T) {
	tests := []struct {
		mode      string
		wantError string
	}{
		{"learnings-commit", "learnings made a commit"},
		{"learnings-no-report", "learnings gave no report"},
		{"learnings-rejected-by-cli", "learnings gave no report"},
		{"learnings-bypass", "learnings report is invalid"},
	}
	for _, tt := range tests {
		t.Run(tt.mode, func(t *testing.T) {
			e := newEnv(t, tt.mode)
			before := e.remoteHead("main")
			fin := e.runJob(e.job(stepLearnings))
			if fin.Outcome != api.OutcomeFailed || !strings.HasPrefix(fin.Error, tt.wantError) {
				t.Fatalf("finish = %+v", fin)
			}
			if e.remoteHead("main") != before {
				t.Fatal("the learnings step moved the remote")
			}
			e.checkClean()
		})
	}
}

func TestLearningsCLIRefusesAnInvalidRecordAndSaysWhy(t *testing.T) {
	e := newEnv(t, "learnings-rejected-by-cli")
	e.runJob(e.job(stepLearnings))
	if msg := e.read(filepath.Join(e.fakeDir, "cli-error")); !strings.Contains(msg, "record proposal 1") {
		t.Fatalf("the session got no reason: %q", msg)
	}
}

func TestLearningsJobNeedsNoBranchAndNoFork(t *testing.T) {
	e := newEnv(t, "learnings")
	job := e.job(stepLearnings)
	job.Branch, job.HeadSHA = "", ""
	if err := validateJob(job); err != nil {
		t.Fatalf("a learnings job has no branch and no commit: %v", err)
	}
	job.PushRepository = "me/widget"
	if err := validateJob(job); err == nil {
		t.Fatal("a learnings job takes no push repository")
	}
}

func TestAgentCLIReportsLearnings(t *testing.T) {
	out := t.TempDir()
	t.Setenv("ARGUS_OUT", out)
	run := func(args ...string) (int, string) {
		var stdout, stderr bytes.Buffer
		return AgentCLI(args, &stdout, &stderr), stderr.String()
	}
	write := func(name, content string) string {
		path := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	good := `{"adrs":[{"title":"Passkeys come first","context":"c","decision":"d","consequences":"q"}]}`
	if code, stderr := run("report", "--summary", "found one", "--learnings", write("l.json", good)); code != 0 {
		t.Fatalf("good learnings: code %d, stderr %q", code, stderr)
	}
	res, ok := readReport(out)
	if !ok || res.Learnings == nil || len(res.Learnings.ADRs) != 1 || res.Summary != "found one" {
		t.Fatalf("report = %+v", res)
	}
	for name, args := range map[string][]string{
		"missing file":  {"report", "--summary", "s", "--learnings", filepath.Join(out, "nope.json")},
		"not JSON":      {"report", "--summary", "s", "--learnings", write("a.json", "not json")},
		"unknown field": {"report", "--summary", "s", "--learnings", write("b.json", `{"extra":1}`)},
		"two values":    {"report", "--summary", "s", "--learnings", write("c.json", good+good)},
		"with a slice":  {"report", "--summary", "s", "--learnings", write("d.json", `{"adrs":[{"title":"T","context":"c","decision":"d","consequences":"q","slice":"a"}]}`)},
		"reserved name": {"report", "--summary", "s", "--learnings", write("e.json", `{"global_skills":[{"name":"argus-decisions","description":"x","text":"y"}]}`)},
		"huge file":     {"report", "--summary", "s", "--learnings", write("f.json", strings.Repeat(" ", api.MaxPlanBytes+1))},
	} {
		if code, stderr := run(args...); code != 1 || stderr == "" {
			t.Fatalf("%s: code %d, stderr %q", name, code, stderr)
		}
	}
	// A rejected file does not replace the stored report.
	if res, _ := readReport(out); res.Summary != "found one" || res.Learnings == nil {
		t.Fatalf("report = %+v", res)
	}
}
