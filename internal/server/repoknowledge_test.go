package server

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/github"
	"github.com/ostendorf-cloud/argus/internal/precheck"
)

func skillText(name, desc, tags, body string) string {
	md := ""
	if tags != "" {
		md = "metadata:\n  argus-tags: " + tags + "\n"
	}
	return "---\nname: " + name + "\ndescription: " + desc + "\n" + md + "---\n\n" + body + "\n"
}

// agentFiles is a repository with every agent file and a few skills, good and bad.
func agentFiles() map[string]string {
	return map[string]string{
		"AGENTS.md":                      "# Rules\n",
		"CLAUDE.md":                      "@AGENTS.md\n",
		".claude/skills":                 linkPrefix + "../.agents/skills",
		"docs/concept.md":                "# Concept\n\nThe goal.\n",
		"docs/decisions/0001-use-go.md":  "# Use Go\n",
		"docs/decisions/notes.txt":       "not a record",
		".agents/skills/review/SKILL.md": skillText("review", "How to review a change", "review", "Read the diff first."),
		// The name does not match the directory: a problem.
		".agents/skills/wrongname/SKILL.md": skillText("other", "x", "", "Body."),
		// SKILL.md is a link: not a skill at all.
		".agents/skills/linked/SKILL.md": linkPrefix + "../../../secrets",
		// A link next to SKILL.md: a problem, the link is not followed.
		".agents/skills/withlink/SKILL.md": skillText("withlink", "Has a link", "", "Body."),
		".agents/skills/withlink/extra":    linkPrefix + "/etc/passwd",
	}
}

// agentRepo sets the tree of acme/app, adds the repository and waits for the first read.
func (e *env) agentRepo(files map[string]string) api.Repository {
	e.t.Helper()
	e.gh.editTree("acme/app", func(t *fakeRepoTree) { t.files = files })
	r := e.repo()
	e.srv.Wait()
	return r
}

func (e *env) repoKnowledge(id string) api.RepoKnowledgeDetail {
	e.t.Helper()
	var d api.RepoKnowledgeDetail
	e.must(http.StatusOK, http.MethodGet, "/api/v1/repositories/"+id+"/knowledge", nil, &d)
	return d
}

func (e *env) refreshKnowledge(id string) api.RepoKnowledgeDetail {
	e.t.Helper()
	var d api.RepoKnowledgeDetail
	e.must(http.StatusOK, http.MethodPost, "/api/v1/repositories/"+id+"/knowledge/refresh", nil, &d)
	return d
}

func (e *env) treeStats(repo string) (trees int, etags []string, blobs []string) {
	e.gh.editTree(repo, func(t *fakeRepoTree) {
		trees, etags, blobs = t.treeCalls, append([]string(nil), t.treeETagsSeen...), append([]string(nil), t.blobCalls...)
	})
	return trees, etags, blobs
}

func skillByName(d api.RepoKnowledgeDetail, name string) (api.RepoSkill, bool) {
	for _, s := range d.Skills {
		if s.Name == name {
			return s, true
		}
	}
	return api.RepoSkill{}, false
}

