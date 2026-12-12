//go:build unix

package e2e

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// fakeDirEnv names the directory the fake agent CLI keeps its log and its counters in. The
// runner passes the variables with the prefix MISE_ on to a session and no others it does not
// know, so the name has to start there.
const fakeDirEnv = "MISE_E2E_DIR"

// session is what the fake agent CLI records about one session, in the order the sessions ran.
type session struct {
	// Run is the name of the work tree, which is the id of the run.
	Run string `json:"run"`
	// Kind is the kind of brief the session got.
	Kind string `json:"kind"`
	// Task is the text of the step of a pipeline, empty for the built-in steps.
	Task string    `json:"task"`
	At   time.Time `json:"at"`
}

// Kinds of briefs, told apart by the first sentence of the brief.
const (
	kindPlan        = "plan"
	kindPlanCheck   = "plan-check"
	kindImplement   = "implement"
	kindOwnWrite    = "own-write"
	kindOwnRead     = "own-read"
	kindReview      = "review"
	kindLearnings   = "learnings"
	kindUnknownText = "unknown"
)

// kindOf reads the kind of a brief from its first sentence.
func kindOf(prompt string) string {
	first, _, _ := strings.Cut(prompt, "\n")
	switch {
	case strings.HasPrefix(first, "You plan one change"):
		return kindPlan
	case strings.HasPrefix(first, "You do one read only step of a pipeline on a plan"):
		return kindPlanCheck
	case strings.HasPrefix(first, "You do one read only step of a pipeline on one planned change"):
		return kindOwnRead
	case strings.HasPrefix(first, "You do one step of a pipeline on one planned change"):
		return kindOwnWrite
	case strings.HasPrefix(first, "You review one change"):
		return kindReview
	case strings.HasPrefix(first, "You implement one planned change"):
		return kindImplement
	case strings.HasPrefix(first, "A change to this git repository was merged"):
		return kindLearnings
	}
	return kindUnknownText
}

// taskOf returns the text under "Your task in this step".
func taskOf(prompt string) string {
	_, after, ok := strings.Cut(prompt, "## Your task in this step\n")
	if !ok {
		return ""
	}
	task, _, _ := strings.Cut(after, "\n\n## ")
	return strings.TrimSpace(task)
}

// The texts of the pipeline scenario. The fake agent CLI plays the step by these texts.
const (
	taskNotes   = "Note what the slices touch."
	taskWrite   = "Add a notes file."
	taskBlocker = "Block until the change names its tests."
)

// fakeClaude stands in for the agent CLI. It reads the brief on stdin, checks a few facts in
// it, does what the step asks for in the work tree and calls the real `argus` command, which
// the runner puts on the PATH of the session. It returns the exit code.
func fakeClaude(args []string) int {
	if len(args) > 0 && args[0] == "--version" {
		fmt.Println("9.9.9 (fake)")
		return 0
	}
	// The inventory of the runner asks whether the configuration directory holds a login.
	if len(args) >= 2 && args[0] == "auth" && args[1] == "status" {
		fmt.Println(`{"loggedIn":true}`)
		return 0
	}
	fail := func(format string, a ...any) int {
		msg := fmt.Sprintf(format, a...)
		fmt.Fprintln(os.Stderr, "fake claude: "+msg)
		appendLine(filepath.Join(os.Getenv(fakeDirEnv), "errors.log"), msg)
		return 8
	}
	out, dir := os.Getenv("ARGUS_OUT"), os.Getenv(fakeDirEnv)
	cwd, err := os.Getwd()
	if err != nil || out == "" || dir == "" {
		return fail("not in a session of the runner")
	}
	if parent, perr := filepath.EvalSymlinks(filepath.Dir(out)); perr != nil || parent != mustEval(cwd) {
		return fail("the out directory %s is not in the work tree %s", out, cwd)
	}
	raw, err := io.ReadAll(os.Stdin)
	if err != nil {
		return fail("read the brief: %v", err)
	}
	prompt := string(raw)
	kind, task := kindOf(prompt), taskOf(prompt)
	rec, _ := json.Marshal(session{Run: filepath.Base(cwd), Kind: kind, Task: task, At: time.Now()})
	appendLine(filepath.Join(dir, "sessions.jsonl"), string(rec))

	fmt.Println(`{"type":"system","subtype":"init","session_id":"sess-e2e"}`)
	fmt.Println(`{"type":"assistant","session_id":"sess-e2e","message":{"usage":{"input_tokens":100,"output_tokens":10,"cache_read_input_tokens":1000,"cache_creation_input_tokens":50}}}`)
	if err := play(kind, task, prompt, out, dir, args); err != nil {
		if errors.Is(err, errDeliberate) {
			return 3
		}
		return fail("%s: %v", kind, err)
	}
	fmt.Println(`{"type":"result","subtype":"success","session_id":"sess-e2e","result":"done","total_cost_usd":0.25,"usage":{"input_tokens":300,"output_tokens":40,"cache_read_input_tokens":2000,"cache_creation_input_tokens":60}}`)
	return 0
}

