package knowledge

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/frontmatter"
)

// Directories of the decision records.
const (
	// RecordDir is the directory in a target repository and in the configuration repository itself.
	RecordDir = "docs/decisions"
	// GlobalRecordDir is the directory in the configuration repository for records that apply everywhere.
	GlobalRecordDir = "decisions"
)

// RuleRecordDir is the directory in the configuration repository that holds the decision
// records of one repository of other people. key is the lower case owner/name of RuleKey.
func RuleRecordDir(key string) string {
	return RulesDir + "/" + key + "/" + RuleRecordSub
}

// RuleRecordSub is the name of the record directory below repositories/<owner>/<name>/.
const RuleRecordSub = "decisions"

// RuleRecordKey returns the key of a record directory of the configuration repository, for
// example "owner/name" for "repositories/Owner/Name/decisions". It returns false for any other
// directory.
func RuleRecordKey(dir string) (string, bool) {
	segs := strings.Split(dir, "/")
	if len(segs) != 4 || segs[0] != RulesDir || segs[3] != RuleRecordSub {
		return "", false
	}
	return RuleKey(segs[1] + "/" + segs[2])
}

// Statuses of a record. A superseded record reads "superseded by ADR-NNNN" in its file.
const (
	StatusProposed   = "proposed"
	StatusAccepted   = "accepted"
	StatusRejected   = "rejected"
	StatusDeprecated = "deprecated"
	StatusSuperseded = "superseded"
)

// MaxSlug is the longest slug of a file name in bytes.
const MaxSlug = 60

// The three headings that give a record its structure. Text inside a record must not hold a
// line that equals one of them.
const (
	headingContext      = api.RecordHeadingContext
	headingDecision     = api.RecordHeadingDecision
	headingConsequences = api.RecordHeadingConsequences
)

var (
	recordPathPattern = regexp.MustCompile(`^(?:docs/decisions|decisions|repositories/[^/]+/[^/]+/decisions)/(\d{4})-([a-z0-9]+(?:-[a-z0-9]+)*)\.md$`)
	supersededPattern = regexp.MustCompile(`^superseded by ADR-(\d{4})$`)
)

// Record is a decision record in the minimal MADR 4 form. Number and Slug come from the
// file name. The texts are trimmed and use line feeds.
type Record struct {
	Number int
	Slug   string
	Title  string
	// Status is one of the Status constants.
	Status string
	// SupersededBy is the number of the newer record when Status is StatusSuperseded, else 0.
	SupersededBy int
	// Date is YYYY-MM-DD.
	Date         string
	Context      string
	Decision     string
	Consequences string
}

// StatusLine returns the value of the status key in the file, for example "superseded by ADR-0007".
func (r Record) StatusLine() string {
	if r.Status == StatusSuperseded {
		return fmt.Sprintf("superseded by ADR-%04d", r.SupersededBy)
	}
	return r.Status
}

// FileName returns "NNNN-slug.md". A number over 9999 does not fit the format and is not valid.
func FileName(number int, slug string) string {
	return fmt.Sprintf("%04d-%s.md", number, slug)
}

// Path returns the path of the record, in the global directory or in docs/decisions.
func (r Record) Path(global bool) string {
	dir := RecordDir
	if global {
		dir = GlobalRecordDir
	}
	return dir + "/" + FileName(r.Number, r.Slug)
}

// Validate reports why the record cannot be written and read back unchanged.
func (r Record) Validate() error {
	switch {
	case r.Number < 1 || r.Number > 9999:
		return errors.New("the number must be between 1 and 9999")
	case r.Slug == "" || len(r.Slug) > MaxSlug || !recordPathPattern.MatchString("docs/decisions/0001-"+r.Slug+".md"):
		return fmt.Errorf("the slug must be lower case letters, digits and single hyphens, at most %d characters", MaxSlug)
	case r.Title == "" || r.Title != strings.TrimSpace(r.Title) || strings.ContainsAny(r.Title, "\r\n") || utf8.RuneCountInString(r.Title) > api.MaxADRTitle:
		return fmt.Errorf("the title must be one line of 1 to %d characters", api.MaxADRTitle)
	case !frontmatter.ValidText(r.Title):
		return errors.New("the title holds a control character")
	}
	switch r.Status {
	case StatusProposed, StatusAccepted, StatusRejected, StatusDeprecated:
		if r.SupersededBy != 0 {
			return errors.New("only a superseded record names a newer record")
		}
	case StatusSuperseded:
		if r.SupersededBy < 1 || r.SupersededBy > 9999 || r.SupersededBy == r.Number {
			return errors.New("a superseded record needs the number of another record")
		}
	default:
		return errors.New("the status must be proposed, accepted, rejected, deprecated or superseded by ADR-NNNN")
	}
	if _, err := time.Parse("2006-01-02", r.Date); err != nil || len(r.Date) != 10 {
		return errors.New("the date must be YYYY-MM-DD")
	}
	for _, p := range []struct{ name, text string }{{"context", r.Context}, {"decision", r.Decision}, {"consequences", r.Consequences}} {
		switch {
		case p.text == "" || p.text != strings.TrimSpace(p.text):
			return fmt.Errorf("the %s text must not be empty or start or end with white space", p.name)
		case utf8.RuneCountInString(p.text) > api.MaxADRText:
			return fmt.Errorf("the %s text is longer than %d characters", p.name, api.MaxADRText)
		case strings.Contains(p.text, "\r") || !frontmatter.ValidText(p.text):
			return fmt.Errorf("the %s text holds a control character", p.name)
		}
		for _, l := range strings.Split(p.text, "\n") {
			switch strings.TrimRight(l, " ") {
			case headingContext, headingDecision, headingConsequences:
				return fmt.Errorf("the %s text holds a line that is a heading of the record format", p.name)
			}
		}
	}
	return nil
}