func TestAddingARepositoryIndexesItsAgentFiles(t *testing.T) {
	e := newEnv(t)
	repo := e.agentRepo(agentFiles())
	d := e.repoKnowledge(repo.ID)
	if !d.Indexed || d.Error != "" || !d.HasAgents || !d.HasClaude || !d.HasLink || d.HeadSHA != fakeSHA(1000) || d.Refreshing {
		t.Fatalf("knowledge = %+v", d.RepoKnowledge)
	}
	// Three skill directories hold a SKILL.md that is a file. The fourth has a link as SKILL.md and is no skill.
	if d.SkillCount != 3 || d.SkillIssues != 2 || len(d.Skills) != 3 {
		t.Fatalf("skills = %+v", d.Skills)
	}
	if _, ok := skillByName(d, "linked"); ok {
		t.Fatalf("a SKILL.md that is a link was indexed: %+v", d.Skills)
	}
	review, _ := skillByName(d, "review")
	if review.Problem != "" || review.Description != "How to review a change" || len(review.Tags) != 1 || review.Tags[0] != "review" ||
		review.SourceURL != "https://github.com/acme/app/blob/"+fakeSHA(1000)+"/.agents/skills/review/SKILL.md" {
		t.Fatalf("review = %+v", review)
	}
	if wrong, _ := skillByName(d, "wrongname"); !strings.Contains(wrong.Problem, "name must equal the directory name") {
		t.Fatalf("wrongname = %+v", wrong)
	}
	if link, _ := skillByName(d, "withlink"); !strings.Contains(link.Problem, "link") {
		t.Fatalf("withlink = %+v", link)
	}
	// The concept and the decision records are stored for later changes.
	k, err := e.store.GetRepoKnowledge(context.Background(), repo.ID)
	if err != nil || k.ConceptText != "# Concept\n\nThe goal.\n" || k.ConceptBlob == "" || len(k.DecisionBlobs) != 1 ||
		k.DecisionBlobs["docs/decisions/0001-use-go.md"] == "" {
		t.Fatalf("stored = %+v, %v", k, err)
	}
	// The list of repositories carries the marks.
	var repos []api.Repository
	e.must(http.StatusOK, http.MethodGet, "/api/v1/repositories", nil, &repos)
	if len(repos) != 1 || !repos[0].Knowledge.HasLink || repos[0].Knowledge.SkillCount != 3 {
		t.Fatalf("repositories = %+v", repos)
	}
}

func TestARepositoryWithoutAgentFilesShowsNothingAndNeverActs(t *testing.T) {
	e := newEnv(t)
	repo := e.agentRepo(map[string]string{"README.md": "# x"})
	d := e.repoKnowledge(repo.ID)
	if !d.Indexed || d.HasAgents || d.HasClaude || d.HasLink || d.SkillCount != 0 || d.PrepareOpen {
		t.Fatalf("knowledge = %+v", d.RepoKnowledge)
	}
	// Argus makes no work item by itself.
	var items []api.WorkItem
	e.must(http.StatusOK, http.MethodGet, "/api/v1/work-items?state=all", nil, &items)
	if len(items) != 0 {
		t.Fatalf("work items = %+v", items)
	}
}

func TestARefreshWithUnchangedBlobsMakesNoBlobCall(t *testing.T) {
	e := newEnv(t)
	repo := e.agentRepo(agentFiles())
	_, _, blobs := e.treeStats("acme/app")
	if len(blobs) == 0 {
		t.Fatal("the first read fetched no blob")
	}

	// The button ignores the ETag and reads the tree again. No blob changed, so no blob is read.
	trees, _, _ := e.treeStats("acme/app")
	e.refreshKnowledge(repo.ID)
	trees2, etags, blobs2 := e.treeStats("acme/app")
	if trees2 != trees+1 || etags[len(etags)-1] != "" || len(blobs2) != len(blobs) {
		t.Fatalf("after the button: trees %d -> %d, etags %v, blobs %d -> %d", trees, trees2, etags, len(blobs), len(blobs2))
	}

	// The loop asks with the ETag, GitHub answers 304, and nothing else is read.
	e.clock.Add(16 * time.Minute)
	e.tick()
	e.srv.Wait()
	trees3, etags, blobs3 := e.treeStats("acme/app")
	if trees3 != trees2+1 || etags[len(etags)-1] == "" || len(blobs3) != len(blobs) {
		t.Fatalf("after the loop: trees %d -> %d, etags %v, blobs %d -> %d", trees2, trees3, etags, len(blobs), len(blobs3))
	}
	if d := e.repoKnowledge(repo.ID); d.SkillCount != 3 || d.Error != "" {
		t.Fatalf("knowledge after a 304 = %+v", d.RepoKnowledge)
	}

	// One changed skill costs one blob.
	files := agentFiles()
	files[".agents/skills/review/SKILL.md"] = skillText("review", "How to review a change", "review", "Read the diff twice.")
	e.gh.editTree("acme/app", func(t *fakeRepoTree) { t.files = files })
	e.refreshKnowledge(repo.ID)
	_, _, blobs4 := e.treeStats("acme/app")
	if len(blobs4) != len(blobs)+1 || blobs4[len(blobs4)-1] != blobSHAOf(files[".agents/skills/review/SKILL.md"]) {
		t.Fatalf("blobs after one change = %d, want %d", len(blobs4), len(blobs)+1)
	}
}

