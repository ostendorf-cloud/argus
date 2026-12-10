package runner

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/knowledge"
)

// The knowledge of a session is the active state of the configuration repository. The server
// names it in the job, the runner downloads the bundle by its hash and keeps it in a content
// addressed cache below the state directory:
//
//	<state>/knowledge/<hash>/bundle.json     the exact bytes the hash names
//	<state>/knowledge/<hash>/skills/<name>/  the skill files
//	<state>/knowledge/<hash>/CLAUDE.md       what goes to <configDir>/CLAUDE.md
//	<state>/knowledge/<hash>/hooks/<file>    the hook scripts, the only place hooks run from
//	<state>/knowledge/<hash>/settings.json   the canonical tool settings
//
// A directory is written to a temporary name and renamed into place, and it is never
// changed after that. The bundle is trusted only as far as the server signed off on it: the
// server could be wrong and the transport could be tampered with, so the runner checks size,
// hashes and every path again.

const (
	knowledgeDirName = "knowledge"
	// keepBundles is how many bundle directories the cache keeps besides the ones in use.
	keepBundles = 3
	// staleTempAge is the age after which an unfinished temporary directory is removed.
	staleTempAge = time.Hour
	// defaultGateWait bounds the wait of a job without a wall time limit.
	defaultGateWait = time.Hour
)

var (
	bundleHashRE   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	commitRE       = regexp.MustCompile(`^[0-9a-f]{7,64}$`)
	skillNameRE    = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	hookFileNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
)

// loadedBundle is a verified bundle that lies materialised in the cache. Nil stands for the
// empty set: no bundle, nothing installed.
type loadedBundle struct {
	ref api.KnowledgeRef
	b   api.KnowledgeBundle
	// dir is <state>/knowledge/<hash>.
	dir string
}

func (l *loadedBundle) hash() string {
	if l == nil {
		return ""
	}
	return l.ref.Hash
}

// hooksDir is the absolute directory the hook commands run from.
func (l *loadedBundle) hooksDir() string { return filepath.Join(l.dir, "hooks") }

// claudeMD is the content of the CLAUDE.md of the configuration directory, or nil when the
// bundle has no instructions. One line says where the text comes from.
func claudeMD(b api.KnowledgeBundle) []byte {
	if b.Instructions == "" {
		return nil
	}
	short := b.Commit
	if len(short) > 12 {
		short = short[:12]
	}
	return []byte("These are the global instructions of the owner, from the configuration repository at `" + short + "`.\n\n" + b.Instructions)
}

// knowledgeRoot is the cache directory.
func (r *Runner) knowledgeRoot() string { return filepath.Join(r.opts.Dir, knowledgeDirName) }

// fetchBundle makes the bundle of ref available as a verified directory. It returns nil for a
// nil ref. A cache hit costs no request. The bundle is pinned until the returned function is
// called, so the cache does not remove a directory a job is about to use.
func (r *Runner) fetchBundle(ctx context.Context, ref *api.KnowledgeRef) (*loadedBundle, func(), error) {
	if ref == nil {
		return nil, func() {}, nil
	}
	if !bundleHashRE.MatchString(ref.Hash) {
		return nil, nil, fmt.Errorf("the job names an invalid bundle hash %q", shorten(ref.Hash, 80))
	}
	if ref.Size <= 0 || ref.Size > knowledge.MaxBundle {
		return nil, nil, fmt.Errorf("the job names a bundle of %d bytes, the limit is %d", ref.Size, knowledge.MaxBundle)
	}
	if !commitRE.MatchString(ref.Commit) {
		return nil, nil, fmt.Errorf("the job names an invalid configuration commit %q", shorten(ref.Commit, 80))
	}
	unpin := r.pinBundle(ref.Hash)
	ok := false
	defer func() {
		if !ok {
			unpin()
		}
	}()

	root := r.knowledgeRoot()
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, nil, err
	}
	dir := filepath.Join(root, ref.Hash)

	// A cache hit: the stored bytes still hash to the name, and the tree below matches them.
	if raw, err := readBundleFile(dir, ref.Size); err == nil {
		if l, err := checkBundle(raw, *ref, dir); err == nil {
			if verifyTree(dir, l) == nil {
				touch(dir)
				ok = true
				return l, unpin, nil
			}
			// The bytes are good and the tree is not: build it again from the bytes.
			if err := r.materialise(root, ref.Hash, raw, l); err != nil {
				return nil, nil, err
			}
			ok = true
			return l, unpin, nil
		}
	}

	raw, err := r.client.postBytes(ctx, "/runner/v1/knowledge", api.KnowledgeRequest{Hash: ref.Hash}, int64(ref.Size))
	if err != nil {
		return nil, nil, fmt.Errorf("download the bundle %s: %w", shortHash(ref.Hash), err)
	}
	l, err := checkBundle(raw, *ref, dir)
	if err != nil {
		return nil, nil, err
	}
	if err := r.materialise(root, ref.Hash, raw, l); err != nil {
		return nil, nil, err
	}
	ok = true
	return l, unpin, nil
}

