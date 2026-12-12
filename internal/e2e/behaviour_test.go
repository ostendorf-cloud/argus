//go:build unix

package e2e

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// behaviour tells the fake agent CLI what to do beyond the default path. A scenario writes it
// with setBehaviour, and every session reads it at its start, so a scenario may change it between
// two sessions.
type behaviour struct {
	// Plan replaces the plan of a plan session.
	Plan json.RawMessage `json:"plan,omitempty"`
	// Learnings is what a learnings session proposes.
	Learnings json.RawMessage `json:"learnings,omitempty"`
	// Tamper makes a session that copies an attached file write a different text. It applies to
	// the copy of a session that finds no copy on the branch yet.
	Tamper bool `json:"tamper,omitempty"`
	// RemoveByEdit makes a session that must delete a file edit it instead.
	RemoveByEdit bool `json:"remove_by_edit,omitempty"`
	// Ask is the question the first implement session asks instead of working.
	Ask     string   `json:"ask,omitempty"`
	Options []string `json:"options,omitempty"`
	// ExpectAnswer is a text the brief of the session after the question must hold.
	ExpectAnswer string `json:"expect_answer,omitempty"`
	// FailImplement is the number of implement sessions that exit with an error.
	FailImplement int `json:"fail_implement,omitempty"`
	// Variant makes the default implement session add another function in other files, for a
	// second change after the first merged.
	Variant string `json:"variant,omitempty"`
	// Hold makes every implement session wait until the file $FAKE_DIR/release exists. The
	// session writes $FAKE_DIR/held-<n> when it starts waiting.
	Hold bool `json:"hold,omitempty"`
}

func setBehaviour(t *testing.T, dir string, b behaviour) {
	t.Helper()
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(dir, "behaviour.json.tmp")
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, filepath.Join(dir, "behaviour.json")); err != nil {
		t.Fatal(err)
	}
}

func loadBehaviour(dir string) behaviour {
	var b behaviour
	if raw, err := os.ReadFile(filepath.Join(dir, "behaviour.json")); err == nil {
		_ = json.Unmarshal(raw, &b)
	}
	return b
}

// errDeliberate is a session that ends with an error on purpose. The suite counts no problem.
var errDeliberate = errors.New("the session fails on purpose")

var (
	// copyRecordRE matches the line that attaches a decision record.
	copyRecordRE = regexp.MustCompile("`\\$ARGUS_OUT/files/([^`]+)` to `([^`]+)/<NNNN>-([^`]+)` with `cp`. NNNN is the highest number in `[^`]+` plus (one|\\d+)")
	// copyFileRE matches the line that attaches a concept, a skill or a pipeline file.
	copyFileRE = regexp.MustCompile("`\\$ARGUS_OUT/files/([^`]+)` to `([^`<]+)` with `cp`")
	numberedRE = regexp.MustCompile(`^(\d{4})-(.*)$`)
)

