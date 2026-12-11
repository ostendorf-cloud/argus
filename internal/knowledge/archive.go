package knowledge

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// ErrLimit is wrapped by every error that stops a read because a cap was reached.
var ErrLimit = errors.New("a limit was reached")

// MaxOtherToolFiles is the largest number of files below tools/ outside tools/claude that
// Argus stores for the diff view without reading them.
const MaxOtherToolFiles = 20

// Tree holds the files of one commit that Argus reads. Paths are relative to the repository
// root with forward slashes. Only the areas that Argus uses are kept: argus.yaml, AGENTS.md,
// skills/, tools/, decisions/ and repositories/.
type Tree struct {
	// Commit is the SHA of the commit. The caller sets it, the archive does not say.
	Commit string
	Files  map[string][]byte
	// Exec marks the files that carry an executable bit.
	Exec map[string]bool
}

// capReader reads from r and fails with ErrLimit when more than left bytes are there. Unlike
// io.LimitReader it does not turn an excess into a clean end of file.
type capReader struct {
	r    io.Reader
	left int64
	what string
}

func (c *capReader) Read(p []byte) (int, error) {
	if c.left <= 0 {
		var one [1]byte
		n, err := c.r.Read(one[:])
		if n > 0 {
			return 0, fmt.Errorf("%w: %s", ErrLimit, c.what)
		}
		return 0, err
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	n, err := c.r.Read(p)
	c.left -= int64(n)
	return n, err
}

// ReadTarball reads the gzip compressed tar archive of one commit, as GitHub serves it. The
// first path component, the directory that wraps the commit, is stripped.
//
// A broken archive and a reached cap on the whole archive are errors, and the cap errors
// wrap ErrLimit. A rule violation of a single entry is a Problem and the entry is left
// out, so the caller sees all of them: unsafe paths, two paths that differ only in case,
// a symlink, hard link or device where only files and directories are valid, and a file
// over its cap. Any problem makes the state invalid. The Tree holds the entries that passed.
//
// Nothing is written to disk. Every file is read into memory only after its size from the
// header passed its cap, and the archive is read through limits on the compressed and the
// decompressed size and on the number of entries.
func ReadTarball(r io.Reader) (Tree, []Problem, error) {
	gz, err := gzip.NewReader(&capReader{r: r, left: MaxTarballCompressed, what: "the archive is larger than 5 MiB"})
	if err != nil {
		if errors.Is(err, ErrLimit) {
			return Tree{}, nil, err
		}
		return Tree{}, nil, errors.New("the archive is not gzip compressed")
	}
	defer func() { _ = gz.Close() }()
	tr := tar.NewReader(&capReader{r: gz, left: MaxTarballExtracted, what: "the archive is larger than 20 MiB when unpacked"})

	rd := &tarReader{
		tree:   Tree{Files: map[string][]byte{}, Exec: map[string]bool{}},
		folded: map[string]string{},
		seen:   map[string]bool{},
		files:  map[string]bool{},
		dirs:   map[string]bool{},
		skills: map[string]*dirStat{},

		checkedDirs: map[string]bool{},

		ruleDirs:  map[string]map[string]*dirStat{},
		ruleTools: map[string]bool{},
	}
	entries := 0
	for len(rd.problems) < MaxProblems {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return rd.tree, rd.problems, nil
		}
		if err != nil {
			if errors.Is(err, ErrLimit) {
				return Tree{}, nil, err
			}
			return Tree{}, nil, errors.New("the archive is not a valid tar file")
		}
		entries++
		if entries > MaxTarballEntries {
			return Tree{}, nil, fmt.Errorf("%w: the archive has more than %d entries", ErrLimit, MaxTarballEntries)
		}
		if err := rd.entry(tr, hdr, entries); err != nil {
			return Tree{}, nil, err
		}
	}
	rd.problems = append(rd.problems, Problem{Message: "the archive has more problems, the list stops here"})
	return rd.tree, rd.problems, nil
}

type dirStat struct {
	files int
	bytes int64
}

type tarReader struct {
	tree     Tree
	problems []Problem
	folded   map[string]string
	seen     map[string]bool
	files    map[string]bool
	dirs     map[string]bool
	// checkedDirs holds the directories whose case and file conflicts are checked already.
	checkedDirs map[string]bool
	wrapper     string
	skills      map[string]*dirStat
	other       int
	hooks       int
	records     int
	pipelines   int
	// skillTotal counts the skill directories of the whole state, global and per repository.
	skillTotal int
	// ruleDirs maps the lower case key of a directory below repositories/ to its skills.
	ruleDirs map[string]map[string]*dirStat
	// ruleTools marks the directories whose tools directory was reported.
	ruleTools map[string]bool
	// cur is the skill directory of the file that is read now, so its size is counted.
	cur *dirStat
}