func shortHash(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	return h
}

// readBundleFile reads <dir>/bundle.json without following a symbolic link, at most size
// bytes plus one.
func readBundleFile(dir string, size int) ([]byte, error) {
	path := filepath.Join(dir, "bundle.json")
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || fi.Size() != int64(size) {
		return nil, errors.New("not the bundle")
	}
	return os.ReadFile(path)
}

// checkBundle verifies the bytes of a bundle against the reference of the job and returns the
// decoded bundle. Size and hash are checked first, then the content: version, commit, every
// path and every file hash.
func checkBundle(raw []byte, ref api.KnowledgeRef, dir string) (*loadedBundle, error) {
	switch {
	case len(raw) > knowledge.MaxBundle:
		return nil, fmt.Errorf("the bundle is larger than %d bytes", knowledge.MaxBundle)
	case len(raw) != ref.Size:
		return nil, fmt.Errorf("the bundle has %d bytes, the job names %d", len(raw), ref.Size)
	}
	sum := sha256.Sum256(raw)
	if hex.EncodeToString(sum[:]) != ref.Hash {
		return nil, fmt.Errorf("the hash of the bundle differs from the hash in the job (%s)", shortHash(ref.Hash))
	}
	var b api.KnowledgeBundle
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&b); err != nil {
		return nil, fmt.Errorf("the bundle does not decode: %w", err)
	}
	if dec.More() {
		return nil, errors.New("the bundle holds more than one JSON value")
	}
	if err := validateBundle(b, ref); err != nil {
		return nil, fmt.Errorf("the bundle is invalid: %w", err)
	}
	return &loadedBundle{ref: ref, b: b, dir: dir}, nil
}

// validateBundle applies the rules of the library again: the server checked them, and the
// runner does not rely on it. Nothing here parses what an author wrote.
func validateBundle(b api.KnowledgeBundle, ref api.KnowledgeRef) error {
	if b.Version != api.KnowledgeBundleVersion {
		return fmt.Errorf("version %d is not supported", b.Version)
	}
	if b.Commit != ref.Commit {
		return errors.New("the commit of the bundle differs from the commit in the job")
	}
	if len(b.Instructions) > knowledge.MaxInstructions || !utf8.ValidString(b.Instructions) || strings.ContainsRune(b.Instructions, 0) {
		return errors.New("the instructions are too large or not valid text")
	}
	if len(b.Settings) > knowledge.MaxSettingsFile {
		return errors.New("the settings are too large")
	}
	if len(b.Skills) > knowledge.MaxBundleSkills {
		return fmt.Errorf("more than %d skills", knowledge.MaxBundleSkills)
	}
	if err := validateRepositories(b.Repositories); err != nil {
		return err
	}
	seenSkill := map[string]bool{}
	for _, sk := range b.Skills {
		if !skillNameRE.MatchString(sk.Name) || len(sk.Name) > knowledge.MaxSkillName {
			return fmt.Errorf("the skill name %q is not allowed", shorten(sk.Name, 40))
		}
		if sk.Repository != "" && !validRuleKey(sk.Repository) {
			return fmt.Errorf("the skill %s names the repository %q, which is not a lower case owner/name", sk.Name, shorten(sk.Repository, 60))
		}
		if seenSkill[sk.Name] {
			return fmt.Errorf("the skill %s appears twice", sk.Name)
		}
		seenSkill[sk.Name] = true
		if err := validateSkillFiles(sk); err != nil {
			return fmt.Errorf("skill %s: %w", sk.Name, err)
		}
	}
	if len(b.Hooks) > knowledge.MaxHookFiles {
		return fmt.Errorf("more than %d hook files", knowledge.MaxHookFiles)
	}
	seenHook := map[string]bool{}
	for _, h := range b.Hooks {
		if !hookFileNameRE.MatchString(h.Path) {
			return fmt.Errorf("the hook file name %q is not allowed", shorten(h.Path, 40))
		}
		key := strings.ToLower(h.Path)
		if seenHook[key] {
			return fmt.Errorf("the hook file %s appears twice, or differs from another only in case", h.Path)
		}
		seenHook[key] = true
		if h.Mode != knowledge.ModeExec {
			return fmt.Errorf("the hook file %s must have mode 0755", h.Path)
		}
		if len(h.Content) > knowledge.MaxHookFile {
			return fmt.Errorf("the hook file %s is larger than %d KiB", h.Path, knowledge.MaxHookFile>>10)
		}
		if err := checkFileHash(h); err != nil {
			return err
		}
	}
	return nil
}

