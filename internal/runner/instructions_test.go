package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
)

// pushFiles commits files to main of the fake GitHub. A value that starts with "->" is a
// symlink to the rest of the value.
func (e *env) pushFiles(files map[string]string) {
	e.t.Helper()
	dir := filepath.Join(e.t.TempDir(), "edit")
	gitCmd(e.t, filepath.Dir(dir), "clone", "--quiet", e.remote, dir)
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			e.t.Fatal(err)
		}
		// An earlier commit may have left a symlink here, which a write must not follow.
		_ = os.Remove(path)
		if target, ok := strings.CutPrefix(content, "->"); ok {
			if err := os.Symlink(target, path); err != nil {
				e.t.Fatal(err)
			}
			continue
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			e.t.Fatal(err)
		}
	}
	gitCmd(e.t, dir, "add", "-A")
	gitCmd(e.t, dir, "-c", "user.name=Seed", "-c", "user.email=seed@example.com", "commit", "--quiet", "-m", "chore: files")
	gitCmd(e.t, dir, "push", "--quiet", "origin", "main")
}

func (e *env) sessionArgs() string { return e.read(filepath.Join(e.fakeDir, "args")) }

func (e *env) instructionsPassed() (string, bool) {
	b, err := os.ReadFile(filepath.Join(e.fakeDir, "instructions"))
	return string(b), err == nil
}

// A session takes settings from the configuration directory and from --settings only. The
// instructions of the repository reach it as a file of system prompt text, read from the
// start commit, and the file is gone after the run.
func TestSessionTakesNoSettingsFromTheClone(t *testing.T) {
	e := newEnv(t, "commit")
	e.pushFiles(map[string]string{
		"CLAUDE.md":                   "Use tabs.\n",
		"AGENTS.md":                   "Run the tests.\n",
		".claude/settings.json":       `{"hooks":{}}`,
		".claude/settings.local.json": `{}`,
		".claude/skills/x/SKILL.md":   "---\nname: x\n---\n",
	})
	fin := e.runJob(e.job(stepImplement))
	if fin.Outcome != api.OutcomeSucceeded {
		t.Fatalf("finish = %+v", fin)
	}
	args := e.sessionArgs()
	// The value is exactly user: the next flag follows at once, so no project or local source is named.
	if !strings.Contains(args, "--setting-sources\nuser\n--permission-mode\n") {
		t.Fatalf("setting sources: %s", args)
	}
	got, ok := e.instructionsPassed()
	if !ok {
		t.Fatalf("no instructions passed:\n%s", args)
	}
	for _, want := range []string{"# Instructions of this repository", "## CLAUDE.md\n\nUse tabs.", "## AGENTS.md\n\nRun the tests."} {
		if !strings.Contains(got, want) {
			t.Fatalf("instructions lack %q:\n%s", want, got)
		}
	}
	for _, leak := range []string{"hooks", "SKILL", "settings"} {
		if strings.Contains(got, leak) {
			t.Fatalf("instructions carry %q:\n%s", leak, got)
		}
	}
	if _, err := os.Stat(e.runner.instructionsPath("run-implement")); !os.IsNotExist(err) {
		t.Fatalf("the instructions file is left behind: %v", err)
	}
}

// A read-only step gets the instructions of the commit it looks at.
func TestReviewGetsTheInstructions(t *testing.T) {
	e := newEnv(t, "approve")
	e.pushFiles(map[string]string{"AGENTS.md": "Original.\n"})
	e.runJob(e.job(stepReview))
	got, ok := e.instructionsPassed()
	if !ok || !strings.Contains(got, "Original.") {
		t.Fatalf("instructions = %q, %v", got, ok)
	}
}

func TestNoInstructionsNoFlag(t *testing.T) {
	e := newEnv(t, "commit")
	e.runJob(e.job(stepImplement))
	if args := e.sessionArgs(); strings.Contains(args, "--append-system-prompt-file") {
		t.Fatalf("flag passed without instructions:\n%s", args)
	}
	if _, ok := e.instructionsPassed(); ok {
		t.Fatal("instructions passed for a repository without any")
	}
}

func TestInstructionsEdgeCases(t *testing.T) {
	e := newEnv(t, "commit")
	cache := e.runner.cachePath("acme/widget")
	// The cache is made by the first job of a repository.
	e.runJob(e.job(stepImplement))
	commit := func(files map[string]string) string {
		e.pushFiles(files)
		gitCmd(t, cache, "fetch", "--quiet", e.remote, "main")
		return gitCmd(t, cache, "rev-parse", "FETCH_HEAD")
	}
	ctx := t.Context()

	// A CLAUDE.md that only imports AGENTS.md adds nothing: the text of AGENTS.md follows.
	sha := commit(map[string]string{"CLAUDE.md": "@AGENTS.md\n", "AGENTS.md": "Run the tests.\n"})
	got, err := e.runner.instructions(ctx, cache, sha)
	if err != nil || strings.Contains(got, "@AGENTS.md") || !strings.Contains(got, "## AGENTS.md\n\nRun the tests.") || strings.Contains(got, "## CLAUDE.md") {
		t.Fatalf("import only: %q, %v", got, err)
	}

	// A symlink is never followed.
	sha = commit(map[string]string{"CLAUDE.md": "->/etc/hostname", "AGENTS.md": "->README.md"})
	if got, err := e.runner.instructions(ctx, cache, sha); err != nil || got != "" {
		t.Fatalf("symlinks: %q, %v", got, err)
	}

	// A file over the cap is named and left out.
	sha = commit(map[string]string{"AGENTS.md": strings.Repeat("x", maxInstructionBytes+1), "CLAUDE.md": "Short.\n"})
	got, err = e.runner.instructions(ctx, cache, sha)
	if err != nil || strings.Contains(got, "xxxx") || !strings.Contains(got, "AGENTS.md is left out") || !strings.Contains(got, "## CLAUDE.md\n\nShort.") {
		t.Fatalf("oversize: %q, %v", got, err)
	}

	// A file that is not text is left out.
	sha = commit(map[string]string{"AGENTS.md": "\xff\xfe", "CLAUDE.md": ""})
	if got, err := e.runner.instructions(ctx, cache, sha); err != nil || !strings.Contains(got, "not valid UTF-8") {
		t.Fatalf("binary: %q, %v", got, err)
	}
}
