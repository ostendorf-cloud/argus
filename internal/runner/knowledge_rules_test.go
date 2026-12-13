package runner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
)

// rulesFiles is a state with global rules, rules for acme/widget written with capitals, and
// rules for another repository. A session gets the skills of its own repository only.
var rulesFiles = map[string]string{
	"AGENTS.md":                                       "# Global rules\n",
	"skills/alpha/SKILL.md":                           skillText("alpha"),
	"repositories/Acme/Widget/AGENTS.md":              "Sign off every commit.\n",
	"repositories/Acme/Widget/skills/widget/SKILL.md": skillText("widget"),
	"repositories/other/thing/AGENTS.md":              "Secret rules of another repository.\n",
	"repositories/other/thing/skills/thing/SKILL.md":  skillText("thing"),
}

func TestAJobGetsTheRulesOfItsRepositoryBeforeTheInstructionsOfTheRepository(t *testing.T) {
	e := newEnv(t, "approve")
	e.pushFiles(map[string]string{"AGENTS.md": "Conventions of the target.\n"})
	fin := e.runJob(e.knowledgeJob(rulesFiles, 1))
	if fin.Outcome != api.OutcomeSucceeded {
		t.Fatalf("outcome = %s: %s", fin.Outcome, fin.Error)
	}
	got, ok := e.instructionsPassed()
	if !ok {
		t.Fatal("no instructions passed")
	}
	if !strings.HasPrefix(got, ownerRulesHeader+"\n\n") {
		t.Fatalf("the file does not start with the fixed line:\n%s", got)
	}
	rules, target := strings.Index(got, "Sign off every commit."), strings.Index(got, "Conventions of the target.")
	if rules < 0 || target < 0 || rules > target {
		t.Fatalf("the rules of the owner must come first:\n%s", got)
	}
	if !strings.Contains(got, "# Instructions of this repository") {
		t.Fatalf("the instructions of the repository lost their heading:\n%s", got)
	}
	if strings.Contains(got, "Secret rules of another repository") {
		t.Fatalf("the rules of another repository reached the session:\n%s", got)
	}
	// The session gets the global skills and those of its repository, not those of another one.
	files := e.read(filepath.Join(e.fakeDir, "pluginfiles"))
	if !strings.Contains(files, "skills/alpha/") || !strings.Contains(files, "skills/widget/") || strings.Contains(files, "thing") {
		t.Fatalf("skills of the run: %s", files)
	}
	if strings.Contains(got, "thing") {
		t.Fatalf("the instructions name a skill of another repository:\n%s", got)
	}
	// The global instructions still go to CLAUDE.md, without the rules of any repository.
	md := e.read(filepath.Join(e.fakeDir, "claude_md"))
	if !strings.Contains(md, "# Global rules") || strings.Contains(md, "Sign off") {
		t.Fatalf("CLAUDE.md = %q", md)
	}
	if _, err := os.Stat(e.runner.instructionsPath("run-review")); !os.IsNotExist(err) {
		t.Fatalf("the instructions file is left behind: %v", err)
	}
}

func TestAJobOfAnotherRepositoryGetsNoRules(t *testing.T) {
	e := newEnv(t, "approve")
	files := map[string]string{
		"AGENTS.md":                          "# Global rules\n",
		"repositories/other/thing/AGENTS.md": "Secret rules of another repository.\n",
	}
	fin := e.runJob(e.knowledgeJob(files, 1))
	if fin.Outcome != api.OutcomeSucceeded {
		t.Fatalf("outcome = %s: %s", fin.Outcome, fin.Error)
	}
	if got, ok := e.instructionsPassed(); ok {
		t.Fatalf("instructions passed for a repository without rules: %q", got)
	}
	if args := e.sessionArgs(); strings.Contains(args, "--append-system-prompt-file") {
		t.Fatalf("flag passed without instructions:\n%s", args)
	}
}

func TestTheRulesAreMatchedWithoutRegardToCase(t *testing.T) {
	_, ref := buildKnowledge(t, commitN(1), rulesFiles)
	l := loadFor(t, ref, rulesFiles)
	for _, name := range []string{"acme/widget", "ACME/WIDGET", "Acme/Widget", "aCmE/wIdGeT"} {
		if got := ownerRules(l, name); !strings.Contains(got, "Sign off every commit.") {
			t.Errorf("%s: no rules: %q", name, got)
		}
	}
	for _, name := range []string{"", "acme", "acme/widget2", "acme/widge", "xacme/widget", "acme/widget/", "other/widget", "../acme/widget", "acme/../acme/widget", " acme/widget"} {
		if got := ownerRules(l, name); got != "" {
			t.Errorf("%q: rules for a name that is not the repository: %q", name, got)
		}
	}
	if got := ownerRules(nil, "acme/widget"); got != "" {
		t.Fatalf("rules without a bundle: %q", got)
	}
}

