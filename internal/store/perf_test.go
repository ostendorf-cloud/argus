//go:build perf

package store

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

// hotQuery is a call that runs on a tick, a device poll or a poll of the web app.
type hotQuery struct {
	name string
	// budget is the most the median of a call may take at the default volume of the seed. It is
	// two to three times what a laptop needs and less than what the call needed before its
	// index, so a slow CI machine passes and a lost index or a loop does not.
	budget time.Duration
	run    func(ctx context.Context, s *Store, seed perfSeed) error
}

func hotQueries() []hotQuery {
	// b holds for a call that reads a few rows by index. heavy holds for the two reads that join
	// the usage of every open work item.
	const b, heavy = 40 * time.Millisecond, 120 * time.Millisecond
	return []hotQuery{
		{"tick: open work item infos", heavy, func(ctx context.Context, s *Store, _ perfSeed) error {
			_, err := s.ListWorkItemInfos(ctx, false)
			return err
		}},
		{"tick: repositories, pauses", b, func(ctx context.Context, s *Store, _ perfSeed) error {
			if _, err := s.ListRepositories(ctx); err != nil {
				return err
			}
			_, err := s.Pauses(ctx)
			return err
		}},
		{"tick: expired runs, stranded items", b, func(ctx context.Context, s *Store, _ perfSeed) error {
			if _, err := s.ExpiredRuns(ctx); err != nil {
				return err
			}
			_, err := s.StrandedWorkItems(ctx, time.Minute)
			return err
		}},
		{"tick: cleanups, delete requests", b, func(ctx context.Context, s *Store, _ perfSeed) error {
			if _, err := s.ListCleanups(ctx, time.Now()); err != nil {
				return err
			}
			_, err := s.ListDeleteRequests(ctx)
			return err
		}},
		{"tick: learnings sweep", b, func(ctx context.Context, s *Store, _ perfSeed) error {
			if _, err := s.OverdueLearningRuns(ctx, time.Hour); err != nil {
				return err
			}
			if _, err := s.OrphanLearnings(ctx, time.Hour); err != nil {
				return err
			}
			if _, err := s.LearningCandidates(ctx, time.Now().Add(-90*24*time.Hour), 5); err != nil {
				return err
			}
			_, err := s.NextPendingLearning(ctx)
			if err != nil && !errors.Is(err, ErrNotFound) {
				return err
			}
			return nil
		}},
		{"tick: intake to check", b, func(ctx context.Context, s *Store, _ perfSeed) error {
			_, err := s.IntakeToCheck(ctx, time.Now().Add(-time.Hour), 20)
			return err
		}},
		{"poll: open work items", b, func(ctx context.Context, s *Store, _ perfSeed) error {
			_, err := s.ListOpenWorkItems(ctx)
			return err
		}},
		{"poll: devices, device infos, profiles", b, func(ctx context.Context, s *Store, seed perfSeed) error {
			if _, err := s.ListDevices(ctx); err != nil {
				return err
			}
			if _, err := s.ListDeviceInfos(ctx); err != nil {
				return err
			}
			if _, err := s.RepositoryProfiles(ctx); err != nil {
				return err
			}
			return s.SeenDevice(ctx, seed.Devices[0], []byte(`{}`))
		}},
		{"poll: one work item info", b, func(ctx context.Context, s *Store, seed perfSeed) error {
			_, err := s.GetWorkItemInfo(ctx, seed.OpenItem)
			return err
		}},
		{"GET /cards open", b, func(ctx context.Context, s *Store, _ perfSeed) error {
			if _, err := s.ListCards(ctx, false); err != nil {
				return err
			}
			_, err := s.ListLearningProposals(ctx)
			return err
		}},
		{"GET /cards all", b, func(ctx context.Context, s *Store, _ perfSeed) error {
			_, err := s.ListCards(ctx, true)
			return err
		}},
		{"work list open", heavy, func(ctx context.Context, s *Store, _ perfSeed) error {
			_, err := s.ListWorkItemInfosForOwner(ctx, false)
			return err
		}},
		{"work list all", b, func(ctx context.Context, s *Store, _ perfSeed) error {
			_, err := s.ListWorkItemInfosForOwner(ctx, true)
			return err
		}},
		{"work item page", b, func(ctx context.Context, s *Store, seed perfSeed) error {
			if _, err := s.GetWorkItemInfo(ctx, seed.OpenItem); err != nil {
				return err
			}
			if _, err := s.ListRuns(ctx, seed.OpenItem); err != nil {
				return err
			}
			if _, err := s.ListCardsOf(ctx, seed.OpenItem); err != nil {
				return err
			}
			_, err := s.ListAudit(ctx, seed.OpenItem)
			return err
		}},
		{"usage page 90 days", 80 * time.Millisecond, func(ctx context.Context, s *Store, _ perfSeed) error {
			if _, err := s.UsageSince(ctx, time.Now().AddDate(0, 0, -90)); err != nil {
				return err
			}
			_, err := s.RecentRuns(ctx, 50)
			return err
		}},
		{"decisions, intake list", b, func(ctx context.Context, s *Store, _ perfSeed) error {
			if _, err := s.ListDecisions(ctx, DecisionFilter{}); err != nil {
				return err
			}
			if _, err := s.ListIntakeItems(ctx, true); err != nil {
				return err
			}
			_, err := s.ListIntakeItems(ctx, false)
			return err
		}},
		{"webhook delivery", b, func(ctx context.Context, s *Store, _ perfSeed) error {
			if _, err := s.RecordWebhookDelivery(ctx, "fresh-"+time.Now().Format(time.RFC3339Nano), time.Now()); err != nil {
				return err
			}
			_, err := s.ListWebhooks(ctx)
			return err
		}},
	}
}

// TestPerfHotQueries seeds a database with the volume of a busy workspace and fails when the
// median of a hot call exceeds its budget. It runs only with the build tag perf:
//
//	ARGUS_TEST_DATABASE_URL=postgres://.../argus_test go test -tags perf -run TestPerfHotQueries -v ./internal/store
func TestPerfHotQueries(t *testing.T) {
	s, seed := seedPerf(t)
	ctx := context.Background()
	const rounds = 7
	for _, q := range hotQueries() {
		var took []time.Duration
		for i := 0; i < rounds; i++ {
			start := time.Now()
			if err := q.run(ctx, s, seed); err != nil {
				t.Fatalf("%s: %v", q.name, err)
			}
			took = append(took, time.Since(start))
		}
		slices.Sort(took)
		median := took[rounds/2]
		t.Logf("%-40s median %8s  max %8s  budget %s", q.name, median.Round(10*time.Microsecond), took[rounds-1].Round(10*time.Microsecond), q.budget)
		if median > q.budget {
			t.Errorf("%s: median %s exceeds the budget %s", q.name, median, q.budget)
		}
	}
}