// RenderRecord writes a record in the format
//
//	---
//	status: accepted
//	date: 2026-12-08
//	---
//
//	# Title
//
//	## Context and Problem Statement
//	...
//
// The record should pass Validate, otherwise ParseRecord may not read the text back. The
// output ends with one line feed.
func RenderRecord(r Record) string {
	return "---\nstatus: " + r.StatusLine() + "\ndate: " + r.Date + "\n---\n\n" + RecordBody(r)
}

// RecordBody writes the part of a record after the front matter. It ends with one line feed.
func RecordBody(r Record) string {
	var b strings.Builder
	b.WriteString("# " + r.Title + "\n\n")
	b.WriteString(headingContext + "\n\n" + r.Context + "\n\n")
	b.WriteString(headingDecision + "\n\n" + r.Decision + "\n\n")
	b.WriteString(headingConsequences + "\n\n" + r.Consequences + "\n")
	return b.String()
}

// Summary is the first line of the decision, at most 300 characters.
func (r Record) Summary() string {
	for _, l := range strings.Split(r.Decision, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			if utf8.RuneCountInString(l) > 300 {
				l = string([]rune(l)[:300])
			}
			return l
		}
	}
	return ""
}

// RenderProposal writes the file of an accepted proposal. The number is not part of the
// text: the session picks it when it copies the file. The text is trimmed and uses line
// feeds. It fails when the proposal cannot be written and read back unchanged.
func RenderProposal(p api.ADRProposal, slug, date string) (string, error) {
	clean := func(s string) string {
		return strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n"))
	}
	r := Record{Number: 1, Slug: slug, Title: clean(p.Title), Status: StatusAccepted, Date: date,
		Context: clean(p.Context), Decision: clean(p.Decision), Consequences: clean(p.Consequences)}
	if err := r.Validate(); err != nil {
		return "", err
	}
	return RenderRecord(r), nil
}

