package knowledge

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/core"
)

func devSteps(s ...PipelineStep) Pipeline {
	return Pipeline{Version: 1, Name: "x", Description: "d", Kind: PipelineDevelopment, Steps: s}
}

var (
	vImpl   = PipelineStep{ID: "i", Kind: KindImplement}
	vPre    = PipelineStep{ID: "p", Kind: KindPrecheck}
	vRev    = PipelineStep{ID: "r", Kind: KindReview}
	vMerge  = PipelineStep{ID: "m", Kind: KindMerge}
	vWriter = PipelineStep{ID: "w", Kind: KindSession, Brief: "b", Access: AccessWrite, Result: ResultNotes}
	vReader = PipelineStep{ID: "o", Kind: KindSession, Brief: "b", Access: AccessRead, Result: ResultBlocking}
)

func TestValidatePipelineRefusesWhatTheFileCheckRefuses(t *testing.T) {
	if err := ValidatePipeline(devSteps(vImpl, vWriter, vPre, vReader, vRev, vMerge)); err != nil {
		t.Fatal(err)
	}
	for name, p := range map[string]Pipeline{
		"write after the pre-checks": devSteps(vImpl, vPre, vWriter, vRev, vMerge),
		"write after the review":     devSteps(vImpl, vPre, vRev, vWriter, vMerge),
		"own step before implement":  devSteps(vReader, vImpl, vPre, vRev, vMerge),
		"no precheck":                devSteps(vImpl, vRev, vMerge),
		"merge not last":             devSteps(vImpl, vPre, vRev, vMerge, vReader),
		"order":                      devSteps(vImpl, vRev, vPre, vMerge),
		"twice":                      devSteps(vImpl, vImpl, vPre, vRev, vMerge),
		"marker in lower case":       devSteps(PipelineStep{ID: "i", Kind: KindImplement, Instructions: "x pipeline  extra\tinstructions"}, vPre, vRev, vMerge),
		"bad model":                  devSteps(PipelineStep{ID: "i", Kind: KindImplement, Model: "a b"}, vPre, vRev, vMerge),
		"marker":                     devSteps(PipelineStep{ID: "i", Kind: KindImplement, Instructions: "x " + ExtraInstructionsMarker}, vPre, vRev, vMerge),
	} {
		if err := ValidatePipeline(p); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	plan := PipelineStep{ID: "p", Kind: KindPlan}
	ref := func(s ...PipelineStep) Pipeline {
		return Pipeline{Version: 1, Name: "r", Description: "d", Kind: PipelineRefinement, Steps: s}
	}
	if err := ValidatePipeline(ref(plan, vReader)); err != nil {
		t.Errorf("a reading own step after the plan: %v", err)
	}
	for name, p := range map[string]Pipeline{
		"writing own step":   ref(plan, vWriter),
		"own step before":    ref(vReader, plan),
		"no plan step":       ref(vReader),
		"review in the plan": ref(plan, vRev),
		"plan step twice":    ref(plan, PipelineStep{ID: "q", Kind: KindPlan}),
	} {
		if err := ValidatePipeline(p); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestOwnStagesOfARefinementPipelineFollowThePlan(t *testing.T) {
	p := Pipeline{Version: 1, Name: "r", Description: "d", Kind: PipelineRefinement,
		Steps: []PipelineStep{{ID: "p", Kind: KindPlan}, vReader}}
	got := OwnStages(p)
	if len(got) != 1 || got[0].ID != "o" || got[0].After != core.StepPlan || got[0].Write || !got[0].Blocking {
		t.Fatalf("stages = %+v", got)
	}
}

func TestDecodePipelineChecksTheStoredDefinition(t *testing.T) {
	raw, _ := json.Marshal(devSteps(vImpl, vPre, vWriter, vRev, vMerge))
	if _, err := DecodePipeline(raw); err == nil || !strings.Contains(err.Error(), "after the pre-checks") {
		t.Fatalf("err = %v", err)
	}
	if _, err := DecodePipeline([]byte(`{`)); err == nil {
		t.Fatal("garbage accepted")
	}
	for _, b := range BuiltinPipelines(nil) {
		if err := ValidatePipeline(b); err != nil {
			t.Fatalf("built-in %s: %v", b.Name, err)
		}
	}
}
