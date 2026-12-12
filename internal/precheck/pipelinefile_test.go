package precheck

import (
	"strings"
	"testing"
)

const pipelineText = "version: 1\nname: docs\ndescription: Docs.\nkind: development\nsteps:\n  - id: a\n    kind: implement\n"

func TestThePipelineFileMustReachTheBranchUnchangedAndAloneInTheChange(t *testing.T) {
	const path = "pipeline/docs.yaml"
	added := mustParse(t, addedDiff(path, "100644", pipelineText))
	changed := mustParse(t, "diff --git a/pipeline/docs.yaml b/pipeline/docs.yaml\nindex 1111111..2222222 100644\n--- a/pipeline/docs.yaml\n+++ b/pipeline/docs.yaml\n@@ -1,2 +1,2 @@\n version: 1\n-name: old\n+name: docs\n")
	for name, d := range map[string]Diff{"added": added, "changed": changed} {
		if got := CheckPipelineFile(d, path, pipelineText, conceptHead(pipelineText)); len(got) != 0 {
			t.Errorf("%s: %s", name, messages(got))
		}
	}
	extra := mustParse(t, addedDiff(path, "100644", pipelineText)+addedDiff("pipeline/other.yaml", "100644", "x: y\n"))
	if got := messages(CheckPipelineFile(extra, path, pipelineText, conceptHead(pipelineText))); !strings.Contains(got, "pipeline/other.yaml") {
		t.Errorf("a second file: %s", got)
	}
	if got := messages(CheckPipelineFile(added, path, pipelineText, conceptHead(pipelineText+"more\n"))); !strings.Contains(got, "differs from the attached text") {
		t.Errorf("other text: %s", got)
	}
	elsewhere := mustParse(t, addedDiff("pipeline/docs.yml", "100644", pipelineText))
	if got := messages(CheckPipelineFile(elsewhere, path, pipelineText, conceptHead(pipelineText))); !strings.Contains(got, "does not change the attached file") {
		t.Errorf("other path: %s", got)
	}
}

func TestThePipelineFileMayNotBeRenamedOrChangeItsMode(t *testing.T) {
	const path = "pipeline/docs.yaml"
	cases := map[string]string{
		"rename": "diff --git a/pipeline/old.yaml b/pipeline/docs.yaml\nsimilarity index 100%\nrename from pipeline/old.yaml\nrename to pipeline/docs.yaml\n",
		"mode":   "diff --git a/pipeline/docs.yaml b/pipeline/docs.yaml\nold mode 100644\nnew mode 100755\nindex 1111111..2222222\n--- a/pipeline/docs.yaml\n+++ b/pipeline/docs.yaml\n@@ -1,2 +1,2 @@\n version: 1\n-name: old\n+name: docs\n",
	}
	for name, raw := range cases {
		if got := CheckPipelineFile(mustParse(t, raw), path, pipelineText, conceptHead(pipelineText)); len(got) == 0 {
			t.Errorf("%s: no finding", name)
		}
	}
}

func TestADeletedPipelineFileMustBeTheOnlyChange(t *testing.T) {
	const path = "pipeline/docs.yaml"
	deleted := "diff --git a/pipeline/docs.yaml b/pipeline/docs.yaml\ndeleted file mode 100644\nindex 1111111..0000000\n--- a/pipeline/docs.yaml\n+++ /dev/null\n@@ -1 +0,0 @@\n-version: 1\n"
	if got := CheckPipelineDelete(mustParse(t, deleted), path); len(got) != 0 {
		t.Errorf("deleted: %s", messages(got))
	}
	cases := map[string]struct {
		diff Diff
		want string
	}{
		"modified":  {mustParse(t, "diff --git a/pipeline/docs.yaml b/pipeline/docs.yaml\nindex 1111111..2222222 100644\n--- a/pipeline/docs.yaml\n+++ b/pipeline/docs.yaml\n@@ -1,2 +1,2 @@\n version: 1\n-name: old\n+name: docs\n"), "must be deleted"},
		"renamed":   {mustParse(t, "diff --git a/pipeline/docs.yaml b/pipeline/other.yaml\nsimilarity index 100%\nrename from pipeline/docs.yaml\nrename to pipeline/other.yaml\n"), "must be deleted"},
		"another":   {mustParse(t, deleted+addedDiff("README.md", "100644", "x\n")), "README.md"},
		"nothing":   {Diff{}, "does not delete"},
		"unrelated": {mustParse(t, addedDiff("README.md", "100644", "x\n")), "README.md"},
	}
	for name, c := range cases {
		if got := messages(CheckPipelineDelete(c.diff, path)); !strings.Contains(got, c.want) {
			t.Errorf("%s: %q", name, got)
		}
	}
}
