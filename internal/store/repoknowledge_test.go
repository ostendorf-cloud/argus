package store

import (
	"errors"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/core"
)

func skillRow(name, description, body string, tags ...string) RepoSkill {
	return RepoSkill{Name: name, Path: ".agents/skills/" + name + "/SKILL.md", BlobSHA: "blob-" + name, Description: description,
		Tags: tags, Body: body}
}

func names(rows []KnowledgeRow) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Scope+":"+r.Name)
	}
	return out
}

func TestSearchRanksANameHitBeforeABodyHit(t *testing.T) {
	d := newTestDB(t)
	s := d.Workspace(DefaultWorkspaceID)
	ctx := t.Context()
	repo, err := s.CreateRepository(ctx, "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	// The body of the first skill names terraform three times. The name of the second one is terraform-style.
	err = s.ReplaceRepoKnowledge(ctx, repo, RepoKnowledgeWrite{HeadSHA: cfgSHA(9), At: time.Now()}, []RepoSkill{
		skillRow("a-release-notes", "How to write release notes", "terraform terraform terraform", "docs"),
		skillRow("terraform-style", "Format files", "Run the formatter.", "infra"),
		skillRow("tag-only", "Unrelated", "nothing", "terraform"),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	// A global skill with the word in its description comes in the middle.
	if err := s.SetConfigRepo(ctx, "acme/config", ""); err != nil {
		t.Fatal(err)
	}
	st := newState(1, true, tagRef("v1"))
	st.Skills = []ConfigSkill{{Name: "global-plan", Description: "Plan terraform changes", Body: "x", Tags: []string{"infra"}}}
	state, _, err := s.UpsertConfigState(ctx, "acme/config", st)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ActivateConfigState(ctx, ConfigActivateParams{StateID: state.ID, Kind: ConfigActivate, At: time.Now()}); err != nil {
		t.Fatal(err)
	}

	rows, err := s.ListKnowledge(ctx, KnowledgeFilter{Query: "terraform:*"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"repository:terraform-style", "global:global-plan", "repository:tag-only", "repository:a-release-notes"}
	if got := names(rows); len(got) != 4 || got[0] != want[0] {
		t.Fatalf("hits = %v, want the name hit first: %v", got, want)
	}
	// The body hit is the last of the four.
	if got := names(rows); got[3] != want[3] {
		t.Fatalf("hits = %v, want the body hit last", got)
	}
	// A prefix finds the word, a second word narrows the result.
	if rows, _ := s.ListKnowledge(ctx, KnowledgeFilter{Query: "terra:*"}); len(rows) != 4 {
		t.Fatalf("prefix hits = %v", names(rows))
	}
	if rows, _ := s.ListKnowledge(ctx, KnowledgeFilter{Query: "terra:* & format:*"}); len(rows) != 1 || rows[0].Name != "terraform-style" {
		t.Fatalf("two words = %v", names(rows))
	}
	// The filters.
	for _, tc := range []struct {
		name string
		f    KnowledgeFilter
		want int
	}{
		{"no filter", KnowledgeFilter{}, 4},
		{"global", KnowledgeFilter{Scope: "global"}, 1},
		{"repository", KnowledgeFilter{Scope: "repository"}, 3},
		{"this repository", KnowledgeFilter{RepositoryID: repo}, 3},
		{"another repository", KnowledgeFilter{RepositoryID: "nope"}, 0},
		{"tag infra", KnowledgeFilter{Tag: "infra"}, 2},
		{"tag and scope", KnowledgeFilter{Tag: "infra", Scope: "global"}, 1},
	} {
		got, err := s.ListKnowledge(ctx, tc.f)
		if err != nil || len(got) != tc.want {
			t.Errorf("%s: %v, %v, want %d rows", tc.name, names(got), err, tc.want)
		}
	}
	tags, err := s.KnowledgeTags(ctx)
	if err != nil || len(tags) != 3 || tags[0] != "docs" || tags[2] != "terraform" {
		t.Fatalf("tags = %v, %v", tags, err)
	}
	// The source repository and the version tell where a global skill and a repository skill come from.
	rows, _ = s.ListKnowledge(ctx, KnowledgeFilter{Query: "global:*"})
	if len(rows) != 1 || rows[0].SourceRepository != "acme/config" || rows[0].Version != cfgSHA(1) || rows[0].Path != "skills/global-plan/SKILL.md" {
		t.Fatalf("global row = %+v", rows)
	}
	rows, _ = s.ListKnowledge(ctx, KnowledgeFilter{Query: "terraform:* & style:*"})
	if len(rows) != 1 || rows[0].SourceRepository != "acme/app" || rows[0].Version != cfgSHA(9) || rows[0].Path != ".agents/skills/terraform-style/SKILL.md" {
		t.Fatalf("repository row = %+v", rows)
	}
}

func TestTheSkillIndexOfARepositoryLeavesOutASkillWithAProblem(t *testing.T) {
	d := newTestDB(t)
	s := d.Workspace(DefaultWorkspaceID)
	ctx := t.Context()
	repo, _ := s.CreateRepository(ctx, "acme/app")
	good := skillRow("good", "A good skill", "b1")
	bad := skillRow("broken", "A broken skill", "b2")
	bad.Problem = "the file is larger than 64 KiB"
	w := RepoKnowledgeWrite{HeadSHA: cfgSHA(1), At: time.Now()}
	if err := s.ReplaceRepoKnowledge(ctx, repo, w, []RepoSkill{bad, good}, nil); err != nil {
		t.Fatal(err)
	}
	index, err := s.RepoSkillIndex(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(index) != 1 || index[0].Name != "good" {
		t.Fatalf("index = %+v, want only the skill without a problem", index)
	}
	if all, _ := s.RepoSkills(ctx, repo); len(all) != 2 {
		t.Fatalf("the broken skill must stay stored, skills = %+v", all)
	}
}

func TestAReplaceKeepsOnlyTheNewSkillsAndACheckKeepsTheRows(t *testing.T) {
	d := newTestDB(t)
	s := d.Workspace(DefaultWorkspaceID)
	ctx := t.Context()
	repo, _ := s.CreateRepository(ctx, "acme/app")
	k, err := s.GetRepoKnowledge(ctx, repo)
	if err != nil || k.RefreshedAt != nil || k.SkillCount != 0 {
		t.Fatalf("before the first read = %+v, %v", k, err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	w := RepoKnowledgeWrite{HeadSHA: cfgSHA(1), TreeETag: `"e1"`, HasAgentsMD: true, HasSkillsLink: true, ConceptBlob: "cb",
		ConceptText: "# Concept", DecisionBlobs: map[string]string{"docs/decisions/0001-a.md": "b1"}, At: now}
	bad := skillRow("broken", "d", "")
	bad.Problem = "the file is larger than 64 KiB"
	if err := s.ReplaceRepoKnowledge(ctx, repo, w, []RepoSkill{skillRow("one", "d", "b"), bad}, nil); err != nil {
		t.Fatal(err)
	}
	k, _ = s.GetRepoKnowledge(ctx, repo)
	if k.SkillCount != 2 || k.ProblemCount != 1 || !k.HasAgentsMD || k.HasClaudeMD || !k.HasSkillsLink || k.ConceptText != "# Concept" ||
		k.DecisionBlobs["docs/decisions/0001-a.md"] != "b1" || k.TreeETag != `"e1"` || k.RefreshedAt == nil {
		t.Fatalf("after the first read = %+v", k)
	}
	// A failed read keeps rows and ETag and sets the error. A good check clears the error.
	if err := s.RecordRepoCheck(ctx, repo, RepoCheck{At: now.Add(time.Minute), Err: "GitHub did not answer"}); err != nil {
		t.Fatal(err)
	}
	k, _ = s.GetRepoKnowledge(ctx, repo)
	if k.Error != "GitHub did not answer" || k.SkillCount != 2 || k.TreeETag != `"e1"` || !k.HasAgentsMD {
		t.Fatalf("after a failed read = %+v", k)
	}
	if err := s.RecordRepoCheck(ctx, repo, RepoCheck{At: now.Add(2 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if k, _ = s.GetRepoKnowledge(ctx, repo); k.Error != "" {
		t.Fatalf("after a good check = %+v", k)
	}
	// A second read with fewer skills drops the others.
	if err := s.ReplaceRepoKnowledge(ctx, repo, w, []RepoSkill{skillRow("two", "d", "b")}, nil); err != nil {
		t.Fatal(err)
	}
	if skills, _ := s.RepoSkills(ctx, repo); len(skills) != 1 || skills[0].Name != "two" {
		t.Fatalf("skills = %+v", skills)
	}
	// Due for a read: the repository was read two minutes after `now`.
	due, err := s.RepositoriesDueForKnowledge(ctx, now.Add(time.Hour))
	if err != nil || len(due) != 1 {
		t.Fatalf("due = %+v, %v", due, err)
	}
	if due, _ = s.RepositoriesDueForKnowledge(ctx, now.Add(-time.Hour)); len(due) != 0 {
		t.Fatalf("due long ago = %+v", due)
	}
	// Removing the repository drops its index, and a repository that is gone is not found.
	if err := s.RemoveRepository(ctx, repo); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetRepoKnowledge(ctx, repo); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetRepoKnowledge after the removal = %v", err)
	}
	if err := s.ReplaceRepoKnowledge(ctx, repo, w, nil, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ReplaceRepoKnowledge after the removal = %v", err)
	}
	if err := s.RecordRepoCheck(ctx, repo, RepoCheck{At: now}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("RecordRepoCheck after the removal = %v", err)
	}
}

func TestOnlyOneOpenItemPerOriginAndRepository(t *testing.T) {
	d := newTestDB(t)
	s := d.Workspace(DefaultWorkspaceID)
	ctx := t.Context()
	a, _ := s.CreateRepository(ctx, "acme/a")
	b, _ := s.CreateRepository(ctx, "acme/b")
	prepare := func(repo, slug string) (WorkItemInfo, error) {
		return s.CreateOriginWorkItem(ctx, core.WorkItem{RepositoryID: repo, Title: "Add the agent files", Phase: core.PhaseReady,
			Next: core.StepImplement, PlannedPaths: []string{"AGENTS.md"}}, "brief", Naming{CommitType: "chore", BranchSlug: slug}, "prepare")
	}
	first, err := prepare(a, "agent-files")
	if err != nil || first.CommitType != "chore" || first.BranchSlug != "agent-files" || first.Body != "brief" {
		t.Fatalf("first = %+v, %v", first, err)
	}
	if _, err := prepare(a, "agent-files"); !errors.Is(err, ErrOriginOpen) {
		t.Fatalf("second item of the same repository = %v, want ErrOriginOpen", err)
	}
	if _, err := prepare(b, "agent-files"); err != nil {
		t.Fatalf("item of another repository = %v", err)
	}
	if open, _ := s.OpenOriginWorkItem(ctx, a, "prepare"); !open {
		t.Fatal("the open item is not found")
	}
	if open, _ := s.OpenOriginWorkItem(ctx, a, "other"); open {
		t.Fatal("another origin is found")
	}
	// A finished item frees the origin.
	if _, err := s.pool.Exec(ctx, `UPDATE work_item SET phase = 'cancelled' WHERE id = $1`, first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := prepare(a, "agent-files-2"); err != nil {
		t.Fatalf("item after the first was cancelled = %v", err)
	}
}