func TestTheLoopReadsEveryFifteenMinutes(t *testing.T) {
	e := newEnv(t)
	e.agentRepo(agentFiles())
	trees := func() int { n, _, _ := e.treeStats("acme/app"); return n }
	base := trees()
	e.tick()
	e.srv.Wait()
	e.clock.Add(14*time.Minute + 59*time.Second)
	e.tick()
	e.srv.Wait()
	if trees() != base {
		t.Fatalf("the loop asked GitHub before the 15 minutes")
	}
	e.clock.Add(2 * time.Second)
	e.tick()
	e.srv.Wait()
	if trees() != base+1 {
		t.Fatalf("trees = %d, want %d after 15 minutes", trees(), base+1)
	}
}

func TestATruncatedTreeKeepsTheOldRowsAndShowsAnError(t *testing.T) {
	e := newEnv(t)
	repo := e.agentRepo(agentFiles())
	e.gh.editTree("acme/app", func(t *fakeRepoTree) {
		t.truncated = true
		t.files = map[string]string{"README.md": "# x"}
	})
	d := e.refreshKnowledge(repo.ID)
	if !strings.Contains(d.Error, "too many files") || !d.HasAgents || !d.HasLink || d.SkillCount != 3 || len(d.Skills) != 3 {
		t.Fatalf("knowledge after a truncated tree = %+v", d)
	}
	// The error clears with the next good read.
	e.gh.editTree("acme/app", func(t *fakeRepoTree) { t.truncated = false })
	d = e.refreshKnowledge(repo.ID)
	if d.Error != "" || d.HasAgents || d.SkillCount != 0 {
		t.Fatalf("knowledge after the repair = %+v", d)
	}
}

func TestAFailureWhileReadingABlobStoresNothing(t *testing.T) {
	e := newEnv(t)
	repo := e.agentRepo(agentFiles())
	files := agentFiles()
	delete(files, "AGENTS.md")
	files[".agents/skills/review/SKILL.md"] = skillText("review", "Changed", "review", "New body.")
	e.gh.editTree("acme/app", func(t *fakeRepoTree) { t.files, t.blobErr = files, github.ErrRateLimited })
	d := e.refreshKnowledge(repo.ID)
	review, _ := skillByName(d, "review")
	if d.Error == "" || !d.HasAgents || review.Description != "How to review a change" {
		t.Fatalf("knowledge after a failed blob = %+v, review %+v", d.RepoKnowledge, review)
	}
	e.gh.editTree("acme/app", func(t *fakeRepoTree) { t.blobErr = nil })
	d = e.refreshKnowledge(repo.ID)
	review, _ = skillByName(d, "review")
	if d.Error != "" || d.HasAgents || review.Description != "Changed" {
		t.Fatalf("knowledge after the repair = %+v, review %+v", d.RepoKnowledge, review)
	}
}

func TestASkillThatIsTooLargeIsIndexedWithAProblemAndFetchedNever(t *testing.T) {
	e := newEnv(t)
	files := map[string]string{".agents/skills/big/SKILL.md": skillText("big", "Big", "", strings.Repeat("x", 70<<10))}
	repo := e.agentRepo(files)
	_, _, blobs := e.treeStats("acme/app")
	d := e.repoKnowledge(repo.ID)
	big, _ := skillByName(d, "big")
	if len(blobs) != 0 || !strings.Contains(big.Problem, "larger than 64 KiB") || big.Description != "" {
		t.Fatalf("big = %+v, blobs %v", big, blobs)
	}
}