// playSpecial plays the sessions of the extended scenarios. It reports whether it handled the
// brief.
func playSpecial(kind, prompt, out, dir string, b behaviour) (bool, error) {
	if kind != kindImplement {
		return false, nil
	}
	switch {
	case strings.Contains(prompt, "Add the function Bar to internal/bar and test it."):
		// A change on paths of its own. It does not wait for a hold.
		if err := commitFile("internal/bar/bar.go", "package bar\n\n// Bar returns one.\nfunc Bar() int { return 1 }\n", "feat: add a bar"); err != nil {
			return true, err
		}
		if err := commitFile("internal/bar/bar_test.go", "package bar\n\nimport \"testing\"\n\nfunc TestBar(t *testing.T) {\n\tif Bar() != 1 {\n\t\tt.Fatal(\"bar\")\n\t}\n}\n", "test: cover the bar"); err != nil {
			return true, err
		}
		return true, report("--summary", "Added Bar and its test.")
	case strings.Contains(prompt, "$ARGUS_OUT/files/") && !strings.Contains(prompt, "Add the function Sum to internal/foo and test it."):
		return true, playAttached(prompt, out, b)
	case strings.Contains(prompt, "with `git rm`"):
		return true, playRemove(prompt, dir, b)
	}
	n := count(dir, "special")
	if b.Hold {
		appendLine(filepath.Join(dir, "held-"+strconv.Itoa(n)), "waiting")
		end := time.Now().Add(90 * time.Second)
		for {
			if _, err := os.Stat(filepath.Join(dir, "release")); err == nil {
				break
			}
			if time.Now().After(end) {
				return true, errors.New("nobody released the session")
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	if b.Ask != "" && !strings.Contains(prompt, "Answer: ") {
		args := []string{"ask", b.Ask}
		for _, o := range b.Options {
			args = append(args, "--option", o)
		}
		return true, runArgus(args...)
	}
	if b.ExpectAnswer != "" && !strings.Contains(prompt, b.ExpectAnswer) {
		return true, fmt.Errorf("the brief lacks the answer %q", b.ExpectAnswer)
	}
	if b.FailImplement > 0 && count(dir, "fail-implement") < b.FailImplement {
		fmt.Fprintln(os.Stderr, "fake claude: this session fails on purpose")
		return true, errDeliberate
	}
	return false, nil
}

// runArgus calls the real command of the session.
func runArgus(args ...string) error {
	return sh("argus", args...)
}

// playAttached does what the brief of a session with attached files asks for: it copies each
// file with cp to its place, numbering a record like the brief says. A copy that exists on the
// branch is written again, which is what the session does in a rework round.
func playAttached(prompt, out string, b behaviour) error {
	written, err := attachFiles(prompt, out, b)
	if err != nil {
		return err
	}
	if len(written) == 0 {
		return report("--summary", "Nothing left to change.")
	}
	return report("--summary", "Copied "+strings.Join(written, ", ")+".")
}

// attachFiles copies the attached files and commits them when they change the branch. It returns
// the files it committed.
func attachFiles(prompt, out string, b behaviour) ([]string, error) {
	changed := false
	var written []string
	put := func(name, target string, numbered bool, plus int) error {
		raw, err := os.ReadFile(filepath.Join(out, "files", name))
		if err != nil {
			return err
		}
		dest := target
		if numbered {
			dest = filepath.Join(target, fmt.Sprintf("%04d-%s", nextNumber(target, name, plus), name))
			if existing := existingRecord(target, name); existing != "" {
				dest = filepath.Join(target, existing)
			}
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		_, statErr := os.Stat(dest)
		if b.Tamper && statErr != nil {
			raw = append(raw, 'x')
		}
		if err := os.WriteFile(dest, raw, 0o644); err != nil {
			return err
		}
		written = append(written, dest)
		return nil
	}
	for _, m := range copyRecordRE.FindAllStringSubmatch(prompt, -1) {
		plus := 1
		if m[4] != "one" {
			plus, _ = strconv.Atoi(m[4])
		}
		if err := put(m[1], m[2], true, plus); err != nil {
			return nil, err
		}
		changed = true
	}
	for _, m := range copyFileRE.FindAllStringSubmatch(prompt, -1) {
		if err := put(m[1], m[2], false, 0); err != nil {
			return nil, err
		}
		changed = true
	}
	if !changed {
		return nil, errors.New("the brief names no file to copy")
	}
	if err := sh("git", "add", "-A"); err != nil {
		return nil, err
	}
	// A rework round that finds the right text in place makes no commit.
	if sh("git", "diff", "--cached", "--quiet") == nil {
		return nil, nil
	}
	if err := sh("git", "commit", "--quiet", "-m", "docs: add the attached files"); err != nil {
		return nil, err
	}
	return written, nil
}

// nextNumber is the number of a new record: the highest number in the directory plus plus.
func nextNumber(dir, name string, plus int) int {
	highest := 0
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if m := numberedRE.FindStringSubmatch(e.Name()); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil && n > highest {
				highest = n
			}
		}
	}
	return highest + plus
}

// existingRecord returns the file of a record that is on the branch already.
func existingRecord(dir, name string) string {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if m := numberedRE.FindStringSubmatch(e.Name()); m != nil && m[2] == name {
			return e.Name()
		}
	}
	return ""
}

var removeRE = regexp.MustCompile("Delete the file `([^`]+)`")

// playRemove deletes the file the brief names, or edits it when the behaviour says so.
func playRemove(prompt, dir string, b behaviour) error {
	m := removeRE.FindStringSubmatch(prompt)
	if m == nil {
		return errors.New("the brief names no file to delete")
	}
	// Only the first session edits. The second one follows the finding and deletes the file.
	if b.RemoveByEdit && count(dir, "remove-edit") == 0 {
		raw, err := os.ReadFile(m[1])
		if err != nil {
			return err
		}
		if err := commitFile(m[1], string(raw)+"# edited\n", "feat: edit the pipeline"); err != nil {
			return err
		}
		return report("--summary", "Edited "+m[1]+".")
	}
	if err := sh("git", "rm", "--quiet", m[1]); err != nil {
		return err
	}
	if err := sh("git", "commit", "--quiet", "-m", "feat: remove the pipeline"); err != nil {
		return err
	}
	return report("--summary", "Removed "+m[1]+".")
}
