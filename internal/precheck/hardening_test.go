package precheck

import (
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/core"
)

func TestParseRefusesEntryWithTwoKindsOfChange(t *testing.T) {
	cases := map[string]string{
		"rename then delete":  "diff --git a/in/a b/out/b\nsimilarity index 100%\nrename from in/a\nrename to out/b\ndeleted file mode 100644\n",
		"delete names a path": "diff --git a/in/a b/in/a\ndeleted file mode 100644\n--- a/in/a\n+++ b/out/b\n@@ -1 +0,0 @@\n-x\n",
		"new file with old":   "diff --git a/in/a b/in/a\nnew file mode 100644\n--- a/in/a\n+++ b/in/a\n@@ -0,0 +1 @@\n+x\n",
		"copy then new":       "diff --git a/in/a b/out/b\ncopy from in/a\ncopy to out/b\nnew file mode 100644\n",
		"two renames":         "diff --git a/a b/b\nrename from a\nrename to b\nrename from c\nrename to d\n",
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse(raw); err == nil {
				t.Fatal("the entry is accepted")
			}
			if r := CheckRaw(raw, Plan{Paths: []string{"in"}}); r.Gate != core.GateUnavailable {
				t.Fatalf("gate %s, want unavailable", r.Gate)
			}
		})
	}
}

func TestScopeSeesEveryPath(t *testing.T) {
	t.Run("copy onto its own path", func(t *testing.T) {
		d := Diff{Files: []File{{OldPath: "out/a", NewPath: "out/a", Status: StatusAdded}}}
		if got := checkScope(d, []string{"in"}); len(got) != 1 || got[0].File != "out/a" {
			t.Fatalf("findings %v", got)
		}
	})
	t.Run("path that climbs out of the prefix", func(t *testing.T) {
		d := Diff{Files: []File{{OldPath: "in/../out/a", NewPath: "in/../out/a", Status: StatusModified}}}
		if got := checkScope(d, []string{"in"}); len(got) != 1 {
			t.Fatalf("findings %v", got)
		}
	})
	t.Run("lock file moved out of scope", func(t *testing.T) {
		d := Diff{Files: []File{
			{OldPath: "out/go.sum", NewPath: "in/go.sum", Status: StatusRenamed},
			{OldPath: "in/go.mod", NewPath: "in/go.mod", Status: StatusModified},
		}}
		got := checkScope(d, []string{"in"})
		if len(got) != 1 || got[0].File != "out/go.sum" {
			t.Fatalf("findings %v", got)
		}
	})
}

func TestAttachedFileIsOneBlockFromLineOne(t *testing.T) {
	raw := "diff --git a/docs/decisions/0001-x.md b/docs/decisions/0001-x.md\nnew file mode 100644\nindex 0000000..2222222\n" +
		"--- /dev/null\n+++ b/docs/decisions/0001-x.md\n@@ -0,0 +1 @@\n+a\n@@ -0,0 +5 @@\n+b\n"
	d, err := Parse(raw)
	if err != nil {
		t.Skip("the parser refuses it, which is fine")
	}
	got := CheckAttached(d, []Attached{{Target: "docs/decisions", Slug: "x", Content: "a\nb\n"}}, nil)
	if len(got) == 0 {
		t.Fatal("two blocks with a gap are accepted as one text")
	}
	if !strings.Contains(got[0].Message, "block") {
		t.Fatalf("message %q", got[0].Message)
	}
}