func TestAPanicWhileReadingLeavesTheServerAliveAndSaysSo(t *testing.T) {
	var logged bytes.Buffer
	e := newEnv(t)
	e.srv.log = slog.New(slog.NewTextHandler(&logged, nil))
	repo := e.agentRepo(agentFiles())
	e.gh.editTree("acme/app", func(t *fakeRepoTree) { t.panicInTree = true })
	d := e.refreshKnowledge(repo.ID)
	if d.Error != "the read failed unexpectedly" || d.Refreshing || !d.HasAgents {
		t.Fatalf("knowledge after the panic = %+v", d)
	}
	if strings.Contains(logged.String(), "secret content") || !strings.Contains(logged.String(), "panicked") {
		t.Fatalf("log = %q, want the panic named and its content left out", logged.String())
	}
	e.gh.editTree("acme/app", func(t *fakeRepoTree) { t.panicInTree = false })
	if d := e.refreshKnowledge(repo.ID); d.Error != "" {
		t.Fatalf("knowledge after the repair = %+v", d)
	}
}

func TestASlowGitHubForARepositoryBlocksNeitherTheLoopNorAnotherWorkspace(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	block, entered := make(chan struct{}), make(chan struct{}, 1)
	var once sync.Once
	release := func() { once.Do(func() { close(block) }) }
	t.Cleanup(release)
	slow, err := e.store.CreateRepository(ctx, "acme/slow")
	if err != nil {
		t.Fatal(err)
	}
	e.gh.editTree("acme/slow", func(t *fakeRepoTree) { t.block, t.entered, t.files = block, entered, agentFiles() })
	_, other := e.otherWorkspace()
	healthy, err := other.CreateRepository(ctx, "acme/healthy")
	if err != nil {
		t.Fatal(err)
	}
	e.gh.editTree("acme/healthy", func(t *fakeRepoTree) { t.files = agentFiles() })
	d := e.enrol("mac")
	e.newItem("Work during the hang")

	done := make(chan struct{})
	go func() {
		e.tick()
		close(done)
	}()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the read of the slow repository never started")
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the pass of the loop waits for the slow GitHub")
	}
	waitFor(t, "the read of the other workspace", func() bool {
		k, err := other.GetRepoKnowledge(ctx, healthy)
		return err == nil && k.RefreshedAt != nil && k.HasAgentsMD
	})
	// The owner is answered while the read hangs, and sees it.
	if got := e.repoKnowledge(slow); !got.Refreshing || got.Indexed {
		t.Fatalf("knowledge during the hang = %+v", got.RepoKnowledge)
	}
	// Its other work goes on: the device gets the job.
	e.job(d)
	// Later passes and the button start no second read and do not wait.
	e.clock.Add(time.Hour)
	e.tick()
	if got := e.refreshKnowledge(slow); !got.Refreshing {
		t.Fatalf("knowledge after the button = %+v", got.RepoKnowledge)
	}
	if trees, _, _ := e.treeStats("acme/slow"); trees != 1 {
		t.Fatalf("GitHub was asked %d times for the slow repository, want 1", trees)
	}
	release()
	e.srv.Wait()
	waitFor(t, "the slow read to end", func() bool { return !e.repoKnowledge(slow).Refreshing })
	if got := e.repoKnowledge(slow); !got.Indexed || got.Error != "" || got.SkillCount != 3 {
		t.Fatalf("knowledge after the hang = %+v", got.RepoKnowledge)
	}
}

