package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/frontmatter"
	"github.com/ostendorf-cloud/argus/internal/knowledge"
	"github.com/ostendorf-cloud/argus/internal/store"
)

// configPipelines converts the checked pipelines of a state for the index.
func configPipelines(ps []knowledge.Pipeline) []store.ConfigPipeline {
	out := make([]store.ConfigPipeline, 0, len(ps))
	for _, p := range ps {
		out = append(out, store.ConfigPipeline{Name: p.Name, Kind: p.Kind, Description: p.Description, Path: p.Path,
			Definition: mustJSON(p)})
	}
	return out
}

func toAPIPipeline(p knowledge.Pipeline) api.Pipeline {
	out := api.Pipeline{Name: p.Name, Kind: p.Kind, Description: p.Description, BuiltIn: p.BuiltIn, Path: p.Path,
		Steps: make([]api.PipelineStep, 0, len(p.Steps))}
	for _, s := range p.Steps {
		out.Steps = append(out.Steps, api.PipelineStep(s))
	}
	return out
}

// pipelinesOfActiveState returns the pipelines the pages show: those of the active state, or the
// built-in ones when the state defines none or no state is active.
func (s *wsCtx) pipelinesOfActiveState(r *http.Request) (api.PipelineList, error) {
	ctx := r.Context()
	out := api.PipelineList{Pipelines: []api.Pipeline{}}
	repo, err := s.store.GetConfigRepo(ctx)
	switch {
	case err == nil:
		out.ConfigRepository = repo.Repository
	case !errors.Is(err, store.ErrNotFound):
		return out, err
	}
	rows, err := s.store.ActiveConfigPipelines(ctx)
	if err != nil {
		return out, err
	}
	if repo.ActiveStateID != "" {
		st, err := s.store.GetConfigState(ctx, repo.ActiveStateID)
		if err != nil {
			return out, err
		}
		out.Commit = st.CommitSHA
	}
	settings, err := s.store.StepSettings(ctx)
	if err != nil {
		return out, err
	}
	have := map[string]bool{}
	for _, row := range rows {
		var p knowledge.Pipeline
		if err := json.Unmarshal(row.Definition, &p); err != nil {
			return out, fmt.Errorf("decode the pipeline %s: %w", row.Name, err)
		}
		have[p.Kind] = true
		// A step that sets no model or effort runs with the setting of the workspace.
		for i, st := range p.Steps {
			set := settings[core.StepType(st.Kind)]
			if st.Kind == knowledge.KindSession {
				set = settings[core.StepImplement]
			}
			if st.Model == "" && runsSession(st) {
				p.Steps[i].Model = set.Model
			}
			if st.Effort == "" && runsSession(st) {
				p.Steps[i].Effort = set.Effort
			}
		}
		out.Pipelines = append(out.Pipelines, toAPIPipeline(p))
	}
	// A kind that the state does not define runs by the built-in pipeline of that kind.
	out.BuiltIn = len(out.Pipelines) == 0
	for _, p := range knowledge.BuiltinPipelines(settings) {
		if !have[p.Kind] {
			out.Pipelines = append(out.Pipelines, toAPIPipeline(p))
		}
	}
	return out, nil
}

// runsSession reports whether a step of a pipeline runs a session, so it has a model.
func runsSession(st knowledge.PipelineStep) bool {
	return st.Kind == knowledge.KindSession || core.StepType(st.Kind).NeedsSession()
}