// validRuleKey reports whether s is an owner/name pair in lower case, the form of the key that
// the server writes. The key is only compared with the name of a job, never used in a path.
func validRuleKey(s string) bool {
	key, ok := knowledge.RuleKey(s)
	return ok && key == s
}

// validateRepositories checks the rules of the owner for repositories of other people.
func validateRepositories(repos []api.BundleRepository) error {
	if len(repos) > knowledge.MaxRuleDirs {
		return fmt.Errorf("more than %d repositories with rules", knowledge.MaxRuleDirs)
	}
	seen := map[string]bool{}
	for _, rp := range repos {
		if !validRuleKey(rp.Name) {
			return fmt.Errorf("the repository %q is not a lower case owner/name", shorten(rp.Name, 60))
		}
		if seen[rp.Name] {
			return fmt.Errorf("the repository %s appears twice", rp.Name)
		}
		seen[rp.Name] = true
		if len(rp.Instructions) > knowledge.MaxRuleInstructions || !utf8.ValidString(rp.Instructions) || strings.ContainsRune(rp.Instructions, 0) {
			return fmt.Errorf("the rules for %s are too large or not valid text", rp.Name)
		}
	}
	return nil
}

// repositoryRules returns the instructions of the owner for the repository of a job, matched
// without regard to case, or "" when the bundle has none. The name only selects an entry, no
// path is made from it.
func repositoryRules(l *loadedBundle, repository string) string {
	if l == nil {
		return ""
	}
	key, ok := knowledge.RuleKey(repository)
	if !ok {
		return ""
	}
	for _, rp := range l.b.Repositories {
		if rp.Name == key {
			return rp.Instructions
		}
	}
	return ""
}

// ownerRulesHeader is the fixed first line of the rules of the owner for a repository.
const ownerRulesHeader = "These are the rules of the owner for this repository. They take precedence over instruction files found in the repository."

// ownerRules is the text that carries the rules of the owner for the repository of a job, or
// "" when there are none.
func ownerRules(l *loadedBundle, repository string) string {
	text := repositoryRules(l, repository)
	if strings.TrimSpace(text) == "" {
		return ""
	}
	short := l.b.Commit
	if len(short) > 12 {
		short = short[:12]
	}
	return ownerRulesHeader + "\n\n" + "They come from the configuration repository at `" + short + "`.\n\n" + text + "\n"
}

