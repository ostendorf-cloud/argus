package store

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/scheduler"
)

func TestRepositoryReadAndDefaultBranch(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	repo, _, _ := fixture(t, s)

	got, err := s.GetRepository(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "ostendorf-cloud/argus" || got.DefaultBranch != "main" || got.Paused || got.ConceptUpdatedAt != nil {
		t.Fatalf("repository = %+v", got)
	}
	if _, err := s.CreateRepository(ctx, "ostendorf-cloud/argus"); !errors.Is(err, ErrExists) {
		t.Fatalf("duplicate name: want ErrExists, got %v", err)
	}
	if err := s.SetRepositoryDefaultBranch(ctx, repo, "trunk"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRepositoryDefaultBranch(ctx, "missing", "trunk"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	if err := s.SetConcept(ctx, repo, "# Concept"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateRepository(ctx, "a/first"); err != nil {
		t.Fatal(err)
	}
	list, err := s.ListRepositories(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Name != "a/first" || list[1].DefaultBranch != "trunk" || list[1].ConceptUpdatedAt == nil {
		t.Fatalf("repositories = %+v", list)
	}
	if _, err := s.GetRepository(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestRemoveRepository(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	repo, _, item := fixture(t, s)
	if err := s.SetConcept(ctx, repo, "# Concept"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRepositoryDefaultBranch(ctx, repo, "trunk"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRepositoryPause(ctx, repo, true); err != nil {
		t.Fatal(err)
	}

	// The running item blocks the removal and nothing changes.
	if err := s.RemoveRepository(ctx, repo); !errors.Is(err, ErrRepositoryBusy) {
		t.Fatalf("running item: want ErrRepositoryBusy, got %v", err)
	}
	if _, err := s.GetRepository(ctx, repo); err != nil {
		t.Fatalf("repository after a refused removal: %v", err)
	}
	if err := s.RemoveRepository(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown repository: want ErrNotFound, got %v", err)
	}

	if _, err := s.pool.Exec(ctx, `UPDATE work_item SET phase = 'done' WHERE id = $1`, item.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveRepository(ctx, repo); err != nil {
		t.Fatal(err)
	}

	// The repository is hidden and takes no change, the history stays readable.
	if _, err := s.GetRepository(ctx, repo); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed repository: want ErrNotFound, got %v", err)
	}
	if list, err := s.ListRepositories(ctx); err != nil || len(list) != 0 {
		t.Fatalf("list = %+v, err = %v", list, err)
	}
	if err := s.SetRepositoryPause(ctx, repo, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("pause: want ErrNotFound, got %v", err)
	}
	if err := s.SetConcept(ctx, repo, "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("concept: want ErrNotFound, got %v", err)
	}
	if err := s.RemoveRepository(ctx, repo); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second removal: want ErrNotFound, got %v", err)
	}
	info, err := s.GetWorkItemInfo(ctx, item.ID)
	if err != nil || info.RepositoryName != "ostendorf-cloud/argus" {
		t.Fatalf("history of a removed repository = %+v, err = %v", info, err)
	}
	if p, err := s.Pauses(ctx); err != nil || p.Repositories[repo] {
		t.Fatalf("pauses = %+v, err = %v", p, err)
	}

	// Adding the name again reactivates the row with the defaults and the old concept.
	again, err := s.CreateRepository(ctx, "ostendorf-cloud/argus")
	if err != nil || again != repo {
		t.Fatalf("add again = %q, %v, want id %q", again, err, repo)
	}
	got, err := s.GetRepository(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if got.Paused || got.DefaultBranch != "main" || got.ConceptUpdatedAt == nil {
		t.Fatalf("reactivated repository = %+v", got)
	}
	if _, err := s.CreateRepository(ctx, "ostendorf-cloud/argus"); !errors.Is(err, ErrExists) {
		t.Fatalf("active duplicate: want ErrExists, got %v", err)
	}

	// A cancelled item does not block, an item in any other phase does.
	if _, err := s.pool.Exec(ctx, `UPDATE work_item SET phase = 'cancelled' WHERE id = $1`, item.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateWorkItem(ctx, core.WorkItem{RepositoryID: repo, Title: "ready",
		Phase: core.PhaseReady, Next: core.StepImplement}); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveRepository(ctx, repo); !errors.Is(err, ErrRepositoryBusy) {
		t.Fatalf("ready item: want ErrRepositoryBusy, got %v", err)
	}
}

func TestClaimBranch(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	repo, _, first := fixture(t, s)
	other, err := s.CreateRepository(ctx, "ostendorf-cloud/other")
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.CreateWorkItem(ctx, core.WorkItem{RepositoryID: repo, Title: "second", Phase: core.PhaseReady, Next: core.StepImplement})
	if err != nil {
		t.Fatal(err)
	}
	third, err := s.CreateWorkItem(ctx, core.WorkItem{RepositoryID: other, Title: "third", Phase: core.PhaseReady, Next: core.StepImplement})
	if err != nil {
		t.Fatal(err)
	}

	if used, err := s.BranchInUse(ctx, repo, "feat/same-name"); err != nil || used {
		t.Fatalf("free branch: used = %v, err = %v", used, err)
	}
	if ok, err := s.ClaimBranch(ctx, first.ID, "feat/same-name"); err != nil || !ok {
		t.Fatalf("first claim = %v, %v", ok, err)
	}
	if used, err := s.BranchInUse(ctx, repo, "feat/same-name"); err != nil || !used {
		t.Fatalf("claimed branch: used = %v, err = %v", used, err)
	}
	// Another open item of the repository cannot take the name. One of another repository can.
	if ok, err := s.ClaimBranch(ctx, second.ID, "feat/same-name"); err != nil || ok {
		t.Fatalf("second claim of the name = %v, %v", ok, err)
	}
	if ok, err := s.ClaimBranch(ctx, third.ID, "feat/same-name"); err != nil || !ok {
		t.Fatalf("claim in another repository = %v, %v", ok, err)
	}
	// An item that has a branch keeps it.
	if ok, err := s.ClaimBranch(ctx, first.ID, "feat/other-name"); err != nil || ok {
		t.Fatalf("claim over a branch = %v, %v", ok, err)
	}
	// A cancelled item frees the name.
	if _, err := s.Decide(ctx, first.ID, scheduler.Event{Kind: scheduler.EventCancelled}); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.ClaimBranch(ctx, second.ID, "feat/same-name"); err != nil || !ok {
		t.Fatalf("claim after the cancel = %v, %v", ok, err)
	}

	if err := s.MarkBranchCreated(ctx, second.ID); err != nil {
		t.Fatal(err)
	}
	info, err := s.GetWorkItemInfo(ctx, second.ID)
	if err != nil || !info.BranchCreated || info.Branch != "feat/same-name" {
		t.Fatalf("item = %+v, %v", info, err)
	}
	if err := s.MarkBranchCreated(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestWorkItemInfoPlanFieldsAndUsage(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	repo, device, first := fixture(t, s)

	item, err := s.CreatePlannedWorkItem(ctx, core.WorkItem{RepositoryID: repo, Title: "planned",
		PlannedPaths: []string{"internal/server"}}, "# Plan", []string{"web/dist"}, Naming{CommitType: "fix", BranchSlug: "the-fix"})
	if err != nil {
		t.Fatal(err)
	}
	if item.CommitType != "fix" || item.BranchSlug != "the-fix" || item.BranchCreated {
		t.Fatalf("naming of the new item = %+v", item)
	}
	if item.Body != "# Plan" || len(item.GeneratedPaths) != 1 || item.RepositoryName != "ostendorf-cloud/argus" ||
		item.Phase != core.PhaseReady || item.Next != core.StepImplement || item.Limits != core.DefaultLimits() ||
		item.Branch != "" || item.PRNumber != 0 || item.CIWaitSince != nil || item.Usage != (Usage{CostKind: CostReported}) {
		t.Fatalf("new item = %+v", item)
	}

	since := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	for _, err := range []error{
		s.SetBranch(ctx, item.ID, "argus/abc"),
		s.SetPRNumber(ctx, item.ID, 7),
		s.SetFeedback(ctx, item.ID, "fix the test"),
		s.SetReviewNotes(ctx, item.ID, "CI is green"),
		s.SetCIWaitSince(ctx, item.ID, since),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetBranch(ctx, "missing", "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}

	// Two runs of the item add up. A run of another item does not count.
	for i, u := range []Usage{
		{InputTokens: 1, OutputTokens: 2, CacheReadTokens: 3, CacheCreationTokens: 4, EstimatedCostUSD: 0.5, WallSeconds: 10, CostKind: CostReported},
		{InputTokens: 10, OutputTokens: 20, CacheReadTokens: 30, CacheCreationTokens: 40, EstimatedCostUSD: 1.25, WallSeconds: 5, CostKind: CostUnknown},
	} {
		run, err := s.CreateRun(ctx, item.ID, core.StepImplement, device, "", time.Minute)
		if err != nil {
			t.Fatalf("run %d: %v", i, err)
		}
		if err := s.FinishRun(ctx, run.ID, RunSucceeded, u); err != nil {
			t.Fatal(err)
		}
	}
	other, _ := s.CreateRun(ctx, first.ID, core.StepImplement, device, "", time.Minute)
	if err := s.FinishRun(ctx, other.ID, RunFailed, Usage{InputTokens: 1000}); err != nil {
		t.Fatal(err)
	}

	got, err := s.GetWorkItemInfo(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := Usage{InputTokens: 11, OutputTokens: 22, CacheReadTokens: 33, CacheCreationTokens: 44, EstimatedCostUSD: 1.75, WallSeconds: 15,
		// One run is reported and one unknown, so the sum is only an estimate.
		CostKind: CostEstimated}
	if got.Branch != "argus/abc" || got.PRNumber != 7 || got.Feedback != "fix the test" || got.ReviewNotes != "CI is green" ||
		got.CIWaitSince == nil || !got.CIWaitSince.Equal(since) || got.Usage != want {
		t.Fatalf("item = %+v", got)
	}
	if _, err := s.GetWorkItemInfo(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}

	// Open lists the newest first and leaves out what is done. All includes it.
	if _, err := s.Decide(ctx, first.ID, scheduler.Event{Kind: scheduler.EventCancelled}); err != nil {
		t.Fatal(err)
	}
	open, err := s.ListWorkItemInfos(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	all, err := s.ListWorkItemInfos(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 1 || open[0].ID != item.ID || len(all) != 2 || all[0].ID != item.ID {
		t.Fatalf("open = %d items, all = %d items", len(open), len(all))
	}
}

func TestRunInfoProgressOutcomeAndCancel(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	_, device, w := fixture(t, s)

	run, err := s.CreateRun(ctx, w.ID, core.StepReview, device, "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetRunModel(ctx, run.ID, "model-a", "high"); err != nil {
		t.Fatal(err)
	}
	progress := Usage{InputTokens: 5, OutputTokens: 6, EstimatedCostUSD: 0.25, WallSeconds: 3, CostKind: CostEstimated}
	cancel, err := s.RecordProgress(ctx, run.ID, progress, 1200)
	if err != nil || cancel {
		t.Fatalf("progress: cancel = %v, err = %v", cancel, err)
	}
	if err := s.RequestCancel(ctx, w.ID); err != nil {
		t.Fatal(err)
	}
	if cancel, err = s.RecordProgress(ctx, run.ID, progress, 1300); err != nil || !cancel {
		t.Fatalf("progress after cancel request: cancel = %v, err = %v", cancel, err)
	}
	info, err := s.GetRunInfo(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if info.Model != "model-a" || info.ContextTokens != 1300 || info.Usage != progress || !info.CancelRequested ||
		info.DeviceName != "mac" || info.Status != RunRunning || string(info.Result) != "{}" {
		t.Fatalf("run info = %+v", info)
	}

	final := Usage{InputTokens: 50, OutputTokens: 60, EstimatedCostUSD: 2.5, WallSeconds: 30, CostKind: CostReported}
	result := []byte(`{"summary": "fine", "verdict": "approve"}`)
	if err := s.FinishRunWith(ctx, run.ID, RunSucceeded, RunOutcome{Usage: final, SessionID: "sess-9",
		ContextTokens: 2000, Result: result, Error: "note"}); err != nil {
		t.Fatal(err)
	}
	info, _ = s.GetRunInfo(ctx, run.ID)
	if info.Status != RunSucceeded || info.Usage != final || info.SessionID != "sess-9" || info.ContextTokens != 2000 ||
		!bytes.Contains(info.Result, []byte(`"approve"`)) || info.Error != "note" || info.FinishedAt == nil {
		t.Fatalf("finished run = %+v, result = %s", info, info.Result)
	}
	if err := s.FinishRunWith(ctx, run.ID, RunFailed, RunOutcome{}); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("second finish: want ErrNotRunning, got %v", err)
	}
	if _, err := s.RecordProgress(ctx, run.ID, progress, 1); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("progress after finish: want ErrNotRunning, got %v", err)
	}
	if err := s.FinishRunWith(ctx, run.ID, RunRunning, RunOutcome{}); err == nil {
		t.Fatal("running must not end a run")
	}

	// A lost run keeps the usage of its last heartbeat.
	lost, _ := s.CreateRun(ctx, w.ID, core.StepReview, device, "", time.Minute)
	if _, err := s.RecordProgress(ctx, lost.ID, progress, 700); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkRunLost(ctx, lost.ID, "silent"); err != nil {
		t.Fatal(err)
	}
	info, _ = s.GetRunInfo(ctx, lost.ID)
	if info.Status != RunLost || info.Usage != progress || info.ContextTokens != 700 || info.Error != "silent" {
		t.Fatalf("lost run = %+v", info)
	}
	if err := s.MarkRunLost(ctx, lost.ID, "again"); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("second lost: want ErrNotRunning, got %v", err)
	}

	runs, err := s.ListRuns(ctx, w.ID)
	if err != nil || len(runs) != 2 || runs[0].ID != run.ID {
		t.Fatalf("runs = %+v, err = %v", runs, err)
	}
	recent, err := s.RecentRuns(ctx, 1)
	if err != nil || len(recent) != 1 || recent[0].ID != lost.ID {
		t.Fatalf("recent = %+v, err = %v", recent, err)
	}

	rows, err := s.UsageSince(ctx, time.Now().Add(-time.Hour))
	if err != nil || len(rows) != 2 {
		t.Fatalf("usage rows = %+v, err = %v", rows, err)
	}
	if r := rows[0]; r.RepositoryName != "ostendorf-cloud/argus" || r.WorkItemID != w.ID || r.WorkItemTitle != "first" ||
		r.Step != "review" || r.Model != "model-a" || r.Usage != final {
		t.Fatalf("usage row = %+v", r)
	}
	if rows, _ = s.UsageSince(ctx, time.Now().Add(time.Hour)); len(rows) != 0 {
		t.Fatalf("usage in the future = %+v", rows)
	}
}

func TestCostKindIsNormalisedAndStored(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	_, device, w := fixture(t, s)
	run, err := s.CreateRun(ctx, w.ID, core.StepImplement, device, "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if info, _ := s.GetRunInfo(ctx, run.ID); info.Usage.CostKind != CostUnknown {
		t.Fatalf("a new run has cost kind %q, want unknown", info.Usage.CostKind)
	}
	if _, err := s.RecordProgress(ctx, run.ID, Usage{CostKind: "bogus"}, 1); err != nil {
		t.Fatal(err)
	}
	if info, _ := s.GetRunInfo(ctx, run.ID); info.Usage.CostKind != CostUnknown {
		t.Fatalf("a bogus kind is stored as %q", info.Usage.CostKind)
	}
	if err := s.FinishRunWith(ctx, run.ID, RunSucceeded, RunOutcome{Usage: Usage{CostKind: CostEstimated, EstimatedCostUSD: 1}}); err != nil {
		t.Fatal(err)
	}
	if info, _ := s.GetRunInfo(ctx, run.ID); info.Usage.CostKind != CostEstimated {
		t.Fatalf("finished run has cost kind %q", info.Usage.CostKind)
	}
	// An item without runs sums to zero, which is exact.
	empty, err := s.CreateWorkItem(ctx, core.WorkItem{RepositoryID: w.RepositoryID, Title: "none", Phase: core.PhaseReady})
	if err != nil {
		t.Fatal(err)
	}
	if info, _ := s.GetWorkItemInfo(ctx, empty.ID); info.Usage.CostKind != CostReported {
		t.Fatalf("empty sum has kind %q", info.Usage.CostKind)
	}
}

func TestRateLimitsOfADevice(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	_, device, _ := fixture(t, s)
	info, err := s.GetDeviceInfo(ctx, device)
	if err != nil || len(info.RateLimits) != 0 {
		t.Fatalf("new device: %+v, %v", info.RateLimits, err)
	}
	resets := time.Now().UTC().Add(72 * time.Hour).Truncate(time.Second)
	util := 0.24
	if err := s.RecordRateLimits(ctx, device, []RateLimit{
		{Type: "seven_day", Status: "allowed", Utilization: &util, ResetsAt: &resets},
		{Type: "five_hour", Status: "allowed"},
		{Type: ""},
	}); err != nil {
		t.Fatal(err)
	}
	// A later report replaces its window and keeps the others.
	util2 := 0.5
	if err := s.RecordRateLimits(ctx, device, []RateLimit{{Type: "seven_day", Status: "allowed_warning", Utilization: &util2}}); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordRateLimits(ctx, device, nil); err != nil {
		t.Fatal(err)
	}
	info, err = s.GetDeviceInfo(ctx, device)
	if err != nil || len(info.RateLimits) != 2 {
		t.Fatalf("limits = %+v, %v", info.RateLimits, err)
	}
	five, seven := info.RateLimits[0], info.RateLimits[1]
	if five.Type != "five_hour" || five.Utilization != nil || five.ResetsAt != nil || five.SeenAt.IsZero() {
		t.Fatalf("five_hour = %+v", five)
	}
	if seven.Type != "seven_day" || seven.Status != "allowed_warning" || seven.Utilization == nil || *seven.Utilization != 0.5 || seven.ResetsAt != nil {
		t.Fatalf("seven_day = %+v", seven)
	}
	if err := s.RecordRateLimits(ctx, "missing", []RateLimit{{Type: "seven_day", Status: "allowed"}}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown device: %v", err)
	}
}

func TestRateLimitWindowsAreCapped(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	_, device, _ := fixture(t, s)
	// Fill the cap, one report at a time, so the seen times differ.
	for i := range MaxRateLimitWindows {
		if err := s.RecordRateLimits(ctx, device, []RateLimit{{Type: fmt.Sprintf("w%d", i), Status: "allowed"}}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	// Names outside the pattern are not stored at all.
	if err := s.RecordRateLimits(ctx, device, []RateLimit{{Type: "Bad Name", Status: "allowed"}}); err != nil {
		t.Fatal(err)
	}
	info, _ := s.GetDeviceInfo(ctx, device)
	if len(info.RateLimits) != MaxRateLimitWindows {
		t.Fatalf("windows = %d", len(info.RateLimits))
	}
	// A new window pushes out the one seen longest ago, w0.
	if err := s.RecordRateLimits(ctx, device, []RateLimit{{Type: "extra", Status: "allowed"}}); err != nil {
		t.Fatal(err)
	}
	// Refreshing w1 makes w2 the oldest.
	if err := s.RecordRateLimits(ctx, device, []RateLimit{{Type: "w1", Status: "rejected"}, {Type: "extra2", Status: "allowed"}}); err != nil {
		t.Fatal(err)
	}
	info, _ = s.GetDeviceInfo(ctx, device)
	names := map[string]string{}
	for _, l := range info.RateLimits {
		names[l.Type] = l.Status
	}
	if len(names) != MaxRateLimitWindows || names["w0"] != "" || names["w2"] != "" || names["extra"] == "" ||
		names["extra2"] == "" || names["w1"] != "rejected" {
		t.Fatalf("windows = %v", names)
	}

	// Concurrent reports of new windows cannot exceed the cap.
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := s.RecordRateLimits(ctx, device, []RateLimit{{Type: fmt.Sprintf("race%d", i), Status: "allowed"}}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	info, _ = s.GetDeviceInfo(ctx, device)
	if len(info.RateLimits) != MaxRateLimitWindows {
		t.Fatalf("windows after the race = %d", len(info.RateLimits))
	}
}

func TestStrandedWorkItems(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	_, device, w := fixture(t, s)

	// The fixture item is running and has no run at all.
	ids, err := s.StrandedWorkItems(ctx, time.Minute)
	if err != nil || len(ids) != 1 || ids[0] != w.ID {
		t.Fatalf("stranded = %v, err = %v", ids, err)
	}
	run, err := s.CreateRun(ctx, w.ID, core.StepImplement, device, "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if ids, _ = s.StrandedWorkItems(ctx, time.Minute); len(ids) != 0 {
		t.Fatalf("an item with a running run is not stranded: %v", ids)
	}
	if err := s.FinishRun(ctx, run.ID, RunSucceeded, Usage{}); err != nil {
		t.Fatal(err)
	}
	if ids, _ = s.StrandedWorkItems(ctx, time.Minute); len(ids) != 0 {
		t.Fatalf("a run that just finished still covers the item: %v", ids)
	}
	if _, err := s.pool.Exec(ctx, `UPDATE run SET finished_at = now() - interval '5 minutes' WHERE id = $1`, run.ID); err != nil {
		t.Fatal(err)
	}
	if ids, _ = s.StrandedWorkItems(ctx, time.Minute); len(ids) != 1 {
		t.Fatalf("stranded after the grace = %v, want the item", ids)
	}
	// A step without a session never strands.
	if _, err := s.pool.Exec(ctx, `UPDATE work_item SET next_step = 'merge' WHERE id = $1`, w.ID); err != nil {
		t.Fatal(err)
	}
	if ids, _ = s.StrandedWorkItems(ctx, time.Minute); len(ids) != 0 {
		t.Fatalf("a merge step is not stranded: %v", ids)
	}
}

func TestCardsDecisionsAndAudit(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	_, _, w := fixture(t, s)

	if _, err := s.Decide(ctx, w.ID, scheduler.Event{Kind: scheduler.EventAsked, Reason: "PostgreSQL or SQLite?"}); err != nil {
		t.Fatal(err)
	}
	open, err := s.ListCards(ctx, false)
	if err != nil || len(open) != 1 {
		t.Fatalf("open cards = %+v, err = %v", open, err)
	}
	card := open[0]
	if card.WorkItemID != w.ID || card.WorkItemTitle != "first" || card.RepositoryName != "ostendorf-cloud/argus" ||
		card.Reason != "question" || card.Answer != nil || card.AnsweredAt != nil {
		t.Fatalf("card = %+v", card)
	}
	if _, err := s.AnswerCard(ctx, card.ID, "PostgreSQL"); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetCard(ctx, card.ID)
	if err != nil || got.Answer == nil || *got.Answer != "PostgreSQL" || got.AnsweredAt == nil {
		t.Fatalf("answered card = %+v, err = %v", got, err)
	}
	if _, err := s.GetCard(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	if open, _ = s.ListCards(ctx, false); len(open) != 0 {
		t.Fatalf("open cards after the answer = %+v", open)
	}
	if all, _ := s.ListCards(ctx, true); len(all) != 1 {
		t.Fatalf("all cards = %+v", all)
	}
	if of, _ := s.ListCardsOf(ctx, w.ID); len(of) != 1 || of[0].ID != card.ID {
		t.Fatalf("cards of the item = %+v", of)
	}

	for query, want := range map[string]int{"": 1, "sqlite": 1, "postgresql sqlite": 1, "mysql": 0} {
		ds, err := s.ListDecisions(ctx, DecisionFilter{Query: query})
		if err != nil || len(ds) != want {
			t.Fatalf("decisions for %q = %+v, err = %v, want %d", query, ds, err, want)
		}
		if want == 1 && (ds[0].Answer != "PostgreSQL" || ds[0].RepositoryName != "ostendorf-cloud/argus" || ds[0].WorkItemID != w.ID) {
			t.Fatalf("decision = %+v", ds[0])
		}
	}

	if err := s.AppendAudit(ctx, w.ID, "pull_request_closed", "abc", "closed outside",
		core.NewMsg("reason.prClosedOutside", "n", 2, "nested", core.NewMsg("step.plan"))); err != nil {
		t.Fatal(err)
	}
	audit, err := s.ListAudit(ctx, w.ID)
	if err != nil || len(audit) != 3 {
		t.Fatalf("audit = %+v, err = %v", audit, err)
	}
	if audit[0].Event != "asked" || audit[1].Event != "owner_answered" || audit[2].Event != "pull_request_closed" ||
		audit[2].SHA != "abc" || audit[2].Reason != "closed outside" {
		t.Fatalf("audit = %+v", audit)
	}
	// The message survives the round trip, nested messages and numbers included. A row
	// written without one reads back without one.
	if m := audit[2].Msg; m == nil || m.Key != "reason.prClosedOutside" || m.Params["n"] != float64(2) {
		t.Fatalf("message of the audit row = %+v", m)
	}
	nested, _ := audit[2].Msg.Params["nested"].(map[string]any)
	if nested["key"] != "step.plan" {
		t.Fatalf("nested message = %+v", audit[2].Msg.Params)
	}
	if m := audit[0].Msg; m == nil || m.Key != "audit.ownerCalled" {
		t.Fatalf("message of the asked row = %+v", m)
	}
}

func TestDeviceInfoAndEnrolment(t *testing.T) {
	dbh := newTestDB(t)
	s := dbh.Workspace(DefaultWorkspaceID)
	ctx := context.Background()
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	hash := []byte("hash-1")
	if err := s.CreateEnrolmentToken(ctx, hash, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	key := bytes.Repeat([]byte{1}, 32)

	if _, err := dbh.Enrol(ctx, []byte("unknown"), NewDevice{Name: "mac", PublicKey: key}, nil, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown token: want ErrNotFound, got %v", err)
	}
	if _, err := dbh.Enrol(ctx, hash, NewDevice{Name: "mac", PublicKey: key}, nil, now.Add(2*time.Hour)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired token: want ErrNotFound, got %v", err)
	}
	id, err := dbh.Enrol(ctx, hash, NewDevice{Name: "mac", PublicKey: key}, []byte(`{"os": "darwin"}`), now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dbh.Enrol(ctx, hash, NewDevice{Name: "other", PublicKey: bytes.Repeat([]byte{2}, 32)}, nil, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("used token: want ErrNotFound, got %v", err)
	}

	// A name that exists leaves the token unused.
	second := []byte("hash-2")
	if err := s.CreateEnrolmentToken(ctx, second, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := dbh.Enrol(ctx, second, NewDevice{Name: "mac", PublicKey: bytes.Repeat([]byte{3}, 32)}, nil, now); !errors.Is(err, ErrExists) {
		t.Fatalf("duplicate name: want ErrExists, got %v", err)
	}
	if _, err := dbh.Enrol(ctx, second, NewDevice{Name: "linux", PublicKey: bytes.Repeat([]byte{3}, 32), Slots: 4}, nil, now); err != nil {
		t.Fatalf("token after a refused enrolment: %v", err)
	}

	d, err := s.GetDeviceInfo(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if d.Name != "mac" || !bytes.Equal(d.PublicKey, key) || d.Slots != 1 || d.Busy != 0 || d.Online || d.Revoked ||
		d.LastSeenAt != nil || !bytes.Contains(d.Inventory, []byte("darwin")) {
		t.Fatalf("device = %+v", d)
	}
	if err := s.SeenDevice(ctx, id, []byte(`{"os": "linux"}`)); err != nil {
		t.Fatal(err)
	}
	if err := s.SetDeviceSlots(ctx, id, 3); err != nil {
		t.Fatal(err)
	}
	if err := s.SetDeviceSlots(ctx, id, 0); err == nil {
		t.Fatal("zero slots must be refused")
	}
	if err := s.RevokeDevice(ctx, id); err != nil {
		t.Fatal(err)
	}
	d, _ = s.GetDeviceInfo(ctx, id)
	if !d.Online || d.LastSeenAt == nil || d.Slots != 3 || !d.Revoked || !bytes.Contains(d.Inventory, []byte("linux")) {
		t.Fatalf("device after contact = %+v", d)
	}
	list, err := s.ListDeviceInfos(ctx)
	if err != nil || len(list) != 2 || list[0].Name != "linux" || list[0].Slots != 4 || list[1].ID != id {
		t.Fatalf("devices = %+v, err = %v", list, err)
	}
	if _, err := s.GetDeviceInfo(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestPushSubscriptionsAndSecrets(t *testing.T) {
	dbh := newTestDB(t)
	s := dbh.Workspace(DefaultWorkspaceID)
	ctx := context.Background()

	for _, p := range []PushSubscription{
		{Endpoint: "https://push.example/a", P256dh: "k1", Auth: "a1"},
		{Endpoint: "https://push.example/b", P256dh: "k2", Auth: "a2"},
		{Endpoint: "https://push.example/a", P256dh: "k3", Auth: "a3"},
	} {
		if err := s.SavePushSubscription(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	subs, err := s.ListPushSubscriptions(ctx)
	if err != nil || len(subs) != 2 || subs[0].P256dh != "k3" || subs[0].Auth != "a3" {
		t.Fatalf("subscriptions = %+v, err = %v", subs, err)
	}
	if err := s.DeletePushSubscription(ctx, "https://push.example/a"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeletePushSubscription(ctx, "https://push.example/unknown"); err != nil {
		t.Fatal(err)
	}
	if subs, _ = s.ListPushSubscriptions(ctx); len(subs) != 1 || subs[0].Endpoint != "https://push.example/b" {
		t.Fatalf("subscriptions after delete = %+v", subs)
	}

	calls := 0
	create := func() ([]byte, error) {
		calls++
		return []byte{byte(calls), 2, 3}, nil
	}
	first, err := dbh.Secret(ctx, "cookie_key", create)
	if err != nil {
		t.Fatal(err)
	}
	again, err := dbh.Secret(ctx, "cookie_key", create)
	if err != nil || !bytes.Equal(first, again) || calls != 1 {
		t.Fatalf("secret changed: %v then %v, %d creates, err = %v", first, again, calls, err)
	}
	if _, err := dbh.Secret(ctx, "broken", func() ([]byte, error) { return nil, errors.New("no entropy") }); err == nil {
		t.Fatal("a failed create must fail")
	}
}
