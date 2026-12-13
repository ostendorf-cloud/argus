//go:build unix

package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/knowledge"
)

func record(number int, slug string) string {
	return knowledge.RenderRecord(knowledge.Record{Number: number, Slug: slug, Title: "Title " + slug, Status: knowledge.StatusAccepted,
		Date: "2026-12-08", Context: "Context.", Decision: "Decision of " + slug + ".", Consequences: "Consequences."})
}

// twoRepositories is a configuration repository with global content and rules for two
// repositories, one with an upper case name and one that starts with a dot.
func twoRepositories() map[string]string {
	return map[string]string{
		"AGENTS.md":                                             "# Owner rules\n",
		"skills/alpha/SKILL.md":                                 skillText("alpha"),
		"decisions/0001-global.md":                              record(1, "global-rule"),
		"repositories/Acme/Widget/AGENTS.md":                    "Widget rules.\n",
		"repositories/Acme/Widget/skills/widget-rules/SKILL.md": skillText("widget-rules"),
		"repositories/Acme/Widget/decisions/0001-use-tabs.md":   record(1, "use-tabs"),
		"repositories/other/Tool/AGENTS.md":                     "Tool rules.\n",
		"repositories/other/Tool/skills/tool-rules/SKILL.md":    skillText("tool-rules"),
		"repositories/other/Tool/decisions/0001-tool-rule.md":   record(1, "tool-rule"),
		"repositories/acme/.github/skills/dot-rules/SKILL.md":   skillText("dot-rules"),
		"repositories/acme/.github/AGENTS.md":                   "Dot rules.\n",
	}
}

func (e *env) loadBundle(files map[string]string, n int) *loadedBundle {
	e.t.Helper()
	raw, ref := buildKnowledge(e.t, commitN(n), files)
	return e.loadRaw(raw, ref)
}

func (e *env) loadRaw(raw []byte, ref api.KnowledgeRef) *loadedBundle {
	e.t.Helper()
	e.serve(ref.Hash, raw)
	l, unpin, err := e.runner.fetchBundle(context.Background(), &ref)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(unpin)
	return l
}

// legacyInstall puts the configuration directory in the state an older runner left: every
// skill of the bundle in skills/, the CLAUDE.md and a marker that lists them.
func (e *env) legacyInstall(raw []byte, ref api.KnowledgeRef) *loadedBundle {
	e.t.Helper()
	l := e.loadRaw(raw, ref)
	cfg := e.runner.configDir
	m := installMarker{Version: markerVersion, Hash: ref.Hash, Commit: ref.Commit, Complete: true}
	for _, sk := range l.b.Skills {
		ms := markerSkill{Name: sk.Name}
		for _, f := range sk.Files {
			rel := "skills/" + sk.Name + "/" + f.Path
			if err := mkdirStrict(cfg, filepath.ToSlash(filepath.Dir(rel))); err != nil {
				e.t.Fatal(err)
			}
			if err := writeNew(filepath.Join(cfg, filepath.FromSlash(rel)), f.Content, f.Mode); err != nil {
				e.t.Fatal(err)
			}
			ms.Files = append(ms.Files, f.Path)
		}
		slices.Sort(ms.Files)
		m.Skills = append(m.Skills, ms)
	}
	if md := claudeMD(l.b); md != nil {
		if err := writeNew(filepath.Join(cfg, "CLAUDE.md"), md, 0o644); err != nil {
			e.t.Fatal(err)
		}
		sum := sha256.Sum256(md)
		m.ClaudeMD = []string{hex.EncodeToString(sum[:])}
	}
	if err := writeMarker(cfg, m); err != nil {
		e.t.Fatal(err)
	}
	return l
}

func skillNames(skills []api.BundleSkill) []string {
	var out []string
	for _, sk := range skills {
		out = append(out, sk.Name)
	}
	slices.Sort(out)
	return out
}

