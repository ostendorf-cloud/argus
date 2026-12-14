package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/github"
)

const (
	cfgRepoName = "acme/config"
	cfgBase     = "/api/v1/knowledge/config"

	// Tool settings for the loosening tests.
	settingsAllowTests  = `{"permissions": {"allow": ["Bash(go test:*)"]}}`
	settingsAllowDomain = `{"permissions": {"allow": ["Bash(go test:*)"]}, "sandbox": {"network": {"allowedDomains": ["proxy.golang.org"]}}}`
)

// configRepo sets the refs and the trees of acme/config in the fake. tags maps a tag to a
// commit number, trees maps a commit number to its files.
func (e *env) configRepo(head int, tags map[string]int, trees map[int]map[string]string) {
	e.t.Helper()
	e.gh.editConfig(cfgRepoName, func(r *fakeConfigRepo) {
		r.head = ""
		if head != 0 {
			r.head = fakeSHA(head)
		}
		r.tags = nil
		// A fixed order, so the tests do not depend on the order of a map.
		for _, name := range []string{"v1", "v2", "v3"} {
			if n, ok := tags[name]; ok {
				r.tags = append(r.tags, github.Tag{Name: name, SHA: fakeSHA(n)})
			}
		}
		r.tagsETag = ""
		for n, files := range trees {
			r.trees[fakeSHA(n)] = files
		}
	})
}

// nameConfigRepo names acme/config as the configuration repository and returns the overview.
func (e *env) nameConfigRepo() api.ConfigOverview {
	e.t.Helper()
	var ov api.ConfigOverview
	e.must(http.StatusOK, http.MethodPut, cfgBase+"/repository", api.ConfigRepositoryUpdate{Repository: cfgRepoName}, &ov)
	return ov
}

func (e *env) checkConfig() api.ConfigOverview {
	e.t.Helper()
	var ov api.ConfigOverview
	e.must(http.StatusOK, http.MethodPost, cfgBase+"/check", nil, &ov)
	return ov
}

func (e *env) overview() api.ConfigOverview {
	e.t.Helper()
	var ov api.ConfigOverview
	e.must(http.StatusOK, http.MethodGet, cfgBase, nil, &ov)
	return ov
}

// stateOf finds the state of a commit number in the candidates, the active and the previous state.
func stateOf(ov api.ConfigOverview, n int) (api.ConfigState, bool) {
	all := append([]api.ConfigState{}, ov.Candidates...)
	if ov.Active != nil {
		all = append(all, *ov.Active)
	}
	if ov.Previous != nil {
		all = append(all, *ov.Previous)
	}
	for _, s := range all {
		if s.CommitSHA == fakeSHA(n) {
			return s, true
		}
	}
	return api.ConfigState{}, false
}

func (e *env) mustState(ov api.ConfigOverview, n int) api.ConfigState {
	e.t.Helper()
	s, ok := stateOf(ov, n)
	if !ok {
		e.t.Fatalf("the overview has no state of commit %d: %+v", n, ov)
	}
	return s
}

func (e *env) diff(id string) api.ConfigDiff {
	e.t.Helper()
	var d api.ConfigDiff
	e.must(http.StatusOK, http.MethodGet, cfgBase+"/states/"+id+"/diff", nil, &d)
	return d
}

// post sends a POST as the owner and returns the status with the decoded answer, an error
// answer included.
func (e *env) post(path string, body any) (int, map[string]any) {
	e.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		e.t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, e.url+path, bytes.NewReader(raw))
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header.Set("X-Argus-CSRF", "1")
	resp, err := e.owner.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	out := map[string]any{}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

// activate confirms the pipeline changes of the state as a careful owner does, with the tokens
// of its diff. activateWith sends exactly what it is given.
func (e *env) activate(id string, token string) (int, map[string]any) {
	e.t.Helper()
	return e.activateWith(id, api.ConfigConfirm{ConfirmLoosening: token, ConfirmGates: e.diff(id).GateTokens})
}

func (e *env) activateWith(id string, c api.ConfigConfirm) (int, map[string]any) {
	e.t.Helper()
	return e.post(cfgBase+"/states/"+id+"/activate", c)
}

func (e *env) rollback(token string) (int, map[string]any) {
	e.t.Helper()
	c := api.ConfigConfirm{ConfirmLoosening: token}
	if prev := e.overview().Previous; prev != nil {
		c.ConfirmGates = e.diff(prev.ID).GateTokens
	}
	return e.rollbackWith(c)
}

func (e *env) rollbackWith(c api.ConfigConfirm) (int, map[string]any) {
	e.t.Helper()
	return e.post(cfgBase+"/rollback", c)
}

// errKey returns the key of the message of an error answer.
func errKey(out map[string]any) string {
	m, _ := out["msg"].(map[string]any)
	k, _ := m["key"].(string)
	return k
}

func (e *env) tarballs() []string {
	var out []string
	e.gh.seenConfig(cfgRepoName, func(r *fakeConfigRepo) { out = append(out, r.tarballs...) })
	return out
}

