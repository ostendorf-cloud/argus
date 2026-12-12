package server

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/knowledge"
	"github.com/ostendorf-cloud/argus/internal/store"
)

func editDefinition(name string) api.PipelineEdit {
	return api.PipelineEdit{Name: name, Kind: "development", Description: "Use for " + name + " changes.", Steps: []api.PipelineStep{
		{ID: "write", Kind: "implement", Effort: "low"},
		{ID: "checks", Kind: "precheck"},
		{ID: "review", Kind: "review"},
		{ID: "ship", Kind: "merge"},
	}}
}

// editEnv has a configuration repository with a valid state and no pipeline file.
func editEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	e.agentRepo(agentFiles())
	e.configRepo(1, nil, map[int]map[string]string{1: validConfigFiles(nil)})
	e.nameConfigRepo()
	e.activateState(1)
	return e
}

func (e *env) pipelineFiles(workItemID string) []store.WorkItemFile {
	e.t.Helper()
	files, err := e.store.WorkItemFiles(context.Background(), workItemID)
	if err != nil {
		e.t.Fatal(err)
	}
	return files
}

func TestThePipelinePreviewRendersTheFileAndNamesTheFieldOfAProblem(t *testing.T) {
	e := newEnv(t)
	var out api.PipelinePreview
	e.must(http.StatusOK, http.MethodPost, "/api/v1/pipelines/preview", editDefinition("docs"), &out)
	if len(out.Problems) != 0 || !strings.HasPrefix(out.Text, "version: 1\nname: docs\n") || !strings.Contains(out.Text, "    effort: low\n") {
		t.Fatalf("preview = %+v", out)
	}
	bad := editDefinition("docs")
	bad.Steps[0].Model = "no good"
	bad.Description = ""
	e.must(http.StatusOK, http.MethodPost, "/api/v1/pipelines/preview", bad, &out)
	fields := map[string]bool{}
	for _, p := range out.Problems {
		fields[p.Field] = true
	}
	if !fields["description"] || !fields["steps[0].model"] {
		t.Fatalf("problems = %+v", out.Problems)
	}
}

func TestSavingAPipelineAttachesTheRenderedFileToAWorkItem(t *testing.T) {
	e := editEnv(t)
	var preview api.PipelinePreview
	e.must(http.StatusOK, http.MethodPost, "/api/v1/pipelines/preview", editDefinition("docs"), &preview)

	var created api.PipelineChangeCreated
	e.must(http.StatusCreated, http.MethodPost, "/api/v1/pipelines/edit", editDefinition("docs"), &created)
	var detail api.WorkItemDetail
	e.must(http.StatusOK, http.MethodGet, "/api/v1/work-items/"+created.WorkItemID, nil, &detail)
	if detail.RepositoryName != cfgRepoName || detail.Phase != "ready" || detail.Title != "Add pipeline: docs" {
		t.Fatalf("work item = %+v", detail.WorkItem)
	}
	if len(detail.PlannedPaths) != 1 || detail.PlannedPaths[0] != "pipeline/docs.yaml" {
		t.Fatalf("planned paths = %v", detail.PlannedPaths)
	}
	files := e.pipelineFiles(created.WorkItemID)
	if len(files) != 1 || files[0].Kind != store.FileKindPipeline || files[0].Target != "pipeline/docs.yaml" ||
		files[0].State != "pending" || files[0].Content != preview.Text {
		t.Fatalf("files = %+v", files)
	}

	// A second open change of the same file is refused, another file is not.
	status, out := e.post("/api/v1/pipelines/edit", editDefinition("docs"))
	if status != http.StatusConflict || errKey(out) != "err.pipelineFileOpen" {
		t.Fatalf("second edit: status = %d, out = %v", status, out)
	}
	e.must(http.StatusCreated, http.MethodPost, "/api/v1/pipelines/edit", editDefinition("infra"), &created)
}

