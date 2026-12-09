package precheck

import (
	"fmt"
	"strings"
	"testing"
)

const attachedContent = "---\nstatus: accepted\ndate: 2026-12-09\n---\n\n# Use a queue\n\n## Context and Problem Statement\n\nBursty.\n\n## Decision Outcome\n\nQueue.\n\n### Consequences\n\nOne more part.\n"

func attachedFile() Attached {
	return Attached{Target: "docs/decisions", Slug: "use-a-queue", Content: attachedContent}
}

// addedDiff is the diff of a new file with the given mode. Every line of content is added.
func addedDiff(path, mode, content string) string {
	lines := strings.Split(strings.TrimSuffix(content, "\n"), "\n")
	var b strings.Builder
	fmt.Fprintf(&b, "diff --git a/%s b/%s\nnew file mode %s\nindex 0000000..1111111\n--- /dev/null\n+++ b/%s\n@@ -0,0 +1,%d @@\n", path, path, mode, path, len(lines))
	for _, l := range lines {
		b.WriteString("+" + l + "\n")
	}
	return b.String()
}

func mustParse(t *testing.T, raw string) Diff {
	t.Helper()
	d, err := Parse(raw)
	if err != nil {
		t.Fatalf("parse: %v\n%s", err, raw)
	}
	return d
}

func messages(fs []Finding) string {
	var out []string
	for _, f := range fs {
		if f.Check != CheckAttachedFile || f.Severity != SeverityRed {
			out = append(out, "unexpected "+f.Check+" "+string(f.Severity))
		}
		out = append(out, f.File+": "+f.Message)
	}
	return strings.Join(out, "\n")
}

func TestAnAttachedFileThatTheDiffAddsUnchangedPasses(t *testing.T) {
	d := mustParse(t, addedDiff("docs/decisions/0003-use-a-queue.md", "100644", attachedContent))
	if got := CheckAttached(d, []Attached{attachedFile()}, map[int]bool{1: true, 2: true}); len(got) != 0 {
		t.Fatalf("findings: %s", messages(got))
	}
}

func TestTheAttachedFileIsComparedByteForByte(t *testing.T) {
	path := "docs/decisions/0003-use-a-queue.md"
	crlf := strings.Replace(addedDiff(path, "100644", attachedContent), "+status: accepted\n", "+status: accepted\r\n", 1)
	noEOL := addedDiff(path, "100644", attachedContent) + "\\ No newline at end of file\n"
	for name, tc := range map[string]struct {
		raw  string
		want string
	}{
		"one byte changed":   {addedDiff(path, "100644", strings.Replace(attachedContent, "Queue.", "Queue!", 1)), "differs from the attached text"},
		"a line added":       {addedDiff(path, "100644", attachedContent+"\nExtra line.\n"), "differs from the attached text"},
		"a line removed":     {addedDiff(path, "100644", strings.Replace(attachedContent, "Bursty.\n\n", "", 1)), "differs from the attached text"},
		"trailing space":     {addedDiff(path, "100644", strings.Replace(attachedContent, "Queue.", "Queue. ", 1)), "differs from the attached text"},
		"carriage return":    {crlf, "carriage return"},
		"no final line feed": {noEOL, "does not end with a line feed"},
		"empty file":         {"diff --git a/" + path + " b/" + path + "\nnew file mode 100644\nindex 0000000..e69de29\n", "differs from the attached text"},
		"a link":             {"diff --git a/" + path + " b/" + path + "\nnew file mode 120000\nindex 0000000..1111111\n--- /dev/null\n+++ b/" + path + "\n@@ -0,0 +1 @@\n+" + "../x\n", "link"},
		"an executable":      {addedDiff(path, "100755", attachedContent), "mode 100644"},
		"a binary file":      {"diff --git a/" + path + " b/" + path + "\nnew file mode 100644\nindex 0000000..1111111\nBinary files /dev/null and b/" + path + " differ\n", "binary"},
		"a rename":           {"diff --git a/docs/old.md b/" + path + "\nsimilarity index 100%\nrename from docs/old.md\nrename to " + path + "\n", "not renamed or copied"},
		"a copy":             {"diff --git a/docs/decisions/0001-a.md b/" + path + "\nsimilarity index 100%\ncopy from docs/decisions/0001-a.md\ncopy to " + path + "\n", "not renamed or copied"},
		"a modified file":    {"diff --git a/" + path + " b/" + path + "\nindex 1111111..2222222 100644\n--- a/" + path + "\n+++ b/" + path + "\n@@ -1 +1 @@\n-x\n+y\n", "new file"},
	} {
		t.Run(name, func(t *testing.T) {
			d := mustParse(t, tc.raw)
			got := CheckAttached(d, []Attached{attachedFile()}, nil)
			if len(got) == 0 || !strings.Contains(messages(got), tc.want) {
				t.Fatalf("findings = %q, want one with %q", messages(got), tc.want)
			}
		})
	}
}