func TestTheFirstCheckFindsTheHeadAndTheTagsAndAddsTheRepository(t *testing.T) {
	e := newEnv(t)
	e.configRepo(2, map[string]int{"v1": 1}, map[int]map[string]string{
		1: validConfigFiles(nil),
		2: validConfigFiles(map[string]string{"AGENTS.md": "# Newer rules\n"}),
	})
	empty := e.overview()
	if empty.Repository != "" || empty.Active != nil || len(empty.Candidates) != 0 {
		t.Fatalf("overview before a repository is named = %+v", empty)
	}

	ov := e.nameConfigRepo()
	if ov.Repository != cfgRepoName || ov.CheckedAt == nil || ov.CheckError != "" || ov.Active != nil || len(ov.Candidates) != 2 {
		t.Fatalf("overview = %+v", ov)
	}
	tag, head := e.mustState(ov, 1), e.mustState(ov, 2)
	if !tag.Valid || tag.Untagged || tag.RefName != "v1" || tag.SkillCount != 1 || !tag.HasInstructions {
		t.Errorf("tag state = %+v", tag)
	}
	if !head.Valid || !head.Untagged || head.Refs[0].Kind != "head" || head.Refs[0].Name != "main" {
		t.Errorf("head state = %+v", head)
	}
	// The repository is one of the repositories of the workspace.
	var repos []api.Repository
	e.must(http.StatusOK, http.MethodGet, "/api/v1/repositories", nil, &repos)
	if len(repos) != 1 || repos[0].Name != cfgRepoName {
		t.Fatalf("repositories = %+v, want the configuration repository", repos)
	}
	// Nothing is active: the user decides.
	var got api.ConfigStateDetail
	e.must(http.StatusOK, http.MethodGet, cfgBase+"/states/"+tag.ID, nil, &got)
	if len(got.Skills) != 1 || got.Skills[0].Name != "review" || got.Skills[0].Tags[0] != "review" || len(got.Files) < 3 {
		t.Errorf("state detail = %+v", got)
	}
}

func TestACheckUsesTheETagAndFetchesNothingForKnownCommits(t *testing.T) {
	e := newEnv(t)
	e.configRepo(2, map[string]int{"v1": 1}, map[int]map[string]string{1: validConfigFiles(nil), 2: validConfigFiles(nil)})
	e.gh.editConfig(cfgRepoName, func(r *fakeConfigRepo) { r.tagsETag = `"tags-1"` })
	e.nameConfigRepo()
	if got := e.tarballs(); len(got) != 2 {
		t.Fatalf("first check downloaded %v, want two archives", got)
	}

	// The pass of the loop sends the ETag.
	e.clock.Add(6 * time.Minute)
	e.tick()
	e.srv.Wait()
	ov := e.overview()
	if got := e.tarballs(); len(got) != 2 {
		t.Fatalf("second check downloaded again: %v", got)
	}
	etags := func() (out []string) {
		e.gh.seenConfig(cfgRepoName, func(r *fakeConfigRepo) { out = append(out, r.tagsETagsSeen...) })
		return out
	}
	if got := etags(); len(got) != 2 || got[0] != "" || got[1] != `"tags-1"` {
		t.Fatalf("ETags sent = %q, want none first and the stored one second", got)
	}
	// The tag stays in the list although GitHub answered 304.
	if s := e.mustState(ov, 1); s.RefName != "v1" || len(s.Refs) != 1 || s.Refs[0].Kind != "tag" {
		t.Fatalf("tag state after a 304 = %+v", s)
	}

	// A tag removed from a later page leaves the first page and its ETag as they are. The
	// loop does not see it. The button reads the whole list and does.
	e.gh.editConfig(cfgRepoName, func(r *fakeConfigRepo) { r.tags = nil })
	e.clock.Add(6 * time.Minute)
	e.tick()
	e.srv.Wait()
	if s := e.mustState(e.overview(), 1); len(s.Refs) != 1 {
		t.Fatalf("the loop dropped a tag behind a 304: %+v", s)
	}
	e.checkConfig()
	if got := etags(); len(got) != 4 || got[3] != "" {
		t.Fatalf("ETags sent = %q, want the button to send none", got)
	}
	if _, ok := stateOf(e.overview(), 1); ok {
		t.Fatal("the button kept a tag that GitHub does not list any more")
	}
	e.configRepo(2, map[string]int{"v1": 1}, nil)
	e.gh.editConfig(cfgRepoName, func(r *fakeConfigRepo) { r.tagsETag = `"tags-1"` })
	e.checkConfig()

	// A new commit on the head is a new candidate, and the old head stays known.
	e.gh.editConfig(cfgRepoName, func(r *fakeConfigRepo) {
		r.head = fakeSHA(3)
		r.trees[fakeSHA(3)] = validConfigFiles(map[string]string{"AGENTS.md": "# Third\n"})
	})
	ov = e.checkConfig()
	if got := e.tarballs(); len(got) != 3 || got[2] != fakeSHA(3) {
		t.Fatalf("downloads = %v, want one more for the new head", got)
	}
	if s := e.mustState(ov, 3); !s.Untagged {
		t.Errorf("new head = %+v", s)
	}
	if _, ok := stateOf(ov, 2); ok {
		t.Error("the old head still shows as a candidate although no ref names it")
	}
}

