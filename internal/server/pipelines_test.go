package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
)

const docsPipelineFile = `version: 1
name: docs
description: Use for slices that change documentation only.
kind: development
steps:
  - id: write
    kind: implement
    model: claude-sonnet-5-5
    effort: low
  - id: checks
    kind: precheck
  - id: review
    kind: review
  - id: ship
    kind: merge
`

func TestPipelinesShowTheBuiltInOnesWithoutAConfigurationRepository(t *testing.T) {
	e := newEnv(t)
	var out api.PipelineList
	e.must(http.StatusOK, http.MethodGet, "/api/v1/pipelines", nil, &out)
	if !out.BuiltIn || len(out.Pipelines) != 2 || out.ConfigRepository != "" {
		t.Fatalf("list = %+v", out)
	}
	if p := out.Pipelines[0]; p.Name != "default" || !p.BuiltIn || p.Kind != "development" || len(p.Steps) != 5 {
		t.Fatalf("default = %+v", p)
	}
	var one api.Pipeline
	e.must(http.StatusOK, http.MethodGet, "/api/v1/pipelines/refinement", nil, &one)
	if one.Kind != "refinement" || len(one.Steps) != 1 || one.Steps[0].Kind != "plan" || one.Steps[0].Model == "" {
		t.Fatalf("refinement = %+v", one)
	}
	e.must(http.StatusNotFound, http.MethodGet, "/api/v1/pipelines/nope", nil, nil)
}

func TestPipelinesOfTheActiveStateAreServedAndTheDiffNamesTheFiles(t *testing.T) {
	e := newEnv(t)
	e.configRepo(1, nil, map[int]map[string]string{
		1: validConfigFiles(nil),
		2: validConfigFiles(map[string]string{"pipeline/docs.yaml": docsPipelineFile}),
	})
	ov := e.nameConfigRepo()
	first := e.mustState(ov, 1)
	if status, _ := e.activate(first.ID, ""); status != http.StatusOK {
		t.Fatalf("activate = %d", status)
	}
	// A state without pipeline files shows the built-in ones.
	var out api.PipelineList
	e.must(http.StatusOK, http.MethodGet, "/api/v1/pipelines", nil, &out)
	if !out.BuiltIn || out.Commit != fakeSHA(1) || out.ConfigRepository != cfgRepoName {
		t.Fatalf("list = %+v", out)
	}

	e.configRepo(2, nil, nil)
	ov = e.checkConfig()
	second := e.mustState(ov, 2)
	if !second.Valid {
		t.Fatalf("state = %+v", second)
	}
	// The pipelines of a candidate are not served before it is active. The diff lists the file.
	e.must(http.StatusOK, http.MethodGet, "/api/v1/pipelines", nil, &out)
	if !out.BuiltIn {
		t.Fatalf("candidate pipelines are served: %+v", out)
	}
	d := e.diff(second.ID)
	if len(d.Files) != 1 || d.Files[0].Path != "pipeline/docs.yaml" || d.Files[0].Status != api.FileAdded {
		t.Fatalf("diff = %+v", d.Files)
	}
	if status, _ := e.activate(second.ID, ""); status != http.StatusOK {
		t.Fatalf("activate = %d", status)
	}
	out = api.PipelineList{}
	e.must(http.StatusOK, http.MethodGet, "/api/v1/pipelines", nil, &out)
	// A kind that the state does not define runs by the built-in pipeline, and the list shows it.
	if out.BuiltIn || len(out.Pipelines) != 2 || out.Pipelines[0].Name != "docs" || out.Pipelines[0].BuiltIn || out.Pipelines[0].Path != "pipeline/docs.yaml" ||
		out.Pipelines[1].Name != "refinement" || !out.Pipelines[1].BuiltIn {
		t.Fatalf("list = %+v", out)
	}
	var one api.Pipeline
	e.must(http.StatusOK, http.MethodGet, "/api/v1/pipelines/docs", nil, &one)
	if len(one.Steps) != 4 || one.Steps[0].Effort != "low" || one.Steps[2].Model == "" || one.Steps[1].Model != "" {
		t.Fatalf("docs = %+v", one)
	}
}