func TestTheDiffMustAddExactlyOneFileWithTheSlug(t *testing.T) {
	good := addedDiff("docs/decisions/0003-use-a-queue.md", "100644", attachedContent)
	for name, tc := range map[string]struct {
		raw  string
		want string
	}{
		"no file":                    {addedDiff("internal/foo/foo.go", "100644", "package foo\n"), "does not add the attached file"},
		"another slug":               {addedDiff("docs/decisions/0003-use-cron.md", "100644", attachedContent), "does not add the attached file"},
		"another dir":                {addedDiff("docs/adr/0003-use-a-queue.md", "100644", attachedContent), "does not add the attached file"},
		"a deeper dir":               {addedDiff("docs/decisions/sub/0003-use-a-queue.md", "100644", attachedContent), "does not add the attached file"},
		"no number":                  {addedDiff("docs/decisions/use-a-queue.md", "100644", attachedContent), "does not add the attached file"},
		"two files":                  {good + addedDiff("docs/decisions/0004-use-a-queue.md", "100644", attachedContent), "holds 2 files"},
		"a stray record":             {good + addedDiff("docs/decisions/0004-other.md", "100644", "# other\n"), "do not account for"},
		"a stray readme":             {good + addedDiff("docs/decisions/README.md", "100644", "# readme\n"), "do not account for"},
		"a deleted file":             {good + "diff --git a/docs/decisions/0001-a.md b/docs/decisions/0001-a.md\ndeleted file mode 100644\nindex 1111111..0000000\n--- a/docs/decisions/0001-a.md\n+++ /dev/null\n@@ -1 +0,0 @@\n-x\n", "do not account for"},
		"a renamed file":             {good + "diff --git a/docs/decisions/0001-a.md b/docs/decisions/0001-b.md\nsimilarity index 100%\nrename from docs/decisions/0001-a.md\nrename to docs/decisions/0001-b.md\n", "do not account for"},
		"a file in a subdirectory":   {good + addedDiff("docs/decisions/sub/notes.md", "100644", "# notes\n"), "do not account for"},
		"a differently cased dir":    {good + addedDiff("Docs/Decisions/0009-x.md", "100644", "# x\n"), "do not account for"},
		"a differently cased subdir": {good + addedDiff("DOCS/decisions/sub/x.md", "100644", "# x\n"), "do not account for"},
		"an edited file":             {good + "diff --git a/docs/decisions/0001-a.md b/docs/decisions/0001-a.md\nindex 1111111..2222222 100644\n--- a/docs/decisions/0001-a.md\n+++ b/docs/decisions/0001-a.md\n@@ -1 +1 @@\n-x\n+y\n", "do not account for"},
	} {
		t.Run(name, func(t *testing.T) {
			got := CheckAttached(mustParse(t, tc.raw), []Attached{attachedFile()}, nil)
			if len(got) == 0 || !strings.Contains(messages(got), tc.want) {
				t.Fatalf("findings = %q, want one with %q", messages(got), tc.want)
			}
		})
	}
	// A file of another directory is not a concern of the check.
	other := good + addedDiff("docs/guides/0001-a.md", "100644", "# guide\n")
	if got := CheckAttached(mustParse(t, other), []Attached{attachedFile()}, nil); len(got) != 0 {
		t.Fatalf("findings: %s", messages(got))
	}
}