func TestTheLimitOfPipelinesCountsOpenNewPipelinesToo(t *testing.T) {
	e := editEnv(t)
	for i := range knowledge.MaxPipelines {
		var created api.PipelineChangeCreated
		e.must(http.StatusCreated, http.MethodPost, "/api/v1/pipelines/edit", editDefinition("p"+strings.Repeat("x", i+1)), &created)
	}
	status, out := e.post("/api/v1/pipelines/edit", editDefinition("one-more"))
	if status != http.StatusConflict || errKey(out) != "err.pipelineTooMany" {
		t.Fatalf("over the limit: status = %d, out = %v", status, out)
	}
}

func TestSavingAnInvalidPipelineAnswersTheProblemsWithTheirFields(t *testing.T) {
	e := editEnv(t)
	bad := editDefinition("docs")
	bad.Steps[2].Effort = "huge"
	status, out := e.post("/api/v1/pipelines/edit", bad)
	problems, _ := out["problems"].([]any)
	if status != http.StatusUnprocessableEntity || len(problems) == 0 {
		t.Fatalf("status = %d, out = %v", status, out)
	}
	first, _ := problems[0].(map[string]any)
	if first["field"] != "steps[2].effort" {
		t.Fatalf("problems = %v", problems)
	}
	if len(e.itemsOf(cfgRepoName)) != 0 {
		t.Fatalf("a work item was created: %+v", e.itemsOf(cfgRepoName))
	}
}

func TestSavingAPipelineNeedsAConfigurationRepository(t *testing.T) {
	e := newEnv(t)
	status, out := e.post("/api/v1/pipelines/edit", editDefinition("docs"))
	if status != http.StatusConflict || errKey(out) != "err.pipelineNoConfigRepo" {
		t.Fatalf("status = %d, out = %v", status, out)
	}
	status, out = e.post("/api/v1/pipelines/docs/remove", api.PipelineRemove{})
	if status != http.StatusConflict || errKey(out) != "err.pipelineNoConfigRepo" {
		t.Fatalf("remove: status = %d, out = %v", status, out)
	}
}

func TestTheEditorBaseGuardsAgainstAChangeOfTheActiveFile(t *testing.T) {
	e := newEnv(t)
	e.agentRepo(agentFiles())
	e.configRepo(1, nil, map[int]map[string]string{
		1: validConfigFiles(map[string]string{"pipeline/docs.yaml": docsPipelineFile}),
	})
	e.nameConfigRepo()
	e.activateState(1)

	var src api.PipelineSource
	e.must(http.StatusOK, http.MethodGet, "/api/v1/pipelines/docs/source", nil, &src)
	if src.Text != docsPipelineFile || src.Base == "" || src.Pipeline.BuiltIn || src.Commit != fakeSHA(1) || src.OpenWorkItemID != "" {
		t.Fatalf("source = %+v", src)
	}
	// The editor shows the file as written: a step without a model has none.
	if src.Pipeline.Steps[1].Model != "" || src.Pipeline.Steps[0].Model != "claude-sonnet-5-5" {
		t.Fatalf("steps = %+v", src.Pipeline.Steps)
	}

	edit := api.PipelineEdit{Name: src.Pipeline.Name, Kind: src.Pipeline.Kind, Description: src.Pipeline.Description,
		Steps: src.Pipeline.Steps, Base: "stale"}
	edit.Steps[0].Effort = "high"
	status, out := e.post("/api/v1/pipelines/edit", edit)
	if status != http.StatusConflict || errKey(out) != "err.pipelineBaseChanged" {
		t.Fatalf("stale base: status = %d, out = %v", status, out)
	}
	// A definition that renders to the active text changes nothing.
	same := edit
	same.Base = src.Base
	same.Steps = append([]api.PipelineStep(nil), src.Pipeline.Steps...)
	same.Steps[0].Effort = "low"
	status, out = e.post("/api/v1/pipelines/edit", same)
	if status != http.StatusConflict || errKey(out) != "err.pipelineUnchanged" {
		t.Fatalf("unchanged: status = %d, out = %v", status, out)
	}
	edit.Base = src.Base
	var created api.PipelineChangeCreated
	e.must(http.StatusCreated, http.MethodPost, "/api/v1/pipelines/edit", edit, &created)
	var detail api.WorkItemDetail
	e.must(http.StatusOK, http.MethodGet, "/api/v1/work-items/"+created.WorkItemID, nil, &detail)
	if detail.Title != "Change pipeline: docs" {
		t.Fatalf("title = %q", detail.Title)
	}
	e.must(http.StatusOK, http.MethodGet, "/api/v1/pipelines/docs/source", nil, &src)
	if src.OpenWorkItemID != created.WorkItemID {
		t.Fatalf("open work item = %q, want %q", src.OpenWorkItemID, created.WorkItemID)
	}
}