func TestASessionSelectsTheSkillsOfItsRepositoryOnly(t *testing.T) {
	e := newEnv(t, "approve")
	l := e.loadBundle(twoRepositories(), 1)
	widget := knowledge.RuleRecordSkillName("acme/widget")
	tool := knowledge.RuleRecordSkillName("other/tool")
	for _, tc := range []struct {
		repository string
		want       []string
	}{
		// The key is lower case, so the case of the job does not matter.
		{"acme/widget", []string{"alpha", knowledge.ReservedSkillName, "widget-rules", widget}},
		{"ACME/Widget", []string{"alpha", knowledge.ReservedSkillName, "widget-rules", widget}},
		{"other/tool", []string{"alpha", knowledge.ReservedSkillName, "tool-rules", tool}},
		// A name with a leading dot is a valid key.
		{"Acme/.GitHub", []string{"alpha", knowledge.ReservedSkillName, "dot-rules"}},
		// A repository without rules and a name that is no pair get the global skills only.
		{"nobody/nothing", []string{"alpha", knowledge.ReservedSkillName}},
		{"not-a-pair", []string{"alpha", knowledge.ReservedSkillName}},
		{"", []string{"alpha", knowledge.ReservedSkillName}},
	} {
		want := slices.Clone(tc.want)
		slices.Sort(want)
		if got := skillNames(skillsOfRepository(l.b, tc.repository)); !slices.Equal(got, want) {
			t.Errorf("%q: skills = %v, want %v", tc.repository, got, want)
		}
	}
}

func TestTheSkillsDirectoryHoldsNothingOfAnotherRepository(t *testing.T) {
	e := newEnv(t, "approve")
	l := e.loadBundle(twoRepositories(), 1)
	s, err := e.runner.buildRunSkills("run-a", l, "Acme/Widget")
	if err != nil {
		t.Fatal(err)
	}
	if s.Dir != filepath.Join(e.state, runSkillsDirName, "run-a") {
		t.Fatalf("dir = %s", s.Dir)
	}
	joined := strings.Join(tree(t, s.Dir), "\n")
	for _, want := range []string{".claude-plugin/plugin.json 644", "skills/alpha/SKILL.md 644", "skills/widget-rules/SKILL.md 644",
		"skills/" + knowledge.ReservedSkillName + "/SKILL.md 644", "skills/" + knowledge.RuleRecordSkillName("acme/widget") + "/SKILL.md 644"} {
		if !strings.Contains(joined, want) {
			t.Errorf("the directory lacks %s:\n%s", want, joined)
		}
	}
	// No name, path or text of the other repositories is anywhere in the directory.
	for _, banned := range []string{"tool-rules", "dot-rules", knowledge.RuleRecordSkillName("other/tool"), "tool-rule", "Tool rules", "Dot rules"} {
		_ = filepath.WalkDir(s.Dir, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if strings.Contains(path, banned) {
				t.Errorf("%s names %q", path, banned)
			}
			if d.Type().IsRegular() {
				if b, _ := os.ReadFile(path); strings.Contains(string(b), banned) {
					t.Errorf("%s holds %q", path, banned)
				}
			}
			return nil
		})
	}
	// The record skill of the global records holds no record of the repository.
	b, err := os.ReadFile(filepath.Join(s.Dir, "skills", knowledge.ReservedSkillName, "SKILL.md"))
	if err != nil || strings.Contains(string(b), "use-tabs") {
		t.Fatalf("global record skill: %v, %s", err, b)
	}
	if err := verifyRunSkills(s); err != nil {
		t.Fatal(err)
	}
	// The directory is checked against the bundle: a change, a link and a new file fail.
	skill := filepath.Join(s.Dir, "skills", "alpha", "SKILL.md")
	if err := os.WriteFile(skill, []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := verifyRunSkills(s); err == nil || !strings.Contains(err.Error(), "differs") {
		t.Fatalf("a changed file passed: %v", err)
	}
	if err := os.Remove(skill); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/passwd", skill); err != nil {
		t.Fatal(err)
	}
	if err := verifyRunSkills(s); err == nil || !strings.Contains(err.Error(), "symbolic link") {
		t.Fatalf("a link passed: %v", err)
	}
	_ = os.Remove(skill)
	if err := verifyRunSkills(s); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("a missing file passed: %v", err)
	}
}