func TestOnlyTheFirstHundredTagsAreReadAndTheOverviewSaysSo(t *testing.T) {
	e := newEnv(t)
	e.gh.editConfig(cfgRepoName, func(r *fakeConfigRepo) {
		r.tagsETag = `"many"`
		for i := range 120 {
			r.tags = append(r.tags, github.Tag{Name: fmt.Sprintf("t%03d", i), SHA: fakeSHA(1)})
		}
		r.trees[fakeSHA(1)] = validConfigFiles(nil)
	})
	ov := e.nameConfigRepo()
	if !ov.TagsTruncated || len(e.mustState(ov, 1).Refs) != github.MaxTags {
		t.Fatalf("overview = truncated %v, %d refs, want true and %d", ov.TagsTruncated, len(e.mustState(ov, 1).Refs), github.MaxTags)
	}
	// A pass of the loop with an unchanged first page keeps the note.
	e.clock.Add(6 * time.Minute)
	e.tick()
	e.srv.Wait()
	if !e.overview().TagsTruncated {
		t.Fatal("a 304 dropped the note that tags are left out")
	}
	// Fewer tags, read by the button, clear it.
	e.gh.editConfig(cfgRepoName, func(r *fakeConfigRepo) { r.tags = r.tags[:5] })
	if ov := e.checkConfig(); ov.TagsTruncated {
		t.Fatal("the note stays although all tags are read")
	}
}

func TestAnInvalidStateIsKeptWithItsProblemsAndCannotBeActivated(t *testing.T) {
	e := newEnv(t)
	e.configRepo(1, map[string]int{"v1": 2}, map[int]map[string]string{
		// No argus.yaml.
		1: validConfigFiles(map[string]string{"argus.yaml": ""}),
		// A skill with a wrong name.
		2: validConfigFiles(map[string]string{"skills/review/SKILL.md": "---\nname: other\ndescription: x\n---\nbody\n"}),
	})
	ov := e.nameConfigRepo()
	missing, wrongName := e.mustState(ov, 1), e.mustState(ov, 2)
	if missing.Valid || wrongName.Valid {
		t.Fatalf("states = %+v, %+v, want both invalid", missing, wrongName)
	}
	var text string
	for _, p := range missing.Problems {
		text += p.Message + "\n"
	}
	if !strings.Contains(text, "argus.yaml is missing") || !strings.Contains(text, "version: 1") {
		t.Errorf("the problems of a repository without argus.yaml = %q, want the file name and the line to add", text)
	}

	for _, s := range []api.ConfigState{missing, wrongName} {
		status, out := e.activate(s.ID, "")
		if status != http.StatusUnprocessableEntity || errKey(out) != "err.configStateInvalid" {
			t.Errorf("activate an invalid state = %d %v, want 422 err.configStateInvalid", status, out)
		}
		// The right token does not help: an invalid state has no loosening list at all.
		if d := e.diff(s.ID); d.LooseningToken != "" || len(d.Loosening) != 0 {
			t.Errorf("diff of an invalid state = %+v", d)
		}
		if status, _ := e.activate(s.ID, "anything"); status != http.StatusUnprocessableEntity {
			t.Errorf("activate an invalid state with a token = %d, want 422", status)
		}
	}
	if ov := e.overview(); ov.Active != nil || ov.Previous != nil {
		t.Fatalf("an invalid state became active: %+v", ov)
	}
	if status, _ := e.rollback(""); status != http.StatusConflict {
		t.Errorf("rollback without a previous state = %d, want 409", status)
	}
}

func TestAnArchiveOverTheCapIsAnInvalidState(t *testing.T) {
	e := newEnv(t)
	e.configRepo(1, nil, map[int]map[string]string{1: validConfigFiles(nil)})
	e.gh.editConfig(cfgRepoName, func(r *fakeConfigRepo) { r.failTarball = github.ErrTooLarge })
	ov := e.nameConfigRepo()
	s := e.mustState(ov, 1)
	if s.Valid || len(s.Problems) != 1 || !strings.Contains(s.Problems[0].Message, "larger than 5 MiB") {
		t.Fatalf("state = %+v", s)
	}
}

func TestAnArchiveThatGrowsOverTheCapWhileItIsReadIsAnInvalidState(t *testing.T) {
	e := newEnv(t)
	// Random bytes do not compress, so the archive passes 5 MiB as it is sent.
	noise := make([]byte, 6<<20)
	if _, err := rand.Read(noise); err != nil {
		t.Fatal(err)
	}
	e.configRepo(1, nil, map[int]map[string]string{1: validConfigFiles(map[string]string{"skills/review/noise.bin": string(noise)})})
	s := e.mustState(e.nameConfigRepo(), 1)
	if s.Valid || len(s.Problems) != 1 || !strings.Contains(s.Problems[0].Message, "larger than 5 MiB") {
		t.Fatalf("state = %+v", s)
	}
}

func TestADownloadThatFailsStoresNothingAndTheNextCheckTriesAgain(t *testing.T) {
	e := newEnv(t)
	e.configRepo(1, nil, map[int]map[string]string{1: validConfigFiles(nil)})
	e.gh.editConfig(cfgRepoName, func(r *fakeConfigRepo) { r.failTarball = errBoom })
	ov := e.nameConfigRepo()
	if len(ov.Candidates) != 0 || ov.CheckErrorKind != api.ConfigErrFailed || ov.CheckError != "GitHub did not answer, or the files could not be read" {
		t.Fatalf("overview = %+v, want no state and the error", ov)
	}
	e.gh.editConfig(cfgRepoName, func(r *fakeConfigRepo) { r.failTarball = nil })
	ov = e.checkConfig()
	if ov.CheckError != "" || len(ov.Candidates) != 1 || !ov.Candidates[0].Valid {
		t.Fatalf("overview after the repair = %+v", ov)
	}
}

