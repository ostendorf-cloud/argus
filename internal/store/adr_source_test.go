package store

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
)

// answeredDecision answers a question of a new work item and returns the decision.
func answeredDecision(t *testing.T, s *Store, repo string) (core.WorkItem, DecisionInfo) {
	t.Helper()
	ctx := context.Background()
	w := startedItem(t, s, repo)
	card := openCard(t, s, w, core.CardQuestion, nil)
	if _, err := s.AnswerCard(ctx, card.ID, "Use PostgreSQL"); err != nil {
		t.Fatal(err)
	}
	ds, err := s.ListDecisions(ctx, DecisionFilter{RepositoryID: repo})
	if err != nil || len(ds) == 0 {
		t.Fatalf("decisions: %+v, %v", ds, err)
	}
	return w, ds[0]
}

func TestADRStaysReadableAfterItsWorkItemIsDeleted(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	repo, _, _ := fixture(t, s)
	w, d := answeredDecision(t, s, repo)
	n := newADR(repo, "Database", "")
	n.DecisionID = d.ID
	a := mustADR(t, s, n)
	if a.WorkItemID != w.ID || a.WorkItemTitle != "item" || a.WorkItemDeleted {
		t.Fatalf("source before the delete: %+v", a)
	}
	if _, err := s.pool.Exec(ctx, `UPDATE work_item SET deleted_at = now() WHERE id = $1`, w.ID); err != nil {
		t.Fatal(err)
	}
	for name, get := range map[string]func() (api.ADR, error){
		"get": func() (api.ADR, error) { return s.GetADR(ctx, a.ID) },
		"list": func() (api.ADR, error) {
			list, err := s.ListADRs(ctx, ADRFilter{})
			if err != nil || len(list) != 1 {
				return api.ADR{}, errors.Join(err, errors.New("list is not one record"))
			}
			return list[0], nil
		},
	} {
		got, err := get()
		if err != nil || got.ID != a.ID || got.WorkItemTitle != "" || !got.WorkItemDeleted || got.Decision != a.Decision {
			t.Errorf("%s after the delete: %+v, %v", name, got, err)
		}
	}
	// A single read of the decision names the missing item. The list leaves the row out.
	one, err := s.GetDecision(ctx, d.ID)
	if err != nil || !one.WorkItemDeleted {
		t.Fatalf("decision after the delete: %+v, %v", one, err)
	}
	if ds, _ := s.ListDecisions(ctx, DecisionFilter{}); len(ds) != 0 {
		t.Fatalf("list after the delete: %+v", ds)
	}
}

func TestPromotionNeedsTheRepositoryOfTheDecisionOrGlobal(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	repo, _, _ := fixture(t, s)
	other, err := s.CreateRepository(ctx, "ostendorf-cloud/other")
	if err != nil {
		t.Fatal(err)
	}
	_, d := answeredDecision(t, s, repo)

	n := newADR(other, "Elsewhere", "")
	n.DecisionID = d.ID
	if _, err := s.CreateADR(ctx, n); !errors.Is(err, ErrADRDecisionRepository) {
		t.Fatalf("another repository: %v", err)
	}
	if list, _ := s.ListADRs(ctx, ADRFilter{}); len(list) != 0 {
		t.Fatalf("a refused promotion left a record: %+v", list)
	}
	n = newADR("", "Global", "")
	n.DecisionID = d.ID
	if _, err := s.CreateADR(ctx, n); err != nil {
		t.Fatalf("global promotion: %v", err)
	}
}

func TestConcurrentCreatesTakeDifferentNumbers(t *testing.T) {
	s := newTestStore(t)
	repo, _, _ := fixture(t, s)
	for _, scope := range []string{repo, ""} {
		const workers = 8
		numbers := make(chan int, workers)
		errs := make(chan error, workers)
		var wg sync.WaitGroup
		for i := range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				a, err := s.CreateADR(context.Background(), newADR(scope, "concurrent "+string(rune('a'+i)), ""))
				if err != nil {
					errs <- err
					return
				}
				numbers <- a.Number
			}()
		}
		wg.Wait()
		close(numbers)
		close(errs)
		for err := range errs {
			t.Errorf("scope %q: %v", scope, err)
		}
		seen := map[int]bool{}
		for n := range numbers {
			if seen[n] || n < 1 || n > workers {
				t.Errorf("scope %q: number %d repeats or is out of range", scope, n)
			}
			seen[n] = true
		}
		if len(seen) != workers {
			t.Errorf("scope %q: numbers = %v", scope, seen)
		}
	}
}