func TestAMergeReadsTheFilesOfTheRepositoryAgain(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	repo := e.agentRepo(map[string]string{"README.md": "# x"})
	if d := e.repoKnowledge(repo.ID); d.HasAgents {
		t.Fatalf("knowledge = %+v", d.RepoKnowledge)
	}
	item, review := e.toReview(dev, "Merge it", sha1)
	e.finish(dev, review, api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: sha1,
		Result: api.RunResult{Summary: "fine", Verdict: "approve"}})
	// The merge of the pull request adds the files. Less than 15 minutes pass.
	files := agentFiles()
	e.gh.editTree("acme/app", func(t *fakeRepoTree) { t.files = files })
	e.ticks(6)
	e.state(item.ID, "done", "merge")
	e.srv.Wait()
	if d := e.repoKnowledge(repo.ID); !d.HasAgents || d.SkillCount != 3 {
		t.Fatalf("knowledge after the merge = %+v", d.RepoKnowledge)
	}
}

// ---- prepare ------------------------------------------------------------------------

func (e *env) prepare(id string) (int, map[string]any, api.WorkItem) {
	e.t.Helper()
	var item api.WorkItem
	status, body := e.post("/api/v1/repositories/"+id+"/prepare", nil)
	if status == http.StatusOK {
		e.must(http.StatusOK, http.MethodGet, "/api/v1/work-items/"+body["id"].(string), nil, &item)
	}
	return status, body, item
}

func TestPrepareMakesOneReadySliceThatAddsTheAgentFiles(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	repo := e.agentRepo(map[string]string{"README.md": "# x"})

	status, _, item := e.prepare(repo.ID)
	if status != http.StatusOK || item.Phase != "ready" || item.NextStep != "implement" || item.Title != "Add the agent files" ||
		item.CommitType != "chore" || item.BranchSlug != "agent-files" || item.RepositoryID != repo.ID {
		t.Fatalf("prepare = %d %+v", status, item)
	}
	detail := e.detail(item.ID)
	if strings.Join(detail.PlannedPaths, " ") != "AGENTS.md CLAUDE.md .claude/skills .agents/skills" || detail.Body != prepareBrief {
		t.Fatalf("detail = %+v", detail)
	}
	for _, want := range []string{"150 lines", "`@AGENTS.md`", ".gitkeep", "ln -s ../.agents/skills .claude/skills", "Do not invent a rule"} {
		if !strings.Contains(prepareBrief, want) {
			t.Errorf("the brief lacks %q", want)
		}
	}
	if k := e.repoKnowledge(repo.ID); !k.PrepareOpen {
		t.Fatalf("knowledge = %+v", k.RepoKnowledge)
	}
	// A second click while the item is open is a conflict, with the message key the web app shows.
	status, body, _ := e.prepare(repo.ID)
	msg, _ := body["msg"].(map[string]any)
	if status != http.StatusConflict || msg["key"] != "err.prepareOpen" {
		t.Fatalf("second prepare = %d %v", status, body)
	}
	// The runner gets the item like any ready slice.
	job := e.job(dev)
	if job.Branch != "chore/agent-files" || job.CommitType != "chore" || !strings.Contains(job.Prompt, "Add the agent files") ||
		!strings.Contains(job.Prompt, "AGENTS.md") {
		t.Fatalf("job = %+v", job)
	}
	// Once the item is cancelled, the owner can ask again.
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+item.ID+"/cancel", nil, nil)
	if status, _, again := e.prepare(repo.ID); status != http.StatusOK || again.ID == item.ID {
		t.Fatalf("prepare after the cancel = %d %+v", status, again)
	}
}

func TestPrepareIsRefusedWhenEveryAgentFileExists(t *testing.T) {
	e := newEnv(t)
	repo := e.agentRepo(agentFiles())
	status, body, _ := e.prepare(repo.ID)
	msg, _ := body["msg"].(map[string]any)
	if status != http.StatusConflict || msg["key"] != "err.prepareComplete" {
		t.Fatalf("prepare = %d %v", status, body)
	}
	// An unknown repository is not found, and the route needs the CSRF header.
	if status, _ := e.post("/api/v1/repositories/nope/prepare", nil); status != http.StatusNotFound {
		t.Fatalf("prepare of an unknown repository = %d", status)
	}
}