func TestTwoRunsAtOnceDoNotShareADirectory(t *testing.T) {
	e := newEnv(t, "approve")
	l := e.loadBundle(twoRepositories(), 1)
	repos := map[string]string{"run-a": "acme/widget", "run-b": "other/tool"}
	built := map[string]runSkills{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for run, repo := range repos {
		wg.Go(func() {
			s, err := e.runner.buildRunSkills(run, l, repo)
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			built[run] = s
			mu.Unlock()
		})
	}
	wg.Wait()
	a, b := built["run-a"], built["run-b"]
	if a.Dir == "" || b.Dir == "" || a.Dir == b.Dir {
		t.Fatalf("dirs = %q, %q", a.Dir, b.Dir)
	}
	if !slices.Contains(a.Names, "widget-rules") || slices.Contains(a.Names, "tool-rules") ||
		!slices.Contains(b.Names, "tool-rules") || slices.Contains(b.Names, "widget-rules") {
		t.Fatalf("names = %v, %v", a.Names, b.Names)
	}
	// The end of one run leaves the other one alone.
	e.runner.removeRunSkills("run-a")
	if _, err := os.Lstat(a.Dir); err == nil {
		t.Fatal("the directory of the first run is still there")
	}
	if err := verifyRunSkills(b); err != nil {
		t.Fatal(err)
	}
	e.runner.removeRunSkills("run-b")
	e.runner.removeRunSkills("run-b")
	if entries, err := os.ReadDir(RunSkillsRoot(e.state)); err != nil || len(entries) != 0 {
		t.Fatalf("left over: %v, %v", entries, err)
	}
}

func TestARunWithoutSkillsGetsNoDirectoryAndAStaleOneIsReplaced(t *testing.T) {
	e := newEnv(t, "approve")
	stale := filepath.Join(RunSkillsRoot(e.state), "run-x")
	writeFile(t, filepath.Join(stale, "skills", "old", "SKILL.md"), "old")
	s, err := e.runner.buildRunSkills("run-x", nil, "acme/widget")
	if err != nil || s.Dir != "" || len(s.pluginDirs()) != 0 {
		t.Fatalf("skills = %+v, %v", s, err)
	}
	if _, err := os.Lstat(stale); err == nil {
		t.Fatal("the stale directory of the run stayed")
	}
	l := e.loadBundle(twoRepositories(), 1)
	writeFile(t, filepath.Join(stale, "skills", "old", "SKILL.md"), "old")
	if s, err = e.runner.buildRunSkills("run-x", l, "acme/widget"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(stale, "skills", "old")); err == nil {
		t.Fatal("a file of the stale directory stayed")
	}
	if len(s.pluginDirs()) != 1 {
		t.Fatalf("plugin dirs = %v", s.pluginDirs())
	}
}

func TestACleanStartRemovesWhatACrashLeft(t *testing.T) {
	e := newEnv(t, "approve")
	l := e.loadBundle(twoRepositories(), 1)
	if _, err := e.runner.buildRunSkills("run-a", l, "acme/widget"); err != nil {
		t.Fatal(err)
	}
	if err := e.runner.cleanStart(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(RunSkillsRoot(e.state)); err == nil {
		t.Fatal("the skills of a crashed run are still readable")
	}
}

func TestOnlyDirectoriesBelowTheRootAreRemoved(t *testing.T) {
	e := newEnv(t, "approve")
	for _, path := range []string{"", RunSkillsRoot(e.state), filepath.Dir(RunSkillsRoot(e.state)), filepath.Join(RunSkillsRoot(e.state), "..", "work")} {
		if err := e.runner.removeBelowRunSkillsRoot(path); err == nil {
			t.Errorf("%q was accepted", path)
		}
	}
}

func TestTheSettingsOpenOnlyTheSkillsOfTheRun(t *testing.T) {
	e := newEnv(t, "approve")
	l := e.loadBundle(twoRepositories(), 1)
	own, err := e.runner.buildRunSkills("run-a", l, "acme/widget")
	if err != nil {
		t.Fatal(err)
	}
	other, err := e.runner.buildRunSkills("run-b", l, "other/tool")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := e.runner.sessionSettingsFor(l, filepath.Join(e.state, "work", "run-a"), "", nil, own.Dir)
	if err != nil {
		t.Fatal(err)
	}
	var s settingsOut
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		t.Fatal(err)
	}
	fs := s.Sandbox.Filesystem
	for _, p := range resolved(own.Dir) {
		if !slices.Contains(fs.AllowRead, p) || !slices.Contains(s.Permissions.Allow, "Read(/"+filepath.ToSlash(p)+"/**)") {
			t.Errorf("the run may not read %s", p)
		}
	}
	for _, p := range resolved(other.Dir) {
		if slices.Contains(fs.AllowRead, p) || slices.Contains(s.Permissions.Allow, "Read(/"+filepath.ToSlash(p)+"/**)") {
			t.Errorf("the run may read %s", p)
		}
	}
	// The directory of the other run is denied, for the sandbox and the tools. The root is not.
	for _, p := range resolved(other.Dir) {
		if !slices.Contains(fs.DenyRead, p) || !slices.Contains(fs.DenyWrite, p) ||
			!slices.Contains(s.Permissions.Deny, "Read(/"+filepath.ToSlash(p)+"/**)") ||
			!slices.Contains(s.Permissions.Deny, "Edit(/"+filepath.ToSlash(p)+"/**)") {
			t.Errorf("the skills of the other run %s are not denied", p)
		}
	}
	for _, p := range resolved(RunSkillsRoot(e.state)) {
		if slices.Contains(fs.DenyRead, p) || slices.Contains(fs.DenyWrite, p) {
			t.Errorf("the root %s is denied", p)
		}
	}
	for _, p := range resolved(e.runner.knowledgeRoot()) {
		if !slices.Contains(fs.DenyRead, p) || !slices.Contains(s.Permissions.Deny, "Read(/"+filepath.ToSlash(p)+"/**)") {
			t.Errorf("the bundle store %s is readable", p)
		}
	}
	// The transcripts of other sessions lie in the configuration directory.
	for _, name := range []string{"projects", "sessions"} {
		if p := filepath.Join(e.runner.configDir, name); !slices.Contains(fs.DenyRead, p) {
			t.Errorf("%s is readable", p)
		}
	}
}

// denyPath returns the path a deny entry names, or "" for an entry that names none.
func denyPath(rule string) string {
	for _, prefix := range []string{"Read(/", "Edit(/", "Write(/"} {
		if rest, ok := strings.CutPrefix(rule, prefix); ok {
			p := strings.TrimSuffix(strings.TrimSuffix(rest, ")"), "/**")
			return strings.TrimSuffix(p, "/")
		}
	}
	return ""
}

// No deny entry of any kind is the skills directory of the run or one of its ancestors, with a
// state directory that holds a space, a character outside ASCII and a symbolic link. A narrow
// allow entry then never depends on how the sandbox orders it against a wide deny entry.
func TestNoDenyEntryLiesAboveTheSkillsOfTheRun(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "target")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(base, "my state ü")
	if err := os.Symlink(target, state); err != nil {
		t.Fatal(err)
	}
	r := &Runner{opts: Options{Dir: state}, configDir: filepath.Join(state, "claude"),
		log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	b := api.KnowledgeBundle{Version: api.KnowledgeBundleVersion, Skills: []api.BundleSkill{
		{Name: "alpha", Files: []api.BundleFile{fileOf(skillText("alpha"), 0o644, "SKILL.md")}},
		{Name: "rules", Repository: "acme/widget", Files: []api.BundleFile{fileOf(skillText("rules"), 0o644, "SKILL.md")}},
	}}
	l := &loadedBundle{b: b, dir: filepath.Join(state, "knowledge", strings.Repeat("a", 64))}
	for _, id := range []string{"run-a", "run-b", "run-c"} {
		if _, err := r.buildRunSkills(id, l, "acme/widget"); err != nil {
			t.Fatal(err)
		}
	}
	own := r.runSkillsJobDir("run-a")
	raw, err := r.sessionSettingsFor(l, filepath.Join(state, "work", "run-a"), "", nil, own)
	if err != nil {
		t.Fatal(err)
	}
	var s settingsOut
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		t.Fatal(err)
	}
	entries := slices.Concat(s.Sandbox.Filesystem.DenyRead, s.Sandbox.Filesystem.DenyWrite)
	for _, rule := range s.Permissions.Deny {
		if p := denyPath(rule); p != "" {
			entries = append(entries, p)
		}
	}
	// The files of the run are named too, in both spellings of the state directory.
	targets := resolved(own)
	targets = append(targets, resolved(filepath.Join(own, "skills", "alpha", "SKILL.md"))...)
	for _, e := range entries {
		for _, tg := range targets {
			if within(tg, e) {
				t.Errorf("the deny entry %s lies above or is %s", e, tg)
			}
		}
	}
	// The other runs are denied one by one, in both spellings.
	for _, id := range []string{"run-b", "run-c"} {
		for _, p := range resolved(r.runSkillsJobDir(id)) {
			if !slices.Contains(s.Sandbox.Filesystem.DenyRead, p) {
				t.Errorf("the skills of %s are readable at %s", id, p)
			}
		}
	}
}

