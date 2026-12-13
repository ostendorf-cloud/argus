package runner

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/knowledge"
)

// The runner installs the knowledge of a job into the configuration directory of the
// sessions, which is CLAUDE_CONFIG_DIR. The CLI loads the user CLAUDE.md from there, and a
// session runs with the setting source user only.
//
// What the runner writes there:
//
//	CLAUDE.md                   the instructions, with one line that names their origin
//	.argus-knowledge.json       the marker: exactly what the runner wrote
//
// The skills are not here. Every run gets a directory of its own that holds the skills of its
// repository (runskills.go). An older runner installed them in skills/, and the marker still
// lists them until removeLegacySkills has removed them.
//
// The runner touches nothing else: not the login, not .claude.json, not settings.json, not
// projects/. A switch of versions removes exactly what the marker lists. Entries the marker
// does not list are foreign, and then the run fails and nothing is deleted.

const (
	markerFile    = ".argus-knowledge.json"
	markerVersion = 1
	// tempPrefix starts the name of the temporary file of an atomic write. A crash can leave
	// one behind. The foreign check ignores it and the next install removes it.
	tempPrefix = ".argus-tmp-"
)

// installMarker is the content of the marker file. It is written before the first change and
// again after the last one. While Complete is false the lists name everything an interrupted
// install may have written, the old and the new version, so a retry removes all of it.
type installMarker struct {
	Version  int           `json:"version"`
	Hash     string        `json:"hash"`
	Commit   string        `json:"commit,omitempty"`
	Complete bool          `json:"complete"`
	Skills   []markerSkill `json:"skills"`
	// ClaudeMD holds the SHA-256 of every CLAUDE.md the runner wrote and may have left.
	ClaudeMD []string `json:"claude_md_sha256"`
}

type markerSkill struct {
	Name  string   `json:"name"`
	Files []string `json:"files"`
}

var hexRE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// foreignError is the refusal to run while the configuration directory holds entries that the
// runner did not write. Nothing is deleted.
type foreignError struct {
	dir     string
	entries []string
}

func (e *foreignError) Error() string {
	shown := e.entries
	more := ""
	if len(shown) > 10 {
		more = fmt.Sprintf(" and %d more", len(shown)-10)
		shown = shown[:10]
	}
	text := fmt.Sprintf("the configuration directory %s holds entries that Argus did not write: %s%s. "+
		"Sessions load them as skills and instructions, so they would run outside the active configuration. "+
		"Move them out of that directory, then the next run installs the configuration. Argus deleted nothing",
		e.dir, strings.Join(shown, ", "), more)
	if slices.Contains(e.entries, syncedSkills) {
		text += ". " + syncedNote
	}
	return text
}

// syncedSkills is the folder in which the CLI itself puts the skills of the signed-in account.
const syncedSkills = "skills/synced"

// syncedNote says what skills/synced is. The runner switches the sync off with
// syncClaudeAiSkills=false, so the folder does not come back once it is removed.
const syncedNote = "skills/synced holds the skills of your Claude account, which the CLI wrote itself. " +
	"The runner now switches that sync off, so you can remove the folder once and it does not come back"

// readMarker reads the marker of dir. A missing file is an empty marker. A marker that does
// not parse, or that names a path outside skills/, is an error: the runner then cannot tell
// what it wrote, and it does not guess.
func readMarker(dir string) (installMarker, error) {
	path := filepath.Join(dir, markerFile)
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return installMarker{Version: markerVersion, Complete: true}, nil
	}
	if err != nil {
		return installMarker{}, err
	}
	bad := func(why string) error {
		return fmt.Errorf("the marker file %s is not usable (%s). It records what Argus installed. Check %s and %s, then remove the marker", path, why,
			filepath.Join(dir, "skills"), filepath.Join(dir, "CLAUDE.md"))
	}
	if !fi.Mode().IsRegular() || fi.Size() > 1<<20 {
		return installMarker{}, bad("not a regular file or too large")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return installMarker{}, err
	}
	var m installMarker
	if err := json.Unmarshal(raw, &m); err != nil {
		return installMarker{}, bad("it does not parse")
	}
	if m.Version != markerVersion {
		return installMarker{}, bad(fmt.Sprintf("version %d", m.Version))
	}
	if m.Hash != "" && !bundleHashRE.MatchString(m.Hash) {
		return installMarker{}, bad("invalid hash")
	}
	for _, s := range m.Skills {
		if !skillNameRE.MatchString(s.Name) || len(s.Name) > knowledge.MaxSkillName {
			return installMarker{}, bad("invalid skill name")
		}
		for _, f := range s.Files {
			if checkRelPath(f, knowledge.MaxSkillDepth) != nil {
				return installMarker{}, bad("invalid file path")
			}
		}
	}
	for _, h := range m.ClaudeMD {
		if !hexRE.MatchString(h) {
			return installMarker{}, bad("invalid CLAUDE.md hash")
		}
	}
	return m, nil
}

