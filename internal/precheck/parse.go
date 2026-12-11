// Package precheck runs cheap, deterministic checks on the diff of a pull request.
// The scheduler runs them before a review agent is paid for.
// All functions are pure: no I/O and no git calls.
//
// A binary file has no added or removed lines, so it counts as zero changed lines
// in the size limit and does not count as a touched test file.
//
// Exemptions never come from the diff. A generated-code marker or a file name proves nothing,
// so only the path prefixes in Plan.Generated exempt files from the size limit and the
// tests-touched check. Lock files are exempt while their manifest is in scope or in the diff.
// Every exempt file is listed as an informational finding. Lint suppressions are matched
// without a string literal exception, so a marker inside a string also counts.
package precheck

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Status is the kind of change of one file.
type Status string

const (
	StatusAdded    Status = "added"
	StatusModified Status = "modified"
	StatusDeleted  Status = "deleted"
	StatusRenamed  Status = "renamed"
)

// Line is one added or removed line without its diff prefix.
// For an added line Number is the line number in the new file.
// For a removed line Number is the line number in the old file, because
// the line does not exist in the new file.
type Line struct {
	Number int
	Text   string
}

// File is one file of a diff.
type File struct {
	// OldPath is empty for an added file. A copy keeps its source here.
	OldPath string
	// NewPath is empty for a deleted file.
	NewPath string
	Status  Status
	Binary  bool
	// ModeChange is true when the file mode changed, for example 100644 to 100755.
	ModeChange       bool
	OldMode, NewMode string
	// IndexMode is the mode on the index line, which git writes when the mode did not change.
	IndexMode      string
	Added, Removed []Line
	// Context holds the unchanged lines that the hunks show. Number is the line number in the
	// old file.
	Context []Line
	// AddedCR is true when an added line ended with a carriage return. The lines in Added
	// are without it, so a byte for byte comparison must read this flag.
	AddedCR bool
	// AddedNoEOL is true when a "\ No newline at end of file" marker followed an added line.
	AddedNoEOL bool
}

// gitSymlinkMode is the mode of a symbolic link in git.
const gitSymlinkMode = "120000"

// IsLink reports whether the file, after the change, is a symbolic link. A deleted file is none.
func (f File) IsLink() bool {
	if f.Status == StatusDeleted || f.NewPath == "" {
		return false
	}
	if f.NewMode != "" {
		return f.NewMode == gitSymlinkMode
	}
	return f.IndexMode == gitSymlinkMode
}

// LinkTarget returns the target of a link that the diff adds, and false when the diff does not
// show it, as for a pure rename. The content of a link is its target on one line.
func (f File) LinkTarget() (string, bool) {
	if len(f.Added) != 1 {
		return "", false
	}
	return f.Added[0].Text, true
}

// Path is the path that identifies the file: the new path, or the old path of a deleted file.
func (f File) Path() string {
	if f.NewPath != "" {
		return f.NewPath
	}
	return f.OldPath
}

// Diff is a parsed unified diff.
type Diff struct {
	Files []File
}

// ErrEmpty is returned for an empty input. An empty diff is never treated as a pass.
var ErrEmpty = errors.New("diff is empty")

var hunkRe = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)

