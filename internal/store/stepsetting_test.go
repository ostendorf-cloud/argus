package store

import (
	"context"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/core"
)

func TestStepSettingsFallBackToTheDefaultsWithoutRows(t *testing.T) {
	s := newTestStore(t)
	got, err := s.StepSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for step, want := range core.DefaultStepSettings() {
		if got[step] != want {
			t.Fatalf("%s = %+v, want %+v", step, got[step], want)
		}
	}
}

func TestSeedStepSettingsFillsOnlyMissingRows(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	seed := map[core.StepType]core.StepSetting{core.StepPlan: {Model: "from-env", Effort: "low"}}
	if err := s.SeedStepSettings(ctx, seed); err != nil {
		t.Fatal(err)
	}
	if err := s.SetStepSettings(ctx, map[core.StepType]core.StepSetting{core.StepPlan: {Model: "from-app", Effort: "max"}}); err != nil {
		t.Fatal(err)
	}
	// A restart with another environment must not undo what the owner set.
	if err := s.SeedStepSettings(ctx, map[core.StepType]core.StepSetting{core.StepPlan: {Model: "changed-env", Effort: "high"}}); err != nil {
		t.Fatal(err)
	}
	got, err := s.StepSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got[core.StepPlan] != (core.StepSetting{Model: "from-app", Effort: "max"}) {
		t.Fatalf("plan = %+v", got[core.StepPlan])
	}
	var rows int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM step_setting`).Scan(&rows); err != nil || rows != len(core.SessionSteps) {
		t.Fatalf("rows = %d, err = %v, want one per session step", rows, err)
	}
}

func TestSeedStepSettingsRejectsAnInvalidValueAndStoresNothing(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	if err := s.SeedStepSettings(ctx, map[core.StepType]core.StepSetting{core.StepReview: {Model: "bad model", Effort: "low"}}); err == nil {
		t.Fatal("invalid seed accepted")
	}
	var rows int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM step_setting`).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("rows = %d, err = %v", rows, err)
	}
}

func TestSetStepSettingsChecksEverythingFirst(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	for name, in := range map[string]map[core.StepType]core.StepSetting{
		"step without a session": {core.StepMerge: {Model: "opus", Effort: "low"}},
		"bad effort":             {core.StepPlan: {Model: "opus", Effort: "default"}},
		"empty model":            {core.StepPlan: {Model: "", Effort: "low"}},
	} {
		if err := s.SetStepSettings(ctx, in); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
}

func TestTheDatabaseRefusesAValueTheCodeWouldRefuse(t *testing.T) {
	s := newTestStore(t)
	for _, q := range []string{
		`INSERT INTO step_setting (workspace_id, step_type, model, effort) VALUES ('default', 'plan', 'a b', 'low')`,
		`INSERT INTO step_setting (workspace_id, step_type, model, effort) VALUES ('default', 'plan', '-x', 'low')`,
		`INSERT INTO step_setting (workspace_id, step_type, model, effort) VALUES ('default', 'plan', '--help', 'low')`,
		`INSERT INTO step_setting (workspace_id, step_type, model, effort) VALUES ('default', 'plan', 'opus', 'default')`,
		`INSERT INTO step_setting (workspace_id, step_type, model, effort) VALUES ('default', 'merge', 'opus', 'low')`,
	} {
		if _, err := s.pool.Exec(context.Background(), q); err == nil {
			t.Fatalf("accepted: %s", q)
		}
	}
}

func TestRunKeepsEffortAndTheModelUsed(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	_, device, w := fixture(t, s)
	run, err := s.CreateRun(ctx, w.ID, core.StepReview, device, "", 60_000_000_000)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetRunModel(ctx, run.ID, "claude-opus-5-5", "high"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRunModelUsed(ctx, run.ID, "claude-opus-5-5"); err != nil {
		t.Fatal(err)
	}
	// An empty id after a real one changes nothing.
	if err := s.SetRunModelUsed(ctx, run.ID, ""); err != nil {
		t.Fatal(err)
	}
	info, err := s.GetRunInfo(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if info.Model != "claude-opus-5-5" || info.Effort != "high" || info.ModelUsed != "claude-opus-5-5" {
		t.Fatalf("run = %+v", info)
	}
}