func TestASessionLoadsTheSkillsOfItsRepositoryAndTheDirectoryIsGoneAfterTheJob(t *testing.T) {
	e := newEnv(t, "approve")
	job := e.knowledgeJob(twoRepositories(), 1)
	job.Prompt = "- Load the skill `widget-rules` before you start.\n- Load the skill `tool-rules` before you start.\n- Load the skill `ghost` before you start.\n"
	fin := e.runJob(job)
	if fin.Outcome != api.OutcomeSucceeded {
		t.Fatalf("outcome = %s: %s", fin.Outcome, fin.Error)
	}
	files := e.read(filepath.Join(e.fakeDir, "pluginfiles"))
	for _, want := range []string{"./skills/widget-rules/SKILL.md", "./skills/alpha/SKILL.md", "./.claude-plugin/plugin.json"} {
		if !strings.Contains(files, want+"\n") {
			t.Errorf("the session did not find %s:\n%s", want, files)
		}
	}
	for _, banned := range []string{"tool-rules", "dot-rules", "tool"} {
		if strings.Contains(files, banned) {
			t.Errorf("the session found %q:\n%s", banned, files)
		}
	}
	args := e.read(filepath.Join(e.fakeDir, "args"))
	plugin := strings.TrimSpace(e.read(filepath.Join(e.fakeDir, "plugindir")))
	if !strings.Contains(args, "--plugin-dir\n"+plugin+"\n") || !within(plugin, RunSkillsRoot(e.state)) {
		t.Fatalf("args = %s", args)
	}
	// Nothing of the bundle lies in the configuration directory of the sessions: it is shared.
	if got := strings.Join(e.installedByTheSession(), " "); got != ".argus-knowledge.json CLAUDE.md" {
		t.Fatalf("the session found %q in its configuration directory", got)
	}
	// The instructions name what is installed and what the brief names without it.
	text := e.read(filepath.Join(e.fakeDir, "instructions"))
	for _, want := range []string{"| `widget-rules` | `argus:widget-rules` |", "| `alpha` | `argus:alpha` |", "| `ghost` | not installed", "| `tool-rules` | not installed", "always means the name from this table", "Widget rules."} {
		if !strings.Contains(text, want) {
			t.Errorf("the instructions lack %q:\n%s", want, text)
		}
	}
	for _, banned := range []string{"Tool rules", "Dot rules", "argus:tool-rules", "use-tabs\n"} {
		if strings.Contains(text, banned) {
			t.Errorf("the instructions hold %q:\n%s", banned, text)
		}
	}
	// The settings of the job deny the store and the root.
	_, after, _ := strings.Cut(args, "--settings\n")
	line, _, _ := strings.Cut(after, "\n")
	var s settingsOut
	if err := json.Unmarshal([]byte(line), &s); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(s.Sandbox.Filesystem.DenyRead, e.runner.knowledgeRoot()) || !slices.Contains(s.Sandbox.Filesystem.AllowRead, plugin) {
		t.Fatalf("settings: %s", line)
	}
	if _, err := os.Lstat(plugin); err == nil {
		t.Fatal("the skills directory is still there after the job")
	}
	e.checkClean()
}

