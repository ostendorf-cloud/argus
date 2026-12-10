package server

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/knowledge"
	"github.com/ostendorf-cloud/argus/internal/store"
)

// planPipelines adds to a plan the development pipelines the owner may choose from. With at
// most one pipeline there is nothing to choose and the list stays empty. While the plan is
// open, every slice shows the pipeline it would run by, the default for an empty name.
func (s *wsCtx) planPipelines(ctx context.Context, info *api.PlanInfo, open bool) error {
	info.Pipelines = []api.PipelineChoice{}
	set, err := s.loadPipelines(ctx)
	if err != nil {
		return err
	}
	if !set.choosable() {
		return nil
	}
	def := set.defaultDev().Name
	for _, p := range set.Dev {
		info.Pipelines = append(info.Pipelines, api.PipelineChoice{Name: p.Name, Description: p.Description, Default: p.Name == def})
	}
	if open {
		resolveSlicePipelines(&info.Plan, set)
	}
	return nil
}

// planBriefPipelines adds to a plan brief the development pipelines the plan may choose from.
// It adds nothing when the active state defines at most one, so the brief costs no tokens then.
func (s *wsCtx) planBriefPipelines(ctx context.Context, in *briefInput) error {
	set, err := s.loadPipelines(ctx)
	if err != nil || !set.choosable() {
		return err
	}
	in.DefaultPipeline = set.defaultDev().Name
	for _, p := range set.Dev {
		in.Pipelines = append(in.Pipelines, api.PipelineChoice{Name: p.Name, Description: p.Description, Default: p.Name == in.DefaultPipeline})
	}
	return nil
}

// pipelineDetail adds the steps of the pipeline a work item runs by to its detail.
func (s *wsCtx) pipelineDetail(ctx context.Context, itemID string, d *api.WorkItemDetail) error {
	d.PipelineSteps = []api.PipelineStep{}
	snap, err := s.store.GetPipeline(ctx, itemID)
	if errors.Is(err, store.ErrNoPipeline) {
		return nil
	}
	if err != nil {
		return err
	}
	var p knowledge.Pipeline
	if err := json.Unmarshal(snap.Definition, &p); err != nil {
		return err
	}
	d.PipelineDescription = p.Description
	for _, st := range p.Steps {
		d.PipelineSteps = append(d.PipelineSteps, api.PipelineStep(st))
	}
	return nil
}