func TestTheNumberMustBeFreeOnTheBaseBranch(t *testing.T) {
	d := mustParse(t, addedDiff("docs/decisions/0003-use-a-queue.md", "100644", attachedContent))
	got := CheckAttached(d, []Attached{attachedFile()}, map[int]bool{3: true})
	if !strings.Contains(messages(got), "the number 0003 is taken already") {
		t.Fatalf("findings = %q", messages(got))
	}
	zero := mustParse(t, addedDiff("docs/decisions/0000-use-a-queue.md", "100644", attachedContent))
	if got := CheckAttached(zero, []Attached{attachedFile()}, nil); !strings.Contains(messages(got), "at least 0001") {
		t.Fatalf("findings = %q", messages(got))
	}
}

func TestSeveralAttachedFilesNeedDifferentNumbers(t *testing.T) {
	second := Attached{Target: "docs/decisions", Slug: "use-cron", Content: "other\n"}
	one := addedDiff("docs/decisions/0003-use-a-queue.md", "100644", attachedContent)
	cron := func(n string) string { return addedDiff("docs/decisions/"+n+"-use-cron.md", "100644", "other\n") }
	if got := CheckAttached(mustParse(t, one+cron("0004")), []Attached{attachedFile(), second}, nil); len(got) != 0 {
		t.Fatalf("findings: %s", messages(got))
	}
	if got := CheckAttached(mustParse(t, one+cron("0003")), []Attached{attachedFile(), second}, nil); !strings.Contains(messages(got), "taken already") {
		t.Fatalf("one number for two files: %q", messages(got))
	}
}

func supersedeAttached() Attached {
	a := attachedFile()
	a.Supersedes, a.OldPath, a.OldStatus = 1, "docs/decisions/0001-use-go.md", "accepted"
	return a
}

func statusDiff(removed, added string) string {
	return "diff --git a/docs/decisions/0001-use-go.md b/docs/decisions/0001-use-go.md\nindex 1111111..2222222 100644\n" +
		"--- a/docs/decisions/0001-use-go.md\n+++ b/docs/decisions/0001-use-go.md\n@@ -1,4 +1,4 @@\n" +
		" ---\n-" + removed + "\n+" + added + "\n date: 2026-12-01\n ---\n"
}