func TestTheSkillsDirectoryIsGoneAfterAFailedJobToo(t *testing.T) {
	e := newEnv(t, "no-verdict")
	fin := e.runJob(e.knowledgeJob(twoRepositories(), 1))
	if fin.Outcome != api.OutcomeFailed {
		t.Fatalf("outcome = %s", fin.Outcome)
	}
	if entries, _ := os.ReadDir(RunSkillsRoot(e.state)); len(entries) != 0 {
		t.Fatalf("left over: %v", entries)
	}
}

func TestAJobWithoutKnowledgeHasNoSkillsDirectory(t *testing.T) {
	e := newEnv(t, "approve")
	job := e.job(stepReview)
	job.Prompt = "- Load the skill `ghost` before you start.\n"
	if fin := e.runJob(job); fin.Outcome != api.OutcomeSucceeded {
		t.Fatalf("%s: %s", fin.Outcome, fin.Error)
	}
	if strings.Contains(e.read(filepath.Join(e.fakeDir, "args")), "--plugin-dir") {
		t.Fatal("a session without skills got a plugin directory")
	}
	if text := e.read(filepath.Join(e.fakeDir, "instructions")); !strings.Contains(text, "| `ghost` | not installed") || strings.Contains(text, "argus:") {
		t.Fatalf("instructions:\n%s", text)
	}
}

