package server

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/github"
)

const (
	ownerBodyMarker = "OWNER-RULE-BODY-MARKER-4713"
	otherBodyMarker = "OTHER-RULE-BODY-MARKER-4714"
)

func ruleSkillText(name string) string {
	return "---\nname: " + name + "\ndescription: Owner rule " + name + "\n---\n\n" + ownerBodyMarker + "\n"
}

// rulesConfigFiles is a configuration repository with rules for acme/app, written with other
// capitals than the repository has, and rules for a repository that is not in the workspace.
func rulesConfigFiles() map[string]string {
	return validConfigFiles(map[string]string{
		"repositories/Acme/App/AGENTS.md":                      "# Rules for app\n",
		"repositories/Acme/App/skills/app-style/SKILL.md":      ruleSkillText("app-style"),
		"repositories/other/thing/skills/thing-style/SKILL.md": "---\nname: thing-style\ndescription: Owner rule thing-style\n---\n\n" + otherBodyMarker + "\n",
	})
}

func TestARepositorySkillOfTheConfigurationReachesOnlyTheBriefsOfItsRepository(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	e.agentRepo(agentFiles())
	e.configRepo(0, map[string]int{"v1": 1}, map[int]map[string]string{1: rulesConfigFiles()})
	ov := e.nameConfigRepo()
	st := e.mustState(ov, 1)
	if !st.Valid {
		t.Fatalf("the state is invalid: %+v", st.Problems)
	}
	if status, _ := e.activate(st.ID, ""); status != http.StatusOK {
		t.Fatal("activate failed")
	}

	// The state view lists the skills with the repository they belong to.
	var detail api.ConfigStateDetail
	e.must(http.StatusOK, http.MethodGet, cfgBase+"/states/"+st.ID, nil, &detail)
	got := map[string]string{}
	for _, k := range detail.Skills {
		got[k.Name] = k.Repository
	}
	if got["review"] != "" || got["app-style"] != "acme/app" || got["thing-style"] != "other/thing" || len(got) != 3 {
		t.Fatalf("skills of the state = %v", got)
	}

	// The Knowledge view shows them under the scope owner, with the source file as written.
	l := e.knowledgeList("?scope=owner")
	if itemNames(l) != "owner:app-style owner:thing-style" {
		t.Fatalf("owner items = %s", itemNames(l))
	}
	for _, i := range l.Items {
		want := map[string]string{"app-style": "acme/app", "thing-style": "other/thing"}[i.Name]
		if i.RepositoryName != want {
			t.Fatalf("%s belongs to %q, want %q", i.Name, i.RepositoryName, want)
		}
	}
	if !strings.HasSuffix(l.Items[0].SourceURL, "/repositories/Acme/App/skills/app-style/SKILL.md") {
		t.Fatalf("source url = %q", l.Items[0].SourceURL)
	}
	if all := e.knowledgeList("?kind=skill"); !strings.Contains(itemNames(all), "global:review") || !strings.Contains(itemNames(all), "owner:app-style") {
		t.Fatalf("all items = %s", itemNames(all))
	}

	item := e.newIdea("Add a route", "Add a route to the API.")
	planJob := e.job(dev)
	requireAll(t, planJob.Prompt, []string{"## Skills index", "- global:review", "- global:app-style"},
		[]string{"thing-style", ownerBodyMarker, otherBodyMarker})

	s := testSlice("a")
	s.Skills = []string{"global:app-style", "global:thing-style"}
	e.planned(dev, planJob, testPlan(s))
	d := e.state(item.ID, "waiting_owner", "plan")
	// The skill of another repository is not in the index of this one, so the plan drops it.
	if got := d.Plan.Slices[0].Skills; !slices.Equal(got, []string{"global:app-style"}) {
		t.Fatalf("plan skills = %v", got)
	}
	if !strings.Contains(d.Plan.Summary, "global:thing-style") {
		t.Fatalf("summary = %q", d.Plan.Summary)
	}
	if status := e.approve(item.ID, api.PlanApproval{Round: d.Plan.Round}); status != http.StatusOK {
		t.Fatalf("approve = %d", status)
	}
	impl := e.job(dev)
	requireAll(t, impl.Prompt, []string{"Load the skill `app-style` before you start."},
		[]string{"thing-style", ownerBodyMarker, otherBodyMarker})
	e.implemented(dev, impl, sha3)
	e.gh.setCI(sha3, github.CIResult{State: github.CIGreen})
	e.ticks(2)
	e.state(item.ID, "ready", "review")
	requireAll(t, e.job(dev).Prompt, []string{"Check the change against these.", "Load the skill `app-style`"}, []string{"thing-style"})
}

func TestTheRulesAreAContentChangeInTheDiffOfAState(t *testing.T) {
	e := newEnv(t)
	e.configRepo(0, map[string]int{"v1": 1, "v2": 2}, map[int]map[string]string{
		1: validConfigFiles(nil),
		2: rulesConfigFiles(),
	})
	ov := e.nameConfigRepo()
	if status, _ := e.activate(e.mustState(ov, 1).ID, ""); status != http.StatusOK {
		t.Fatal("activate failed")
	}
	d := e.diff(e.mustState(e.overview(), 2).ID)
	paths := map[string]string{}
	for _, f := range d.Files {
		paths[f.Path] = f.Status
	}
	for _, p := range []string{"repositories/Acme/App/AGENTS.md", "repositories/Acme/App/skills/app-style/SKILL.md", "repositories/other/thing/skills/thing-style/SKILL.md"} {
		if paths[p] != api.FileAdded {
			t.Fatalf("diff = %v", paths)
		}
	}
	// No loosening: the rules carry no tool settings.
	if len(d.Loosening) != 0 || d.LooseningToken != "" {
		t.Fatalf("loosening = %+v", d.Loosening)
	}
}

func TestAStateWithBadRulesIsInvalidAndCannotBeActivated(t *testing.T) {
	tests := []struct {
		name  string
		extra map[string]string
		msg   string
	}{
		{"a skill with the name of a global skill", map[string]string{"repositories/a/b/skills/review/SKILL.md": ruleSkillText("review")}, "already used by skills/review"},
		{"a tools directory", map[string]string{"repositories/a/b/tools/claude/settings.json": "{}"}, "per repository are not supported"},
		{"a bad owner name", map[string]string{"repositories/a b/c/AGENTS.md": "x"}, "characters other than"},
		{"large instructions", map[string]string{"repositories/a/b/AGENTS.md": strings.Repeat("x", 33<<10)}, "larger than 32 KiB"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.configRepo(0, map[string]int{"v1": 1}, map[int]map[string]string{1: validConfigFiles(tc.extra)})
			ov := e.nameConfigRepo()
			st := e.mustState(ov, 1)
			if st.Valid {
				t.Fatal("the state is valid")
			}
			var text []string
			for _, p := range st.Problems {
				text = append(text, p.Message)
			}
			if !strings.Contains(strings.Join(text, "\n"), tc.msg) {
				t.Fatalf("problems %q do not contain %q", text, tc.msg)
			}
			if status, _ := e.activate(st.ID, ""); status != http.StatusUnprocessableEntity {
				t.Fatalf("activate = %d", status)
			}
		})
	}
}

func TestTheKnowledgeSearchRefusesAnUnknownScope(t *testing.T) {
	e := newEnv(t)
	e.must(http.StatusBadRequest, http.MethodGet, "/api/v1/knowledge?scope=other", nil, nil)
	e.must(http.StatusOK, http.MethodGet, "/api/v1/knowledge?scope=owner", nil, nil)
}
