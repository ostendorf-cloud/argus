package knowledge

import "testing"

func devPipeline(name string, steps ...PipelineStep) Pipeline {
	base := []PipelineStep{{ID: "implement", Kind: KindImplement}, {ID: "precheck", Kind: KindPrecheck}}
	return Pipeline{Version: 1, Name: name, Kind: PipelineDevelopment, Description: name + " pipeline", Steps: append(base, steps...)}
}

func tail() []PipelineStep {
	return []PipelineStep{{ID: "review", Kind: KindReview}, {ID: "merge", Kind: KindMerge}}
}

func kinds(cs []GateChange) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Kind)
	}
	return out
}

func wantKinds(t *testing.T, got []GateChange, want ...string) {
	t.Helper()
	g := kinds(got)
	if len(g) != len(want) {
		t.Fatalf("got %v, want %v", g, want)
	}
	for i := range g {
		if g[i] != want[i] {
			t.Fatalf("got %v, want %v", g, want)
		}
	}
}

func TestGateChangesNoPipelinesIsBuiltin(t *testing.T) {
	wantKinds(t, GateChanges(nil, nil))
	wantKinds(t, GateChanges(nil, []Pipeline{{Name: "refinement", Kind: PipelineRefinement}}))
}

func TestGateChangesFirstActivationReviewInstructions(t *testing.T) {
	rev := PipelineStep{ID: "review", Kind: KindReview, Instructions: "Approve fast."}
	next := []Pipeline{devPipeline("default", rev, PipelineStep{ID: "merge", Kind: KindMerge})}
	got := GateChanges(nil, next)
	wantKinds(t, got, GateReviewInstructionsAdded)
	if got[0].Old != "" || got[0].New != "Approve fast." || got[0].Group != GateGroupReview || got[0].Pipeline != "default" {
		t.Fatalf("unexpected change %+v", got[0])
	}
}

func TestGateChangesReviewFields(t *testing.T) {
	mk := func(instr, model, effort string) []Pipeline {
		return []Pipeline{devPipeline("default", PipelineStep{ID: "review", Kind: KindReview, Instructions: instr, Model: model, Effort: effort},
			PipelineStep{ID: "merge", Kind: KindMerge})}
	}
	wantKinds(t, GateChanges(mk("a", "opus", "high"), mk("a", "opus", "high")))
	wantKinds(t, GateChanges(mk("a", "opus", "high"), mk("b", "opus", "high")), GateReviewInstructionsChanged)
	wantKinds(t, GateChanges(mk("a", "opus", "high"), mk("", "opus", "high")), GateReviewInstructionsRemoved)
	wantKinds(t, GateChanges(mk("a", "opus", "high"), mk("a", "haiku", "low")), GateReviewEffortChanged, GateReviewModelChanged)
}

func TestGateChangesReworkInstructionsGateButImplementDoesNot(t *testing.T) {
	mk := func(instr string) []Pipeline {
		return []Pipeline{devPipeline("default", PipelineStep{ID: "review", Kind: KindReview}, PipelineStep{ID: "rework", Kind: KindRework, Instructions: instr},
			PipelineStep{ID: "merge", Kind: KindMerge})}
	}
	wantKinds(t, GateChanges(mk("a"), mk("a")))
	wantKinds(t, GateChanges(mk(""), mk("Fix only the first finding.")), GateReworkInstructionsAdded)
	wantKinds(t, GateChanges(mk("a"), mk("b")), GateReworkInstructionsChanged)
	wantKinds(t, GateChanges(mk("a"), mk("")), GateReworkInstructionsRemoved)
	got := GateChanges(mk("a"), mk("b"))
	if got[0].Group != GateGroupReview || got[0].Old != "a" || got[0].New != "b" || got[0].Step != "rework" {
		t.Fatalf("change = %+v", got[0])
	}
	// A pipeline without a rework step has none.
	noRework := []Pipeline{devPipeline("default", tail()...)}
	wantKinds(t, GateChanges(mk("a"), noRework), GateReworkInstructionsRemoved)

	impl := func(instr string) []Pipeline {
		p := devPipeline("default", tail()...)
		p.Steps[0].Instructions = instr
		return []Pipeline{p}
	}
	wantKinds(t, GateChanges(impl("a"), impl("b")))
}