func TestTheSkillsOfAnOlderVersionAreRemovedOnceAtTheStart(t *testing.T) {
	e := newEnv(t, "approve")
	cfg := e.runner.configDir
	// What an older runner left: two skills and the marker that lists them.
	m := installMarker{Version: markerVersion, Hash: strings.Repeat("a", 64), Complete: true,
		Skills: []markerSkill{{Name: "alpha", Files: []string{"SKILL.md"}}, {Name: "beta", Files: []string{"SKILL.md", "ref/a.md"}}}}
	for _, p := range []string{"alpha/SKILL.md", "beta/SKILL.md", "beta/ref/a.md"} {
		writeFile(t, filepath.Join(cfg, "skills", filepath.FromSlash(p)), "old")
	}
	writeFile(t, filepath.Join(cfg, ".credentials.json"), "login")
	if err := writeMarker(cfg, m); err != nil {
		t.Fatal(err)
	}
	if err := removeLegacySkills(cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(cfg, "skills")); err == nil {
		t.Fatal("the old skills stayed")
	}
	if _, err := os.Lstat(filepath.Join(cfg, ".credentials.json")); err != nil {
		t.Fatal("the removal touched the login")
	}
	if got, err := readMarker(cfg); err != nil || len(got.Skills) != 0 || got.Hash != m.Hash {
		t.Fatalf("marker = %+v, %v", got, err)
	}
	// A second start finds nothing to do.
	if err := removeLegacySkills(cfg); err != nil {
		t.Fatal(err)
	}
}