func writeMarker(dir string, m installMarker) error {
	m.Version = markerVersion
	if m.Skills == nil {
		m.Skills = []markerSkill{}
	}
	if m.ClaudeMD == nil {
		m.ClaudeMD = []string{}
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(dir, markerFile), append(raw, '\n'), 0o600)
}

// writeAtomic writes a file through a temporary name in the same directory and a rename.
func writeAtomic(path string, content []byte, mode fs.FileMode) error {
	tmp := filepath.Join(filepath.Dir(path), tempPrefix+randomName())
	if err := writeNew(tmp, content, int(mode)); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// foreignEntries lists what the configuration directory holds in skills/ and as CLAUDE.md
// that the marker does not list. A name is relative to the directory.
func foreignEntries(dir string, m installMarker) ([]string, error) {
	var out []string
	listed := map[string]markerSkill{}
	for _, s := range m.Skills {
		listed[s.Name] = s
	}
	skills := filepath.Join(dir, "skills")
	fi, err := os.Lstat(skills)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, err
	case !fi.IsDir():
		out = append(out, "skills (a symbolic link or a file, not a directory)")
	default:
		entries, err := os.ReadDir(skills)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			name := e.Name()
			// A file of the Finder is no skill. It is ignored by this exact name. A
			// temporary file of an interrupted write of the runner is its own.
			if name == ".DS_Store" || strings.HasPrefix(name, tempPrefix) {
				continue
			}
			s, ok := listed[name]
			if !ok {
				out = append(out, "skills/"+name)
				continue
			}
			// A listed entry must be a real directory. A link is never followed: what it
			// points at is not the runner's.
			if e.Type()&fs.ModeSymlink != 0 || !e.IsDir() {
				out = append(out, "skills/"+name+" (a link or a file, not a directory)")
				continue
			}
			// A listed skill directory holds the listed files and nothing else.
			out = append(out, foreignInSkill(skills, s)...)
		}
	}
	path := filepath.Join(dir, "CLAUDE.md")
	if fi, err := os.Lstat(path); err == nil {
		own := false
		if fi.Mode().IsRegular() {
			if raw, err := os.ReadFile(path); err == nil {
				sum := sha256.Sum256(raw)
				own = slices.Contains(m.ClaudeMD, hex.EncodeToString(sum[:]))
			}
		}
		if !own {
			out = append(out, "CLAUDE.md")
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	sort.Strings(out)
	return out, nil
}

// foreignInSkill lists the entries below a skill directory that the marker does not list.
func foreignInSkill(skills string, s markerSkill) []string {
	files := map[string]bool{}
	dirs := map[string]bool{}
	for _, f := range s.Files {
		files[f] = true
		for d := filepath.ToSlash(filepath.Dir(f)); d != "."; d = filepath.ToSlash(filepath.Dir(d)) {
			dirs[d] = true
		}
	}
	root := filepath.Join(skills, s.Name)
	var out []string
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, rerr := filepath.Rel(root, path)
		if rerr != nil || rel == "." {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if !d.IsDir() && strings.HasPrefix(d.Name(), tempPrefix) && d.Type().IsRegular() {
			return nil
		}
		switch {
		case d.IsDir() && dirs[rel]:
		case d.Type().IsRegular() && files[rel]:
		default:
			out = append(out, "skills/"+s.Name+"/"+rel)
			if d.IsDir() {
				return fs.SkipDir
			}
		}
		return nil
	})
	return out
}

