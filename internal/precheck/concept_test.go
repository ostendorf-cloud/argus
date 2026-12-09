package precheck

import (
	"strings"
	"testing"
)

const conceptText = "# Concept\n\nGoal.\n"

func conceptHead(content string) ConceptFile {
	return ConceptFile{Exists: true, Blob: GitBlobSHA(content), Mode: "100644"}
}

func TestGitBlobSHAMatchesGit(t *testing.T) {
	// git hash-object of an empty file and of "hello\n".
	if got := GitBlobSHA(""); got != "e69de29bb2d1d6434b8b29ae775ad8c2e48c5391" {
		t.Fatalf("empty = %s", got)
	}
	if got := GitBlobSHA("hello\n"); got != "ce013625030ba8dba906f756967f9e9ca394464a" {
		t.Fatalf("hello = %s", got)
	}
}

func TestTheConceptFileMustReachTheBranchUnchanged(t *testing.T) {
	added := mustParse(t, addedDiff("docs/concept.md", "100644", conceptText))
	changed := mustParse(t, "diff --git a/docs/concept.md b/docs/concept.md\nindex 1111111..2222222 100644\n--- a/docs/concept.md\n+++ b/docs/concept.md\n@@ -1,2 +1,2 @@\n # Concept\n-Old.\n+Goal.\n")
	for name, d := range map[string]Diff{"added": added, "changed": changed} {
		if got := CheckConceptFile(d, "docs/concept.md", conceptText, conceptHead(conceptText)); len(got) != 0 {
			t.Errorf("%s: %s", name, messages(got))
		}
	}
	other := addedDiff("internal/x.go", "100644", "package x\n")
	exec := mustParse(t, "diff --git a/docs/concept.md b/docs/concept.md\nold mode 100644\nnew mode 100755\n")
	deleted := mustParse(t, "diff --git a/docs/concept.md b/docs/concept.md\ndeleted file mode 100644\nindex 1111111..0000000\n--- a/docs/concept.md\n+++ /dev/null\n@@ -1 +0,0 @@\n-x\n")
	renamed := mustParse(t, "diff --git a/docs/old.md b/docs/concept.md\nsimilarity index 100%\nrename from docs/old.md\nrename to docs/concept.md\n")
	for name, tc := range map[string]struct {
		d    Diff
		head ConceptFile
		want string
	}{
		"not in the diff":       {mustParse(t, other), conceptHead(conceptText), "does not change the attached file"},
		"one byte differs":      {added, conceptHead(strings.Replace(conceptText, "Goal", "Goat", 1)), "differs from the attached text"},
		"a file other than reg": {added, ConceptFile{Exists: true, Blob: GitBlobSHA(conceptText), Mode: "120000"}, "mode 100644"},
		"not on the branch":     {added, ConceptFile{}, "not on the branch"},
		"a mode change":         {exec, conceptHead(conceptText), "mode 100644"},
		"deleted":               {deleted, conceptHead(conceptText), "not deleted, renamed or copied"},
		"renamed in":            {renamed, conceptHead(conceptText), "not deleted, renamed or copied"},
	} {
		t.Run(name, func(t *testing.T) {
			got := CheckConceptFile(tc.d, "docs/concept.md", conceptText, tc.head)
			if len(got) == 0 || !strings.Contains(messages(got), tc.want) {
				t.Fatalf("findings = %q, want %q", messages(got), tc.want)
			}
		})
	}
}