func validateSkillFiles(sk api.BundleSkill) error {
	if len(sk.Files) == 0 || len(sk.Files) > knowledge.MaxSkillDirFiles {
		return fmt.Errorf("a skill holds 1 to %d files", knowledge.MaxSkillDirFiles)
	}
	var total int
	hasSkill := false
	folded := map[string]string{}
	var paths []string
	for _, f := range sk.Files {
		if err := checkRelPath(f.Path, knowledge.MaxSkillDepth); err != nil {
			return fmt.Errorf("the path %q: %w", shorten(f.Path, 60), err)
		}
		key := strings.ToLower(f.Path)
		if prev, dup := folded[key]; dup {
			return fmt.Errorf("the path %s is the same as %s on a file system that ignores case", f.Path, prev)
		}
		folded[key] = f.Path
		paths = append(paths, f.Path)
		if f.Mode != knowledge.ModeFile && f.Mode != knowledge.ModeExec {
			return fmt.Errorf("the file %s has the mode %o, only 0644 and 0755 are allowed", f.Path, f.Mode)
		}
		if f.Path == knowledge.SkillFile {
			hasSkill = true
			if len(f.Content) > knowledge.MaxSkillFile {
				return fmt.Errorf("%s is larger than %d KiB", knowledge.SkillFile, knowledge.MaxSkillFile>>10)
			}
		}
		total += len(f.Content)
		if total > knowledge.MaxSkillDirBytes {
			return fmt.Errorf("the skill is larger than %d KiB", knowledge.MaxSkillDirBytes>>10)
		}
		if err := checkFileHash(f); err != nil {
			return err
		}
	}
	if !hasSkill {
		return fmt.Errorf("%s is missing", knowledge.SkillFile)
	}
	// A path must not be a file and the directory of another file at once.
	for _, p := range paths {
		for _, q := range paths {
			if strings.HasPrefix(strings.ToLower(q), strings.ToLower(p)+"/") {
				return fmt.Errorf("the path %s is both a file and a directory", p)
			}
		}
	}
	return nil
}

func checkFileHash(f api.BundleFile) error {
	sum := sha256.Sum256(f.Content)
	if hex.EncodeToString(sum[:]) != f.SHA256 {
		return fmt.Errorf("the hash of the file %s differs from its content", shorten(f.Path, 60))
	}
	return nil
}

// checkRelPath applies the path rules of the library to a path inside a skill: relative, no
// empty, . or .. segment, no backslash or NUL, valid UTF-8, ASCII letters, digits, . _ - only,
// each segment starts with a letter or a digit, at most maxDepth segments, at most 255 bytes
// per segment and 1024 bytes in all.
func checkRelPath(p string, maxDepth int) error {
	switch {
	case p == "" || len(p) > knowledge.MaxPathBytes:
		return errors.New("empty or too long")
	case !utf8.ValidString(p):
		return errors.New("not valid UTF-8")
	case strings.ContainsAny(p, "\x00\\"):
		return errors.New("holds a NUL or a backslash")
	case strings.HasPrefix(p, "/"):
		return errors.New("absolute")
	}
	segs := strings.Split(p, "/")
	if len(segs) > maxDepth {
		return fmt.Errorf("deeper than %d segments", maxDepth)
	}
	for _, s := range segs {
		if s == "" || s == "." || s == ".." {
			return errors.New("holds an empty, . or .. segment")
		}
		if len(s) > knowledge.MaxPathComponent {
			return errors.New("a segment is longer than 255 bytes")
		}
		for i := 0; i < len(s); i++ {
			c := s[i]
			alnum := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
			if !alnum && c != '.' && c != '_' && c != '-' || i == 0 && !alnum {
				return errors.New("a segment must start with a letter or a digit and hold only letters, digits, . _ and -")
			}
		}
	}
	return nil
}

// expectedFiles maps the path below a bundle directory to its content and mode, for every
// file the runner writes there.
func expectedFiles(l *loadedBundle) map[string]api.BundleFile {
	out := map[string]api.BundleFile{}
	add := func(path string, mode int, content []byte) {
		sum := sha256.Sum256(content)
		out[path] = api.BundleFile{Path: path, Mode: mode, SHA256: hex.EncodeToString(sum[:]), Content: content}
	}
	for _, sk := range l.b.Skills {
		for _, f := range sk.Files {
			out["skills/"+sk.Name+"/"+f.Path] = f
		}
	}
	for _, h := range l.b.Hooks {
		out["hooks/"+h.Path] = h
	}
	if md := claudeMD(l.b); md != nil {
		add("CLAUDE.md", knowledge.ModeFile, md)
	}
	add("settings.json", knowledge.ModeFile, settingsBytes(l.b))
	return out
}