// newFile is the diff of a new file with the given mode, content and extra header lines.
func newFile(p, mode, content string) string {
	d := "diff --git a/" + p + " b/" + p + "\nnew file mode " + mode + "\nindex 0000000..1111111\n"
	if content == "" {
		return d
	}
	return d + "--- /dev/null\n+++ b/" + p + "\n@@ -0,0 +1 @@\n+" + content + "\n"
}

func TestThePrepareItemPassesThePreChecks(t *testing.T) {
	diff := newFile("AGENTS.md", "100644", "# Rules") + newFile("CLAUDE.md", "100644", "@AGENTS.md") +
		newFile(".agents/skills/.gitkeep", "100644", "") +
		newFile(".claude/skills", "120000", "../.agents/skills\n\\ No newline at end of file")
	if f := agentConfigFindings(diff, preparePaths); len(f) != 0 {
		t.Fatalf("agent configuration findings = %+v", f)
	}
	report := precheck.CheckRaw(diff, precheck.Plan{Paths: preparePaths, Limits: core.DefaultLimits()})
	if report.Gate != core.GateGreen {
		t.Fatalf("pre-check = %+v", report)
	}
	// Without the plan naming them, every one of these files is flagged, the new directory too.
	f := agentConfigFindings(diff, []string{"internal/foo"})
	if len(f) != 4 {
		t.Fatalf("findings without the planned paths = %+v", f)
	}
	// A file next to the planned ones is outside the plan and flagged by the scope check.
	extra := diff + newFile("src/main.go", "100644", "package main")
	if r := precheck.CheckRaw(extra, precheck.Plan{Paths: preparePaths, Limits: core.DefaultLimits()}); r.Gate != core.GateRed {
		t.Fatalf("pre-check with an extra file = %+v", r)
	}
	// A skill the prepare item did not name is a skill the plan names only through its directory.
	skill := newFile(".agents/skills/x/SKILL.md", "100644", "---")
	if f := agentConfigFindings(skill, preparePaths); len(f) != 0 {
		t.Fatalf("a file below the planned .agents/skills directory = %+v", f)
	}
}

// ---- the search ---------------------------------------------------------------------

func (e *env) knowledgeList(query string) api.KnowledgeList {
	e.t.Helper()
	var l api.KnowledgeList
	e.must(http.StatusOK, http.MethodGet, "/api/v1/knowledge"+query, nil, &l)
	return l
}

func itemNames(l api.KnowledgeList) string {
	var out []string
	for _, i := range l.Items {
		out = append(out, i.Scope+":"+i.Name)
	}
	return strings.Join(out, " ")
}