func TestAMovedTagIsANewCandidateAndNeverChangesTheActiveState(t *testing.T) {
	e := newEnv(t)
	e.configRepo(0, map[string]int{"v1": 1}, map[int]map[string]string{1: validConfigFiles(nil)})
	ov := e.nameConfigRepo()
	first := e.mustState(ov, 1)
	if status, out := e.activate(first.ID, e.diff(first.ID).LooseningToken); status != http.StatusOK {
		t.Fatalf("activate = %d %v", status, out)
	}

	// The tag v1 moves to another commit.
	e.configRepo(0, map[string]int{"v1": 2}, map[int]map[string]string{2: validConfigFiles(map[string]string{"AGENTS.md": "# Moved\n"})})
	ov = e.checkConfig()
	if ov.Active == nil || ov.Active.CommitSHA != fakeSHA(1) || ov.Active.ID != first.ID {
		t.Fatalf("the active state changed with the tag: %+v", ov.Active)
	}
	if len(ov.Active.Refs) != 0 || !ov.Active.Untagged {
		t.Errorf("the active state still claims the tag: %+v", ov.Active.Refs)
	}
	if len(ov.Candidates) != 1 || ov.Candidates[0].CommitSHA != fakeSHA(2) || ov.Candidates[0].RefName != "v1" {
		t.Fatalf("candidates = %+v, want the new commit under the same tag name", ov.Candidates)
	}
	if d := e.diff(ov.Candidates[0].ID); len(d.Files) != 1 || d.Files[0].Path != "AGENTS.md" || d.Files[0].Status != api.FileChanged ||
		d.Files[0].Old != "# Rules\n\nWrite tests.\n" || d.Files[0].New != "# Moved\n" || d.Against != fakeSHA(1) {
		t.Fatalf("diff = %+v", d)
	}
}

func TestActivationNeedsTheLooseningTokenOfTheListTheOwnerSaw(t *testing.T) {
	e := newEnv(t)
	e.configRepo(0, map[string]int{"v1": 1, "v2": 2}, map[int]map[string]string{
		1: validConfigFiles(map[string]string{"tools/claude/settings.json": settingsAllowTests}),
		2: validConfigFiles(map[string]string{"tools/claude/settings.json": settingsAllowDomain}),
	})
	ov := e.nameConfigRepo()
	v1, v2 := e.mustState(ov, 1), e.mustState(ov, 2)

	// A first activation compares with the empty settings: every allow entry loosens.
	d1 := e.diff(v1.ID)
	if len(d1.Loosening) != 1 || d1.Loosening[0].Kind != "permission-allow-added" || d1.Loosening[0].Value != "Bash(go test:*)" || d1.LooseningToken == "" || d1.Against != "" {
		t.Fatalf("first diff = %+v", d1)
	}
	for _, token := range []string{"", "wrong", d1.LooseningToken + "x"} {
		status, out := e.activate(v1.ID, token)
		if status != http.StatusConflict || errKey(out) != "err.configLooseningUnconfirmed" {
			t.Fatalf("activate with token %q = %d %v, want 409 err.configLooseningUnconfirmed", token, status, out)
		}
	}
	if ov := e.overview(); ov.Active != nil {
		t.Fatalf("a refused activation changed the active state: %+v", ov.Active)
	}
	status, _ := e.activate(v1.ID, d1.LooseningToken)
	if status != http.StatusOK {
		t.Fatalf("activate with the right token = %d", status)
	}
	ov = e.overview()
	if ov.Active == nil || ov.Active.ID != v1.ID || ov.Previous != nil || len(ov.History) != 1 || ov.History[0].LooseningCount != 1 || ov.History[0].UserID == "" {
		t.Fatalf("overview after the activation = %+v", ov)
	}
	if status, _ := e.activate(v1.ID, d1.LooseningToken); status != http.StatusConflict {
		t.Errorf("activate the active state again = %d, want 409", status)
	}

	// The next state adds a network entry. The token of the first list does not pass for it.
	d2 := e.diff(v2.ID)
	if len(d2.Loosening) != 1 || d2.Loosening[0].Kind != "network-allow-added" || d2.Against != fakeSHA(1) {
		t.Fatalf("second diff = %+v", d2)
	}
	if status, out := e.activate(v2.ID, d1.LooseningToken); status != http.StatusConflict || errKey(out) != "err.configLooseningUnconfirmed" {
		t.Fatalf("activate with the token of another list = %d %v", status, out)
	}
	if status, _ := e.activate(v2.ID, d2.LooseningToken); status != http.StatusOK {
		t.Fatalf("activate with the right token = %d", status)
	}
	ov = e.overview()
	if ov.Active.ID != v2.ID || ov.Previous == nil || ov.Previous.ID != v1.ID || len(ov.History) != 2 || ov.History[0].FromCommitSHA != fakeSHA(1) {
		t.Fatalf("overview = %+v", ov)
	}
}

func TestAChangeWithoutLooseningNeedsNoToken(t *testing.T) {
	e := newEnv(t)
	e.configRepo(0, map[string]int{"v1": 1, "v2": 2}, map[int]map[string]string{
		1: validConfigFiles(nil),
		2: validConfigFiles(map[string]string{"AGENTS.md": "# Other\n"}),
	})
	ov := e.nameConfigRepo()
	if status, out := e.activate(e.mustState(ov, 1).ID, ""); status != http.StatusOK {
		t.Fatalf("first activation without settings = %d %v", status, out)
	}
	if status, out := e.activate(e.mustState(ov, 2).ID, ""); status != http.StatusOK {
		t.Fatalf("second activation = %d %v", status, out)
	}
}