func TestAReplacedRecordMayChangeItsStatusLineAndNothingElse(t *testing.T) {
	add := addedDiff("docs/decisions/0003-use-a-queue.md", "100644", attachedContent)
	if got := CheckAttached(mustParse(t, add+statusDiff("status: accepted", "status: superseded by ADR-0003")), []Attached{supersedeAttached()}, nil); len(got) != 0 {
		t.Fatalf("findings: %s", messages(got))
	}
	for name, tc := range map[string]struct {
		raw  string
		want string
	}{
		"the file is not touched": {add, "does not change the status"},
		"another status":          {add + statusDiff("status: accepted", "status: deprecated"), "must read: status: superseded by ADR-0003"},
		"another number":          {add + statusDiff("status: accepted", "status: superseded by ADR-0004"), "must read: status: superseded by ADR-0003"},
		"another removed line":    {add + statusDiff("date: 2026-12-01", "status: superseded by ADR-0003"), "only the status line"},
		"not the old status":      {add + statusDiff("status: proposed", "status: superseded by ADR-0003"), "not the status of the replaced record"},
		"a carriage return":       {strings.Replace(add+statusDiff("status: accepted", "status: superseded by ADR-0003"), "ADR-0003\n date", "ADR-0003\r\n date", 1), "carriage return"},
		"two lines changed": {add + "diff --git a/docs/decisions/0001-use-go.md b/docs/decisions/0001-use-go.md\nindex 1111111..2222222 100644\n" +
			"--- a/docs/decisions/0001-use-go.md\n+++ b/docs/decisions/0001-use-go.md\n@@ -1,4 +1,4 @@\n ---\n-status: accepted\n+status: superseded by ADR-0003\n-date: 2026-12-01\n+date: 2026-12-10\n ---\n",
			"only the status line"},
		"a status line in the body": {add + "diff --git a/docs/decisions/0001-use-go.md b/docs/decisions/0001-use-go.md\nindex 1111111..2222222 100644\n" +
			"--- a/docs/decisions/0001-use-go.md\n+++ b/docs/decisions/0001-use-go.md\n@@ -10,3 +10,3 @@\n text\n-status: accepted\n+status: superseded by ADR-0003\n more\n",
			"not inside the front matter"},
		"a status line after the front matter": {add + "diff --git a/docs/decisions/0001-use-go.md b/docs/decisions/0001-use-go.md\nindex 1111111..2222222 100644\n" +
			"--- a/docs/decisions/0001-use-go.md\n+++ b/docs/decisions/0001-use-go.md\n@@ -1,5 +1,5 @@\n ---\n date: 2026-12-01\n ---\n-status: accepted\n+status: superseded by ADR-0003\n text\n",
			"not inside the front matter"},
		"a mode change": {add + "diff --git a/docs/decisions/0001-use-go.md b/docs/decisions/0001-use-go.md\nold mode 100644\nnew mode 100755\nindex 1111111..2222222\n" +
			"--- a/docs/decisions/0001-use-go.md\n+++ b/docs/decisions/0001-use-go.md\n@@ -1,4 +1,4 @@\n ---\n-status: accepted\n+status: superseded by ADR-0003\n date: 2026-12-01\n ---\n",
			"regular file with its mode"},
		"a deleted file": {add + "diff --git a/docs/decisions/0001-use-go.md b/docs/decisions/0001-use-go.md\ndeleted file mode 100644\nindex 1111111..0000000\n--- a/docs/decisions/0001-use-go.md\n+++ /dev/null\n@@ -1 +0,0 @@\n-x\n",
			"in place"},
	} {
		t.Run(name, func(t *testing.T) {
			got := CheckAttached(mustParse(t, tc.raw), []Attached{supersedeAttached()}, nil)
			if len(got) == 0 || !strings.Contains(messages(got), tc.want) {
				t.Fatalf("findings = %q, want one with %q", messages(got), tc.want)
			}
		})
	}
	// The old file of the replaced record is unknown: nothing can be checked, so it is red.
	unknown := supersedeAttached()
	unknown.OldPath = ""
	if got := CheckAttached(mustParse(t, add), []Attached{unknown}, nil); !strings.Contains(messages(got), "unknown") {
		t.Fatalf("findings = %q", messages(got))
	}
}

func TestTheParserKeepsWhatAByteForByteComparisonNeeds(t *testing.T) {
	d := mustParse(t, "diff --git a/x b/x\nnew file mode 100644\nindex 0000000..1111111\n--- /dev/null\n+++ b/x\n@@ -0,0 +1,2 @@\n+one\r\n+two\n\\ No newline at end of file\n")
	f := d.Files[0]
	if !f.AddedCR || !f.AddedNoEOL || len(f.Added) != 2 || f.Added[0].Text != "one" {
		t.Fatalf("file = %+v", f)
	}
	clean := mustParse(t, addedDiff("x", "100644", "one\ntwo\n")).Files[0]
	if clean.AddedCR || clean.AddedNoEOL {
		t.Fatalf("file = %+v", clean)
	}
}