func TestTheRulesOfANameThatIsNotAsciiAreEmpty(t *testing.T) {
	_, ref := buildKnowledge(t, commitN(1), rulesFiles)
	l := loadFor(t, ref, rulesFiles)
	// U+212A (Kelvin sign) lower-cases to "k", U+0130 to "i" plus a dot: both must not match.
	l.b.Repositories = []api.BundleRepository{{Name: "ak/widget", Instructions: "x"}, {Name: "acme/widget", Instructions: "x"}, {Name: "acme/.github", Instructions: "dot"}}
	for _, name := range []string{"aK/widget", "acme/widget\x00", "acme/Widgeté", "acme/.", "acme/..", ".acme/widget"} {
		if got := repositoryRules(l, name); got != "" {
			t.Errorf("%q: rules for an invalid name: %q", name, got)
		}
	}
	if got := repositoryRules(l, "ACME/Widget"); got != "x" {
		t.Errorf("rules for a valid name = %q", got)
	}
	if got := repositoryRules(l, "Acme/.GitHub"); got != "dot" {
		t.Errorf("rules for a name with a leading dot = %q", got)
	}
	for _, key := range []string{"acme/.github", "acme/_x"} {
		if !validRuleKey(key) {
			t.Errorf("validRuleKey(%q) = false", key)
		}
	}
	for _, key := range []string{"acme/.", "acme/..", ".acme/x", "_acme/x", "Acme/x"} {
		if validRuleKey(key) {
			t.Errorf("validRuleKey(%q) = true", key)
		}
	}
}

func loadFor(t *testing.T, ref api.KnowledgeRef, files map[string]string) *loadedBundle {
	t.Helper()
	raw, ref := buildKnowledge(t, ref.Commit, files)
	l, err := checkBundle(raw, ref, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestTheRulesNeverBecomeAPath(t *testing.T) {
	e := newEnv(t, "approve")
	job := e.knowledgeJob(rulesFiles, 1)
	// A job that names a repository with path characters finds nothing and writes nothing.
	l := loadFor(t, *job.Knowledge, rulesFiles)
	if got := ownerRules(l, "../../etc/x"); got != "" {
		t.Fatalf("rules for a path: %q", got)
	}
	if fin := e.runJob(job); fin.Outcome != api.OutcomeSucceeded {
		t.Fatalf("outcome = %s: %s", fin.Outcome, fin.Error)
	}
	// Below the hash directory lie the bundle, the skills, the hooks directory, the settings
	// and the global instructions, and nothing named after a repository.
	entries, err := os.ReadDir(filepath.Join(e.state, "knowledge", job.Knowledge.Hash))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, en := range entries {
		names = append(names, en.Name())
	}
	if got := strings.Join(names, " "); got != "CLAUDE.md bundle.json hooks settings.json skills" {
		t.Fatalf("hash directory holds %q", got)
	}
}

func TestABundleWithAHostileRepositoryNameFailsTheRun(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*api.KnowledgeBundle)
	}{
		{"a path as a name", func(b *api.KnowledgeBundle) {
			b.Repositories = []api.BundleRepository{{Name: "../../x/y", Instructions: "x"}}
		}},
		{"a name in capitals", func(b *api.KnowledgeBundle) {
			b.Repositories = []api.BundleRepository{{Name: "Acme/Widget", Instructions: "x"}}
		}},
		{"a name without a slash", func(b *api.KnowledgeBundle) {
			b.Repositories = []api.BundleRepository{{Name: "acme", Instructions: "x"}}
		}},
		{"a name twice", func(b *api.KnowledgeBundle) {
			b.Repositories = []api.BundleRepository{{Name: "a/b", Instructions: "x"}, {Name: "a/b", Instructions: "y"}}
		}},
		{"too large instructions", func(b *api.KnowledgeBundle) {
			b.Repositories = []api.BundleRepository{{Name: "a/b", Instructions: strings.Repeat("x", 33<<10)}}
		}},
		{"a NUL byte", func(b *api.KnowledgeBundle) {
			b.Repositories = []api.BundleRepository{{Name: "a/b", Instructions: "a\x00b"}}
		}},
		{"a skill of a hostile repository", func(b *api.KnowledgeBundle) {
			b.Skills[0].Repository = "../../x"
		}},
		{"a skill of a repository with capitals", func(b *api.KnowledgeBundle) {
			b.Skills[0].Repository = "A/B"
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, "approve")
			raw, ref := hostileBundle(t, tc.mutate)
			e.serve(ref.Hash, raw)
			job := e.job(stepReview)
			job.Knowledge = &ref
			fin := e.runJob(job)
			if fin.Outcome != api.OutcomeFailed || !strings.Contains(fin.Error, "the bundle is invalid") {
				t.Fatalf("outcome = %s, error = %q", fin.Outcome, fin.Error)
			}
			if _, err := os.Stat(filepath.Join(e.fakeDir, "prompt")); err == nil {
				t.Fatal("a session started")
			}
		})
	}
}

func TestABundleWithRulesDecodes(t *testing.T) {
	raw, ref := buildKnowledge(t, commitN(1), rulesFiles)
	l, err := checkBundle(raw, ref, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, r := range l.b.Repositories {
		names = append(names, r.Name)
	}
	if strings.Join(names, " ") != "acme/widget other/thing" {
		t.Fatalf("repositories = %v", names)
	}
	var again api.KnowledgeBundle
	if err := json.Unmarshal(raw, &again); err != nil {
		t.Fatal(err)
	}
}
