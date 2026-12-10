package knowledge

import (
	"encoding/json"
	"strings"
	"testing"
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
	ref := Pipeline{Version: 1, Name: "r", Description: "d", Kind: PipelineRefinement, Steps: []PipelineStep{{ID: "p", Kind: KindPlan}, vReader}}
	if err := ValidatePipeline(ref); err == nil {
		t.Error("an own step in a refinement pipeline is accepted")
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
