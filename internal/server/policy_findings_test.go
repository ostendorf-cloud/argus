package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/github"
)

func modifiedFile(path string) string {
	return "diff --git a/" + path + " b/" + path + "\nindex 1111111..2222222 100644\n--- a/" + path + "\n+++ b/" + path + "\n@@ -1 +1 @@\n-a\n+b\n"
}

func deletedFile(path string) string {
	return "diff --git a/" + path + " b/" + path + "\ndeleted file mode 100644\nindex 1111111..0000000\n--- a/" + path + "\n+++ /dev/null\n@@ -1 +0,0 @@\n-a\n"
}

func renamedFile(from, to string) string {
	return "diff --git a/" + from + " b/" + to + "\nsimilarity index 100%\nrename from " + from + "\nrename to " + to + "\n"
}

func TestTheRealDiffIsCheckedAgainstTheSettingsOfTheRepository(t *testing.T) {
	def := core.DefaultPolicy()
	create, change, skills := def, def, def
	create.WriteAgentFiles = false
	change.ChangeInstructionFiles = false
	skills.WriteSkills = false
	both := create
	both.ChangeInstructionFiles = false
	for _, c := range []struct {
		name   string
		policy core.RepositoryPolicy
		diff   string
		red    bool
	}{
		{"default policy", def, addedFile("AGENTS.md", "x\n") + modifiedFile(".agents/skills/a/SKILL.md"), false},
		{"new instruction file", create, addedFile("AGENTS.md", "x\n"), true},
		{"new file in another case", create, addedFile("docs/claude.MD", "x\n"), true},
		{"new nested file", create, addedFile("sub/CLAUDE.md", "x\n"), true},
		{"changing is allowed when only creating is off", create, modifiedFile("AGENTS.md"), false},
		{"changed instruction file", change, modifiedFile("AGENTS.md"), true},
		{"changed in another case", change, modifiedFile("Agents.md"), true},
		{"creating is allowed when only changing is off", change, addedFile("CLAUDE.md", "x\n"), false},
		{"removed instruction file", change, deletedFile("CLAUDE.md"), true},
		{"renamed away", change, renamedFile("AGENTS.md", "docs/rules.md"), true},
		{"renamed to the name", create, renamedFile("docs/rules.md", "AGENTS.md"), true},
		{"skills link", change, modifiedFile(".claude/skills"), true},
		{"unrelated file", both, addedFile("internal/agents.go", "x\n") + addedFile("docs/AGENTS.md.txt", "x\n"), false},
		{"new skill", skills, addedFile(".agents/skills/new/SKILL.md", "x\n"), true},
		{"skill in another case", skills, modifiedFile(".AGENTS/Skills/old/SKILL.md"), true},
		{"skill removed", skills, deletedFile(".agents/skills/old/SKILL.md"), true},
		{"skills allowed", change, addedFile(".agents/skills/new/SKILL.md", "x\n"), false},
		{"a folder that only looks alike", skills, addedFile(".agents/skills-old/x.md", "x\n"), false},
	} {
		found := policyFindings(c.diff, c.policy)
		if (len(found) > 0) != c.red {
			t.Errorf("%s: findings %+v, want red %v", c.name, found, c.red)
		}
		for _, f := range found {
			if f.Check != "repository-settings" || f.File == "" {
				t.Errorf("%s: finding %+v", c.name, f)
			}
		}
	}
}

func TestAPlanWithoutPathsCannotBringInAFileTheSettingsRefuse(t *testing.T) {
	for _, c := range []struct {
		name   string
		patch  api.RepositoryPolicyPatch
		diff   string
		reason string
	}{
		{"new instruction file", api.RepositoryPolicyPatch{WriteAgentFiles: boolp(false)}, addedFile("CLAUDE.md", "@AGENTS.md\n"), "create instruction files"},
		{"skill", api.RepositoryPolicyPatch{WriteSkills: boolp(false)}, addedFile(".agents/skills/x/SKILL.md", "x\n"), "write skills"},
		{"changed file", api.RepositoryPolicyPatch{ChangeInstructionFiles: boolp(false)}, modifiedFile("AGENTS.md"), "change instruction files"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			dev := e.enrol("mac")
			// A slice with no planned paths: the check at job build has nothing to read.
			var item api.WorkItem
			e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items", api.NewWorkItem{RepositoryID: e.repo().ID, Title: "No paths",
				Body: "Change something.", ReadySlice: true, CommitType: "feat"}, &item)
			e.setPolicy(c.patch)
			e.implemented(dev, e.job(dev), sha1)
			e.gh.setCI(sha1, github.CIResult{State: github.CIGreen})
			e.gh.set(func(f *fakeGitHub) { f.diff = greenDiff + c.diff })
			e.ticks(2)
			d := e.state(item.ID, "ready", "rework")
			if !strings.Contains(d.Feedback, c.reason) {
				t.Fatalf("feedback = %q", d.Feedback)
			}
		})
	}
}

func TestTheDiffOfAChangeThatTheSettingsAllowStaysGreen(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	e.setPolicy(api.RepositoryPolicyPatch{WriteSkills: boolp(false), WriteAgentFiles: boolp(false), ChangeInstructionFiles: boolp(false)})
	item := e.newItem("Plain")
	e.implemented(dev, e.job(dev), sha1)
	e.gh.setCI(sha1, github.CIResult{State: github.CIGreen})
	e.ticks(2)
	e.state(item.ID, "ready", "review")
}