// ParseRecord reads a record file. path decides Number and Slug and must be
// "docs/decisions/NNNN-slug.md" or "decisions/NNNN-slug.md". Errors name the path and the line.
func ParseRecord(path string, src []byte) (Record, error) {
	fail := func(line int, format string, args ...any) (Record, error) {
		msg := fmt.Sprintf(format, args...)
		if line > 0 {
			return Record{}, fmt.Errorf("%s:%d: %s", path, line, msg)
		}
		return Record{}, fmt.Errorf("%s: %s", path, msg)
	}
	m := recordPathPattern.FindStringSubmatch(path)
	if m == nil || len(m[2]) > MaxSlug {
		return fail(0, "the file name must be NNNN-slug.md in docs/decisions or decisions")
	}
	if len(src) > MaxRecordFile {
		return fail(0, "the file is larger than %d KiB", MaxRecordFile>>10)
	}
	r := Record{Slug: m[2]}
	r.Number, _ = strconv.Atoi(m[1])
	if r.Number < 1 {
		return fail(0, "the number must be at least 0001")
	}
	head, body, err := frontmatter.Split(src)
	if err != nil {
		if errors.Is(err, frontmatter.ErrNoFrontMatter) {
			return fail(1, "the file must start with a front matter block between two --- lines")
		}
		return fail(lineOf(err), "%s", msgOf(err))
	}
	doc, err := frontmatter.Parse(head)
	if err != nil {
		return fail(lineOf(err)+1, "%s", msgOf(err))
	}
	for _, k := range doc.Keys() {
		if k != "status" && k != "date" {
			return fail(doc.Line(k)+1, "the key %s is not known, use status and date", shortName(k))
		}
	}
	status, ok := doc.String("status")
	if !ok {
		return fail(0, "the key status is required")
	}
	status = strings.TrimSpace(status)
	switch {
	case status == StatusProposed || status == StatusAccepted || status == StatusRejected || status == StatusDeprecated:
		r.Status = status
	case supersededPattern.MatchString(status):
		r.Status = StatusSuperseded
		r.SupersededBy, _ = strconv.Atoi(supersededPattern.FindStringSubmatch(status)[1])
	default:
		return fail(doc.Line("status")+1, "the status must be proposed, accepted, rejected, deprecated or superseded by ADR-NNNN")
	}
	date, ok := doc.String("date")
	if !ok {
		return fail(0, "the key date is required")
	}
	r.Date = strings.TrimSpace(date)
	if _, err := time.Parse("2006-01-02", r.Date); err != nil || len(r.Date) != 10 {
		return fail(doc.Line("date")+1, "the date must be YYYY-MM-DD")
	}

	// Line numbers of the body count from the line after the closing marker.
	offset := strings.Count(string(src[:len(src)-len(body)]), "\n")
	lines := strings.Split(strings.ReplaceAll(string(body), "\r\n", "\n"), "\n")
	i := 0
	skipBlank := func() {
		for i < len(lines) && strings.TrimSpace(lines[i]) == "" {
			i++
		}
	}
	skipBlank()
	if i >= len(lines) || !strings.HasPrefix(lines[i], "# ") {
		return fail(offset+i+1, "the title line # <title> is missing after the front matter")
	}
	r.Title = strings.TrimSpace(lines[i][2:])
	i++
	sections := [3]struct {
		heading string
		text    *string
		name    string
	}{
		{headingContext, &r.Context, "context"},
		{headingDecision, &r.Decision, "decision"},
		{headingConsequences, &r.Consequences, "consequences"},
	}
	for _, sec := range sections {
		skipBlank()
		if i >= len(lines) || strings.TrimRight(lines[i], " ") != sec.heading {
			return fail(offset+min(i, len(lines))+1, "the heading %q is missing or out of order", sec.heading)
		}
		i++
		start := i
		for i < len(lines) && !isStructuralHeading(lines[i]) {
			i++
		}
		*sec.text = strings.TrimSpace(strings.Join(lines[start:i], "\n"))
	}
	if i < len(lines) {
		return fail(offset+i+1, "the file holds a heading of the record format twice")
	}
	if err := r.Validate(); err != nil {
		return fail(0, "%s", err.Error())
	}
	return r, nil
}

func isStructuralHeading(l string) bool {
	switch strings.TrimRight(l, " ") {
	case headingContext, headingDecision, headingConsequences:
		return true
	}
	return false
}

// foldTable maps the letters that ASCII folding knows beyond the plain diacritics.
var foldTable = map[rune]string{
	'ä': "ae", 'ö': "oe", 'ü': "ue", 'ß': "ss", 'æ': "ae", 'œ': "oe", 'ø': "o", 'å': "a", 'ð': "d", 'þ': "th", 'ł': "l", 'đ': "d",
	'à': "a", 'á': "a", 'â': "a", 'ã': "a", 'ç': "c", 'è': "e", 'é': "e", 'ê': "e", 'ë': "e",
	'ì': "i", 'í': "i", 'î': "i", 'ï': "i", 'ñ': "n", 'ò': "o", 'ó': "o", 'ô': "o", 'õ': "o",
	'ù': "u", 'ú': "u", 'û': "u", 'ý': "y", 'ÿ': "y", 'š': "s", 'ž': "z", 'č': "c", 'ř': "r",
}

// Slug turns a title into the slug of a file name: lower case ASCII letters and digits
// joined by single hyphens, at most 60 bytes, "decision" when nothing is left.
func Slug(title string) string {
	var b strings.Builder
	pendingHyphen := false
	emit := func(s string) {
		for i := 0; i < len(s); i++ {
			c := s[i]
			if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' {
				if pendingHyphen && b.Len() > 0 {
					b.WriteByte('-')
				}
				pendingHyphen = false
				b.WriteByte(c)
			} else {
				pendingHyphen = true
			}
		}
	}
	for _, r := range strings.ToLower(title) {
		if r < utf8.RuneSelf {
			emit(string(r))
		} else if s, ok := foldTable[r]; ok {
			emit(s)
		} else {
			pendingHyphen = true
		}
	}
	s := b.String()
	if len(s) > MaxSlug {
		s = s[:MaxSlug]
		if i := strings.LastIndexByte(s, '-'); i > 0 && s[MaxSlug-1] != '-' && b.String()[MaxSlug] != '-' {
			s = s[:i]
		}
		s = strings.TrimRight(s, "-")
	}
	if s == "" {
		return "decision"
	}
	return s
}
