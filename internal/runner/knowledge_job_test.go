//go:build unix

package runner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
)

var hookFiles = map[string]string{
	"AGENTS.md":                   "# Owner rules\n",
	"skills/alpha/SKILL.md":       skillText("alpha"),
	"tools/claude/hooks/guard.sh": "#!/bin/sh\nexit 0\n",
	"tools/claude/settings.json":  `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"${ARGUS_HOOKS}/guard.sh now"}]}]}}`,
}

// knowledgeJob is a review job that names a bundle the fake server serves.
func (e *env) knowledgeJob(files map[string]string, n int) api.Job {
	e.t.Helper()
	raw, ref := buildKnowledge(e.t, commitN(n), files)
	e.serve(ref.Hash, raw)
	job := e.job(stepReview)
	job.Knowledge = &ref
	return job
}

func (e *env) installedByTheSession() []string {
	e.t.Helper()
	return strings.Fields(e.read(filepath.Join(e.fakeDir, "installed")))
}

func TestAJobRunsWithTheKnowledgeItNamesAndTheHooksFromTheCache(t *testing.T) {
	e := newEnv(t, "approve")
	job := e.knowledgeJob(hookFiles, 1)
	fin := e.runJob(job)
	if fin.Outcome != api.OutcomeSucceeded {
		t.Fatalf("outcome = %s: %s", fin.Outcome, fin.Error)
	}
	got := strings.Join(e.installedByTheSession(), " ")
	// The skills are not in the shared configuration directory. They lie in the directory of the run.
	if got != ".argus-knowledge.json CLAUDE.md" {
		t.Fatalf("the session found %q in its configuration directory", got)
	}
	if got := e.read(filepath.Join(e.fakeDir, "pluginfiles")); !strings.Contains(got, "./skills/alpha/SKILL.md\n") {
		t.Fatalf("the session found %q in its skills directory", got)
	}
	md := e.read(filepath.Join(e.fakeDir, "claude_md"))
	if !strings.HasPrefix(md, "These are the global instructions of the owner, from the configuration repository at `"+commitN(1)[:12]+"`.\n\n# Owner rules") {
		t.Fatalf("CLAUDE.md = %q", md)
	}
	// The hook command runs the file of the cache, by its absolute path.
	args := e.read(filepath.Join(e.fakeDir, "args"))
	_, after, _ := strings.Cut(args, "--settings\n")
	line, _, _ := strings.Cut(after, "\n")
	var settings settingsOut
	if err := json.Unmarshal([]byte(line), &settings); err != nil {
		t.Fatal(err)
	}
	hook := settings.Hooks["PreToolUse"][0].Hooks[0].Command
	wantHook := "'" + filepath.Join(e.state, "knowledge", job.Knowledge.Hash, "hooks", "guard.sh") + "' now"
	if hook != wantHook {
		t.Fatalf("hook command = %q, want %q", hook, wantHook)
	}
	if fi, err := os.Stat(filepath.Join(e.state, "knowledge", job.Knowledge.Hash, "hooks", "guard.sh")); err != nil || fi.Mode().Perm() != 0o755 {
		t.Fatalf("hook file: %v, %v", fi, err)
	}
	// The same bundle again: no download, and the installed set stays.
	if fin := e.runJob(e.job(stepReview)); fin.Outcome != api.OutcomeSucceeded {
		t.Fatalf("job without knowledge: %s %s", fin.Outcome, fin.Error)
	}
	if e.bundleCalls() != 1 {
		t.Fatalf("%d downloads, want 1", e.bundleCalls())
	}
	e.checkClean()
}

func TestAJobWithoutKnowledgeInstallsTheEmptySet(t *testing.T) {
	e := newEnv(t, "approve")
	cfg := e.runner.configDir
	if fin := e.runJob(e.knowledgeJob(hookFiles, 1)); fin.Outcome != api.OutcomeSucceeded {
		t.Fatalf("%s: %s", fin.Outcome, fin.Error)
	}
	if _, err := os.Stat(filepath.Join(cfg, "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}
	if fin := e.runJob(e.job(stepReview)); fin.Outcome != api.OutcomeSucceeded {
		t.Fatalf("%s: %s", fin.Outcome, fin.Error)
	}
	if got := e.installedByTheSession(); len(got) != 0 {
		t.Fatalf("the session found %v after the empty set", got)
	}
	for _, gone := range []string{"CLAUDE.md", markerFile, "skills"} {
		if _, err := os.Lstat(filepath.Join(cfg, gone)); err == nil {
			t.Fatalf("%s is still there", gone)
		}
	}
	args := e.read(filepath.Join(e.fakeDir, "args"))
	if strings.Contains(args, "hooks") {
		t.Fatalf("the settings of a job without knowledge name hooks:\n%s", args)
	}
}

func TestAForeignSkillFailsTheRunBeforeTheSessionAndDeletesNothing(t *testing.T) {
	for name, withKnowledge := range map[string]bool{"with knowledge": true, "without": false} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, "approve")
			cfg := e.runner.configDir
			writeFile(t, filepath.Join(cfg, "skills", "synced", "SKILL.md"), "foreign")
			job := e.job(stepReview)
			if withKnowledge {
				job = e.knowledgeJob(hookFiles, 1)
			}
			fin := e.runJob(job)
			if fin.Outcome != api.OutcomeFailed {
				t.Fatalf("outcome = %s", fin.Outcome)
			}
			for _, want := range []string{"skills/synced", "did not write", "Move them out of that directory", "Argus deleted nothing"} {
				if !strings.Contains(fin.Error, want) {
					t.Fatalf("error lacks %q: %s", want, fin.Error)
				}
			}
			if _, err := os.Stat(filepath.Join(e.fakeDir, "prompt")); err == nil {
				t.Fatal("a session started beside a foreign skill")
			}
			if b, _ := os.ReadFile(filepath.Join(cfg, "skills", "synced", "SKILL.md")); string(b) != "foreign" {
				t.Fatal("the foreign skill changed")
			}
			if _, err := os.Stat(filepath.Join(cfg, markerFile)); err == nil {
				t.Fatal("a marker was written")
			}
			// The failed run left the gate usable.
			if e.runner.gate.users != 0 {
				t.Fatalf("the gate counts %d users", e.runner.gate.users)
			}
			e.checkClean()
		})
	}
}

