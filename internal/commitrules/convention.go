package commitrules

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// This file holds the naming rules of the owner: Conventional Commits for every subject
// line, `<type>/<slug>` for every branch, and no trace of the tool in what reaches GitHub.

// Types are the Conventional Commits types a commit, a pull request title and a branch may
// start with. The list is fixed.
var Types = []string{"feat", "fix", "docs", "refactor", "test", "chore", "ci", "build", "perf", "style"}

const (
	// MaxSubject is the longest subject line of a commit, in characters.
	MaxSubject = 72
	// MinSlug and MaxSlug bound the slug of a branch name.
	MinSlug = 3
	MaxSlug = 50
)

var (
	subjectRE = regexp.MustCompile(`^(` + strings.Join(Types, "|") + `)(\([A-Za-z0-9][A-Za-z0-9._/-]*\))?(!)?: (\S.*)$`)
	prefixRE  = regexp.MustCompile(`^(` + strings.Join(Types, "|") + `)(\([^)]*\))?!?:\s+`)
	slugRE    = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	argusRE   = regexp.MustCompile(`(?i)argus`)
)

// ValidType reports whether t is one of Types.
func ValidType(t string) bool {
	for _, x := range Types {
		if x == t {
			return true
		}
	}
	return false
}

// TypeList is the list of types for a message to the owner.
func TypeList() string { return strings.Join(Types, ", ") }

// CheckSubject checks one subject line against Conventional Commits: `type(scope)!: subject`
// with a type of Types, at most MaxSubject characters and no trailing period.
func CheckSubject(subject string) error {
	switch {
	case strings.ContainsAny(subject, "\r\n"):
		return errors.New("the subject must be one line")
	case !subjectRE.MatchString(subject):
		return fmt.Errorf("the subject %q does not follow Conventional Commits, `type(scope)!: subject` with a type of %s", subject, TypeList())
	case utf8.RuneCountInString(subject) > MaxSubject:
		return fmt.Errorf("the subject has %d characters, the limit is %d", utf8.RuneCountInString(subject), MaxSubject)
	case strings.HasSuffix(strings.TrimRightFunc(subject, unicode.IsSpace), "."):
		return errors.New("the subject must not end with a period")
	}
	return nil
}

// FirstLine returns the subject line of a commit message.
func FirstLine(message string) string {
	line, _, _ := strings.Cut(strings.ReplaceAll(message, "\r\n", "\n"), "\n")
	return strings.TrimRightFunc(line, unicode.IsSpace)
}

// ValidSlug reports whether s is a branch slug: MinSlug to MaxSlug characters of a-z, 0-9 and
// "-", with no leading, trailing or doubled "-".
func ValidSlug(s string) bool {
	return len(s) >= MinSlug && len(s) <= MaxSlug && slugRE.MatchString(s)
}

// CheckBranch checks a branch name of the form `<type>/<slug>`.
func CheckBranch(name string) error {
	typ, slug, ok := strings.Cut(name, "/")
	switch {
	case !ok || !ValidType(typ):
		return fmt.Errorf("the branch %q does not start with one of the types %s and a slash", name, TypeList())
	case !ValidSlug(slug):
		return fmt.Errorf("the branch %q has no valid slug: %d to %d characters of a-z, 0-9 and \"-\", no leading or trailing \"-\"", name, MinSlug, MaxSlug)
	}
	return nil
}

// BranchName joins a type and a slug.
func BranchName(typ, slug string) string { return typ + "/" + slug }

// Protected reports whether a branch must never be deleted by the tool: the default branch
// and the names that conventionally hold shared history.
func Protected(branch, defaultBranch string) bool {
	if branch == "" || branch == defaultBranch {
		return true
	}
	switch branch {
	case "main", "master", "develop", "release":
		return true
	}
	return strings.HasPrefix(branch, "release/")
}

var transliteration = strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "ß", "ss", "Ä", "ae", "Ö", "oe", "Ü", "ue")

// Slugify turns a title into a branch slug: lower case words joined by "-", a-z and 0-9
// only, at most MaxSlug characters, cut at a word end where it can. The result is empty
// when the title holds fewer than MinSlug usable characters.
func Slugify(title string) string {
	var b strings.Builder
	dash := true
	for _, r := range strings.ToLower(transliteration.Replace(title)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			dash = false
		} else if !dash {
			b.WriteByte('-')
			dash = true
		}
	}
	slug := CutSlug(strings.Trim(b.String(), "-"), MaxSlug)
	if len(slug) < MinSlug {
		return ""
	}
	return slug
}

// CutSlug shortens a valid slug to at most n characters, at a word end where it can.
func CutSlug(slug string, n int) string {
	if len(slug) <= n {
		return slug
	}
	cut := slug[:n]
	if slug[n] != '-' {
		if i := strings.LastIndexByte(cut, '-'); i >= MinSlug {
			cut = cut[:i]
		}
	}
	cut = strings.TrimRight(cut, "-")
	if len(cut) < MinSlug {
		return ""
	}
	return cut
}

// SubjectText turns the title of a work item into the text after "type: ": one line, the
// first letter in lower case unless the first word is an acronym or a name with a capital
// inside, no trailing period, at most max characters, cut at a word end where it can.
func SubjectText(title string, max int) string {
	if max < 1 {
		return ""
	}
	line, _, _ := strings.Cut(strings.TrimSpace(title), "\n")
	line = strings.Join(strings.Fields(line), " ")
	// A title that carries a type of its own keeps the text only: the type comes from the plan.
	line = prefixRE.ReplaceAllString(line, "")
	words := strings.SplitN(line, " ", 2)
	if first := []rune(words[0]); len(first) > 0 && unicode.IsUpper(first[0]) {
		inner := false
		for _, r := range first[1:] {
			inner = inner || unicode.IsUpper(r)
		}
		if !inner {
			first[0] = unicode.ToLower(first[0])
			words[0] = string(first)
			line = strings.Join(words, " ")
		}
	}
	if r := []rune(line); len(r) > max {
		cut := string(r[:max])
		if r[max] != ' ' {
			if i := strings.LastIndexByte(cut, ' '); i > max/2 {
				cut = cut[:i]
			}
		}
		line = cut
	}
	return strings.TrimRight(line, " .,;:")
}

// MentionsTool reports whether the text names the tool, in any case. Text the tool writes
// by itself must not: nothing at GitHub shows that the tool is used.
func MentionsTool(s string) bool { return argusRE.MatchString(s) }
