package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
)

func anyPathSlice() api.Slice {
	s := testSlice("a")
	s.PlannedPaths = []string{"."}
	return s
}

func TestAnySliceShowsAtTheGateAndIsApproved(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item, gate := e.toGate(dev, testPlan(anyPathSlice()))
	if !gate.Plan.Slices[0].AnyPath {
		t.Fatalf("the gate does not flag the slice: %+v", gate.Plan.Slices[0])
	}
	if status := e.approve(item.ID, api.PlanApproval{Round: 1}); status != http.StatusOK {
		t.Fatalf("approve = %d", status)
	}
}

func TestSliceWithNamedPathsHasNoAnyFlag(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	_, gate := e.toGate(dev, testPlan(testSlice("a")))
	if gate.Plan.Slices[0].AnyPath {
		t.Fatal("a slice with named paths is flagged")
	}
}

func TestCarefulRepositoryRefusesAnySlice(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item, _ := e.toGate(dev, testPlan(anyPathSlice()))
	e.setPolicy(api.RepositoryPolicyPatch{PullRequestMode: strp("none"), BranchDone: strp("upstream")})
	if status := e.approve(item.ID, api.PlanApproval{Round: 1}); status != http.StatusConflict {
		t.Fatalf("approve = %d, want 409", status)
	}
	e.state(item.ID, "waiting_owner", "plan")
}

func TestBriefAndPullRequestBodySayAnyPath(t *testing.T) {
	in := briefInputFor(core.StepImplement)
	in.Paths = []string{api.AnyPathMarker}
	requireAll(t, buildBrief(in), []string{"may change any path of the repository"}, []string{"- ."})
	if got := prBodyFor("Do it.", "T", []string{"."}); !strings.Contains(got, "may touch any path of the repository") {
		t.Errorf("body = %q", got)
	}
	if got := prBodyFor("Do it.", "T", []string{"internal/foo"}); got != "Do it." {
		t.Errorf("body = %q", got)
	}
}