func TestARollbackNeedsTheSameConfirmationInTheOtherDirection(t *testing.T) {
	e := newEnv(t)
	e.configRepo(0, map[string]int{"v1": 1, "v2": 2}, map[int]map[string]string{
		// v1 allows a command, v2 does not.
		1: validConfigFiles(map[string]string{"tools/claude/settings.json": settingsAllowTests}),
		2: validConfigFiles(nil),
	})
	ov := e.nameConfigRepo()
	v1, v2 := e.mustState(ov, 1), e.mustState(ov, 2)
	if status, _ := e.activate(v1.ID, e.diff(v1.ID).LooseningToken); status != http.StatusOK {
		t.Fatalf("activate v1 = %d", status)
	}
	// Going to v2 removes the allow entry: tighter, no token.
	if d := e.diff(v2.ID); len(d.Loosening) != 0 || d.LooseningToken != "" {
		t.Fatalf("diff of the tighter state = %+v", d)
	}
	if status, _ := e.activate(v2.ID, ""); status != http.StatusOK {
		t.Fatalf("activate v2 = %d", status)
	}

	// Back to v1 adds the allow entry again.
	back := e.diff(v1.ID)
	if len(back.Loosening) != 1 || back.LooseningToken == "" {
		t.Fatalf("diff of the rollback target = %+v", back)
	}
	for _, token := range []string{"", "wrong"} {
		if status, out := e.rollback(token); status != http.StatusConflict || errKey(out) != "err.configLooseningUnconfirmed" {
			t.Fatalf("rollback with token %q = %d %v, want 409 err.configLooseningUnconfirmed", token, status, out)
		}
	}
	if ov := e.overview(); ov.Active.ID != v2.ID {
		t.Fatalf("a refused rollback moved the pointer: %+v", ov.Active)
	}
	if status, out := e.rollback(back.LooseningToken); status != http.StatusOK {
		t.Fatalf("rollback with the token = %d %v", status, out)
	}
	ov = e.overview()
	if ov.Active.ID != v1.ID || ov.Previous == nil || ov.Previous.ID != v2.ID || ov.History[0].Kind != "rollback" {
		t.Fatalf("overview after the rollback = %+v", ov)
	}
}

func TestAHookChangeIsALooseningItemOnItsOwn(t *testing.T) {
	e := newEnv(t)
	hookSettings := `{"hooks": {"Stop": [{"matcher": "", "hooks": [{"type": "command", "command": "${ARGUS_HOOKS}/report.sh"}]}]}}`
	e.configRepo(0, map[string]int{"v1": 1, "v2": 2}, map[int]map[string]string{
		1: validConfigFiles(map[string]string{"tools/claude/settings.json": hookSettings, "tools/claude/hooks/report.sh": "#!/bin/sh\necho one\n"}),
		2: validConfigFiles(map[string]string{"tools/claude/settings.json": hookSettings, "tools/claude/hooks/report.sh": "#!/bin/sh\necho two\n"}),
	})
	ov := e.nameConfigRepo()
	v1, v2 := e.mustState(ov, 1), e.mustState(ov, 2)
	if v1.HookCount != 1 {
		t.Fatalf("hook count = %d", v1.HookCount)
	}
	d1 := e.diff(v1.ID)
	kinds := map[string]bool{}
	for _, i := range d1.Loosening {
		kinds[i.Kind] = true
	}
	if !kinds["hook-added"] || !kinds["hook-file-added"] {
		t.Fatalf("loosening of a first hook = %+v", d1.Loosening)
	}
	if status, _ := e.activate(v1.ID, ""); status != http.StatusConflict {
		t.Fatalf("activate a hook without the token = %d, want 409", status)
	}
	if status, _ := e.activate(v1.ID, d1.LooseningToken); status != http.StatusOK {
		t.Fatalf("activate a hook with the token = %d", status)
	}
	// Only the script changed. The settings are the same, and the change still needs a token.
	d2 := e.diff(v2.ID)
	got := map[string]bool{}
	for _, i := range d2.Loosening {
		got[i.Kind] = true
	}
	if !got["hook-file-changed"] || d2.LooseningToken == "" {
		t.Fatalf("loosening of a changed script = %+v", d2.Loosening)
	}
	if status, _ := e.activate(v2.ID, ""); status != http.StatusConflict {
		t.Fatalf("activate a changed script without the token = %d, want 409", status)
	}
}

