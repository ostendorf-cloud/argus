package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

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

func TestAnInstructionFileThatIsALinkCountsAndIsMarked(t *testing.T) {
	e := newEnv(t)
	repo := e.agentRepo(map[string]string{"AGENTS.md": "# Rules\n", "CLAUDE.md": linkPrefix + "AGENTS.md"})
	d := e.repoKnowledge(repo.ID)
	if !d.HasAgents || !d.HasClaude || !d.InstructionLink {
		t.Fatalf("knowledge = %+v", d.RepoKnowledge)
	}
	e.gh.editTree("acme/app", func(t *fakeRepoTree) { t.files = agentFiles() })
	if d := e.refreshKnowledge(repo.ID); d.InstructionLink || !d.HasClaude {
		t.Fatalf("regular files are marked as links: %+v", d.RepoKnowledge)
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
	if d.Error != api.RepoErrTruncated || !d.HasAgents || !d.HasLink || d.SkillCount != 3 || len(d.Skills) != 3 {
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
	if d.Error != api.RepoErrRateLimited || !d.HasAgents || review.Description != "How to review a change" {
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
	if d.Error != api.RepoErrUnexpected || d.Refreshing || !d.HasAgents {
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

// What GitHub says about a failure never reaches the index error. Only a code does, and a long
// text with multi-byte characters at any cut point neither breaks the row nor shows up.
func TestTheIndexErrorIsAFixedCodeAndUpstreamTextStaysInTheLog(t *testing.T) {
	var logged bytes.Buffer
	e := newEnv(t)
	e.srv.log = slog.New(slog.NewTextHandler(&logged, nil))
	repo := e.agentRepo(agentFiles())
	upstream := strings.Repeat("ä", 400) + " token ghp_secret"
	for _, tc := range []struct {
		err  error
		code string
	}{
		{errors.New(upstream), api.RepoErrFailed},
		{fmt.Errorf("%s: %w", upstream, github.ErrNotFound), api.RepoErrNotFound},
		{fmt.Errorf("%s: %w", upstream, github.ErrUnauthorized), api.RepoErrNotFound},
		{fmt.Errorf("%s: %w", upstream, github.ErrRateLimited), api.RepoErrRateLimited},
		{fmt.Errorf("%s: %w", upstream, ErrNoGitHubToken), api.RepoErrToken},
	} {
		e.gh.editTree("acme/app", func(t *fakeRepoTree) { t.treeErr = tc.err })
		d := e.refreshKnowledge(repo.ID)
		if d.Error != tc.code || !d.HasAgents {
			t.Errorf("error %v: index error = %q, want %q with the old marks", tc.err, d.Error, tc.code)
		}
	}
	if !strings.Contains(logged.String(), "ä") {
		t.Errorf("the detail is not in the log")
	}
	// The configuration check has fixed texts too.
	for _, err := range []error{errors.New(upstream), fmt.Errorf("%s: %w", upstream, github.ErrRateLimited)} {
		if _, text := configErrorOf(err); strings.Contains(text, "ä") || strings.Contains(text, "ghp_") || text == "" {
			t.Errorf("configErrorOf(%.20q...) = %q", err, text)
		}
	}
}

func TestCuttingTextCountsRunesAndKeepsItValid(t *testing.T) {
	// 'ä' has two bytes, so a cut by bytes at an odd count would split it.
	in := strings.Repeat("ä", 400) + "\xff" + "\x00end"
	got := capRunes(cleanText(in), 301)
	if !utf8.ValidString(got) || utf8.RuneCountInString(got) != 301 || strings.ContainsRune(got, 0) {
		t.Fatalf("capRunes = %d runes, valid %v", utf8.RuneCountInString(got), utf8.ValidString(got))
	}
	if capRunes("short", 301) != "short" {
		t.Fatal("a short text changed")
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

// linkDiff is the diff of an added link. changed makes it a modified link, whose mode stays on
// the index line.
func linkDiff(p, target string, changed bool) string {
	if changed {
		return "diff --git a/" + p + " b/" + p + "\nindex 1111111..2222222 120000\n--- a/" + p + "\n+++ b/" + p +
			"\n@@ -1 +1 @@\n-../old\n\\ No newline at end of file\n+" + target + "\n\\ No newline at end of file\n"
	}
	return newFile(p, "120000", target+"\n\\ No newline at end of file")
}

func TestOnlyTheOneLinkOfTheAgentFilesIsAccepted(t *testing.T) {
	plan := preparePaths
	for _, tc := range []struct {
		name string
		diff string
		want []string
	}{
		{"the link of the prepare item", linkDiff(".claude/skills", "../.agents/skills", false), nil},
		{"the same link, changed in place", linkDiff(".claude/skills", "../.agents/skills", true), nil},
		{"an absolute target", linkDiff(".claude/skills", "/etc", false), []string{".claude/skills"}},
		{"an absolute target, changed", linkDiff(".claude/skills", "/home/me/.ssh", true), []string{".claude/skills"}},
		{"a target that leaves the tree", linkDiff(".claude/skills", "../../outside", false), []string{".claude/skills"}},
		{"a target that leaves the tree by a detour", linkDiff(".claude/skills", "../.agents/../../x", false), []string{".claude/skills"}},
		{"another target inside the tree", linkDiff(".claude/skills", "../docs", false), []string{".claude/skills"}},
		{"another link in .agents", linkDiff(".agents/skills/x", "../../docs", false), []string{".agents/skills/x"}},
		{"a link in .claude with a planned path", linkDiff(".claude/other", "../.agents/skills", false), []string{".claude/other"}},
	} {
		var got []string
		for _, f := range agentConfigFindings(tc.diff, append([]string{".claude/other"}, plan...)) {
			if f.Check == "agent-config-link" {
				got = append(got, f.File)
				if f.Severity != precheck.SeverityRed {
					t.Errorf("%s: severity = %s", tc.name, f.Severity)
				}
			}
		}
		if strings.Join(got, " ") != strings.Join(tc.want, " ") {
			t.Errorf("%s: link findings = %v, want %v", tc.name, got, tc.want)
		}
	}
	// A link elsewhere in the tree is no agent configuration.
	if f := agentConfigFindings(linkDiff("docs/latest", "/etc", false), nil); len(f) != 0 {
		t.Errorf("a link outside agent configuration = %+v", f)
	}
	// The target of a link that a pure rename brings is not in the diff.
	rename := "diff --git a/tmp/l b/.claude/skills\nsimilarity index 100%\nrename from tmp/l\nrename to .claude/skills\n"
	if f := agentConfigFindings(rename, preparePaths); len(f) == 0 {
		t.Error("a rename to .claude/skills passed")
	}
}

func TestAPureRenameIntoTheNameOfAnInstructionFileIsChecked(t *testing.T) {
	// The plan names the file, so only the link check can find something. A pure rename shows
	// no mode, so the diff cannot say whether the file is a link.
	for _, name := range []string{"CLAUDE.md", "AGENTS.md", ".mcp.json", "sub/CLAUDE.local.md"} {
		rename := "diff --git a/tmp/l b/" + name + "\nsimilarity index 100%\nrename from tmp/l\nrename to " + name + "\n"
		got := 0
		for _, f := range agentConfigFindings(rename, []string{name}) {
			if f.Check == "agent-config-link" && f.File == name && f.Severity == precheck.SeverityRed {
				got++
			}
		}
		if got != 1 {
			t.Errorf("rename to %s: %d link findings, want 1", name, got)
		}
	}
	// A rename with a change shows the mode and is judged by it. A rename of a plain file
	// elsewhere is no configuration.
	changed := "diff --git a/tmp/l b/CLAUDE.md\nsimilarity index 90%\nrename from tmp/l\nrename to CLAUDE.md\nindex 1111111..2222222 100644\n--- a/tmp/l\n+++ b/CLAUDE.md\n@@ -1 +1,2 @@\n line\n+more\n"
	for _, f := range agentConfigFindings(changed, []string{"CLAUDE.md"}) {
		t.Errorf("a rename with a shown mode = %+v", f)
	}
	plain := "diff --git a/tmp/l b/docs/notes.md\nsimilarity index 100%\nrename from tmp/l\nrename to docs/notes.md\n"
	if f := agentConfigFindings(plain, nil); len(f) != 0 {
		t.Errorf("a rename outside agent configuration = %+v", f)
	}
}

func TestALinkUnderTheNameOfAnInstructionFileIsChecked(t *testing.T) {
	names := []string{"CLAUDE.md", "CLAUDE.local.md", "AGENTS.md", ".mcp.json", "sub/CLAUDE.md"}
	for _, name := range names {
		// The plan names the file, so only the link check can find something.
		planned := []string{name}
		for _, tc := range []struct {
			target  string
			changed bool
		}{
			{"/etc/passwd", false},
			{"/etc/passwd", true},
			{"../../outside", false},
			{"../outside", true},
			{".claude/settings.json", false},
			{".claude/settings.json", true},
			{"other.md", false},
		} {
			got := 0
			for _, f := range agentConfigFindings(linkDiff(name, tc.target, tc.changed), planned) {
				if f.Check == "agent-config-link" && f.File == name {
					got++
				}
			}
			if got != 1 {
				t.Errorf("%s -> %s (changed %v): %d link findings, want 1", name, tc.target, tc.changed, got)
			}
		}
	}
	// The one accepted case, added or changed in place, and nothing else.
	for _, name := range []string{"CLAUDE.md", "sub/CLAUDE.md"} {
		for _, changed := range []bool{false, true} {
			if f := agentConfigFindings(linkDiff(name, "AGENTS.md", changed), []string{name}); len(f) != 0 {
				t.Errorf("%s -> AGENTS.md (changed %v) = %+v", name, changed, f)
			}
		}
	}
	for _, name := range []string{"AGENTS.md", "CLAUDE.local.md", ".mcp.json"} {
		target := "CLAUDE.md"
		if name != "AGENTS.md" {
			target = "AGENTS.md"
		}
		if f := agentConfigFindings(linkDiff(name, target, false), []string{name}); len(f) != 1 || f[0].Check != "agent-config-link" {
			t.Errorf("%s -> %s = %+v, want a link finding", name, target, f)
		}
	}
	// Without the name in the plan the file is flagged as well, and a regular file is no link.
	if f := agentConfigFindings(linkDiff("CLAUDE.md", "AGENTS.md", false), nil); len(f) != 1 || f[0].Check != "agent-config" {
		t.Errorf("an unplanned accepted link = %+v", f)
	}
	if f := agentConfigFindings(newFile("CLAUDE.md", "100644", "@AGENTS.md"), []string{"CLAUDE.md"}); len(f) != 0 {
		t.Errorf("a regular CLAUDE.md = %+v", f)
	}
}

func TestThePlannedLinkNamesOnlyTheLink(t *testing.T) {
	file := newFile(".claude/skills/x/SKILL.md", "100644", "---")
	for _, tc := range []struct {
		planned []string
		want    int
	}{
		{[]string{".claude/skills"}, 1},
		{[]string{"./.claude/skills"}, 1},
		{[]string{".claude/skills/"}, 0},
		{[]string{".claude/skills/**"}, 0},
		{[]string{".claude/skills/x"}, 0},
		{[]string{".claude/skills/x/SKILL.md"}, 0},
		{preparePaths, 1},
	} {
		if got := len(agentConfigFindings(file, tc.planned)); got != tc.want {
			t.Errorf("planned %v: %d findings, want %d", tc.planned, got, tc.want)
		}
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
	// Six skills and the file docs/decisions/0001-use-go.md, which is no record and is kept with its problem.
	if len(all.Items) != 7 || len(all.Tags) != 3 || all.Tags[0] != "docs" {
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
	if n := len(e.knowledgeList("?q=%27%20%26%20%7C").Items); n != 7 {
		t.Fatalf("a query of punctuation matched %d items", n)
	}
	// The global skill of the active state, with its source in the configuration repository.
	g := e.knowledgeList("?scope=global")
	if len(g.Items) != 1 || g.Items[0].Name != "review" || g.Items[0].Version != fakeSHA(1) || g.Items[0].RepositoryID != "" ||
		g.Items[0].SourceURL != "https://github.com/acme/config/blob/"+fakeSHA(1)+"/skills/review/SKILL.md" {
		t.Fatalf("global = %+v", g.Items)
	}
	if n := len(e.knowledgeList("?scope=repository&repository_id=" + repo.ID).Items); n != 6 {
		// Five skills and the file docs/decisions/0001-use-go.md.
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
	// Decision records are a kind of their own since the records became files.
	for _, bad := range []string{"?kind=concept", "?scope=everywhere"} {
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