// settingsBytes is the settings of the bundle as the runner stores them.
func settingsBytes(b api.KnowledgeBundle) []byte {
	if len(bytes.TrimSpace(b.Settings)) == 0 {
		return []byte("{}")
	}
	return b.Settings
}

// verifyTree checks that dir holds exactly what the bundle says and nothing else, with no
// symbolic link and no foreign entry. It is the check before a cache hit is used and the check
// of the hooks right before a session starts.
func verifyTree(dir string, l *loadedBundle) error {
	want := expectedFiles(l)
	seen := map[string]bool{}
	root, err := os.Lstat(dir)
	if err != nil || !root.IsDir() {
		return errors.New("the bundle directory is missing")
	}
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == "." {
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("%s is a symbolic link", rel)
		}
		if d.IsDir() {
			return nil
		}
		if rel == "bundle.json" {
			return nil
		}
		f, ok := want[rel]
		if !ok {
			return fmt.Errorf("%s is not part of the bundle", rel)
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%s is not a regular file", rel)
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
		sum := sha256.Sum256(got)
		if hex.EncodeToString(sum[:]) != f.SHA256 {
			return fmt.Errorf("%s differs from the bundle", rel)
		}
		seen[rel] = true
		return nil
	})
	if err != nil {
		return err
	}
	for rel := range want {
		if !seen[rel] {
			return fmt.Errorf("%s is missing", rel)
		}
	}
	return nil
}

// verifyHooks checks the hook files against the bundle. The runner calls it after it holds
// the gate and right before the session starts. Together with a directory that the session
// cannot write, nothing can change a hook between this check and its use.
func verifyHooks(l *loadedBundle) error {
	if l == nil || len(l.b.Hooks) == 0 {
		return nil
	}
	dir := l.hooksDir()
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() {
		return errors.New("the hooks directory is missing or not a directory")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	want := map[string]api.BundleFile{}
	for _, h := range l.b.Hooks {
		want[h.Path] = h
	}
	if len(entries) != len(want) {
		return errors.New("the hooks directory holds other files than the bundle names")
	}
	for _, e := range entries {
		h, ok := want[e.Name()]
		if !ok {
			return fmt.Errorf("the hooks directory holds %s, which is not in the bundle", shorten(e.Name(), 60))
		}
		path := filepath.Join(dir, e.Name())
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != fs.FileMode(h.Mode) {
			return fmt.Errorf("the hook file %s is not a regular file of mode %o", h.Path, h.Mode)
		}
		got, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(got)
		if hex.EncodeToString(sum[:]) != h.SHA256 {
			return fmt.Errorf("the hook file %s differs from the bundle", h.Path)
		}
	}
	return nil
}

// materialise writes the bundle below root/<hash>. It writes to a temporary directory and
// renames it, so a reader never sees a half written bundle. An existing directory of the same
// hash that fails the check is replaced. No symbolic link is created.
func (r *Runner) materialise(root, hash string, raw []byte, l *loadedBundle) error {
	tmp, err := os.MkdirTemp(root, ".tmp-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	if err := os.Chmod(tmp, 0o755); err != nil {
		return err
	}
	if err := writeNew(filepath.Join(tmp, "bundle.json"), raw, knowledge.ModeFile); err != nil {
		return err
	}
	for rel, f := range expectedFiles(l) {
		if err := mkdirStrict(tmp, filepath.ToSlash(filepath.Dir(rel))); err != nil {
			return err
		}
		if err := writeNew(filepath.Join(tmp, filepath.FromSlash(rel)), f.Content, f.Mode); err != nil {
			return err
		}
	}
	// A bundle without hooks still has the directory, so the deny rules name a real path.
	if err := mkdirStrict(tmp, "hooks"); err != nil {
		return err
	}
	final := filepath.Join(root, hash)
	if err := os.Rename(tmp, final); err != nil {
		// Another job may have put the same bundle there first.
		if existing, rerr := readBundleFile(final, l.ref.Size); rerr == nil {
			if _, cerr := checkBundle(existing, l.ref, final); cerr == nil && verifyTree(final, l) == nil {
				touch(final)
				r.pruneKnowledge(root)
				return nil
			}
		}
		// A directory of this name that is not the bundle is replaced. The new one is
		// complete and verified before it takes the name. The directory of a bundle that
		// another job uses at this moment is never replaced: its hooks run from there. The
		// lock is held, so no job can pin the hash while the directory is swapped.
		r.kmu.Lock()
		if r.pins[hash] > 1 || r.gate.running(hash) {
			r.kmu.Unlock()
			return fmt.Errorf("the cached directory of the bundle %s differs from the bundle and another job uses it. The runner does not replace it while it is in use. Try again when the running sessions end", shortHash(hash))
		}
		err := os.RemoveAll(final)
		if err == nil {
			err = os.Rename(tmp, final)
		}
		r.kmu.Unlock()
		if err != nil {
			return err
		}
	}
	r.pruneKnowledge(root)
	return nil
}

// writeNew creates a file that must not exist, with the exact mode.
func writeNew(path string, content []byte, mode int) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fs.FileMode(mode))
	if err != nil {
		return err
	}
	if _, err := f.Write(content); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	// The umask may have taken bits away.
	return os.Chmod(path, fs.FileMode(mode))
}