// Parse reads a unified diff as `git diff` prints it.
// It is strict: input it does not understand is an error, so a caller never
// treats a half read diff as a clean one. Combined diffs are not supported.
// It expects the default a/ and b/ path prefixes.
func Parse(raw string) (Diff, error) {
	if strings.TrimSpace(raw) == "" {
		return Diff{}, ErrEmpty
	}
	lines := strings.Split(raw, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}

	var d Diff
	var cur *File
	sawPaths := false
	// copied is true when the entry names the source of a copy. Only then may a file that
	// counts as added keep an old path.
	copied := false

	finish := func() error {
		if cur == nil {
			return nil
		}
		// A deleted file has no new path, and an added file has no old path unless it is a copy.
		// An entry that says otherwise names a path the checks would not see.
		if cur.Status == StatusDeleted && cur.NewPath != "" && cur.NewPath != cur.OldPath {
			return fmt.Errorf("deleted file %q names the different new path %q", truncate(cur.OldPath, 60), truncate(cur.NewPath, 60))
		}
		if cur.Status == StatusAdded && !copied && cur.OldPath != "" {
			return fmt.Errorf("added file %q names an old path", truncate(cur.NewPath, 60))
		}
		// The 'diff --git' line names both sides even for an add or a delete.
		if cur.Status == StatusDeleted {
			cur.NewPath = ""
		}
		if cur.Path() == "" {
			return errors.New("file entry without a path")
		}
		if cur.Status == StatusRenamed && (cur.OldPath == "" || cur.NewPath == "") {
			return fmt.Errorf("rename of %q lacks a source or target path", cur.Path())
		}
		d.Files = append(d.Files, *cur)
		cur = nil
		return nil
	}

	for i := 0; i < len(lines); {
		line := strings.TrimSuffix(lines[i], "\r")
		if strings.HasPrefix(line, "diff --git ") {
			if err := finish(); err != nil {
				return Diff{}, err
			}
			oldP, newP, err := parseGitHeader(strings.TrimPrefix(line, "diff --git "))
			if err != nil {
				return Diff{}, fmt.Errorf("line %d: %w", i+1, err)
			}
			cur = &File{OldPath: oldP, NewPath: newP, Status: StatusModified}
			sawPaths = false
			copied = false
			i++
			continue
		}
		if cur == nil {
			return Diff{}, fmt.Errorf("line %d: content before the first file header", i+1)
		}
		if strings.HasPrefix(line, "diff ") {
			return Diff{}, fmt.Errorf("line %d: unsupported diff format: %q", i+1, line)
		}

		isStatusLine := strings.HasPrefix(line, "deleted file mode ") || strings.HasPrefix(line, "new file mode ") ||
			strings.HasPrefix(line, "rename from ") || strings.HasPrefix(line, "copy from ")
		if isStatusLine && cur.Status != StatusModified {
			return Diff{}, fmt.Errorf("line %d: a second kind of change for one file", i+1)
		}

		switch {
		case line == "":
			// Blank separators occur in binary patches and trailing output.
		case strings.HasPrefix(line, "old mode "):
			cur.ModeChange = true
			cur.OldMode = strings.TrimPrefix(line, "old mode ")
		case strings.HasPrefix(line, "new mode "):
			cur.ModeChange = true
			cur.NewMode = strings.TrimPrefix(line, "new mode ")
		case strings.HasPrefix(line, "deleted file mode "):
			cur.Status = StatusDeleted
			cur.OldMode = strings.TrimPrefix(line, "deleted file mode ")
		case strings.HasPrefix(line, "new file mode "):
			cur.Status = StatusAdded
			cur.OldPath = ""
			cur.NewMode = strings.TrimPrefix(line, "new file mode ")
		case strings.HasPrefix(line, "index "):
			// "index 1111111..2222222 100644": the mode is there when it did not change.
			if fields := strings.Fields(line); len(fields) == 3 {
				cur.IndexMode = fields[2]
			}
		case strings.HasPrefix(line, "similarity index "),
			strings.HasPrefix(line, "dissimilarity index "):
			// Metadata the checks do not need.
		case strings.HasPrefix(line, "rename from "), strings.HasPrefix(line, "copy from "):
			p, err := parsePathValue(line[strings.Index(line, " from ")+len(" from "):])
			if err != nil {
				return Diff{}, fmt.Errorf("line %d: %w", i+1, err)
			}
			cur.OldPath = p
			if strings.HasPrefix(line, "rename") {
				cur.Status = StatusRenamed
			} else {
				cur.Status = StatusAdded
				copied = true
			}
		case strings.HasPrefix(line, "rename to "), strings.HasPrefix(line, "copy to "):
			p, err := parsePathValue(line[strings.Index(line, " to ")+len(" to "):])
			if err != nil {
				return Diff{}, fmt.Errorf("line %d: %w", i+1, err)
			}
			cur.NewPath = p
		case strings.HasPrefix(line, "Binary files ") && strings.HasSuffix(line, " differ"):
			cur.Binary = true
		case line == "GIT binary patch":
			cur.Binary = true
			// The patch body is base85 text. Skip to the next file header.
			for i+1 < len(lines) && !strings.HasPrefix(lines[i+1], "diff --git ") {
				i++
			}
		case strings.HasPrefix(line, "--- "):
			if sawPaths {
				return Diff{}, fmt.Errorf("line %d: unexpected file header inside a file entry", i+1)
			}
			if i+1 >= len(lines) || !strings.HasPrefix(lines[i+1], "+++ ") {
				return Diff{}, fmt.Errorf("line %d: '---' line without a '+++' line", i+1)
			}
			oldP, err := parseSidePath(line[4:], "a/")
			if err != nil {
				return Diff{}, fmt.Errorf("line %d: %w", i+1, err)
			}
			newP, err := parseSidePath(strings.TrimSuffix(lines[i+1], "\r")[4:], "b/")
			if err != nil {
				return Diff{}, fmt.Errorf("line %d: %w", i+2, err)
			}
			// These lines hold the exact paths, so they win over the ambiguous
			// 'diff --git' line. /dev/null yields an empty path.
			if cur.Status != StatusRenamed || oldP != "" {
				cur.OldPath = oldP
			}
			if cur.Status != StatusRenamed || newP != "" {
				cur.NewPath = newP
			}
			sawPaths = true
			i++ // consume the '+++' line
		case strings.HasPrefix(line, "@@ "):
			if !sawPaths {
				return Diff{}, fmt.Errorf("line %d: hunk before the file header", i+1)
			}
			next, err := parseHunk(lines, i, cur)
			if err != nil {
				return Diff{}, err
			}
			i = next
			continue
		default:
			return Diff{}, fmt.Errorf("line %d: unexpected line: %q", i+1, truncate(line, 60))
		}
		i++
	}
	if err := finish(); err != nil {
		return Diff{}, err
	}
	if len(d.Files) == 0 {
		return Diff{}, errors.New("no file header found")
	}
	return d, nil
}