func TestTheEditorStartsFromTheDefaultBranchWhenItHoldsANewerFile(t *testing.T) {
	e := newEnv(t)
	e.agentRepo(agentFiles())
	merged := strings.Replace(docsPipelineFile, "effort: low", "effort: medium", 1)
	e.configRepo(1, nil, map[int]map[string]string{
		1: validConfigFiles(map[string]string{"pipeline/docs.yaml": docsPipelineFile}),
		2: validConfigFiles(map[string]string{"pipeline/docs.yaml": merged}),
	})
	e.nameConfigRepo()
	e.activateState(1)
	var active api.PipelineSource
	e.must(http.StatusOK, http.MethodGet, "/api/v1/pipelines/docs/source", nil, &active)
	if active.NewerThanActive || active.Text != docsPipelineFile {
		t.Fatalf("source before the merge = %+v", active)
	}

	// A change is merged into the default branch and not activated yet.
	e.configRepo(2, nil, nil)
	var src api.PipelineSource
	e.must(http.StatusOK, http.MethodGet, "/api/v1/pipelines/docs/source", nil, &src)
	if !src.NewerThanActive || src.Text != merged || src.Base == "" || src.Base == active.Base || src.Pipeline.Steps[0].Effort != "medium" {
		t.Fatalf("source = %+v", src)
	}
	edit := api.PipelineEdit{Name: "docs", Kind: src.Pipeline.Kind, Description: src.Pipeline.Description,
		Steps: append([]api.PipelineStep(nil), src.Pipeline.Steps...), Base: active.Base}
	edit.Steps[0].Effort = "high"
	// An editor that started from the active file would undo the merged change.
	status, out := e.post("/api/v1/pipelines/edit", edit)
	if status != http.StatusConflict || errKey(out) != "err.pipelineBaseChanged" {
		t.Fatalf("base of the active file: status = %d, out = %v", status, out)
	}
	status, out = e.post("/api/v1/pipelines/docs/remove", api.PipelineRemove{Base: active.Base})
	if status != http.StatusConflict || errKey(out) != "err.pipelineBaseChanged" {
		t.Fatalf("remove with the base of the active file: status = %d, out = %v", status, out)
	}
	// The file on the default branch changes once more after the editor loaded it.
	moved := strings.Replace(docsPipelineFile, "effort: low", "effort: max", 1)
	e.configRepo(3, nil, map[int]map[string]string{3: validConfigFiles(map[string]string{"pipeline/docs.yaml": moved})})
	edit.Base = src.Base
	status, out = e.post("/api/v1/pipelines/edit", edit)
	if status != http.StatusConflict || errKey(out) != "err.pipelineBaseChanged" {
		t.Fatalf("base of a moved branch: status = %d, out = %v", status, out)
	}
	// The editor loads again and saves on top of the newest file.
	e.must(http.StatusOK, http.MethodGet, "/api/v1/pipelines/docs/source", nil, &src)
	edit.Base = src.Base
	edit.Steps = append([]api.PipelineStep(nil), src.Pipeline.Steps...)
	edit.Steps[0].Effort = "high"
	var created api.PipelineChangeCreated
	e.must(http.StatusCreated, http.MethodPost, "/api/v1/pipelines/edit", edit, &created)
	// A definition that renders to the text of the branch changes nothing.
	same := edit
	same.Steps = append([]api.PipelineStep(nil), src.Pipeline.Steps...)
	status, out = e.post("/api/v1/pipelines/edit", same)
	if status != http.StatusConflict {
		t.Fatalf("unchanged: status = %d, out = %v", status, out)
	}
}

