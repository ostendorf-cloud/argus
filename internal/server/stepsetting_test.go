package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
)

func TestStepSettingsAreReadAndChangedByTheOwner(t *testing.T) {
	e := newEnv(t)

	var got api.StepSettings
	e.must(http.StatusOK, http.MethodGet, "/api/v1/settings/steps", nil, &got)
	want := []api.StepSetting{
		{Step: "plan", Model: "model-plan", Effort: "max"},
		{Step: "implement", Model: "model-implement", Effort: "low"},
		{Step: "rework", Model: "model-rework", Effort: "xhigh"},
		{Step: "review", Model: "model-review", Effort: "high"},
		// The learnings step has a cheap default of its own.
		{Step: "learnings", Model: core.DefaultModelFast, Effort: "low"},
	}
	if len(got.Steps) != 5 {
		t.Fatalf("steps = %+v", got.Steps)
	}
	for i, w := range want {
		if got.Steps[i] != w {
			t.Fatalf("step %d = %+v, want %+v", i, got.Steps[i], w)
		}
	}

	// A PUT may change one step. The others stay.
	e.must(http.StatusOK, http.MethodPut, "/api/v1/settings/steps",
		api.StepSettings{Steps: []api.StepSetting{{Step: "review", Model: "claude-opus-5-5", Effort: "xhigh"}}}, &got)
	if got.Steps[3] != (api.StepSetting{Step: "review", Model: "claude-opus-5-5", Effort: "xhigh"}) || got.Steps[0] != want[0] {
		t.Fatalf("after the put = %+v", got.Steps)
	}
}

func TestStepSettingsAreRefusedWhenInvalid(t *testing.T) {
	e := newEnv(t)
	long := strings.Repeat("a", 65)
	for name, in := range map[string][]api.StepSetting{
		"empty model":    {{Step: "plan", Model: "", Effort: "high"}},
		"model chars":    {{Step: "plan", Model: "opus --x", Effort: "high"}},
		"model dash":     {{Step: "plan", Model: "-x", Effort: "high"}},
		"model flag":     {{Step: "plan", Model: "--help", Effort: "high"}},
		"model slash":    {{Step: "plan", Model: "a/b", Effort: "high"}},
		"model length":   {{Step: "plan", Model: long, Effort: "high"}},
		"empty effort":   {{Step: "plan", Model: "opus", Effort: ""}},
		"default effort": {{Step: "plan", Model: "opus", Effort: "default"}},
		"unknown effort": {{Step: "plan", Model: "opus", Effort: "ultracode"}},
		"unknown step":   {{Step: "merge", Model: "opus", Effort: "low"}},
		"twice":          {{Step: "plan", Model: "opus", Effort: "low"}, {Step: "plan", Model: "opus", Effort: "high"}},
		// The first entry is valid. Nothing may be stored when a later one is not.
		"all or none": {{Step: "plan", Model: "opus", Effort: "low"}, {Step: "review", Model: "bad one", Effort: "low"}},
	} {
		t.Run(name, func(t *testing.T) {
			e.must(http.StatusBadRequest, http.MethodPut, "/api/v1/settings/steps", api.StepSettings{Steps: in}, nil)
		})
	}
	var got api.StepSettings
	e.must(http.StatusOK, http.MethodGet, "/api/v1/settings/steps", nil, &got)
	if got.Steps[0] != (api.StepSetting{Step: "plan", Model: "model-plan", Effort: "max"}) {
		t.Fatalf("a refused put changed the settings: %+v", got.Steps)
	}
}

func TestStepSettingsNeedTheOwner(t *testing.T) {
	e := newEnv(t)
	if status := e.call(e.anon, http.MethodGet, "/api/v1/settings/steps", nil, nil, nil); status != http.StatusUnauthorized {
		t.Fatalf("get without a session = %d", status)
	}
	if status := e.call(e.owner, http.MethodPut, "/api/v1/settings/steps", api.StepSettings{}, nil, nil); status != http.StatusForbidden {
		t.Fatalf("put without the CSRF header = %d", status)
	}
}

func TestTheNextJobUsesTheChangedSettingAndTheRunKeepsIt(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	e.must(http.StatusOK, http.MethodPut, "/api/v1/settings/steps",
		api.StepSettings{Steps: []api.StepSetting{{Step: "implement", Model: "sonnet", Effort: "medium"}}}, nil)
	item := e.newItem("Settings")
	job := e.job(dev)
	if job.Model != "sonnet" || job.Effort != "medium" {
		t.Fatalf("job = %q, %q", job.Model, job.Effort)
	}
	// Changing the setting later does not rewrite the run that already started.
	e.must(http.StatusOK, http.MethodPut, "/api/v1/settings/steps",
		api.StepSettings{Steps: []api.StepSetting{{Step: "implement", Model: "opus", Effort: "max"}}}, nil)
	if runs := e.detail(item.ID).Runs; len(runs) != 1 || runs[0].Model != "sonnet" || runs[0].Effort != "medium" || runs[0].ModelUsed != "" {
		t.Fatalf("runs = %+v", runs)
	}
}

func TestTheModelOfTheFinishRequestIsTheModelUsed(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item := e.newItem("Used")
	job := e.job(dev)
	e.gh.pushed(job.Branch, sha1)
	e.finish(dev, job, api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: sha1, SessionID: "s", Model: "claude-sonnet-5-5",
		Result: api.RunResult{Summary: "done"}})
	if runs := e.detail(item.ID).Runs; len(runs) != 1 || runs[0].ModelUsed != "claude-sonnet-5-5" || runs[0].Model != "model-implement" {
		t.Fatalf("runs = %+v", runs)
	}
}

func TestAnImplausibleModelFromADeviceIsDropped(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item := e.newItem("Odd")
	job := e.job(dev)
	var beat api.HeartbeatResponse
	if status := e.runner(dev, "/runner/v1/runs/"+job.RunID+"/heartbeat",
		api.HeartbeatRequest{SessionID: "s", Model: "<script>x</script>"}, &beat); status != http.StatusOK {
		t.Fatalf("heartbeat = %d", status)
	}
	if runs := e.detail(item.ID).Runs; len(runs) != 1 || runs[0].ModelUsed != "" {
		t.Fatalf("runs = %+v", runs)
	}
}