func TestTheDiffShowsTextOnlyForTextFilesWithinTheCap(t *testing.T) {
	e := newEnv(t)
	big := strings.Repeat("x", 150<<10)
	e.configRepo(0, map[string]int{"v1": 1, "v2": 2}, map[int]map[string]string{
		1: validConfigFiles(nil),
		2: validConfigFiles(map[string]string{
			"tools/codex/blob.bin":   "\x00\x01\x02binary",
			"skills/review/big.txt":  big,
			"skills/review/note.txt": "plain note\n",
		}),
	})
	ov := e.nameConfigRepo()
	if s := e.mustState(ov, 2); !s.Valid {
		t.Fatalf("state = %+v", s)
	}
	if status, _ := e.activate(e.mustState(ov, 1).ID, ""); status != http.StatusOK {
		t.Fatal("activate v1 failed")
	}
	byPath := map[string]api.FileDiff{}
	for _, f := range e.diff(e.mustState(ov, 2).ID).Files {
		byPath[f.Path] = f
	}
	if f := byPath["skills/review/note.txt"]; f.Status != api.FileAdded || f.New != "plain note\n" || f.Omitted {
		t.Errorf("text file = %+v", f)
	}
	if f := byPath["tools/codex/blob.bin"]; f.Status != api.FileAdded || f.New != "" || !f.Omitted || !f.Binary {
		t.Errorf("binary file = %+v, want changed without content", f)
	}
	if f := byPath["skills/review/big.txt"]; f.Status != api.FileAdded || f.New != "" || !f.Omitted || f.Binary {
		t.Errorf("oversize file = %+v, want changed without content", f)
	}
}

func TestARepositoryTheTokenCannotReachIsRefusedAndAnActiveStateStays(t *testing.T) {
	e := newEnv(t)
	var out map[string]any
	if status := e.api(http.MethodPut, cfgBase+"/repository", api.ConfigRepositoryUpdate{Repository: "acme/hidden"}, &out); status != http.StatusUnprocessableEntity {
		t.Fatalf("name a repository that does not exist = %d, want 422", status)
	}
	if status := e.api(http.MethodPut, cfgBase+"/repository", api.ConfigRepositoryUpdate{Repository: "no-owner"}, &out); status != http.StatusBadRequest {
		t.Fatalf("name without an owner = %d, want 400", status)
	}
	if ov := e.overview(); ov.Repository != "" {
		t.Fatalf("a refused name was stored: %+v", ov)
	}

	e.configRepo(0, map[string]int{"v1": 1}, map[int]map[string]string{1: validConfigFiles(nil)})
	ov := e.nameConfigRepo()
	if status, _ := e.activate(e.mustState(ov, 1).ID, ""); status != http.StatusOK {
		t.Fatal("activate failed")
	}
	// The token loses the access.
	e.gh.editConfig(cfgRepoName, func(r *fakeConfigRepo) { r.hidden = true })
	ov = e.checkConfig()
	if ov.CheckErrorKind != api.ConfigErrUnreachable || ov.CheckError == "" || ov.Active == nil || ov.Active.CommitSHA != fakeSHA(1) {
		t.Fatalf("overview = %+v, want the error and the active state", ov)
	}
	// The pass of the loop records the same and does not crash.
	e.clock.Add(10 * time.Minute)
	e.tick()
	e.srv.Wait()
	if ov := e.overview(); ov.CheckErrorKind != api.ConfigErrUnreachable || ov.Active == nil {
		t.Fatalf("overview after a pass = %+v", ov)
	}
	// It heals when the access comes back.
	e.gh.editConfig(cfgRepoName, func(r *fakeConfigRepo) { r.hidden = false })
	if ov := e.checkConfig(); ov.CheckError != "" || ov.CheckErrorKind != "" {
		t.Fatalf("overview after the repair = %+v", ov)
	}
}

func TestRemovingTheRepositoryClearsThePointers(t *testing.T) {
	e := newEnv(t)
	e.configRepo(0, map[string]int{"v1": 1}, map[int]map[string]string{1: validConfigFiles(nil)})
	ov := e.nameConfigRepo()
	if status, _ := e.activate(e.mustState(ov, 1).ID, ""); status != http.StatusOK {
		t.Fatal("activate failed")
	}
	e.must(http.StatusNoContent, http.MethodDelete, cfgBase+"/repository", nil, nil)
	if ov := e.overview(); ov.Repository != "" || ov.Active != nil || len(ov.Candidates) != 0 {
		t.Fatalf("overview = %+v", ov)
	}
	if commit, _, _, err := e.store.ActiveKnowledge(context.Background()); err != nil || commit != "" {
		t.Fatalf("active commit = %q, %v", commit, err)
	}
	e.must(http.StatusNoContent, http.MethodDelete, cfgBase+"/repository", nil, nil)
}