func (t *tarReader) add(rel string, warning bool, format string, args ...any) {
	t.problems = append(t.problems, Problem{Path: rel, Message: fmt.Sprintf(format, args...), Warning: warning})
}

var unsafePathReason = []string{
	"the path is empty or too long",
	"the path is not valid UTF-8",
	"the path holds a NUL byte or a backslash",
	"the path is absolute",
	"the path holds an empty, . or .. segment",
	"a path component is longer than 255 bytes",
	"the path has more than 40 segments",
}

// splitArchivePath checks a path of the archive and returns its segments, or the index of the
// violated rule in unsafePathReason.
func splitArchivePath(name string) ([]string, int) {
	name = strings.TrimSuffix(name, "/")
	switch {
	case name == "" || len(name) > MaxPathBytes:
		return nil, 0
	case !utf8.ValidString(name):
		return nil, 1
	case strings.ContainsAny(name, "\x00\\"):
		return nil, 2
	case strings.HasPrefix(name, "/"):
		return nil, 3
	}
	if strings.Count(name, "/") >= MaxPathDepth {
		return nil, 6
	}
	segs := strings.Split(name, "/")
	for _, s := range segs {
		if s == "" || s == "." || s == ".." {
			return nil, 4
		}
		if len(s) > MaxPathComponent {
			return nil, 5
		}
	}
	return segs, -1
}

// freshAncestors returns the directories above rel that no earlier entry has checked,
// shallowest first. A directory that passed the checks passed them with all its own parents,
// so the walk up stops at the first one it knows. This keeps the work per entry in step with
// the new part of the path and not with its depth squared.
func (t *tarReader) freshAncestors(rel string) []string {
	var fresh []string
	for end := len(rel); ; {
		j := strings.LastIndexByte(rel[:end], '/')
		if j < 0 {
			break
		}
		anc := rel[:j]
		if t.checkedDirs[anc] {
			break
		}
		fresh = append(fresh, anc)
		end = j
	}
	slices.Reverse(fresh)
	return fresh
}

func (t *tarReader) entry(tr *tar.Reader, hdr *tar.Header, n int) error {
	if hdr.Typeflag == tar.TypeXGlobalHeader {
		return nil
	}
	segs, bad := splitArchivePath(hdr.Name)
	if bad >= 0 {
		t.add("", false, "entry %d of the archive has an unsafe path: %s", n, unsafePathReason[bad])
		return nil
	}
	if hdr.Typeflag == tar.TypeReg && strings.HasSuffix(hdr.Name, "/") {
		t.add("", false, "entry %d of the archive is a regular file with a name that ends in a slash", n)
		return nil
	}
	// Every entry lies in the one directory that wraps the commit.
	if t.wrapper == "" {
		t.wrapper = segs[0]
	} else if segs[0] != t.wrapper {
		t.add("", false, "entry %d of the archive is outside the directory that wraps the commit", n)
		return nil
	}
	if len(segs) < 2 {
		// The wrapper directory itself.
		return nil
	}
	rel := strings.Join(segs[1:], "/")
	// A case insensitive file system, as on a macOS runner, would merge two paths that
	// differ only in case. The same goes for the directories above a path.
	fresh := t.freshAncestors(rel)
	for _, anc := range fresh {
		if prev, ok := t.folded[strings.ToLower(anc)]; ok && prev != anc {
			t.add(rel, false, "the path differs from another path only in case")
			return nil
		}
	}
	for _, anc := range fresh {
		t.folded[strings.ToLower(anc)] = anc
	}
	// A path must not be a file and the directory of another entry at once.
	for _, anc := range fresh {
		if t.files[anc] {
			t.add(rel, false, "the path lies below a file of the same name")
			return nil
		}
		t.dirs[anc] = true
		t.checkedDirs[anc] = true
	}
	if hdr.Typeflag == tar.TypeDir {
		if t.files[rel] {
			t.add(rel, false, "the path is both a file and a directory")
			return nil
		}
		t.dirs[rel] = true
	} else {
		if t.dirs[rel] {
			t.add(rel, false, "the path is both a file and a directory")
			return nil
		}
		t.files[rel] = true
	}
	key := strings.ToLower(rel)
	if prev, ok := t.folded[key]; ok && prev != rel {
		t.add(rel, false, "the path differs from another path only in case")
		return nil
	}
	if t.seen[rel] {
		t.add(rel, false, "the path appears twice in the archive")
		return nil
	}
	t.seen[rel] = true
	t.folded[key] = rel

	top := segs[1]
	if !relevantTop(top) {
		return nil
	}
	// Names inside the indexed folders are ASCII only. This keeps two names from meeting
	// on a file system that folds case or normalises Unicode, and keeps control and shell
	// characters out of the names that a runner writes. The name is not repeated here.
	if !safePath(rel) {
		t.add("", false, "a name below %s uses characters other than ASCII letters, digits, . _ and -", top)
		return nil
	}
	// The reader turns the old regular file flag into TypeReg or TypeDir.
	isFile := hdr.Typeflag == tar.TypeReg
	isDir := hdr.Typeflag == tar.TypeDir
	if !isFile && !isDir {
		t.add(rel, false, "only files and directories are allowed here, not a symbolic link, hard link or device")
		return nil
	}
	single := len(segs) == 2
	switch top {
	case ManifestFile, "AGENTS.md":
		if !single || !isFile {
			t.add(rel, false, "%s must be a regular file", top)
			return nil
		}
	default:
		if single {
			if !isDir {
				t.add(rel, false, "%s must be a directory", top)
			}
			return nil
		}
	}
	t.cur = nil
	var limit int64
	var ok bool
	if top == RulesDir {
		limit, ok = t.ruleLimit(rel, segs[1:], isDir)
	} else if !isDir {
		limit, ok = t.limitFor(rel, segs[1:])
	}
	if !ok {
		return nil
	}
	if hdr.Size < 0 || hdr.Size > limit {
		t.add(rel, false, "the file is larger than %d KiB", limit>>10)
		return nil
	}
	buf := make([]byte, hdr.Size)
	if _, err := io.ReadFull(tr, buf); err != nil {
		if errors.Is(err, ErrLimit) {
			return err
		}
		return errors.New("the archive is not a valid tar file")
	}
	t.tree.Files[rel] = buf
	if t.cur != nil {
		t.cur.bytes += hdr.Size
	}
	if hdr.Mode&0o111 != 0 {
		t.tree.Exec[rel] = true
	}
	return nil
}