func TestAConfigurationThatViolatesTheFloorFailsTheRunBeforeTheSession(t *testing.T) {
	e := newEnv(t, "approve")
	files := map[string]string{
		"skills/alpha/SKILL.md":      skillText("alpha"),
		"tools/claude/settings.json": `{"sandbox":{"filesystem":{"allowWrite":["~/.ssh"]}}}`,
	}
	fin := e.runJob(e.knowledgeJob(files, 1))
	if fin.Outcome != api.OutcomeFailed || !strings.HasPrefix(fin.Error, "configuration violates the floor: ") || !strings.Contains(fin.Error, "~/.ssh") {
		t.Fatalf("outcome = %s, error = %q", fin.Outcome, fin.Error)
	}
	if _, err := os.Stat(filepath.Join(e.fakeDir, "prompt")); err == nil {
		t.Fatal("a session started")
	}
	// Nothing was installed either: the floor check comes before the gate.
	if _, err := os.Stat(filepath.Join(e.runner.configDir, "skills")); err == nil {
		t.Fatal("skills were installed for a configuration that violates the floor")
	}
	e.checkClean()
}

func TestAJobFailsWhenTheServerDoesNotKnowTheBundle(t *testing.T) {
	e := newEnv(t, "approve")
	_, ref := buildKnowledge(t, commitN(1), hookFiles)
	job := e.job(stepReview)
	job.Knowledge = &ref
	fin := e.runJob(job)
	if fin.Outcome != api.OutcomeFailed || !strings.Contains(fin.Error, "fetch the configuration") || !strings.Contains(fin.Error, "404") {
		t.Fatalf("outcome = %s, error = %q", fin.Outcome, fin.Error)
	}
	if _, err := os.Stat(filepath.Join(e.fakeDir, "prompt")); err == nil {
		t.Fatal("a session started")
	}
	e.checkClean()
}

func TestAJobWithAnOversizedReferenceFailsWithoutARequest(t *testing.T) {
	e := newEnv(t, "approve")
	job := e.job(stepReview)
	job.Knowledge = &api.KnowledgeRef{Commit: commitN(1), Hash: strings.Repeat("a", 64), Size: 1 << 30}
	fin := e.runJob(job)
	if fin.Outcome != api.OutcomeFailed || !strings.Contains(fin.Error, "the limit is") {
		t.Fatalf("outcome = %s, error = %q", fin.Outcome, fin.Error)
	}
	if e.bundleCalls() != 0 {
		t.Fatal("the runner asked the server for a bundle that it refuses by size")
	}
}

func TestTheVersionOfAJobReplacesTheInstalledOne(t *testing.T) {
	e := newEnv(t, "approve")
	if fin := e.runJob(e.knowledgeJob(hookFiles, 1)); fin.Outcome != api.OutcomeSucceeded {
		t.Fatalf("%s: %s", fin.Outcome, fin.Error)
	}
	second := map[string]string{"skills/beta/SKILL.md": skillText("beta")}
	if fin := e.runJob(e.knowledgeJob(second, 2)); fin.Outcome != api.OutcomeSucceeded {
		t.Fatalf("%s: %s", fin.Outcome, fin.Error)
	}
	got := strings.Join(e.installedByTheSession(), " ")
	if got != ".argus-knowledge.json" {
		t.Fatalf("the session found %q", got)
	}
	// The skills of the new version are in the skills directory of the run, and only those.
	files := e.read(filepath.Join(e.fakeDir, "pluginfiles"))
	if !strings.Contains(files, "./skills/beta/SKILL.md\n") || strings.Contains(files, "alpha") {
		t.Fatalf("the session found %q in its skills directory", files)
	}
}
