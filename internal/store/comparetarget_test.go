package store

import (
	"context"
	"testing"
)

func TestCompareTargetsReadsBranchAndRepositoryInOneQuery(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	repo, _, w := fixture(t, s)
	if err := s.SetBranch(ctx, w.ID, "feat/one"); err != nil {
		t.Fatal(err)
	}
	got, err := s.CompareTargets(ctx, []string{w.ID, "missing"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d targets, want 1: %+v", len(got), got)
	}
	target := got[w.ID]
	if target.Branch != "feat/one" || target.Repository.ID != repo || target.Repository.Name != "ostendorf-cloud/argus" {
		t.Fatalf("target = %+v", target)
	}
	none, err := s.CompareTargets(ctx, nil)
	if err != nil || len(none) != 0 {
		t.Fatalf("no ids gave %v, %v", none, err)
	}
}

func TestCompareTargetsSkipsAnotherWorkspace(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	_, _, w := fixture(t, s)
	other := newStore(s.pool, "other")
	got, err := other.CompareTargets(ctx, []string{w.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("another workspace read %+v", got)
	}
}
