package knowledge

import (
	"errors"
	"strings"
	"unicode/utf8"
)

// Globs know three wildcards and nothing else. "*" matches any run of characters inside one
// path segment, "?" matches one character inside one segment, and "**" as a whole segment
// matches zero or more segments. No regular expression is built from a glob. The match runs
// in time proportional to the number of pattern segments times the number of path segments.

// MaxGlobLen is the longest glob in bytes.
const MaxGlobLen = 200

// CheckGlob reports why a glob is not valid, or nil. A valid glob is relative, has no ".."
// or empty segment, uses "**" only as a whole segment and holds none of the characters
// [ ] { } and backslash.
func CheckGlob(glob string) error {
	switch {
	case glob == "":
		return errors.New("the pattern is empty")
	case len(glob) > MaxGlobLen:
		return errors.New("the pattern is too long")
	case !utf8.ValidString(glob):
		return errors.New("the pattern is not valid UTF-8")
	case strings.HasPrefix(glob, "/"):
		return errors.New("the pattern must be relative")
	}
	for _, r := range glob {
		if r < 0x20 || r == 0x7f {
			return errors.New("the pattern holds a control character")
		}
		if strings.ContainsRune(`[]{}\`, r) {
			return errors.New("the pattern may use only the wildcards *, ** and ?")
		}
	}
	for _, seg := range strings.Split(glob, "/") {
		switch {
		case seg == "":
			return errors.New("the pattern has an empty path segment")
		case seg == "..":
			return errors.New("the pattern must not hold a parent directory segment")
		case seg == ".":
			return errors.New("the pattern must not hold a . segment")
		case seg != "**" && strings.Contains(seg, "**"):
			return errors.New("** must be a whole path segment")
		}
	}
	return nil
}

func splitPath(p string) []string {
	p = strings.TrimPrefix(p, "./")
	p = strings.Trim(p, "/")
	if p == "" {
		return nil
	}
	return strings.Split(p, "/")
}

// MatchGlob reports whether path matches glob. A glob that fails CheckGlob matches nothing.
func MatchGlob(glob, path string) bool {
	if CheckGlob(glob) != nil {
		return false
	}
	return matchSegments(collapse(strings.Split(glob, "/")), splitPath(path))
}

// collapse merges runs of "**" into one, so a hostile pattern costs no more than a short one.
func collapse(pat []string) []string {
	out := pat[:0:0]
	for _, s := range pat {
		if s == "**" && len(out) > 0 && out[len(out)-1] == "**" {
			continue
		}
		out = append(out, s)
	}
	return out
}

func matchSegments(pat, path []string) bool {
	// reach[j] is true when the pattern segments seen so far match the first j path segments.
	reach := make([]bool, len(path)+1)
	reach[0] = true
	next := make([]bool, len(path)+1)
	for _, seg := range pat {
		for j := range next {
			next[j] = false
		}
		if seg == "**" {
			seen := false
			for j := 0; j <= len(path); j++ {
				seen = seen || reach[j]
				next[j] = seen
			}
		} else {
			for j := 0; j < len(path); j++ {
				if reach[j] && matchSegment(seg, path[j]) {
					next[j+1] = true
				}
			}
		}
		reach, next = next, reach
	}
	return reach[len(path)]
}

// matchSegment matches one pattern segment with * and ? against one path segment.
// It keeps one backtrack point, so it needs at most len(pattern)*len(name) steps.
func matchSegment(pat, name string) bool {
	p, n := 0, 0
	star, mark := -1, 0
	for n < len(name) {
		switch {
		case p < len(pat) && pat[p] == '*':
			star, mark = p, n
			p++
		case p < len(pat) && pat[p] == '?':
			_, w := utf8.DecodeRuneInString(name[n:])
			p++
			n += w
		case p < len(pat) && pat[p] == name[n]:
			p++
			n++
		case star >= 0:
			_, w := utf8.DecodeRuneInString(name[mark:])
			mark += w
			p, n = star+1, mark
		default:
			return false
		}
	}
	for p < len(pat) && pat[p] == '*' {
		p++
	}
	return p == len(pat)
}

// Overlaps reports whether a change at the planned path may touch what the glob names.
//
// It takes the literal prefix of the glob, which is the segments before the first segment
// with a wildcard. When the prefix is not empty, the glob and the planned path overlap when
// one of the two is a path prefix of the other. When the prefix is empty, as in "**/*.tf",
// they overlap only when MatchGlob accepts the planned path. The code cannot tell a file
// from a directory, so a planned directory never overlaps such a glob.
func Overlaps(glob, planned string) bool {
	if CheckGlob(glob) != nil {
		return false
	}
	pp := splitPath(planned)
	if len(pp) == 0 {
		return false
	}
	var prefix []string
	for _, seg := range strings.Split(glob, "/") {
		if strings.ContainsAny(seg, "*?") {
			break
		}
		prefix = append(prefix, seg)
	}
	if len(prefix) == 0 {
		return MatchGlob(glob, planned)
	}
	n := min(len(prefix), len(pp))
	for i := 0; i < n; i++ {
		if prefix[i] != pp[i] {
			return false
		}
	}
	return true
}