// parseHunk consumes one hunk starting at lines[start] and returns the index of the next line.
func parseHunk(lines []string, start int, f *File) (int, error) {
	m := hunkRe.FindStringSubmatch(lines[start])
	if m == nil {
		return 0, fmt.Errorf("line %d: malformed hunk header: %q", start+1, truncate(lines[start], 60))
	}
	num := func(s string, def int) int {
		if s == "" {
			return def
		}
		n, _ := strconv.Atoi(s) // digits only, guaranteed by the regexp
		return n
	}
	oldNo, oldLeft := num(m[1], 0), num(m[2], 1)
	newNo, newLeft := num(m[3], 0), num(m[4], 1)
	// A zero length hunk reports the line before the change.
	if oldLeft == 0 {
		oldNo++
	}
	if newLeft == 0 {
		newNo++
	}

	i := start + 1
	for oldLeft > 0 || newLeft > 0 {
		if i >= len(lines) {
			return 0, fmt.Errorf("line %d: hunk ends early, %d old and %d new lines missing", i+1, oldLeft, newLeft)
		}
		l := lines[i]
		var c byte
		if l != "" {
			c = l[0]
		}
		switch c {
		case ' ', 0: // an empty line is a context line whose space was stripped
			if oldLeft == 0 || newLeft == 0 {
				return 0, fmt.Errorf("line %d: context line beyond the hunk length", i+1)
			}
			// Git always prints the space. A blank line that would end the hunk cannot be told
			// from padding after a truncated diff, so it is not accepted.
			if l == "" && oldLeft == 1 && newLeft == 1 {
				return 0, fmt.Errorf("line %d: hunk ends early, a blank line cannot complete it", i+1)
			}
			f.Context = append(f.Context, Line{Number: oldNo, Text: strings.TrimSuffix(strings.TrimPrefix(l, " "), "\r")})
			oldLeft--
			newLeft--
			oldNo++
			newNo++
		case '-':
			if oldLeft == 0 {
				return 0, fmt.Errorf("line %d: removed line beyond the hunk length", i+1)
			}
			f.Removed = append(f.Removed, Line{Number: oldNo, Text: strings.TrimSuffix(l[1:], "\r")})
			oldLeft--
			oldNo++
		case '+':
			if newLeft == 0 {
				return 0, fmt.Errorf("line %d: added line beyond the hunk length", i+1)
			}
			if strings.HasSuffix(l, "\r") {
				f.AddedCR = true
			}
			f.Added = append(f.Added, Line{Number: newNo, Text: strings.TrimSuffix(l[1:], "\r")})
			newLeft--
			newNo++
		case '\\':
			// "\ No newline at end of file" belongs to the previous line.
			if i > start+1 && lines[i-1] != "" && lines[i-1][0] == '+' {
				f.AddedNoEOL = true
			}
		default:
			return 0, fmt.Errorf("line %d: unexpected line in hunk: %q", i+1, truncate(l, 60))
		}
		i++
	}
	for i < len(lines) && strings.HasPrefix(lines[i], "\\") {
		if lines[i-1] != "" && lines[i-1][0] == '+' {
			f.AddedNoEOL = true
		}
		i++
	}
	return i, nil
}