func TestAnInvalidPipelineFileMakesTheStateInvalid(t *testing.T) {
	e := newEnv(t)
	e.configRepo(1, nil, map[int]map[string]string{
		1: validConfigFiles(map[string]string{"pipeline/docs.yaml": strings.Replace(docsPipelineFile, "kind: review", "kind: deploy", 1)}),
	})
	st := e.mustState(e.nameConfigRepo(), 1)
	if st.Valid {
		t.Fatalf("state = %+v", st)
	}
	found := false
	for _, p := range st.Problems {
		found = found || (p.Path == "pipeline/docs.yaml" && strings.Contains(p.Message, "step kind deploy"))
	}
	if !found {
		t.Fatalf("problems = %+v", st.Problems)
	}
}

func TestChangingThePipelinesCreatesAWorkItemInTheConfigurationRepository(t *testing.T) {
	e := newEnv(t)
	e.agentRepo(agentFiles())
	e.configRepo(1, nil, map[int]map[string]string{1: validConfigFiles(nil)})
	e.nameConfigRepo()
	var created api.PipelineChangeCreated
	e.must(http.StatusCreated, http.MethodPost, "/api/v1/pipelines/change", api.PipelineChange{Instruction: "  Add a pipeline for infrastructure.  "}, &created)
	var detail api.WorkItemDetail
	e.must(http.StatusOK, http.MethodGet, "/api/v1/work-items/"+created.WorkItemID, nil, &detail)
	if detail.RepositoryName != cfgRepoName || detail.NextStep != "implement" || detail.Phase != "ready" {
		t.Fatalf("work item = %+v", detail.WorkItem)
	}
	for _, want := range []string{"pipeline/<name>.yaml", "`merge`", "Add a pipeline for infrastructure."} {
		if !strings.Contains(detail.Body, want) {
			t.Fatalf("body lacks %q:\n%s", want, detail.Body)
		}
	}
	if strings.Contains(detail.Body, "  Add a pipeline") {
		t.Fatalf("instruction is not trimmed:\n%s", detail.Body)
	}
}

func TestChangingThePipelinesRefusesASecondOpenItem(t *testing.T) {
	e := newEnv(t)
	e.agentRepo(agentFiles())
	e.configRepo(1, nil, map[int]map[string]string{1: validConfigFiles(nil)})
	e.nameConfigRepo()
	var created api.PipelineChangeCreated
	e.must(http.StatusCreated, http.MethodPost, "/api/v1/pipelines/change", api.PipelineChange{Instruction: "Add one."}, &created)
	status, out := e.post("/api/v1/pipelines/change", api.PipelineChange{Instruction: "Add another."})
	if status != http.StatusConflict || errKey(out) != "err.pipelineChangeOpen" {
		t.Fatalf("status = %d, out = %v", status, out)
	}
}

func TestChangingThePipelinesNeedsAConfigurationRepository(t *testing.T) {
	e := newEnv(t)
	status, out := e.post("/api/v1/pipelines/change", api.PipelineChange{Instruction: "Add one."})
	if status != http.StatusConflict || errKey(out) != "err.pipelineNoConfigRepo" {
		t.Fatalf("status = %d, out = %v", status, out)
	}
}

func TestChangingThePipelinesChecksTheInstruction(t *testing.T) {
	e := newEnv(t)
	for name, in := range map[string]string{
		"empty":   "   ",
		"control": "a\x00b",
		"hidden":  "a\u200bb",
		"long":    strings.Repeat("a", api.MaxPipelineInstruction+1),
	} {
		if status, _ := e.post("/api/v1/pipelines/change", api.PipelineChange{Instruction: in}); status != http.StatusBadRequest {
			t.Fatalf("%s: status = %d", name, status)
		}
	}
}