func (s *wsCtx) listPipelines(w http.ResponseWriter, r *http.Request) {
	out, err := s.pipelinesOfActiveState(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *wsCtx) getPipeline(w http.ResponseWriter, r *http.Request) {
	out, err := s.pipelinesOfActiveState(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	name := r.PathValue("name")
	for _, p := range out.Pipelines {
		if p.Name == name {
			writeJSON(w, http.StatusOK, p)
			return
		}
	}
	writeError(w, http.StatusNotFound, "no pipeline of that name")
}

// pipelineChangeBody is the body of the work item that changes the pipelines. The preamble is
// fixed. It names the format and the files, so the session needs no other source. The
// instruction of the owner follows it.
func pipelineChangeBody(instruction string) string {
	var b strings.Builder
	b.WriteString("Change the pipeline definitions of this configuration repository as the owner describes below.\n\n")
	b.WriteString("Files: one YAML file per pipeline, `" + knowledge.PipelineDir + "/<name>.yaml`. Change only files in `" + knowledge.PipelineDir + "/`. ")
	b.WriteString("Keep every file that the instruction does not touch.\n\n")
	b.WriteString("Format of a file. The list `steps` is the last key.\n\n")
	b.WriteString("- `version`: `" + knowledge.PipelineVersion + "`\n")
	b.WriteString("- `name`: the file name without `.yaml`, lower case letters, digits and `-`, at most 40 characters\n")
	b.WriteString("- `description`: one line of at most " + fmt.Sprint(knowledge.MaxPipelineDescription) + " characters that tells the plan step when to use the pipeline\n")
	b.WriteString("- `kind`: `" + strings.Join(knowledge.PipelineKinds, "` or `") + "`\n")
	b.WriteString("- `steps`: an ordered list, at most " + fmt.Sprint(knowledge.MaxPipelineSteps) + " steps. Each step has:\n")
	b.WriteString("  - `id`: unique in the file, lower case letters, digits and `-`\n")
	b.WriteString("  - `kind`: `" + strings.Join(knowledge.StepKinds, "`, `") + "`\n")
	b.WriteString("  - `provider`: `" + strings.Join(knowledge.Providers, "`, `") + "` (default `" + knowledge.ProviderClaude + "`), `model`, `effort` (`" + strings.Join(core.Efforts, "`, `") + "`): for the kinds that run a session\n")
	b.WriteString("  - `instructions`: extra instructions for a fixed step that runs a session\n")
	b.WriteString("  - `brief`, `access` (`read` or `write`) and `result` (`blocking` or `notes`): required for a step of the kind `session`, and only there\n\n")
	b.WriteString("Rules.\n\n")
	b.WriteString("- A development pipeline holds the steps `implement`, `precheck`, `review` and `merge` once each, in this order. `merge` is last. `rework` is optional and stands between `implement` and `merge`.\n")
	b.WriteString("- A refinement pipeline holds one `plan` step. Own steps may follow it, and they only read: `access: read`. They check the plan before the owner sees it.\n")
	b.WriteString("- In a development pipeline an own step stands after `implement` and before `merge`. An own step that writes stands before `precheck`.\n")
	b.WriteString("- Use plain text. Keep a brief under " + fmt.Sprint(knowledge.MaxStepBrief>>10) + " KiB and a file under " + fmt.Sprint(knowledge.MaxPipelineFile>>10) + " KiB. At most " + fmt.Sprint(knowledge.MaxPipelines) + " pipelines.\n\n")
	b.WriteString("Instruction of the owner:\n\n")
	b.WriteString(instruction)
	b.WriteString("\n")
	return b.String()
}

// pipelineChangeOrigin marks the work item that changes the pipelines. At most one is open.
const pipelineChangeOrigin = "pipeline-change"

// postPipelineChange is the route "Change the pipelines". It makes a work item in the
// configuration repository. A session edits the files and the result is a pull request there.
func (s *wsCtx) postPipelineChange(w http.ResponseWriter, r *http.Request) {
	if !s.requireSetup(w, r) {
		return
	}
	var req api.PipelineChange
	if !decode(w, r, &req) {
		return
	}
	instruction := strings.TrimSpace(req.Instruction)
	switch {
	case instruction == "":
		writeError(w, http.StatusBadRequest, "instruction must not be empty")
		return
	case utf8.RuneCountInString(instruction) > api.MaxPipelineInstruction:
		writeError(w, http.StatusBadRequest, fmt.Sprintf("instruction is longer than %d characters", api.MaxPipelineInstruction))
		return
	case !frontmatter.ValidText(instruction):
		writeError(w, http.StatusBadRequest, "instruction holds a control or invisible character")
		return
	}
	ctx := r.Context()
	cfg, err := s.store.GetConfigRepo(ctx)
	if errors.Is(err, store.ErrNotFound) || (err == nil && cfg.RepositoryID == "") {
		writeErrorMsg(w, http.StatusConflict, "no configuration repository is set, so there is no place to change the pipelines",
			core.NewMsg("err.pipelineNoConfigRepo"))
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	repo, err := s.store.GetRepository(ctx, cfg.RepositoryID)
	if errors.Is(err, store.ErrNotFound) {
		writeErrorMsg(w, http.StatusConflict, "the configuration repository is not a repository of the workspace, name it again in the profile",
			core.NewMsg("err.pipelineNoConfigRepo"))
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if repo.Paused {
		writeErrorMsg(w, http.StatusConflict, "the configuration repository is paused, resume it first",
			core.NewMsg("err.pipelineConfigPaused"))
		return
	}
	item, err := s.store.CreateOriginWorkItem(ctx, core.WorkItem{
		RepositoryID: cfg.RepositoryID, Title: "Change the pipelines", Priority: core.PriorityNormal,
		Phase: core.PhaseReady, Next: core.StepImplement, PlannedPaths: []string{knowledge.PipelineDir}, Limits: core.DefaultLimits(),
	}, pipelineChangeBody(instruction), store.Naming{CommitType: "feat", BranchSlug: "change-pipelines"}, pipelineChangeOrigin)
	if errors.Is(err, store.ErrOriginOpen) {
		writeErrorMsg(w, http.StatusConflict, "a work item that changes the pipelines is open already",
			core.NewMsg("err.pipelineChangeOpen"))
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, api.PipelineChangeCreated{WorkItemID: item.ID})
}