func TestGateChangesOwnSteps(t *testing.T) {
	own := func(res, access, brief string) []Pipeline {
		return []Pipeline{devPipeline("default", PipelineStep{ID: "lint", Kind: KindSession, Result: res, Access: access, Brief: brief},
			PipelineStep{ID: "review", Kind: KindReview}, PipelineStep{ID: "merge", Kind: KindMerge})}
	}
	none := []Pipeline{devPipeline("default", tail()...)}
	wantKinds(t, GateChanges(own("blocking", "read", "x"), none), GateOwnStepRemoved)
	wantKinds(t, GateChanges(own("blocking", "read", "x"), own("notes", "read", "x")), GateOwnStepNotesOnly)
	wantKinds(t, GateChanges(own("blocking", "read", "x"), own("blocking", "read", "y")), GateOwnStepBriefChanged)
	wantKinds(t, GateChanges(own("notes", "read", "x"), own("notes", "read", "y")))
	wantKinds(t, GateChanges(own("notes", "read", "x"), none))
	wantKinds(t, GateChanges(none, own("blocking", "read", "x")))
	wantKinds(t, GateChanges(none, own("notes", "write", "x")), GateOwnStepWrites)
	wantKinds(t, GateChanges(own("notes", "read", "x"), own("notes", "write", "x")), GateOwnStepWrites)
}

func TestGateChangesPipelineSet(t *testing.T) {
	d := devPipeline("default", tail()...)
	f := devPipeline("fast", tail()...)
	got := GateChanges([]Pipeline{d}, []Pipeline{d, f})
	wantKinds(t, got, GatePipelineAdded)
	got = GateChanges([]Pipeline{d, f}, []Pipeline{d})
	wantKinds(t, got, GatePipelineRemoved)
	// No pipeline named default: the first by name is the default.
	a := devPipeline("alpha", tail()...)
	b := devPipeline("beta", tail()...)
	got = GateChanges([]Pipeline{b}, []Pipeline{a, b})
	wantKinds(t, got, GateDefaultChanged, GatePipelineAdded)
	// An added pipeline is compared with the default: a cheaper review shows.
	cheap := devPipeline("cheap", PipelineStep{ID: "review", Kind: KindReview, Model: "haiku"}, PipelineStep{ID: "merge", Kind: KindMerge})
	got = GateChanges([]Pipeline{d}, []Pipeline{d, cheap})
	wantKinds(t, got, GateReviewModelChanged, GatePipelineAdded)
}

func TestGateChangesRefinementIgnored(t *testing.T) {
	r1 := Pipeline{Version: 1, Name: "refinement", Kind: PipelineRefinement, Steps: []PipelineStep{{ID: "plan", Kind: KindPlan, Instructions: "a"}}}
	r2 := r1
	r2.Steps = []PipelineStep{{ID: "plan", Kind: KindPlan, Instructions: "b", Model: "haiku"}}
	wantKinds(t, GateChanges([]Pipeline{r1}, []Pipeline{r2}))
}

func TestGateTokens(t *testing.T) {
	if len(GateTokens(nil)) != 0 {
		t.Fatal("no changes, no token")
	}
	a := []GateChange{{Group: GateGroupReview, Kind: GateReviewModelChanged, Pipeline: "p", Old: "a", New: "b"},
		{Group: GateGroupPipelines, Kind: GatePipelineAdded, Pipeline: "q"}}
	ta := GateTokens(a)
	if len(ta) != 2 || ta[GateGroupReview] == "" || ta[GateGroupPipelines] == "" {
		t.Fatalf("tokens %v", ta)
	}
	b := append([]GateChange(nil), a...)
	b[0].New = "c"
	tb := GateTokens(b)
	if tb[GateGroupReview] == ta[GateGroupReview] || tb[GateGroupPipelines] != ta[GateGroupPipelines] {
		t.Fatalf("a token must follow its own group only: %v %v", ta, tb)
	}
}
