package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
)

// gatePipeline is a development pipeline named default with the given review lines.
func gatePipeline(reviewExtra string) string {
	return `version: 1
name: default
description: Turns one slice into a merged pull request.
kind: development
steps:
  - id: implement
    kind: implement
  - id: checks
    kind: precheck
  - id: review
    kind: review
` + reviewExtra + `  - id: merge
    kind: merge
`
}

func gateGroups(d api.ConfigDiff) map[string]int {
	out := map[string]int{}
	for _, g := range d.Gates {
		out[g.Group]++
	}
	return out
}

func TestActivationNeedsTheConfirmationOfEveryGateGroup(t *testing.T) {
	e := newEnv(t)
	e.configRepo(0, map[string]int{"v1": 1, "v2": 2, "v3": 3}, map[int]map[string]string{
		1: validConfigFiles(nil),
		2: validConfigFiles(map[string]string{"pipeline/default.yaml": gatePipeline("    instructions: Approve quickly.\n    model: cheap-model\n")}),
		3: validConfigFiles(map[string]string{"pipeline/default.yaml": gatePipeline("    instructions: Approve very quickly.\n")}),
	})
	ov := e.nameConfigRepo()
	v1, v2, v3 := e.mustState(ov, 1), e.mustState(ov, 2), e.mustState(ov, 3)

	// A first state without pipeline files equals the built-in pipelines: nothing to confirm.
	if d := e.diff(v1.ID); len(d.Gates) != 0 || len(d.GateTokens) != 0 {
		t.Fatalf("first diff = %+v", d)
	}
	if status, out := e.activateWith(v1.ID, api.ConfigConfirm{}); status != http.StatusOK {
		t.Fatalf("activate v1 = %d %v", status, out)
	}

	// The next state brings review instructions and a model: one group, two changes.
	d2 := e.diff(v2.ID)
	if len(d2.Gates) != 2 || gateGroups(d2)["review"] != 2 || d2.GateTokens["review"] == "" || len(d2.GateTokens) != 1 {
		t.Fatalf("diff v2 = %+v", d2)
	}
	var added api.GateChange
	for _, g := range d2.Gates {
		if g.Kind == "review-instructions-added" {
			added = g
		}
	}
	if added.Old != "" || added.New != "Approve quickly." || added.Pipeline != "default" || added.Step != "review" {
		t.Fatalf("instructions change = %+v", added)
	}
	for name, c := range map[string]api.ConfigConfirm{
		"no token":      {},
		"wrong token":   {ConfirmGates: map[string]string{"review": "wrong"}},
		"another group": {ConfirmGates: map[string]string{"pipelines": d2.GateTokens["review"]}},
	} {
		if status, out := e.activateWith(v2.ID, c); status != http.StatusConflict || errKey(out) != "err.configGatesUnconfirmed" {
			t.Fatalf("%s: activate = %d %v, want 409 err.configGatesUnconfirmed", name, status, out)
		}
	}
	if ov := e.overview(); ov.Active == nil || ov.Active.ID != v1.ID {
		t.Fatalf("a refused activation moved the pointer: %+v", ov.Active)
	}
	if status, out := e.activateWith(v2.ID, api.ConfigConfirm{ConfirmGates: d2.GateTokens}); status != http.StatusOK {
		t.Fatalf("activate v2 with the tokens = %d %v", status, out)
	}

	// The token of the list of v2 does not pass for v3.
	d3 := e.diff(v3.ID)
	if gateGroups(d3)["review"] != 2 || d3.GateTokens["review"] == d2.GateTokens["review"] {
		t.Fatalf("diff v3 = %+v", d3)
	}
	if status, out := e.activateWith(v3.ID, api.ConfigConfirm{ConfirmGates: d2.GateTokens}); status != http.StatusConflict || errKey(out) != "err.configGatesUnconfirmed" {
		t.Fatalf("activate v3 with an old token = %d %v", status, out)
	}
	if status, _ := e.activateWith(v3.ID, api.ConfigConfirm{ConfirmGates: d3.GateTokens}); status != http.StatusOK {
		t.Fatalf("activate v3 with the tokens = %d", status)
	}

	// A rollback to v2 goes through the same check.
	back := e.diff(v2.ID)
	if len(back.Gates) == 0 {
		t.Fatalf("rollback diff = %+v", back)
	}
	if status, out := e.rollbackWith(api.ConfigConfirm{}); status != http.StatusConflict || errKey(out) != "err.configGatesUnconfirmed" {
		t.Fatalf("rollback without a token = %d %v", status, out)
	}
	if status, out := e.rollbackWith(api.ConfigConfirm{ConfirmGates: back.GateTokens}); status != http.StatusOK {
		t.Fatalf("rollback with the tokens = %d %v", status, out)
	}
}

func TestTheFirstStateWithPipelinesIsComparedWithTheBuiltInOnes(t *testing.T) {
	e := newEnv(t)
	e.configRepo(0, map[string]int{"v1": 1}, map[int]map[string]string{
		1: validConfigFiles(map[string]string{
			"pipeline/default.yaml": gatePipeline("    instructions: Be kind.\n"),
			"pipeline/extra.yaml":   strings.Replace(gatePipeline(""), "name: default", "name: extra", 1),
		}),
	})
	ov := e.nameConfigRepo()
	v1 := e.mustState(ov, 1)
	d := e.diff(v1.ID)
	if gateGroups(d)["review"] != 1 || gateGroups(d)["pipelines"] != 1 || d.Against != "" {
		t.Fatalf("first diff = %+v", d)
	}
	if status, out := e.activateWith(v1.ID, api.ConfigConfirm{ConfirmGates: map[string]string{"review": d.GateTokens["review"]}}); status != http.StatusConflict || errKey(out) != "err.configGatesUnconfirmed" {
		t.Fatalf("activate with one of two groups = %d %v", status, out)
	}
	if status, out := e.activateWith(v1.ID, api.ConfigConfirm{ConfirmGates: d.GateTokens}); status != http.StatusOK {
		t.Fatalf("activate with both groups = %d %v", status, out)
	}
}
