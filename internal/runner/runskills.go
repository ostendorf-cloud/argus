package runner

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/knowledge"
)

// The skills of a session. The bundle holds the skills of every repository the owner keeps
// rules for, and a session of one repository must not read those of another. So the runner
// builds a directory of its own for each run, from the verified bundle in memory:
//
//	<state>/runskills/<run id>/.claude-plugin/plugin.json
//	<state>/runskills/<run id>/skills/<name>/...
//
// The directory holds the global skills, the generated global record skill, and for the
// repository of the job its own rule skills and its generated record skill. The session loads
// it with --plugin-dir, so a skill reaches it as `argus:<name>`. Nothing is installed in the
// configuration directory of the sessions: it is shared by all sessions and holds the login.
//
// Files are copied, not linked. A symbolic link out of the directory is not readable in the
// sandbox, and a hard link would share the inode of a file of the bundle store. The directory is
// read only for the session by rule (see baseSettings), the bundle store is not readable at all,
// and the directory is removed when the job ends and at every start of the runner.

const (
	runSkillsDirName = "runskills"
	// runPluginName is the name of the plugin that carries the skills. The CLI prefixes the
	// name of each skill with it.
	runPluginName  = "argus"
	pluginManifest = ".claude-plugin/plugin.json"
)

// pluginManifestBytes is the manifest of the plugin of a run. It names no hook, agent, command
// or server: the plugin carries skills only.
var pluginManifestBytes = []byte(`{"name":"` + runPluginName + `","description":"The skills of one Argus run","version":"1.0.0"}` + "\n")

// RunSkillsRoot is the directory that holds the skill directories of all running jobs.
func RunSkillsRoot(stateDir string) string { return filepath.Join(stateDir, runSkillsDirName) }

func (r *Runner) runSkillsJobDir(runID string) string {
	return filepath.Join(RunSkillsRoot(r.opts.Dir), runID)
}

// runSkills is the skills directory of one run.
type runSkills struct {
	// Dir is the plugin directory. It is empty when the run has no skill.
	Dir string
	// Names are the installed skills, sorted.
	Names []string
	// files are the skills as written, for the check before the session.
	skills []api.BundleSkill
}

// pluginDirs are the values of --plugin-dir.
func (s runSkills) pluginDirs() []string {
	if s.Dir == "" {
		return nil
	}
	return []string{s.Dir}
}

// skillsOfRepository selects the skills a session of repository may load: the global ones and
// those of the repository, matched by the lower case key. The name only selects entries, no
// path is made from it. A name that is no owner/name pair selects the global skills only.
func skillsOfRepository(b api.KnowledgeBundle, repository string) []api.BundleSkill {
	key, _ := knowledge.RuleKey(repository)
	var out []api.BundleSkill
	for _, sk := range b.Skills {
		if sk.Repository == "" || (key != "" && sk.Repository == key) {
			out = append(out, sk)
		}
	}
	return out
}

// buildRunSkills writes the skills directory of a run. A failure leaves nothing behind.
func (r *Runner) buildRunSkills(runID string, l *loadedBundle, repository string) (runSkills, error) {
	var skills []api.BundleSkill
	if l != nil {
		skills = skillsOfRepository(l.b, repository)
	}
	jobDir := r.runSkillsJobDir(runID)
	// A directory of an earlier attempt of the same run is stale, and so is one of a run
	// without skills.
	if _, err := os.Lstat(RunSkillsRoot(r.opts.Dir)); err == nil {
		if err := r.removeBelowRunSkillsRoot(jobDir); err != nil {
			return runSkills{}, err
		}
	}
	if len(skills) == 0 {
		return runSkills{}, nil
	}
	if strings.ContainsAny(jobDir, patternChars) {
		return runSkills{}, errors.New("the path of the state directory holds a character that a permission rule reads as a pattern")
	}
	if err := privateDir(RunSkillsRoot(r.opts.Dir), false); err != nil {
		return runSkills{}, err
	}
	if err := privateDir(jobDir, true); err != nil {
		return runSkills{}, err
	}
	fail := func(err error) (runSkills, error) {
		if rerr := r.removeBelowRunSkillsRoot(jobDir); rerr != nil {
			r.log.Warn("remove an unfinished skills directory", "run", runID, "error", rerr)
		}
		return runSkills{}, err
	}
	for rel, f := range runSkillFiles(skills) {
		if err := mkdirStrict(jobDir, filepath.ToSlash(filepath.Dir(rel))); err != nil {
			return fail(err)
		}
		if err := writeNew(filepath.Join(jobDir, filepath.FromSlash(rel)), f.Content, f.Mode); err != nil {
			return fail(err)
		}
	}
	names := make([]string, 0, len(skills))
	for _, sk := range skills {
		names = append(names, sk.Name)
	}
	slices.Sort(names)
	out := runSkills{Dir: jobDir, Names: names, skills: skills}
	if err := verifyRunSkills(out); err != nil {
		return fail(err)
	}
	return out, nil
}