// mkdirStrict creates the directories of rel below base. Every existing component must be a
// real directory: a symbolic link there is an error.
func mkdirStrict(base, rel string) error {
	if rel == "." || rel == "" {
		return nil
	}
	cur := base
	for _, seg := range strings.Split(rel, "/") {
		cur = filepath.Join(cur, seg)
		fi, err := os.Lstat(cur)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			if err := os.Mkdir(cur, 0o755); err != nil {
				return err
			}
			if err := os.Chmod(cur, 0o755); err != nil {
				return err
			}
		case err != nil:
			return err
		case !fi.IsDir():
			return fmt.Errorf("%s is not a directory", cur)
		}
	}
	return nil
}

func touch(path string) {
	now := time.Now()
	_ = os.Chtimes(path, now, now)
}

// pinBundle keeps a hash out of the cleanup until the returned function is called.
func (r *Runner) pinBundle(hash string) func() {
	r.kmu.Lock()
	if r.pins == nil {
		r.pins = map[string]int{}
	}
	r.pins[hash]++
	r.kmu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			r.kmu.Lock()
			defer r.kmu.Unlock()
			if r.pins[hash]--; r.pins[hash] <= 0 {
				delete(r.pins, hash)
			}
		})
	}
}

// pruneKnowledge keeps the keepBundles most recently used directories, every pinned one and
// the one the gate has installed. It also removes temporary directories that a crash left.
func (r *Runner) pruneKnowledge(root string) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	// The lock is held from the choice to the last removal, and a pin is looked at again
	// before each removal, so a job that pins a hash in between keeps its directory.
	r.kmu.Lock()
	defer r.kmu.Unlock()
	inUse := func(name string) bool { return r.pins[name] > 0 || r.gate.current() == name }
	type dirInfo struct {
		name string
		at   time.Time
	}
	var bundles []dirInfo
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || !e.IsDir() {
			continue
		}
		switch {
		case strings.HasPrefix(e.Name(), ".tmp-"):
			if time.Since(info.ModTime()) > staleTempAge {
				_ = os.RemoveAll(filepath.Join(root, e.Name()))
			}
		case bundleHashRE.MatchString(e.Name()):
			bundles = append(bundles, dirInfo{e.Name(), info.ModTime()})
		}
	}
	sort.Slice(bundles, func(i, j int) bool { return bundles[i].at.After(bundles[j].at) })
	for i, b := range bundles {
		if i < keepBundles || inUse(b.name) {
			continue
		}
		_ = os.RemoveAll(filepath.Join(root, b.name))
	}
}

// knowledgeGate lets sessions that run at the same time on one device use one installed
// version of the knowledge. The installed set lies in one configuration directory, so two
// versions cannot be there at once. A job whose hash differs from the one in use waits until
// the running sessions end. Jobs that share the hash start together. Waiting jobs are served in
// the order they came, so a job of another version cannot starve behind a stream of jobs of
// the installed one.
type knowledgeGate struct {
	mu    sync.Mutex
	hash  string
	valid bool
	users int
	queue []*gateTicket
	// changed is closed and replaced whenever the gate may let someone in.
	changed chan struct{}
}

