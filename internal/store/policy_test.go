package store

import (
	"context"
	"errors"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/scheduler"
)

func TestARepositoryStartsWithTheDefaultPolicy(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	repo, _, _ := fixture(t, s)
	got, err := s.RepositoryPolicy(ctx, repo)
	if err != nil || got != core.DefaultPolicy() {
		t.Fatalf("policy = %+v, %v", got, err)
	}
	r, err := s.GetRepository(ctx, repo)
	if err != nil || r.Policy != core.DefaultPolicy() {
		t.Fatalf("repository policy = %+v, %v", r.Policy, err)
	}
	if _, err := s.RepositoryPolicy(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestThePolicyIsStoredAsAWholeAndReadBack(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	repo, _, _ := fixture(t, s)
	want := core.RepositoryPolicy{WriteAgentFiles: false, WriteSkills: false, WriteDecisions: false, WriteConcept: true,
		UseRepositoryKnowledge: true, ArgusMerges: false, PullRequestMode: core.PullRequestNone, BranchDone: core.BranchDoneUpstream, Fork: "me/argus"}
	if err := s.SetRepositoryPolicy(ctx, repo, want); err != nil {
		t.Fatal(err)
	}
	got, err := s.RepositoryPolicy(ctx, repo)
	if err != nil || got != want {
		t.Fatalf("policy = %+v, %v", got, err)
	}
	list, err := s.ListRepositories(ctx)
	if err != nil || len(list) != 1 || list[0].Policy != want {
		t.Fatalf("list = %+v, %v", list, err)
	}
}

func TestThePolicyRefusesValuesTheDatabaseWouldRefuse(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	repo, _, _ := fixture(t, s)
	for name, change := range map[string]func(p *core.RepositoryPolicy){
		"mode":     func(p *core.RepositoryPolicy) { p.PullRequestMode = "merge" },
		"done":     func(p *core.RepositoryPolicy) { p.BranchDone = "never" },
		"fork":     func(p *core.RepositoryPolicy) { p.Fork = "not a fork" },
		"empty":    func(p *core.RepositoryPolicy) { p.PullRequestMode = "" },
		"traverse": func(p *core.RepositoryPolicy) { p.Fork = "me/.." },
	} {
		p := core.DefaultPolicy()
		change(&p)
		if err := s.SetRepositoryPolicy(ctx, repo, p); !errors.Is(err, ErrInvalidPolicy) {
			t.Errorf("%s: want ErrInvalidPolicy, got %v", name, err)
		}
	}
	if err := s.SetRepositoryPolicy(ctx, "missing", core.DefaultPolicy()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestTheForkCannotChangeWhileAnItemHoldsABranch(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	repo, _, item := fixture(t, s)
	if err := s.SetBranch(ctx, item.ID, "feat/x"); err != nil {
		t.Fatal(err)
	}
	p := core.DefaultPolicy()
	p.Fork = "me/argus"
	if err := s.SetRepositoryPolicy(ctx, repo, p); !errors.Is(err, ErrRepositoryBusy) {
		t.Fatalf("want ErrRepositoryBusy, got %v", err)
	}
	// The way the work ends is read again by every pass, so it stays too.
	for name, change := range map[string]func(p *core.RepositoryPolicy){
		"mode":   func(p *core.RepositoryPolicy) { p.PullRequestMode = core.PullRequestDraft },
		"done":   func(p *core.RepositoryPolicy) { p.BranchDone = core.BranchDoneUpstream },
		"merges": func(p *core.RepositoryPolicy) { p.ArgusMerges = false },
	} {
		p = core.DefaultPolicy()
		change(&p)
		if err := s.SetRepositoryPolicy(ctx, repo, p); !errors.Is(err, ErrRepositoryBusy) {
			t.Errorf("%s: want ErrRepositoryBusy, got %v", name, err)
		}
	}
	// A setting that no pass of the loop reads again changes freely.
	p = core.DefaultPolicy()
	p.WriteSkills = false
	if err := s.SetRepositoryPolicy(ctx, repo, p); err != nil {
		t.Fatal(err)
	}
	// An item that holds only a pull request number is open work too.
	if err := s.SetBranch(ctx, item.ID, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPRNumber(ctx, item.ID, 7); err != nil {
		t.Fatal(err)
	}
	p.PullRequestMode = core.PullRequestNone
	if err := s.SetRepositoryPolicy(ctx, repo, p); !errors.Is(err, ErrRepositoryBusy) {
		t.Fatalf("pull request only: want ErrRepositoryBusy, got %v", err)
	}
	// Once the item is finished and cleaned up the settings may change.
	if _, err := s.Decide(ctx, item.ID, scheduler.Event{Kind: scheduler.EventCancelled}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRepositoryPolicy(ctx, repo, p); err != nil && !errors.Is(err, ErrRepositoryBusy) {
		t.Fatal(err)
	}
}

func TestTheSchedulerReadsThePolicyOfTheRepositoryWhenAnEventIsApplied(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	repo, _, _ := fixture(t, s)
	p := core.DefaultPolicy()
	p.PullRequestMode = core.PullRequestNone
	p.ArgusMerges = false
	if err := s.SetRepositoryPolicy(ctx, repo, p); err != nil {
		t.Fatal(err)
	}
	w, err := s.CreateWorkItem(ctx, core.WorkItem{RepositoryID: repo, Title: "review", Phase: core.PhaseRunning, Next: core.StepReview,
		HeadSHA: "c1"})
	if err != nil {
		t.Fatal(err)
	}
	d, err := s.Decide(ctx, w.ID, scheduler.Event{Kind: scheduler.EventReview, Verdict: scheduler.VerdictApprove, SHA: "c1"})
	if err != nil {
		t.Fatal(err)
	}
	if d.Item.Phase != core.PhaseWaitingOwner || d.Item.CardReason != core.CardBranchReady {
		t.Fatalf("item = %+v", d.Item)
	}
	cards, err := s.ListCards(ctx, false)
	if err != nil || len(cards) != 1 || cards[0].Reason != string(core.CardBranchReady) {
		t.Fatalf("cards = %+v, %v", cards, err)
	}
}

func TestARemovedRepositoryComesBackWithTheDefaultPolicy(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	id, err := s.CreateRepository(ctx, "acme/solo")
	if err != nil {
		t.Fatal(err)
	}
	p := core.DefaultPolicy()
	p.PullRequestMode = core.PullRequestNone
	p.Fork = "me/solo"
	if err := s.SetRepositoryPolicy(ctx, id, p); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveRepository(ctx, id); err != nil {
		t.Fatal(err)
	}
	// The cleanup of an old item still reads the fork of a removed repository.
	if got, err := s.RepositoryPolicy(ctx, id); err != nil || got.Fork != "me/solo" {
		t.Fatalf("removed policy = %+v, %v", got, err)
	}
	again, err := s.CreateRepository(ctx, "acme/solo")
	if err != nil || again != id {
		t.Fatalf("id = %q, %v", again, err)
	}
	if got, err := s.RepositoryPolicy(ctx, id); err != nil || got != core.DefaultPolicy() {
		t.Fatalf("policy = %+v, %v", got, err)
	}
}