func TestTheKnowledgeSearchCoversTheActiveStateAndEveryRepository(t *testing.T) {
	e := newEnv(t)
	files := agentFiles()
	files[".agents/skills/terraform-style/SKILL.md"] = skillText("terraform-style", "Format infrastructure files", "infra", "Run the formatter.")
	files[".agents/skills/release-notes/SKILL.md"] = skillText("release-notes", "Write release notes", "docs", "Mention terraform changes. terraform terraform.")
	repo := e.agentRepo(files)
	e.configRepo(1, nil, map[int]map[string]string{1: validConfigFiles(nil)})
	ov := e.nameConfigRepo()
	st := e.mustState(ov, 1)
	e.must(http.StatusOK, http.MethodPost, cfgBase+"/states/"+st.ID+"/activate", nil, nil)

	all := e.knowledgeList("")
	if len(all.Items) != 6 || len(all.Tags) != 3 || all.Tags[0] != "docs" {
		t.Fatalf("all = %s, tags %v", itemNames(all), all.Tags)
	}
	// A name hit comes before a body hit.
	l := e.knowledgeList("?q=terraform")
	if names := itemNames(l); names != "repository:terraform-style repository:release-notes" {
		t.Fatalf("terraform = %s", names)
	}
	top := l.Items[0]
	if top.Kind != "skill" || top.RepositoryID != repo.ID || top.RepositoryName != "acme/app" || top.Version != fakeSHA(1000) ||
		top.SourceURL != "https://github.com/acme/app/blob/"+fakeSHA(1000)+"/.agents/skills/terraform-style/SKILL.md" ||
		len(top.Tags) != 1 || top.Tags[0] != "infra" {
		t.Fatalf("top = %+v", top)
	}
	// A word start finds the word, text is never query syntax.
	if names := itemNames(e.knowledgeList("?q=terra")); !strings.Contains(names, "repository:terraform-style") {
		t.Fatalf("prefix = %s", names)
	}
	if names := itemNames(e.knowledgeList("?q=terraform%27%20%26%20%7C%20!%28%3A*")); names != "repository:terraform-style repository:release-notes" {
		t.Fatalf("query syntax changed the search: %s", names)
	}
	// A query without a word is no filter.
	if n := len(e.knowledgeList("?q=%27%20%26%20%7C").Items); n != 6 {
		t.Fatalf("a query of punctuation matched %d items", n)
	}
	// The global skill of the active state, with its source in the configuration repository.
	g := e.knowledgeList("?scope=global")
	if len(g.Items) != 1 || g.Items[0].Name != "review" || g.Items[0].Version != fakeSHA(1) || g.Items[0].RepositoryID != "" ||
		g.Items[0].SourceURL != "https://github.com/acme/config/blob/"+fakeSHA(1)+"/skills/review/SKILL.md" {
		t.Fatalf("global = %+v", g.Items)
	}
	if n := len(e.knowledgeList("?scope=repository&repository_id=" + repo.ID).Items); n != 5 {
		t.Fatalf("repository filter = %d", n)
	}
	if names := itemNames(e.knowledgeList("?tag=review")); names != "global:review repository:review" {
		t.Fatalf("tag review = %s", names)
	}
	// A skill with a problem is listed with it.
	p := e.knowledgeList("?q=wrongname")
	if len(p.Items) != 1 || !strings.Contains(p.Items[0].Problem, "directory name") {
		t.Fatalf("problem = %+v", p.Items)
	}
	for _, bad := range []string{"?kind=decision", "?scope=everywhere"} {
		if status := e.call(e.owner, http.MethodGet, "/api/v1/knowledge"+bad, nil, nil, nil); status != http.StatusBadRequest {
			t.Errorf("GET %s = %d, want 400", bad, status)
		}
	}
	if e.knowledgeList("?kind=skill").Items == nil {
		t.Error("kind=skill must be accepted")
	}
	// Removing the repository takes its skills out of the search.
	e.must(http.StatusNoContent, http.MethodDelete, "/api/v1/repositories/"+repo.ID, nil, nil)
	if n := len(e.knowledgeList("").Items); n != 1 {
		t.Fatalf("items after the removal = %d", n)
	}
}

func TestKnowledgeRoutesNeedALogin(t *testing.T) {
	e := newEnv(t)
	for _, p := range []string{"/api/v1/knowledge", "/api/v1/repositories/x/knowledge"} {
		if status := e.call(e.anon, http.MethodGet, p, nil, nil, nil); status != http.StatusUnauthorized {
			t.Errorf("GET %s without a session = %d", p, status)
		}
	}
	for _, p := range []string{"/api/v1/repositories/x/prepare", "/api/v1/repositories/x/knowledge/refresh"} {
		if status := e.call(e.anon, http.MethodPost, p, nil, nil, nil); status != http.StatusUnauthorized {
			t.Errorf("POST %s without a session = %d", p, status)
		}
	}
}