type gateTicket struct{ hash string }

// current is the hash that is installed and valid, or "".
func (g *knowledgeGate) current() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.valid {
		return g.hash
	}
	return ""
}

func (g *knowledgeGate) wake() {
	if g.changed != nil {
		close(g.changed)
	}
	g.changed = make(chan struct{})
}

// acquire waits for its turn and returns once the version named by hash is installed and no
// session of another version runs. It calls install, under the lock of the gate, when the
// installed version differs. A failed install leaves the version unknown, so the next job
// installs again. release must be called once when the session ends.
func (g *knowledgeGate) acquire(ctx context.Context, hash string, install func() error) error {
	ticket := &gateTicket{hash: hash}
	queued := false
	for {
		g.mu.Lock()
		if g.changed == nil {
			g.changed = make(chan struct{})
		}
		// Only the first in line may enter, and a newcomer is first when nobody waits.
		first := len(g.queue) == 0 && !queued || queued && g.queue[0] == ticket
		if first && (g.users == 0 || (g.valid && g.hash == hash)) {
			if queued {
				g.queue = g.queue[1:]
				// The next in line may share the version, so it gets its look.
				g.wake()
			}
			if !g.valid || g.hash != hash {
				if err := install(); err != nil {
					g.valid = false
					g.wake()
					g.mu.Unlock()
					return err
				}
				g.hash, g.valid = hash, true
			}
			g.users++
			g.mu.Unlock()
			return nil
		}
		if !queued {
			g.queue = append(g.queue, ticket)
			queued = true
		}
		ch := g.changed
		g.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			g.mu.Lock()
			for i, t := range g.queue {
				if t == ticket {
					g.queue = append(g.queue[:i], g.queue[i+1:]...)
					break
				}
			}
			g.wake()
			g.mu.Unlock()
			return ctx.Err()
		}
	}
}

// running reports whether a session of this version runs now.
func (g *knowledgeGate) running(hash string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.users > 0 && g.valid && g.hash == hash
}

// invalidate marks the installed version unknown, so the next job installs it again.
func (g *knowledgeGate) invalidate() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.valid = false
	g.wake()
}

// release ends the use of the installed version.
func (g *knowledgeGate) release() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.users > 0 {
		g.users--
	}
	g.wake()
}

// enterKnowledge waits at the gate for the knowledge of the job, installs it when the
// installed version differs, and checks the hook files against the bundle. The returned
// function ends the use. The wait is bounded by the wall time of a session, which is the
// longest a running session of another version can last: the lease of the run is kept by the
// heartbeat meanwhile.
func (r *Runner) enterKnowledge(ctx context.Context, job api.Job, l *loadedBundle) (func(), error) {
	wait := time.Duration(job.MaxWallSeconds) * time.Second
	if wait <= 0 {
		wait = defaultGateWait
	}
	waitCtx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	err := r.gate.acquire(waitCtx, l.hash(), func() error { return r.installKnowledge(l) })
	if err != nil {
		if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
			return nil, fmt.Errorf("waited %s for the running sessions to end: they use another version of the configuration, and only one can be installed at a time", wait)
		}
		return nil, err
	}
	var once sync.Once
	release := func() { once.Do(r.gate.release) }
	// The gate is held, so the installed version cannot change. The check comes last: a hook
	// is code outside the sandbox, and it runs only when its bytes are the bundle's.
	if err := verifyInstalled(r.configDir, l); err != nil {
		release()
		r.gate.invalidate()
		return nil, err
	}
	if err := verifyHooks(l); err != nil {
		release()
		return nil, fmt.Errorf("the hook files do not match the bundle: %w", err)
	}
	return release, nil
}

// randomName returns a short random suffix for a temporary file.
func randomName() string {
	var b [6]byte
	if _, err := io.ReadFull(rand.Reader, b[:]); err != nil {
		panic(err) // the system source of randomness does not fail
	}
	return hex.EncodeToString(b[:])
}