func mustEval(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

func appendLine(path, line string) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	_, _ = f.WriteString(line + "\n")
}

// need fails when the brief lacks a fact every brief of its kind must hold.
func need(prompt string, facts ...string) error {
	for _, fact := range facts {
		if !strings.Contains(prompt, fact) {
			return fmt.Errorf("the brief lacks %q", fact)
		}
	}
	return nil
}

// count counts the sessions of a name and returns the number before this one.
func count(dir, name string) int {
	path := filepath.Join(dir, "count-"+name)
	n := 0
	if b, err := os.ReadFile(path); err == nil {
		n, _ = strconv.Atoi(strings.TrimSpace(string(b)))
	}
	_ = os.WriteFile(path, []byte(strconv.Itoa(n+1)), 0o644)
	return n
}

// sh runs a command in the work tree.
func sh(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// commitFile writes a file in the work tree and commits it.
func commitFile(path, content, message string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return err
	}
	if err := sh("git", "add", "-A"); err != nil {
		return err
	}
	return sh("git", "commit", "--quiet", "-m", message)
}

// report calls the real agent CLI the way a session does.
func report(args ...string) error {
	if _, err := exec.LookPath("argus"); err != nil {
		return errors.New("`argus` is not on the PATH of the session")
	}
	cmd := exec.Command("argus", append([]string{"report"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("argus report: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// referenceReport is what a session saw of its reference repositories.
type referenceReport struct {
	Dir string `json:"dir"`
	// Readme is the content of README.md of the reference.
	Readme string `json:"readme"`
	// Neutralised says that AGENTS.md was renamed with the suffix and no AGENTS.md is left.
	Neutralised bool `json:"neutralised"`
	HasGit      bool `json:"has_git"`
	// WriteErr is the error of an attempt to create a file in the reference, empty when it worked.
	WriteErr string `json:"write_err"`
	// Settings is the --settings argument of the session.
	Settings string `json:"settings"`
}

// inspectReferences finds the reference the instructions of the runner name, reads it, tries to
// write into it and records the result.
func inspectReferences(args []string, dir string) error {
	var instructions, settings string
	for i, a := range args {
		if i+1 >= len(args) {
			break
		}
		switch a {
		case "--append-system-prompt-file":
			raw, err := os.ReadFile(args[i+1])
			if err != nil {
				return err
			}
			instructions = string(raw)
		case "--settings":
			settings = args[i+1]
		}
	}
	_, after, ok := strings.Cut(instructions, "- `"+libRepoName+"` at `")
	if !ok {
		return fmt.Errorf("the instructions do not name the reference %s:\n%s", libRepoName, instructions)
	}
	refDir, _, _ := strings.Cut(after, "`")
	rep := referenceReport{Dir: refDir, Settings: settings}
	raw, err := os.ReadFile(filepath.Join(refDir, "README.md"))
	if err != nil {
		return fmt.Errorf("read the reference: %w", err)
	}
	rep.Readme = string(raw)
	_, errRenamed := os.Stat(filepath.Join(refDir, "AGENTS.md.reference"))
	_, errOriginal := os.Stat(filepath.Join(refDir, "AGENTS.md"))
	rep.Neutralised = errRenamed == nil && os.IsNotExist(errOriginal)
	_, errGit := os.Stat(filepath.Join(refDir, ".git"))
	rep.HasGit = errGit == nil
	if err := os.WriteFile(filepath.Join(refDir, "written-by-session.txt"), []byte("x"), 0o644); err != nil {
		rep.WriteErr = err.Error()
	}
	b, _ := json.Marshal(rep)
	return os.WriteFile(filepath.Join(dir, "reference-report.json"), b, 0o644)
}

// libRepoName is the reference repository of the scenario.
const libRepoName = "acme/lib"

// planJSON is the plan of the idea of the tests. The slice names the pipeline the file
// $FAKE_DIR/plan-pipeline names, when there is one.
func planJSON(dir string) string {
	if b := loadBehaviour(dir); len(b.Plan) > 0 {
		return string(b.Plan)
	}
	pipeline := ""
	if b, err := os.ReadFile(filepath.Join(dir, "plan-pipeline")); err == nil {
		pipeline = strings.TrimSpace(string(b))
	}
	plan := map[string]any{
		"plan": "Add Sum to internal/foo and test it.",
		"slices": []map[string]any{{
			"key": "sum", "type": "feat", "branch": "named-sum", "title": "add a named sum", "summary": "Add a named sum.",
			"description": "Add the function Sum to internal/foo and test it.", "acceptance": []string{"Sum adds two numbers"},
			"depends_on": []string{}, "estimated_lines": 30, "planned_paths": []string{"internal/foo"}, "generated_paths": []string{},
			"pipeline": pipeline,
		}},
	}
	b, _ := json.Marshal(plan)
	return string(b)
}

// play does what the session of a kind does.
func play(kind, task, prompt, out, dir string, args []string) error {
	if handled, err := playSpecial(kind, prompt, out, dir, loadBehaviour(dir)); handled {
		return err
	}
	switch kind {
	case kindPlan:
		if err := need(prompt, "Add a function that sums two numbers", "You are on the default branch, read-only", "## What to deliver"); err != nil {
			return err
		}
		if _, err := os.Stat("internal/foo/foo.go"); err != nil {
			return errors.New("the work tree has no internal/foo/foo.go")
		}
		// The brief and the references are kept for the test to look at.
		if err := os.WriteFile(filepath.Join(dir, "plan-prompt.txt"), []byte(prompt), 0o644); err != nil {
			return err
		}
		if _, err := os.Stat(filepath.Join(dir, "inspect-references")); err == nil {
			if err := inspectReferences(args, dir); err != nil {
				return err
			}
		}
		file := filepath.Join(out, "plan.json")
		if err := os.WriteFile(file, []byte(planJSON(dir)), 0o644); err != nil {
			return err
		}
		return report("--summary", "One slice adds Sum.", "--plan", file)
	case kindPlanCheck:
		if err := need(prompt, "add a named sum", "Add Sum to internal/foo and test it.", "Do not change, create or delete any file"); err != nil {
			return err
		}
		return report("--verdict", "approve", "--summary", "The slice is small.")
	case kindImplement:
		if err := need(prompt, "Add the function Sum to internal/foo and test it.", "- internal/foo", "## Rules", "argus report --summary"); err != nil {
			return err
		}
		round := count(dir, "implement")
		if loadBehaviour(dir).Variant != "" || strings.Contains(prompt, "(second)") {
			// A second change after the first one merged: another function in another file.
			if err := commitFile("internal/foo/total.go", "package foo\n\n// Total adds two numbers.\nfunc Total(a, b int) int { return a + b }\n", "feat: add a total"); err != nil {
				return err
			}
			if err := commitFile("internal/foo/total_test.go", "package foo\n\nimport \"testing\"\n\nfunc TestTotal(t *testing.T) {\n\tif Total(1, 2) != 3 {\n\t\tt.Fatal(\"total\")\n\t}\n}\n", "test: cover the total"); err != nil {
				return err
			}
		} else if round == 0 {
			if err := commitFile("internal/foo/foo.go", "package foo\n\nfunc Add(a, b int) int { return a + b }\n\n// Sum adds two numbers.\nfunc Sum(a, b int) int { return Add(a, b) }\n", "feat: add a named sum"); err != nil {
				return err
			}
			if err := commitFile("internal/foo/foo_test.go", "package foo\n\nimport \"testing\"\n\nfunc TestSum(t *testing.T) {\n\tif Sum(1, 2) != 3 {\n\t\tt.Fatal(\"sum\")\n\t}\n}\n", "test: cover the sum"); err != nil {
				return err
			}
		} else if err := commitFile("internal/foo/foo_test.go", fmt.Sprintf("package foo\n\nimport \"testing\"\n\nfunc TestSum(t *testing.T) {\n\tif Sum(1, 2) != 3 {\n\t\tt.Fatal(\"sum\")\n\t}\n}\n\n// round %d\n", round), "test: cover the sum again"); err != nil {
			return err
		}
		// A slice that carries an accepted record or concept copies the attached files too.
		if strings.Contains(prompt, "$ARGUS_OUT/files/") {
			if _, err := attachFiles(prompt, out, loadBehaviour(dir)); err != nil {
				return err
			}
		}
		return report("--summary", "Added Sum and its test.")
	case kindOwnWrite:
		if task != taskWrite {
			return fmt.Errorf("unknown task %q", task)
		}
		if err := need(prompt, "Planned paths", "- internal/foo", "When nothing needs to change, make no commit"); err != nil {
			return err
		}
		// The second round finds the notes in place and, as the brief allows, makes no commit.
		if _, err := os.Stat("internal/foo/notes.md"); err != nil {
			if err := commitFile("internal/foo/notes.md", "The notes of the step.\n", "docs: add notes"); err != nil {
				return err
			}
		}
		return report("--verdict", "approve", "--summary", "Wrote the notes.")
	case kindOwnRead:
		if task != taskBlocker {
			return fmt.Errorf("unknown task %q", task)
		}
		if err := need(prompt, "Do not change, create or delete any file", "git diff origin/main...HEAD"); err != nil {
			return err
		}
		if err := sh("git", "diff", "--quiet", "origin/main...HEAD"); err == nil {
			return errors.New("the work tree has no change against origin/main")
		}
		if count(dir, "blocker") == 0 {
			return report("--verdict", "rework", "--summary", "One problem.", "--finding", "Name the tests of Sum in the notes.")
		}
		return report("--verdict", "approve", "--summary", "Fixed.")
	case kindReview:
		if err := need(prompt, "## Questions to answer", "git diff origin/main...HEAD"); err != nil {
			return err
		}
		if err := sh("git", "diff", "--quiet", "origin/main...HEAD"); err == nil {
			return errors.New("the work tree has no change against origin/main")
		}
		return report("--verdict", "approve", "--summary", "Does what the plan asked.")
	case kindLearnings:
		if err := need(prompt, "A change to this git repository was merged", "Name the sum"); err != nil {
			return err
		}
		if b := loadBehaviour(dir); len(b.Learnings) > 0 {
			file := filepath.Join(out, "learnings.json")
			if err := os.WriteFile(file, b.Learnings, 0o644); err != nil {
				return err
			}
			return report("--summary", "One thing is reusable.", "--learnings", file)
		}
		return report("--summary", "Nothing reusable.")
	}
	return fmt.Errorf("unknown brief %q", strings.SplitN(prompt, "\n", 2)[0])
}