func TestTheConfigurationRepositoryCannotBeRemovedUntilAnotherOneIsNamedOrTheSettingIsCleared(t *testing.T) {
	e := newEnv(t)
	e.configRepo(0, map[string]int{"v1": 1}, map[int]map[string]string{1: validConfigFiles(nil)})
	e.nameConfigRepo()
	var repos []api.Repository
	e.must(http.StatusOK, http.MethodGet, "/api/v1/repositories", nil, &repos)
	if len(repos) != 1 || repos[0].Webhook.State != api.WebhookOff {
		t.Fatalf("repositories = %+v, want the configuration repository with its webhook option", repos)
	}
	id := repos[0].ID

	req, err := http.NewRequest(http.MethodDelete, e.url+"/api/v1/repositories/"+id, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Argus-CSRF", "1")
	resp, err := e.owner.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusConflict || errKey(body) != "err.configRepoInUse" {
		t.Fatalf("remove the configuration repository = %d %v, want 409 err.configRepoInUse", resp.StatusCode, body)
	}
	e.must(http.StatusOK, http.MethodGet, "/api/v1/repositories", nil, &repos)
	if len(repos) != 1 {
		t.Fatalf("the refused removal hid the repository: %+v", repos)
	}

	// Clearing the setting frees it.
	e.must(http.StatusNoContent, http.MethodDelete, cfgBase+"/repository", nil, nil)
	e.must(http.StatusNoContent, http.MethodDelete, "/api/v1/repositories/"+id, nil, nil)
}

func TestEachRunRecordsTheCommitThatWasActive(t *testing.T) {
	e := newEnv(t)
	d := e.enrol("mac")
	item := e.newItem("First")
	first := e.job(d)
	e.finish(d, first, api.FinishRequest{Outcome: api.OutcomeCancelled})
	_ = item

	e.configRepo(0, map[string]int{"v1": 1}, map[int]map[string]string{1: validConfigFiles(nil)})
	ov := e.nameConfigRepo()
	if status, _ := e.activate(e.mustState(ov, 1).ID, ""); status != http.StatusOK {
		t.Fatal("activate failed")
	}
	e.newItem("Second")
	second := e.job(d)

	commits := map[string]string{}
	for _, r := range e.runs() {
		commits[r.ID] = r.ConfigCommit
	}
	if commits[first.RunID] != "" || commits[second.RunID] != fakeSHA(1) {
		t.Fatalf("config commits of the runs = %v, want none for the first and %s for the second", commits, fakeSHA(1))
	}
}

// runs lists the runs of every work item.
func (e *env) runs() []api.Run {
	e.t.Helper()
	var items []api.WorkItem
	e.must(http.StatusOK, http.MethodGet, "/api/v1/work-items", nil, &items)
	var out []api.Run
	for _, it := range items {
		out = append(out, e.detail(it.ID).Runs...)
	}
	return out
}

func TestTheConfigurationRoutesNeedALoginAndTheCSRFHeader(t *testing.T) {
	e := newEnv(t)
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, cfgBase},
		{http.MethodPut, cfgBase + "/repository"},
		{http.MethodDelete, cfgBase + "/repository"},
		{http.MethodPost, cfgBase + "/check"},
		{http.MethodGet, cfgBase + "/states/x"},
		{http.MethodGet, cfgBase + "/states/x/diff"},
		{http.MethodPost, cfgBase + "/states/x/activate"},
		{http.MethodPost, cfgBase + "/rollback"},
	} {
		if status := e.call(e.anon, tc.method, tc.path, api.ConfigConfirm{}, nil, nil); status != http.StatusUnauthorized {
			t.Errorf("%s %s without a session = %d, want 401", tc.method, tc.path, status)
		}
		if tc.method == http.MethodGet {
			continue
		}
		// Logged in, without the header of the other routes.
		if status := e.call(e.owner, tc.method, tc.path, api.ConfigConfirm{}, nil, nil); status != http.StatusForbidden {
			t.Errorf("%s %s without the CSRF header = %d, want 403", tc.method, tc.path, status)
		}
	}
	// An unknown state is not found.
	if status := e.api(http.MethodGet, cfgBase+"/states/nope", nil, nil); status != http.StatusNotFound {
		t.Errorf("unknown state = %d, want 404", status)
	}
	if status := e.api(http.MethodPost, cfgBase+"/states/nope/activate", api.ConfigConfirm{}, nil); status != http.StatusConflict && status != http.StatusNotFound {
		t.Errorf("activate without a configuration repository = %d", status)
	}
}

func TestTheLoopChecksEveryFiveMinutes(t *testing.T) {
	e := newEnv(t)
	e.configRepo(1, nil, map[int]map[string]string{1: validConfigFiles(nil)})
	e.nameConfigRepo()
	calls := func() (n int) {
		e.gh.seenConfig(cfgRepoName, func(r *fakeConfigRepo) { n = r.repoCalls })
		return n
	}
	base := calls()
	e.tick()
	e.srv.Wait()
	if calls() != base {
		t.Fatalf("a pass right after a check asked GitHub again")
	}
	e.clock.Add(4*time.Minute + 59*time.Second)
	e.tick()
	e.srv.Wait()
	if calls() != base {
		t.Fatalf("a pass before the five minutes asked GitHub again")
	}
	e.clock.Add(2 * time.Second)
	e.tick()
	e.srv.Wait()
	if calls() != base+1 {
		t.Fatalf("calls = %d, want %d after five minutes", calls(), base+1)
	}
}

func TestAPanicInACheckLeavesTheServerAliveAndShowsTheError(t *testing.T) {
	var logged bytes.Buffer
	e := newEnv(t)
	e.srv.log = slog.New(slog.NewTextHandler(&logged, nil))
	e.configRepo(1, nil, map[int]map[string]string{1: validConfigFiles(nil)})
	e.nameConfigRepo()
	e.gh.editConfig(cfgRepoName, func(r *fakeConfigRepo) { r.panicInRepo = true })

	// The pass of the loop starts the check in the background. The panic ends only the check.
	e.clock.Add(6 * time.Minute)
	e.tick()
	e.srv.Wait()
	ov := e.overview()
	if ov.Syncing || ov.CheckErrorKind != api.ConfigErrFailed || ov.CheckError != "the check failed unexpectedly" {
		t.Fatalf("overview after the panic = %+v", ov)
	}
	if strings.Contains(logged.String(), "secret content") || !strings.Contains(logged.String(), "panicked") {
		t.Fatalf("log = %q, want the panic named and its content left out", logged.String())
	}
	// The button path survives it too, and the flag is free for the next check.
	if ov := e.checkConfig(); ov.Syncing || ov.CheckError != "the check failed unexpectedly" {
		t.Fatalf("overview after the button = %+v", ov)
	}
	e.gh.editConfig(cfgRepoName, func(r *fakeConfigRepo) { r.panicInRepo = false })
	if ov := e.checkConfig(); ov.CheckError != "" || len(ov.Candidates) != 1 {
		t.Fatalf("overview after the repair = %+v", ov)
	}
}

