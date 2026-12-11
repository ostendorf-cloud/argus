package precheck

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// CheckAttachedFile is the check of the files that the server attached to a work item.
const CheckAttachedFile = "attached-file"

// regularMode is the only mode of an attached file.
const regularMode = "100644"

// Attached is a file that the server fixed for a work item: the diff must add exactly this
// text under Target. Everything from the pull request is data. The comparison reads the
// diff and trusts nothing the session reports.
type Attached struct {
	// Target is the directory the file goes to, for example "docs/decisions".
	Target string
	// File is set for a file with a fixed name, such as SKILL.md. The diff must then add
	// exactly Target/File and the file takes no record number. Slug is not used.
	File string
	// Slug is the slug in the file name <NNNN>-<slug>.md.
	Slug string
	// Content is the exact text of the file.
	Content string
	// Supersedes is the number of the record that the new record replaces, 0 for none.
	// OldPath is the file of that record and OldStatus the value of its status line.
	Supersedes int
	OldPath    string
	OldStatus  string
}

// CheckAttached compares the diff with the attached files. taken holds the numbers that the
// base branch uses already. A file passes when the diff adds exactly one file named
// <Target>/<NNNN>-<Slug>.md as a regular file, its added lines are the content byte for byte,
// and its number is free. A replaced record may change its status line and nothing else. Any
// other change in a directory of an attached file is a finding.
func CheckAttached(d Diff, files []Attached, taken map[int]bool) []Finding {
	var out []Finding
	red := func(file, format string, args ...any) {
		out = append(out, Finding{Check: CheckAttachedFile, Severity: SeverityRed, File: file, Message: fmt.Sprintf(format, args...)})
	}
	claimed := map[string]bool{}
	used := map[int]bool{}
	targets := map[string]bool{}
	for _, a := range files {
		targets[a.Target] = true
		name := a.Target + "/<NNNN>-" + a.Slug + ".md"
		re := regexp.MustCompile(`^` + regexp.QuoteMeta(a.Target) + `/(\d{4})-` + regexp.QuoteMeta(a.Slug) + `\.md$`)
		if a.File != "" {
			name = a.Target + "/" + a.File
			re = regexp.MustCompile(`^` + regexp.QuoteMeta(name) + `$`)
		}
		var hits []File
		for _, f := range d.Files {
			if re.MatchString(f.Path()) {
				hits = append(hits, f)
			}
		}
		switch {
		case len(hits) == 0:
			red(name, "the diff does not add the attached file %s", name)
			continue
		case len(hits) > 1:
			red(name, "the diff holds %d files named like the attached file %s", len(hits), name)
			continue
		}
		f := hits[0]
		claimed[f.Path()] = true
		number := 0
		if a.File == "" {
			number, _ = strconv.Atoi(re.FindStringSubmatch(f.Path())[1])
			switch {
			case taken[number] || used[number]:
				red(f.Path(), "the number %04d is taken already", number)
			case number < 1:
				red(f.Path(), "the number must be at least 0001")
			}
			used[number] = true
		}
		if msg := attachedProblem(f, a.Content); msg != "" {
			red(f.Path(), "%s", msg)
		}
		if a.Supersedes > 0 {
			if msg := supersedeProblem(d, a, number); msg != "" {
				red(a.OldPath, "%s", msg)
			}
			claimed[a.OldPath] = true
		}
	}
	// A file anywhere below a target counts, whatever the case of the directory names: some
	// file systems treat Docs/Decisions and docs/decisions as one directory.
	for _, f := range d.Files {
		for _, p := range []string{f.OldPath, f.NewPath} {
			if p == "" || claimed[p] {
				continue
			}
			for t := range targets {
				if len(p) > len(t) && strings.EqualFold(p[:len(t)+1], t+"/") {
					red(p, "the change touches a file in %s that the attached files do not account for", t)
					break
				}
			}
		}
	}
	return out
}

// attachedProblem says why the file of the diff is not the attached content, or returns "".
func attachedProblem(f File, content string) string {
	mode := f.NewMode
	if mode == "" {
		mode = f.IndexMode
	}
	switch {
	case f.Status != StatusAdded || f.OldPath != "":
		return "the file must be added as a new file, not renamed or copied"
	case f.IsLink():
		return "the file is a link"
	case f.Binary:
		return "the file is binary"
	case mode != regularMode || f.ModeChange:
		return "the file must be a regular file with mode " + regularMode
	case len(f.Removed) > 0:
		return "the diff of the file removes lines"
	case f.AddedCR:
		return "the file has a carriage return at the end of a line"
	case f.AddedNoEOL:
		return "the file does not end with a line feed"
	}
	// A new file is one block of added lines from line 1. Context or a gap between hunks
	// means the added lines are not the whole text.
	if len(f.Context) > 0 {
		return "the diff of the file shows unchanged lines, a new file has none"
	}
	texts := make([]string, len(f.Added))
	for i, l := range f.Added {
		if l.Number != i+1 {
			return "the added lines of the file are not one block from line 1"
		}
		texts[i] = l.Text
	}
	if strings.Join(texts, "\n")+"\n" != content {
		return "the text of the file differs from the attached text"
	}
	return ""
}

// inFrontMatter reports whether the old line n lies inside the front matter, as far as the
// hunks show. The front matter opens with a "---" line on line 1 and closes with the next
// one. A hunk that does not show line 1 proves nothing, so the answer is false.
func inFrontMatter(f File, n int) bool {
	if n < 2 {
		return false
	}
	text := map[int]string{}
	for _, l := range f.Context {
		text[l.Number] = l.Text
	}
	for _, l := range f.Removed {
		text[l.Number] = l.Text
	}
	if t, ok := text[1]; !ok || t != "---" {
		return false
	}
	for i := 2; i < n; i++ {
		t, ok := text[i]
		if !ok || t == "---" {
			return false
		}
	}
	return true
}

// supersedeProblem checks the file of the record that the new one replaces: one changed
// line, the status line, and nothing else.
func supersedeProblem(d Diff, a Attached, number int) string {
	if a.OldPath == "" {
		return "the file of the record to replace is unknown"
	}
	var f *File
	for i := range d.Files {
		if d.Files[i].Path() == a.OldPath || d.Files[i].OldPath == a.OldPath {
			f = &d.Files[i]
			break
		}
	}
	if f == nil {
		return "the diff does not change the status of the replaced record"
	}
	switch {
	case f.Status != StatusModified || f.NewPath != a.OldPath || f.OldPath != a.OldPath:
		return "the replaced record must be changed in place"
	case f.IsLink() || f.ModeChange || f.Binary:
		return "the replaced record must stay a regular file with its mode"
	case f.AddedCR || f.AddedNoEOL:
		return "the status line of the replaced record has a carriage return or no line feed"
	case len(f.Removed) != 1 || len(f.Added) != 1:
		return "only the status line of the replaced record may change"
	case !strings.HasPrefix(f.Removed[0].Text, "status:"):
		return "only the status line of the replaced record may change"
	case !inFrontMatter(*f, f.Removed[0].Number):
		return "the changed status line is not inside the front matter of the replaced record"
	case a.OldStatus != "" && f.Removed[0].Text != "status: "+a.OldStatus:
		return "the status line that changes is not the status of the replaced record"
	case f.Added[0].Text != fmt.Sprintf("status: superseded by ADR-%04d", number):
		return fmt.Sprintf("the status line must read: status: superseded by ADR-%04d", number)
	}
	return ""
}
