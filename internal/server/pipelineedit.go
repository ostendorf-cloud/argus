package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/commitrules"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/knowledge"
	"github.com/ostendorf-cloud/argus/internal/store"
)

// pipelineFileOrigin is the origin of a work item that changes one pipeline file, followed by
// the name of the pipeline. At most one such item per file is open, so an edit of docs and an
// edit of default may be open together and two edits of docs may not.
const pipelineFileOrigin = "pipeline-file:"

func definitionOf(e api.PipelineEdit) knowledge.Pipeline {
	p := knowledge.Pipeline{Name: e.Name, Kind: e.Kind, Description: e.Description, Steps: make([]knowledge.PipelineStep, 0, len(e.Steps))}
	for _, st := range e.Steps {
		p.Steps = append(p.Steps, knowledge.PipelineStep(st))
	}
	return p
}

func toAPIProblems(ps []knowledge.PipelineProblem) []api.PipelineProblem {
	out := make([]api.PipelineProblem, 0, len(ps))
	for _, p := range ps {
		out = append(out, api.PipelineProblem(p))
	}
	return out
}

// activePipelineFile reads the file of a pipeline in the active state. found is false when the
// state has no such file. The content of a file that is too large to keep is empty.
func (s *wsCtx) activePipelineFile(r *http.Request, name string) (row store.ConfigFileRow, text string, found bool, err error) {
	file := knowledge.PipelineFile(name)
	row, found, err = s.store.ActiveConfigFile(r.Context(), file)
	if err != nil || !found {
		return row, "", false, err
	}
	return row, string(row.Content), true, nil
}

// pipelineConfigRepo finds the configuration repository for a change of its pipelines. It
// answers 409 and returns false when there is none or it cannot take work.
func (s *wsCtx) pipelineConfigRepo(w http.ResponseWriter, r *http.Request) (store.ConfigRepo, bool) {
	ctx := r.Context()
	cfg, err := s.store.GetConfigRepo(ctx)
	if errors.Is(err, store.ErrNotFound) || (err == nil && cfg.RepositoryID == "") {
		writeErrorMsg(w, http.StatusConflict, "no configuration repository is set, so there is no place to change the pipelines",
			core.NewMsg("err.pipelineNoConfigRepo"))
		return cfg, false
	}
	if err != nil {
		s.fail(w, r, err)
		return cfg, false
	}
	repo, err := s.store.GetRepository(ctx, cfg.RepositoryID)
	if errors.Is(err, store.ErrNotFound) {
		writeErrorMsg(w, http.StatusConflict, "the configuration repository is not a repository of the workspace, name it again in the profile",
			core.NewMsg("err.pipelineNoConfigRepo"))
		return cfg, false
	}
	if err != nil {
		s.fail(w, r, err)
		return cfg, false
	}
	if repo.Paused {
		writeErrorMsg(w, http.StatusConflict, "the configuration repository is paused, resume it first",
			core.NewMsg("err.pipelineConfigPaused"))
		return cfg, false
	}
	return cfg, true
}

// getPipelineSource answers what the editor starts from: the definition as the file of the
// active state holds it, the text of the file and the base a save must send back.
func (s *wsCtx) getPipelineSource(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	list, err := s.pipelinesOfActiveState(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var found *api.Pipeline
	for i := range list.Pipelines {
		if list.Pipelines[i].Name == name {
			found = &list.Pipelines[i]
		}
	}
	if found == nil {
		writeError(w, http.StatusNotFound, "no pipeline of that name")
		return
	}
	out := api.PipelineSource{Pipeline: *found, Commit: list.Commit, ConfigRepository: list.ConfigRepository}
	if !found.BuiltIn {
		row, text, ok, err := s.activePipelineFile(r, name)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if ok {
			out.Base, out.Text = row.SHA256, text
			// The editor shows the file as written: a step that sets no model stays without one.
			if row.Content != nil {
				if parsed, ps := knowledge.ParsePipeline(knowledge.PipelineFile(name), row.Content); !knowledge.HasErrors(ps) {
					out.Pipeline = toAPIPipeline(parsed)
				}
			}
		}
	}
	if cfg, err := s.store.GetConfigRepo(r.Context()); err == nil && cfg.RepositoryID != "" {
		id, err := s.store.OpenOriginWorkItemID(r.Context(), cfg.RepositoryID, pipelineFileOrigin+name)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		out.OpenWorkItemID = id
	}
	writeJSON(w, http.StatusOK, out)
}

// postPipelinePreview renders the definition of the editor and validates it with the rules of
// a file of the repository. It changes nothing.
func (s *wsCtx) postPipelinePreview(w http.ResponseWriter, r *http.Request) {
	var req api.PipelineEdit
	if !decode(w, r, &req) {
		return
	}
	text, _, problems := knowledge.CheckPipelineDefinition(definitionOf(req))
	writeJSON(w, http.StatusOK, api.PipelinePreview{Text: text, Problems: toAPIProblems(problems)})
}

// baseChanged answers 409 when the active file is not the one the editor started from.
func baseChanged(w http.ResponseWriter, base, current string) bool {
	if base == current {
		return false
	}
	writeErrorMsg(w, http.StatusConflict, "the pipeline file changed in the active state since the editor loaded it, load it again",
		core.NewMsg("err.pipelineBaseChanged"))
	return true
}

func pipelineBranchSlug(prefix, name string) string {
	out := commitrules.CutSlug(prefix+name, commitrules.MaxSlug)
	if !commitrules.ValidSlug(out) {
		return prefix + "file"
	}
	return out
}

// postPipelineEdit saves the definition of the editor. It makes a work item in the configuration
// repository with the rendered file attached. The session copies exactly this text and the
// pre-check compares the pull request with it, so the server never writes to the repository.
func (s *wsCtx) postPipelineEdit(w http.ResponseWriter, r *http.Request) {
	if !s.requireSetup(w, r) {
		return
	}
	var req api.PipelineEdit
	if !decode(w, r, &req) {
		return
	}
	text, def, problems := knowledge.CheckPipelineDefinition(definitionOf(req))
	if len(problems) > 0 {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"error": "the definition is not a valid pipeline", "problems": toAPIProblems(problems)})
		return
	}
	cfg, ok := s.pipelineConfigRepo(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	file := knowledge.PipelineFile(def.Name)
	row, current, exists, err := s.activePipelineFile(r, def.Name)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if baseChanged(w, req.Base, row.SHA256) {
		return
	}
	if exists && current == text {
		writeErrorMsg(w, http.StatusConflict, "the file of the active state holds this text already, so there is nothing to change",
			core.NewMsg("err.pipelineUnchanged"))
		return
	}
	if !exists {
		all, err := s.store.ActiveConfigPipelines(ctx)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		// An open item that adds another pipeline will take a place too.
		count, err := s.pipelinesWithOpenAdditions(ctx, cfg.RepositoryID, all, def.Name)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if count >= knowledge.MaxPipelines {
			writeErrorMsg(w, http.StatusConflict, fmt.Sprintf("the active state and the open new pipelines make %d pipelines already, which is the most a state may hold", knowledge.MaxPipelines),
				core.NewMsg("err.pipelineTooMany", "max", knowledge.MaxPipelines))
			return
		}
	}
	verb, change := "Add", "add"
	if exists {
		verb, change = "Change", "change"
	}
	item, err := s.store.CreateRecordWorkItem(ctx, store.RecordWorkItem{
		RepositoryID: cfg.RepositoryID, Title: verb + " pipeline: " + def.Name, ChangeTitle: change + " pipeline " + def.Name,
		Body: pipelineFileBody(file), Target: file, BranchSlug: pipelineBranchSlug("pipeline-", def.Name),
		CommitType: "feat", Origin: pipelineFileOrigin + def.Name,
		File: store.NewWorkItemFile{Kind: store.FileKindPipeline, Target: file, Slug: def.Name, Content: text},
	})
	if errors.Is(err, store.ErrOriginOpen) {
		writeErrorMsg(w, http.StatusConflict, "a work item that changes this pipeline file is open already",
			core.NewMsg("err.pipelineFileOpen"))
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, api.PipelineChangeCreated{WorkItemID: item.ID})
}

