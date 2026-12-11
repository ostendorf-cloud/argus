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