func relevantTop(top string) bool {
	switch top {
	case ManifestFile, "AGENTS.md", "skills", "tools", "decisions", RulesDir, PipelineDir:
		return true
	}
	return false
}

var recordFilePattern = regexp.MustCompile(`^\d{4}-[a-z0-9]+(-[a-z0-9]+)*\.md$`)

// limitFor returns the size cap of a regular file, and false when the file is left out. It
// counts the files per area, so a cap on a count is enforced before the file is read.
func (t *tarReader) limitFor(rel string, segs []string) (int64, bool) {
	switch segs[0] {
	case ManifestFile:
		return MaxManifest, true
	case "AGENTS.md":
		return MaxInstructions, true
	case "skills":
		if len(segs) == 2 {
			t.add(rel, true, "the file is ignored, the skills directory holds only skill directories")
			return 0, false
		}
		return t.skillLimit(rel, segs, t.skills, MaxSkillsPerState, "the repository has more than %d skills")
	case "tools":
		switch {
		case rel == SettingsFile:
			return MaxSettingsFile, true
		case path.Dir(rel) == HooksDir:
			if t.hooks >= MaxHookFiles {
				t.add(rel, false, "there are more than %d hook files", MaxHookFiles)
				return 0, false
			}
			t.hooks++
			return MaxHookFile, true
		case strings.HasPrefix(rel, HooksDir+"/"):
			t.add(rel, false, "a hook file must lie directly in %s", HooksDir)
			return 0, false
		}
		if t.other >= MaxOtherToolFiles {
			t.add(rel, false, "there are more than %d other files below tools", MaxOtherToolFiles)
			return 0, false
		}
		t.other++
		return MaxOtherToolFile, true
	case PipelineDir:
		if len(segs) != 2 || !strings.HasSuffix(segs[1], ".yaml") {
			t.add(rel, true, "the file is ignored, a pipeline is %s/<name>.yaml", PipelineDir)
			return 0, false
		}
		if t.pipelines >= MaxPipelines {
			t.add(rel, false, "there are more than %d pipelines", MaxPipelines)
			return 0, false
		}
		t.pipelines++
		return MaxPipelineFile, true
	case "decisions":
		if len(segs) != 2 || !recordFilePattern.MatchString(segs[1]) {
			t.add(rel, true, "the file is ignored, a record is decisions/NNNN-slug.md")
			return 0, false
		}
		if t.records >= MaxRecordFiles {
			t.add(rel, false, "there are more than %d decision records", MaxRecordFiles)
			return 0, false
		}
		t.records++
		return MaxRecordFile, true
	}
	return 0, false
}