func TestTheRemovalOfOldSkillsKeepsWhatItDidNotWrite(t *testing.T) {
	e := newEnv(t, "approve")
	cfg := e.runner.configDir
	m := installMarker{Version: markerVersion, Complete: true, Skills: []markerSkill{{Name: "alpha", Files: []string{"SKILL.md"}}}}
	writeFile(t, filepath.Join(cfg, "skills", "alpha", "SKILL.md"), "old")
	writeFile(t, filepath.Join(cfg, "skills", "synced", "SKILL.md"), "foreign")
	writeFile(t, filepath.Join(cfg, "skills", "alpha", "mine.md"), "foreign")
	if err := writeMarker(cfg, m); err != nil {
		t.Fatal(err)
	}
	err := removeLegacySkills(cfg)
	var fe *foreignError
	if !errors.As(err, &fe) {
		t.Fatalf("err = %v", err)
	}
	for _, p := range []string{"alpha/SKILL.md", "synced/SKILL.md", "alpha/mine.md"} {
		if _, err := os.Lstat(filepath.Join(cfg, "skills", filepath.FromSlash(p))); err != nil {
			t.Errorf("%s was removed: %v", p, err)
		}
	}
	// A link in place of a skill directory is never followed.
	outside := filepath.Join(t.TempDir(), "outside")
	writeFile(t, filepath.Join(outside, "SKILL.md"), "keep")
	if err := os.RemoveAll(filepath.Join(cfg, "skills")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(cfg, "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(cfg, "skills", "alpha")); err != nil {
		t.Fatal(err)
	}
	if err := removeLegacySkills(cfg); err == nil {
		t.Fatal("a link passed")
	}
	if b, _ := os.ReadFile(filepath.Join(outside, "SKILL.md")); string(b) != "keep" {
		t.Fatal("the removal followed a link")
	}
}

func TestTheFirstInstallRemovesSkillsOfAnOlderVersionToo(t *testing.T) {
	e := newEnv(t, "approve")
	cfg := e.runner.configDir
	writeFile(t, filepath.Join(cfg, "skills", "alpha", "SKILL.md"), "old")
	if err := writeMarker(cfg, installMarker{Version: markerVersion, Hash: strings.Repeat("a", 64), Complete: true,
		Skills: []markerSkill{{Name: "alpha", Files: []string{"SKILL.md"}}}}); err != nil {
		t.Fatal(err)
	}
	e.install(buildKnowledge(t, commitN(1), twoSkills))
	if _, err := os.Lstat(filepath.Join(cfg, "skills")); err == nil {
		t.Fatal("the install left the old skills or wrote new ones")
	}
}

// Every place where the server tells a session to load a skill, as the format string of the
// server and as a line that it produces.
var loadWordings = []struct {
	name, file, format, line, skill string
}{
	{"step brief", "skillbrief.go", "- Load the skill `%s` before you start.\\n", "- Load the skill `widget-rules` before you start.\n", "widget-rules"},
	{"record of a repository", "recordbrief.go", "- Load the skill `%s` and read record %04d (%s: %s).\\n", "- Load the skill `argus-decisions-0123456789` and read record 0001 (owner ADR-0001: Use tabs).\n", "argus-decisions-0123456789"},
	{"global records", "recordbrief.go", "- Load the skill `%s` and read record %04d (%s: %s).\\n", "- Load the skill `argus-decisions` and read record 0002 (ADR-0002: Language).\n", "argus-decisions"},
}

func TestEveryWordingOfTheServerThatLoadsASkillIsParsed(t *testing.T) {
	for _, w := range loadWordings {
		t.Run(w.name, func(t *testing.T) {
			// The wording is still what the server writes. A change there fails this test.
			src, err := os.ReadFile(filepath.Join("..", "server", w.file))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(src), w.format) {
				t.Fatalf("%s no longer holds %q: update namedSkills and this table", w.file, w.format)
			}
			if got := namedSkills("The brief.\n\n" + w.line); len(got) != 1 || got[0] != w.skill {
				t.Fatalf("names = %v, want %s", got, w.skill)
			}
			// Not installed, so the table says so. Installed, so the table maps the name.
			if got := skillInstructions(runSkills{}, w.line); !strings.Contains(got, "| `"+w.skill+"` | not installed") {
				t.Fatalf("instructions:\n%s", got)
			}
			if got := skillInstructions(runSkills{Names: []string{w.skill}}, w.line); !strings.Contains(got, "| `"+w.skill+"` | `argus:"+w.skill+"` |") || strings.Contains(got, "not installed") {
				t.Fatalf("instructions:\n%s", got)
			}
		})
	}
}

func TestTheInstructionsNameWhatIsInstalledAndWhatIsMissing(t *testing.T) {
	s := runSkills{Names: []string{"alpha", "beta"}}
	prompt := "x\n- Load the skill `beta` before you start.\n- Load the skill `gamma` before you start.\n- Load the skill `gamma` before you start.\n"
	got := skillInstructions(s, prompt)
	want := "# Skills of this run\n\n" +
		"These skills are installed for this repository and no others. The brief and the skills name a skill by its plain name. " +
		"The session loads it under the name in the second column. A skill name in the brief or in a skill always means the name from this table.\n\n" +
		"| Name in the brief | Name to load |\n|---|---|\n" +
		"| `alpha` | `argus:alpha` |\n| `beta` | `argus:beta` |\n| `gamma` | not installed for this repository, it is missing |\n\n" +
		"The brief names skills that are not installed for this repository. Work without them and say so in your report.\n"
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	if got := skillInstructions(runSkills{}, "no skills here"); got != "" {
		t.Fatalf("got %q", got)
	}
	if got := namedSkills("Read `.agents/skills/x/SKILL.md` before you start. Load the skill `Bad Name` before you start."); len(got) != 0 {
		t.Fatalf("names = %v", got)
	}
}
