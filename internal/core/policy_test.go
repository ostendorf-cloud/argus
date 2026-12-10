package core

import "testing"

func TestTheDefaultPolicyIsWhatArgusDidBefore(t *testing.T) {
	p := DefaultPolicy()
	if !p.WriteAgentFiles || !p.WriteSkills || !p.WriteDecisions || !p.WriteConcept || !p.UseRepositoryKnowledge ||
		!p.ArgusMerges || p.PullRequestMode != PullRequestReady || p.BranchDone != BranchDoneOwner || p.Fork != "" {
		t.Fatalf("policy = %+v", p)
	}
	if !p.Merges() || p.Handoff() != (Handoff{Mode: PullRequestReady, NoMerge: false, BranchDone: BranchDoneOwner}) {
		t.Fatalf("handoff = %+v", p.Handoff())
	}
	if got := p.PushRepository("acme/app"); got != "acme/app" {
		t.Fatalf("push repository = %q", got)
	}
}

func TestOnlyTheModeReadyMerges(t *testing.T) {
	for mode, want := range map[PullRequestMode]bool{PullRequestReady: true, PullRequestDraft: false, PullRequestNone: false} {
		p := DefaultPolicy()
		p.PullRequestMode = mode
		if p.Merges() != want || p.Handoff().NoMerge == want {
			t.Errorf("mode %s: merges %v", mode, p.Merges())
		}
	}
	p := DefaultPolicy()
	p.ArgusMerges = false
	if p.Merges() || !p.Handoff().NoMerge {
		t.Error("the switch off must stop the merge")
	}
}

func TestAForkChangesTheRepositoryTheBranchesGoTo(t *testing.T) {
	p := DefaultPolicy()
	p.Fork = "me/app"
	if got := p.PushRepository("acme/app"); got != "me/app" {
		t.Fatalf("push repository = %q", got)
	}
}

func TestValidFork(t *testing.T) {
	for name, want := range map[string]bool{
		"": true, "me/app": true, "Me-1/app.v2_x": true,
		"me": false, "/app": false, "me/": false, "me/a/b": false, "-me/app": false, "me/..": false, "me/.": false,
		"me/app.git": false, "me/ap p": false, "me/app\n": false,
	} {
		if got := ValidFork(name); got != want {
			t.Errorf("ValidFork(%q) = %v, want %v", name, got, want)
		}
	}
}