func TestAFailureOfGitHubWhileNamingTheRepositoryHasAFixedText(t *testing.T) {
	var logged bytes.Buffer
	e := newEnv(t)
	e.srv.log = slog.New(slog.NewTextHandler(&logged, nil))
	e.configRepo(1, nil, map[int]map[string]string{1: validConfigFiles(nil)})
	for _, tc := range []struct {
		err    error
		status int
		key    string
	}{
		{fmt.Errorf("github: GET /repos/x: status 500: upstream detail %w", errBoom), http.StatusBadGateway, "err.githubUnreachable"},
		{fmt.Errorf("github: status 403: upstream detail %w", github.ErrRateLimited), http.StatusServiceUnavailable, "err.githubRateLimited"},
	} {
		e.gh.editConfig(cfgRepoName, func(r *fakeConfigRepo) { r.repoErr = tc.err })
		req, _ := http.NewRequest(http.MethodPut, e.url+cfgBase+"/repository", strings.NewReader(`{"repository":"`+cfgRepoName+`"}`))
		req.Header.Set("X-Argus-CSRF", "1")
		resp, err := e.owner.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var body map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&body)
		_ = resp.Body.Close()
		if resp.StatusCode != tc.status || errKey(body) != tc.key || strings.Contains(fmt.Sprint(body["error"]), "upstream detail") {
			t.Errorf("answer = %d %v, want %d %s without the upstream text", resp.StatusCode, body, tc.status, tc.key)
		}
	}
	if !strings.Contains(logged.String(), "upstream detail") {
		t.Error("the upstream text is not in the server log")
	}
}

func TestTheKindOfACheckError(t *testing.T) {
	long := errors.New(strings.Repeat("x", 500))
	for _, tc := range []struct {
		err  error
		kind string
	}{
		{ErrNoGitHubToken, api.ConfigErrToken},
		{fmt.Errorf("read: %w", github.ErrNotFound), api.ConfigErrUnreachable},
		{fmt.Errorf("read: %w", github.ErrUnauthorized), api.ConfigErrUnreachable},
		{errBoom, api.ConfigErrFailed},
		{long, api.ConfigErrFailed},
	} {
		kind, text := configErrorOf(tc.err)
		if kind != tc.kind || text == "" || len(text) > 300 || strings.Contains(text, "xxx") || strings.Contains(text, "boom") {
			t.Errorf("configErrorOf(%v) = %q, %d characters, want kind %q and a short fixed text", tc.err, kind, len(text), tc.kind)
		}
	}
}

// waitFor polls until cond holds.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestASlowGitHubDelaysNeitherTheLoopNorAnotherWorkspace(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	// The workspace of the owner has a configuration repository on which GitHub hangs.
	block, entered := make(chan struct{}), make(chan struct{}, 1)
	var once sync.Once
	release := func() { once.Do(func() { close(block) }) }
	t.Cleanup(release)
	e.gh.editConfig("acme/slow", func(r *fakeConfigRepo) {
		r.block, r.entered = block, entered
		r.head = fakeSHA(1)
		r.trees[fakeSHA(1)] = validConfigFiles(nil)
	})
	if err := e.store.SetConfigRepo(ctx, "acme/slow", ""); err != nil {
		t.Fatal(err)
	}
	// Another workspace with a healthy one.
	_, other := e.otherWorkspace()
	e.configRepo(2, nil, map[int]map[string]string{2: validConfigFiles(nil)})
	if err := other.SetConfigRepo(ctx, cfgRepoName, ""); err != nil {
		t.Fatal(err)
	}
	// And work of the owner's workspace that the pass must still do.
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
		t.Fatal("the check of the slow repository never started")
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the pass of the loop waits for the slow GitHub")
	}
	waitFor(t, "the check of the other workspace", func() bool {
		states, err := other.ListConfigStates(ctx)
		return err == nil && len(states) == 1
	})
	// The slow workspace answers its owner while the check hangs, and says so.
	if ov := e.overview(); !ov.Syncing || ov.Repository != "acme/slow" {
		t.Fatalf("overview during the hang = %+v", ov)
	}
	// Its other work goes on: the device gets the job.
	e.job(d)

	// Later passes start no second check, and the button does not wait either.
	e.clock.Add(time.Hour)
	e.tick()
	var ov api.ConfigOverview
	e.must(http.StatusOK, http.MethodPost, cfgBase+"/check", nil, &ov)
	if !ov.Syncing {
		t.Fatalf("overview after the button = %+v, want a check in progress", ov)
	}
	calls := 0
	e.gh.seenConfig("acme/slow", func(r *fakeConfigRepo) { calls = r.repoCalls })
	if calls != 1 {
		t.Fatalf("GitHub was asked %d times for the slow repository, want 1", calls)
	}

	release()
	e.srv.Wait()
	waitFor(t, "the slow check to end", func() bool { return !e.overview().Syncing })
	if ov := e.overview(); len(ov.Candidates) != 1 || ov.CheckError != "" {
		t.Fatalf("overview after the hang = %+v", ov)
	}
}