// skillLimit counts one file of a skill directory and returns its size cap. segs start at
// "skills": skills/<name>/<file...>. dirs holds the skill directories of the area, and maxDirs
// is the cap of the area. The cap of the whole state applies as well.
func (t *tarReader) skillLimit(rel string, segs []string, dirs map[string]*dirStat, maxDirs int, tooMany string) (int64, bool) {
	if len(segs) == 2 {
		t.add(rel, true, "the file is ignored, the skills directory holds only skill directories")
		return 0, false
	}
	st := dirs[segs[1]]
	if st == nil {
		switch {
		case len(dirs) >= maxDirs:
			t.add(rel, false, tooMany, maxDirs)
			return 0, false
		case t.skillTotal >= MaxSkillsPerState:
			t.add(rel, false, "the repository has more than %d skills", MaxSkillsPerState)
			return 0, false
		}
		st = &dirStat{}
		dirs[segs[1]] = st
		t.skillTotal++
	}
	if len(segs)-2 > MaxSkillDepth {
		t.add(rel, false, "the file is nested deeper than %d levels in its skill", MaxSkillDepth)
		return 0, false
	}
	if st.files >= MaxSkillDirFiles {
		t.add(rel, false, "the skill has more than %d files", MaxSkillDirFiles)
		return 0, false
	}
	st.files++
	t.cur = st
	limit := int64(MaxSkillDirBytes) - st.bytes
	if len(segs) == 3 && segs[2] == SkillFile {
		limit = min(limit, MaxSkillFile)
	}
	if limit < 0 {
		limit = 0
	}
	return limit, true
}

// ruleLimit applies the rules of an entry below repositories/ and returns the size cap of a
// file that is to be read. A directory, or an entry that breaks a rule, is not read.
func (t *tarReader) ruleLimit(rel string, segs []string, isDir bool) (int64, bool) {
	if len(segs) == 2 {
		switch {
		case !isDir:
			t.add(rel, false, "a file must lie in %s/<owner>/<name>/", RulesDir)
		case !ValidRuleOwner(segs[1], MaxRuleOwner):
			t.add(rel, false, "the owner directory name is not a GitHub owner name")
		}
		return 0, false
	}
	rp, msg := splitRulePath(rel)
	if msg != "" {
		t.add(rel, false, "%s", msg)
		return 0, false
	}
	dirs, known := t.ruleDirs[rp.Key]
	if !known {
		if len(t.ruleDirs) >= MaxRuleDirs {
			t.add(rel, false, "the state has more than %d directories below %s", MaxRuleDirs, RulesDir)
			return 0, false
		}
		dirs = map[string]*dirStat{}
		t.ruleDirs[rp.Key] = dirs
	}
	if len(rp.Rest) == 0 {
		if !isDir {
			t.add(rel, false, "a file must lie in %s/<owner>/<name>/", RulesDir)
		}
		return 0, false
	}
	switch rp.Rest[0] {
	case "tools":
		// One problem per repository directory is enough.
		if !t.ruleTools[rp.Key] {
			t.ruleTools[rp.Key] = true
			t.add(rel, false, "tool settings and hooks per repository are not supported, remove the directory")
		}
		return 0, false
	case "AGENTS.md":
		if len(rp.Rest) != 1 || isDir {
			t.add(rel, false, "AGENTS.md must be a regular file")
			return 0, false
		}
		return MaxRuleInstructions, true
	case "skills":
		if isDir {
			return 0, false
		}
		if len(rp.Rest) == 1 {
			t.add(rel, false, "skills must be a directory")
			return 0, false
		}
		return t.skillLimit(rel, rp.Rest, dirs, MaxRuleDirSkills, "the directory has more than %d skills")
	case RuleRecordSub:
		if isDir {
			return 0, false
		}
		if len(rp.Rest) != 2 || !recordFilePattern.MatchString(rp.Rest[1]) {
			t.add(rel, true, "the file is ignored, a record is %s/NNNN-slug.md", RuleRecordSub)
			return 0, false
		}
		if t.records >= MaxRecordFiles {
			t.add(rel, false, "there are more than %d decision records", MaxRecordFiles)
			return 0, false
		}
		t.records++
		return MaxRecordFile, true
	}
	if !isDir {
		t.add(rel, true, "the file is ignored, a repository directory holds AGENTS.md, skills and decisions only")
	}
	return 0, false
}