// runSkillFiles maps the path below the run directory to the file that lies there.
func runSkillFiles(skills []api.BundleSkill) map[string]api.BundleFile {
	sum := sha256.Sum256(pluginManifestBytes)
	out := map[string]api.BundleFile{pluginManifest: {
		Path: pluginManifest, Mode: knowledge.ModeFile, SHA256: hex.EncodeToString(sum[:]), Content: pluginManifestBytes,
	}}
	for _, sk := range skills {
		for _, f := range sk.Files {
			out["skills/"+sk.Name+"/"+f.Path] = f
		}
	}
	return out
}

// verifyRunSkills checks that the directory holds exactly the files of the skills and the
// manifest, with their bytes and modes, and no link or other entry.
func verifyRunSkills(s runSkills) error {
	if s.Dir == "" {
		return nil
	}
	want := runSkillFiles(s.skills)
	seen := map[string]bool{}
	err := filepath.WalkDir(s.Dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(s.Dir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		switch {
		case rel == ".":
			return nil
		case d.Type()&fs.ModeSymlink != 0:
			return fmt.Errorf("%s is a symbolic link", rel)
		case d.IsDir():
			return nil
		}
		f, ok := want[rel]
		if !ok || !d.Type().IsRegular() {
			return fmt.Errorf("%s is not part of the skills of the run", rel)
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if fi.Mode().Perm() != fs.FileMode(f.Mode) {
			return fmt.Errorf("%s has the mode %o, want %o", rel, fi.Mode().Perm(), f.Mode)
		}
		got, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !bytes.Equal(got, f.Content) {
			return fmt.Errorf("%s differs from the bundle", rel)
		}
		seen[rel] = true
		return nil
	})
	if err != nil {
		return fmt.Errorf("the skills directory of the run is not what the bundle says: %w", err)
	}
	for rel := range want {
		if !seen[rel] {
			return fmt.Errorf("the skills directory of the run is missing %s", rel)
		}
	}
	return nil
}

// removeBelowRunSkillsRoot removes the directory of a run. It refuses every path that is not
// a strict child of the root, so an empty or a short path never removes more than it names.
func (r *Runner) removeBelowRunSkillsRoot(path string) error {
	root := RunSkillsRoot(r.opts.Dir)
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
		return fmt.Errorf("%q is not below the skills root", path)
	}
	return removeCache(path)
}

// removeRunSkills deletes the skills directory of a run. It works after a cancelled context.
func (r *Runner) removeRunSkills(runID string) {
	if err := r.removeBelowRunSkillsRoot(r.runSkillsJobDir(runID)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		r.log.Warn("remove the skills directory of the run", "run", runID, "error", err)
	}
}

// skillNamedRE finds the skill names that a brief tells the session to load. The server writes
// two wordings, "Load the skill `x` before you start." (skillbrief.go) and "Load the skill
// `x` and read record 0001 (...)." (recordbrief.go). Both start the same way, and a test
// reads the source of the server so that a change of wording fails it.
var skillNamedRE = regexp.MustCompile("Load the skill `([a-z0-9]+(?:-[a-z0-9]+)*)`")

// namedSkills returns the skill names the brief names, each once, in order.
func namedSkills(prompt string) []string {
	var out []string
	for _, m := range skillNamedRE.FindAllStringSubmatch(prompt, -1) {
		if !slices.Contains(out, m[1]) {
			out = append(out, m[1])
		}
	}
	return out
}

// skillInstructions is the text for the system prompt that names the installed skills and
// the skills of the brief that are missing. It is empty when the run has neither.
func skillInstructions(s runSkills, prompt string) string {
	var missing []string
	for _, name := range namedSkills(prompt) {
		if !slices.Contains(s.Names, name) {
			missing = append(missing, name)
		}
	}
	if len(s.Names) == 0 && len(missing) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("# Skills of this run\n\n")
	b.WriteString("These skills are installed for this repository and no others. ")
	b.WriteString("The brief and the skills name a skill by its plain name. ")
	b.WriteString("The session loads it under the name in the second column. ")
	b.WriteString("A skill name in the brief or in a skill always means the name from this table.\n\n")
	b.WriteString("| Name in the brief | Name to load |\n|---|---|\n")
	for _, n := range s.Names {
		fmt.Fprintf(&b, "| `%s` | `%s:%s` |\n", n, runPluginName, n)
	}
	for _, n := range missing {
		fmt.Fprintf(&b, "| `%s` | not installed for this repository, it is missing |\n", n)
	}
	if len(missing) > 0 {
		b.WriteString("\nThe brief names skills that are not installed for this repository. Work without them and say so in your report.\n")
	}
	return b.String()
}