// parseGitHeader splits the arguments of a 'diff --git' line into old and new path.
// With a rename the split can be ambiguous. The rename lines correct it later.
func parseGitHeader(rest string) (string, string, error) {
	if strings.HasPrefix(rest, `"`) {
		first, after, err := readQuoted(rest)
		if err != nil {
			return "", "", err
		}
		after = strings.TrimPrefix(after, " ")
		second := after
		if strings.HasPrefix(after, `"`) {
			var tail string
			second, tail, err = readQuoted(after)
			if err != nil {
				return "", "", err
			}
			if tail != "" {
				return "", "", fmt.Errorf("trailing text after file header: %q", truncate(tail, 40))
			}
		}
		if second == "" {
			return "", "", errors.New("file header lacks a second path")
		}
		return strings.TrimPrefix(first, "a/"), strings.TrimPrefix(second, "b/"), nil
	}
	if i := strings.Index(rest, ` "b/`); i >= 0 {
		second, tail, err := readQuoted(rest[i+1:])
		if err != nil {
			return "", "", err
		}
		if tail != "" {
			return "", "", fmt.Errorf("trailing text after file header: %q", truncate(tail, 40))
		}
		return strings.TrimPrefix(rest[:i], "a/"), strings.TrimPrefix(second, "b/"), nil
	}
	// Both unquoted. Prefer the split where both sides name the same file.
	first := -1
	for off := 0; ; {
		j := strings.Index(rest[off:], " b/")
		if j < 0 {
			break
		}
		j += off
		if first < 0 {
			first = j
		}
		if strings.TrimPrefix(rest[:j], "a/") == rest[j+3:] {
			return strings.TrimPrefix(rest[:j], "a/"), rest[j+3:], nil
		}
		off = j + 1
	}
	if first < 0 {
		return "", "", fmt.Errorf("malformed file header: %q", truncate(rest, 60))
	}
	return strings.TrimPrefix(rest[:first], "a/"), rest[first+3:], nil
}

// parseSidePath reads the path of a '---' or '+++' line. /dev/null yields "".
func parseSidePath(s, prefix string) (string, error) {
	s = strings.TrimRight(s, "\t")
	if s == "/dev/null" {
		return "", nil
	}
	p, err := parsePathValue(s)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(p, prefix) {
		return "", fmt.Errorf("path %q lacks the %q prefix", truncate(p, 60), prefix)
	}
	return strings.TrimPrefix(p, prefix), nil
}

// parsePathValue reads a path that git may have quoted.
func parsePathValue(s string) (string, error) {
	s = strings.TrimRight(s, "\t")
	if !strings.HasPrefix(s, `"`) {
		if s == "" {
			return "", errors.New("empty path")
		}
		return s, nil
	}
	p, tail, err := readQuoted(s)
	if err != nil {
		return "", err
	}
	if tail != "" {
		return "", fmt.Errorf("trailing text after quoted path: %q", truncate(tail, 40))
	}
	return p, nil
}

// readQuoted reads one C-style quoted token from the start of s.
// Git writes non-ASCII bytes as octal escapes, which strconv.Unquote decodes to bytes.
func readQuoted(s string) (value, rest string, err error) {
	for j := 1; j < len(s); j++ {
		switch s[j] {
		case '\\':
			j++
		case '"':
			v, uerr := strconv.Unquote(s[:j+1])
			if uerr != nil {
				return "", "", fmt.Errorf("bad quoted path %s: %w", truncate(s[:j+1], 60), uerr)
			}
			return v, s[j+1:], nil
		}
	}
	return "", "", fmt.Errorf("unterminated quoted path: %q", truncate(s, 60))
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