// installKnowledge brings the configuration directory to the version of l. It is called under
// the gate, when the installed version differs. A nil l is the empty set.
//
// The steps, so that a crash at any point is repaired by the next call:
//  1. read the marker, refuse when the directory holds foreign entries;
//  2. write the marker with everything that is there and everything that will be;
//  3. remove what the marker lists;
//  4. write the new files, each through a temporary name and a rename;
//  5. write the final marker, or remove it for the empty set.
func (r *Runner) installKnowledge(l *loadedBundle) error {
	dir := r.configDir
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	m, err := readMarker(dir)
	if err != nil {
		return err
	}
	if foreign, err := foreignEntries(dir, m); err != nil {
		return err
	} else if len(foreign) > 0 {
		return &foreignError{dir: dir, entries: foreign}
	}

	// The skills are not installed here: each run gets a directory of its own (runskills.go).
	// The marker still lists the skills of an older runner, so the first install removes them.
	next := installMarker{Version: markerVersion, Complete: true}
	var md []byte
	if l != nil {
		next.Hash, next.Commit = l.ref.Hash, l.ref.Commit
		if md = claudeMD(l.b); md != nil {
			sum := sha256.Sum256(md)
			next.ClaudeMD = []string{hex.EncodeToString(sum[:])}
		}
	}

	pending := installMarker{Version: markerVersion, Hash: next.Hash, Commit: next.Commit, Complete: false,
		Skills: mergeSkills(m.Skills, next.Skills), ClaudeMD: mergeStrings(m.ClaudeMD, next.ClaudeMD)}
	if err := writeMarker(dir, pending); err != nil {
		return err
	}
	if err := r.crashAt("marker"); err != nil {
		return err
	}
	if err := removeListed(dir, pending); err != nil {
		return err
	}

	if l != nil {
		if err := r.crashAt("copy"); err != nil {
			return err
		}
		if md != nil {
			if err := writeAtomic(filepath.Join(dir, "CLAUDE.md"), md, 0o644); err != nil {
				return err
			}
		}
	}

	if next.Hash == "" && len(next.Skills) == 0 && len(next.ClaudeMD) == 0 {
		// The empty set leaves nothing of the runner behind, the marker included.
		if err := os.Remove(filepath.Join(dir, markerFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	return writeMarker(dir, next)
}

// verifyInstalled compares what the configuration directory holds with the bundle l: the
// marker, every skill file with its bytes and mode, the CLAUDE.md, and no foreign entry. The
// runner calls it under the gate before each session. A difference means that something
// wrote there after the install, so the run fails and names the file. Nothing is repaired
// here: the caller marks the installed version unknown, and the next job installs it again.
func verifyInstalled(dir string, l *loadedBundle) error {
	m, err := readMarker(dir)
	if err != nil {
		return err
	}
	if !m.Complete || m.Hash != l.hash() {
		return fmt.Errorf("the marker %s does not name the version that should be installed", filepath.Join(dir, markerFile))
	}
	if foreign, err := foreignEntries(dir, m); err != nil {
		return err
	} else if len(foreign) > 0 {
		return &foreignError{dir: dir, entries: foreign}
	}
	if l == nil {
		return nil
	}
	differs := func(rel string) error {
		return fmt.Errorf("the installed file %s in %s differs from the bundle. Something wrote there after the install, so the run is stopped and nothing is repaired in place. The next job installs the version again. Find out what changes this file", rel, dir)
	}
	if md := claudeMD(l.b); md != nil {
		path := filepath.Join(dir, "CLAUDE.md")
		fi, err := os.Lstat(path)
		if err != nil || !fi.Mode().IsRegular() {
			return differs("CLAUDE.md")
		}
		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, md) {
			return differs("CLAUDE.md")
		}
	}
	return nil
}

// removeLegacySkills removes the skills that an older runner installed in skills/ of the
// configuration directory, once at the start. It removes exactly the files the marker lists and
// nothing else, and it follows no link. A directory that holds foreign entries is left as it
// is and the error names them, as at every other install. The marker is rewritten without the
// skills, so the next start finds nothing to do.
func removeLegacySkills(dir string) error {
	m, err := readMarker(dir)
	if err != nil {
		return err
	}
	if len(m.Skills) == 0 {
		return nil
	}
	if foreign, err := foreignEntries(dir, m); err != nil {
		return err
	} else if len(foreign) > 0 {
		return &foreignError{dir: dir, entries: foreign}
	}
	// A marker that is not complete lists everything an interrupted install may have written,
	// and so does this one. Nothing is added to it.
	if err := removeListed(dir, installMarker{Skills: m.Skills}); err != nil {
		return err
	}
	m.Skills = nil
	if m.Hash == "" && len(m.ClaudeMD) == 0 {
		if err := os.Remove(filepath.Join(dir, markerFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	return writeMarker(dir, m)
}

// crashAt lets a test stop the install between two steps.
func (r *Runner) crashAt(stage string) error {
	if r.installStop != nil {
		return r.installStop(stage)
	}
	return nil
}

// removeListed removes the files the marker lists, then the directories that become empty.
// It follows no symbolic link: a link in place of a file is removed itself. A CLAUDE.md is
// removed only when its hash is listed.
func removeListed(dir string, m installMarker) error {
	skills := filepath.Join(dir, "skills")
	if len(m.Skills) > 0 {
		if err := requireRealDir(skills); err != nil {
			return err
		}
		removeTemps(skills, false)
	}
	for _, s := range m.Skills {
		root := filepath.Join(skills, s.Name)
		if err := requireRealDir(root); err != nil {
			return err
		}
		var subdirs []string
		for _, f := range s.Files {
			// Every directory above the file must be a real one, and the file a regular
			// file. A link is refused, not removed and not followed.
			parent := root
			for _, seg := range strings.Split(filepath.ToSlash(filepath.Dir(f)), "/") {
				if seg == "." {
					break
				}
				parent = filepath.Join(parent, seg)
				if err := requireRealDir(parent); err != nil {
					return err
				}
			}
			path := filepath.Join(root, filepath.FromSlash(f))
			fi, err := os.Lstat(path)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			if !fi.Mode().IsRegular() {
				return fmt.Errorf("%s is not a regular file, so the runner does not remove it", path)
			}
			if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			for d := filepath.ToSlash(filepath.Dir(f)); d != "."; d = filepath.ToSlash(filepath.Dir(d)) {
				subdirs = append(subdirs, d)
			}
		}
		removeTemps(root, true)
		// The deepest first. A directory that still holds something is kept.
		sort.Slice(subdirs, func(i, j int) bool { return len(subdirs[i]) > len(subdirs[j]) })
		for _, d := range subdirs {
			_ = os.Remove(filepath.Join(root, filepath.FromSlash(d)))
		}
		_ = os.Remove(root)
	}
	if len(m.Skills) > 0 {
		// The directory the runner made goes when nothing else is in it. Another entry keeps it.
		_ = os.Remove(skills)
	}
	path := filepath.Join(dir, "CLAUDE.md")
	if fi, err := os.Lstat(path); err == nil && fi.Mode().IsRegular() {
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(raw)
		if slices.Contains(m.ClaudeMD, hex.EncodeToString(sum[:])) {
			if err := os.Remove(path); err != nil {
				return err
			}
		}
	}
	return nil
}

// requireRealDir accepts a missing path and a real directory. A link, a file or anything else
// is an error: the runner never follows a link out of the configuration directory.
func requireRealDir(path string) error {
	fi, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	case !fi.IsDir():
		return fmt.Errorf("%s is a link or a file, not a directory, so the runner does not follow it. Move it away", path)
	}
	return nil
}

// removeTemps removes the temporary files that an interrupted write of the runner left in
// dir, and below it when deep is set. It never follows a link.
func removeTemps(dir string, deep bool) {
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != dir && !deep {
				return fs.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(d.Name(), tempPrefix) && d.Type().IsRegular() {
			_ = os.Remove(path)
		}
		return nil
	})
}

func mergeStrings(a, b []string) []string {
	out := slices.Clone(a)
	for _, s := range b {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

func mergeSkills(a, b []markerSkill) []markerSkill {
	byName := map[string]*markerSkill{}
	var order []string
	for _, list := range [][]markerSkill{a, b} {
		for _, s := range list {
			if cur, ok := byName[s.Name]; ok {
				cur.Files = mergeStrings(cur.Files, s.Files)
				continue
			}
			c := markerSkill{Name: s.Name, Files: slices.Clone(s.Files)}
			byName[s.Name] = &c
			order = append(order, s.Name)
		}
	}
	out := make([]markerSkill, 0, len(order))
	for _, n := range order {
		out = append(out, *byName[n])
	}
	return out
}

// knowledgeStatus reports what the configuration directory holds, for `argus-runner doctor`:
// the installed hash and the foreign entries. It changes nothing.
func knowledgeStatus(dir string) (hash string, foreign []string, err error) {
	m, err := readMarker(dir)
	if err != nil {
		return "", nil, err
	}
	foreign, err = foreignEntries(dir, m)
	return m.Hash, foreign, err
}

// knowledgeCheck is the doctor check "knowledge". A foreign entry fails every run, so the
// check is required.
func knowledgeCheck(stateDir string) api.Check {
	c := api.Check{ID: "knowledge", Required: true}
	dir, err := ClaudeConfigDir(stateDir)
	if err != nil {
		c.Detail = err.Error()
		return c
	}
	hash, foreign, err := knowledgeStatus(dir)
	switch {
	case err != nil:
		c.Detail = err.Error()
	case len(foreign) > 0:
		c.Detail = (&foreignError{dir: dir, entries: foreign}).Error() + "."
	default:
		c.OK = true
		c.Version = "none installed"
		if hash != "" {
			c.Version = "installed " + shortHash(hash)
		}
	}
	return c
}