// pipelinesWithOpenAdditions counts the pipelines of the active state plus the open work items
// of the configuration repository that change a pipeline file the active state does not have.
// The pipeline named skip is not counted: the caller saves it.
func (s *wsCtx) pipelinesWithOpenAdditions(ctx context.Context, repositoryID string, active []store.ConfigPipeline, skip string) (int, error) {
	origins, err := s.store.OpenOriginsWithPrefix(ctx, repositoryID, pipelineFileOrigin)
	if err != nil {
		return 0, err
	}
	known := map[string]bool{skip: true}
	for _, p := range active {
		known[p.Name] = true
	}
	count := len(active)
	for _, o := range origins {
		name := strings.TrimPrefix(o, pipelineFileOrigin)
		if !known[name] {
			known[name] = true
			count++
		}
	}
	return count, nil
}

// pipelineFileBody is the body of the work item of a pipeline file. The text itself travels as
// the attached file.
func pipelineFileBody(file string) string {
	return fmt.Sprintf("Add or change one pipeline file of this configuration repository: `%s`. "+
		"The file is attached to this job and holds the exact text.\n\nChange no other file.\n", file)
}

// postPipelineRemove deletes the file of a pipeline of the active state. It makes a work item
// with a fixed instruction. Slices in flight keep the snapshot of their pipeline.
func (s *wsCtx) postPipelineRemove(w http.ResponseWriter, r *http.Request) {
	if !s.requireSetup(w, r) {
		return
	}
	name := r.PathValue("name")
	var req api.PipelineRemove
	if !decode(w, r, &req) {
		return
	}
	if !api.PipelineNameRE.MatchString(name) {
		writeError(w, http.StatusNotFound, "no pipeline of that name")
		return
	}
	cfg, ok := s.pipelineConfigRepo(w, r)
	if !ok {
		return
	}
	row, _, exists, err := s.activePipelineFile(r, name)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !exists {
		writeErrorMsg(w, http.StatusNotFound, "the active state has no file for this pipeline", core.NewMsg("err.pipelineNoFile"))
		return
	}
	if baseChanged(w, req.Base, row.SHA256) {
		return
	}
	file := knowledge.PipelineFile(name)
	item, err := s.store.CreateOriginWorkItem(r.Context(), core.WorkItem{
		RepositoryID: cfg.RepositoryID, Title: "Remove pipeline: " + name, Priority: core.PriorityNormal,
		Phase: core.PhaseReady, Next: core.StepImplement, PlannedPaths: []string{file}, Limits: core.DefaultLimits(),
	}, pipelineRemoveBody(file), store.Naming{CommitType: "feat", BranchSlug: pipelineBranchSlug("remove-pipeline-", name)},
		pipelineFileOrigin+name)
	if errors.Is(err, store.ErrOriginOpen) {
		writeErrorMsg(w, http.StatusConflict, "a work item that changes this pipeline file is open already",
			core.NewMsg("err.pipelineFileOpen"))
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, api.PipelineChangeCreated{WorkItemID: item.ID})
}

// pipelineRemoveBody is the fixed instruction that removes one pipeline file.
func pipelineRemoveBody(file string) string {
	return fmt.Sprintf("Delete the file `%s` from this configuration repository with `git rm`.\n\nChange no other file.\n", file)
}