func TestABuiltInPipelineIsAStartingPointForAFileOfTheSameName(t *testing.T) {
	e := editEnv(t)
	var src api.PipelineSource
	e.must(http.StatusOK, http.MethodGet, "/api/v1/pipelines/default/source", nil, &src)
	if !src.Pipeline.BuiltIn || src.Base != "" || src.Text != "" || len(src.Pipeline.Steps) != 5 {
		t.Fatalf("source = %+v", src)
	}
	e.must(http.StatusNotFound, http.MethodGet, "/api/v1/pipelines/nope/source", nil, nil)
	edit := api.PipelineEdit{Name: "default", Kind: src.Pipeline.Kind, Description: src.Pipeline.Description, Steps: src.Pipeline.Steps}
	var created api.PipelineChangeCreated
	e.must(http.StatusCreated, http.MethodPost, "/api/v1/pipelines/edit", edit, &created)
}

func TestARemovalNeedsAFileAndTheRightBase(t *testing.T) {
	e := newEnv(t)
	e.agentRepo(agentFiles())
	e.configRepo(1, nil, map[int]map[string]string{
		1: validConfigFiles(map[string]string{"pipeline/docs.yaml": docsPipelineFile}),
	})
	e.nameConfigRepo()
	e.activateState(1)

	status, out := e.post("/api/v1/pipelines/default/remove", api.PipelineRemove{})
	if status != http.StatusNotFound || errKey(out) != "err.pipelineNoFile" {
		t.Fatalf("built-in: status = %d, out = %v", status, out)
	}
	status, out = e.post("/api/v1/pipelines/docs/remove", api.PipelineRemove{Base: "stale"})
	if status != http.StatusConflict || errKey(out) != "err.pipelineBaseChanged" {
		t.Fatalf("stale: status = %d, out = %v", status, out)
	}
	var src api.PipelineSource
	e.must(http.StatusOK, http.MethodGet, "/api/v1/pipelines/docs/source", nil, &src)
	var created api.PipelineChangeCreated
	e.must(http.StatusCreated, http.MethodPost, "/api/v1/pipelines/docs/remove", api.PipelineRemove{Base: src.Base}, &created)
	var detail api.WorkItemDetail
	e.must(http.StatusOK, http.MethodGet, "/api/v1/work-items/"+created.WorkItemID, nil, &detail)
	if detail.Title != "Remove pipeline: docs" || !strings.Contains(detail.Body, "`pipeline/docs.yaml`") || len(e.pipelineFiles(created.WorkItemID)) != 0 {
		t.Fatalf("work item = %+v, files = %+v", detail.WorkItem, e.pipelineFiles(created.WorkItemID))
	}
	// The same file may not be edited while its removal is open.
	status, out = e.post("/api/v1/pipelines/edit", api.PipelineEdit{Name: "docs", Kind: "development", Description: "x", Steps: editDefinition("docs").Steps, Base: src.Base})
	if status != http.StatusConflict || errKey(out) != "err.pipelineFileOpen" {
		t.Fatalf("edit while removal is open: status = %d, out = %v", status, out)
	}
}

func TestAPipelineFileTurnsWrittenWhenTheActiveStateHoldsIt(t *testing.T) {
	e := editEnv(t)
	var preview api.PipelinePreview
	e.must(http.StatusOK, http.MethodPost, "/api/v1/pipelines/preview", editDefinition("docs"), &preview)
	var created api.PipelineChangeCreated
	e.must(http.StatusCreated, http.MethodPost, "/api/v1/pipelines/edit", editDefinition("docs"), &created)

	e.configRepo(2, nil, map[int]map[string]string{
		1: validConfigFiles(nil),
		2: validConfigFiles(map[string]string{"pipeline/docs.yaml": preview.Text}),
	})
	e.activateState(2)
	files := e.pipelineFiles(created.WorkItemID)
	if len(files) != 1 || files[0].State != "written" {
		t.Fatalf("files = %+v", files)
	}
}
