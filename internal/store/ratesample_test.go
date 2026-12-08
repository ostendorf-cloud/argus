package store

import (
	"context"
	"testing"
	"time"
)

func TestRateSamplesAreThinnedAndBounded(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	_, device, _ := fixture(t, s)
	base := time.Now().UTC().Truncate(time.Second)
	resets := base.Add(72 * time.Hour)
	record := func(at time.Time, window string, util float64) {
		t.Helper()
		u := util
		if err := s.RecordRateLimitsAt(ctx, device, []RateLimit{{Type: window, Status: "allowed", Utilization: &u, ResetsAt: &resets}}, at); err != nil {
			t.Fatal(err)
		}
	}
	samples := func() []RateSample {
		t.Helper()
		got, err := s.ListRateSamples(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	// One sample per five minutes and window.
	record(base, "seven_day", 0.10)
	record(base.Add(time.Minute), "seven_day", 0.11)
	record(base.Add(4*time.Minute), "seven_day", 0.12)
	record(base.Add(6*time.Minute), "seven_day", 0.13)
	record(base.Add(time.Minute), "five_hour", 0.5)
	got := samples()
	if len(got) != 3 {
		t.Fatalf("samples = %+v", got)
	}
	// Ordered by window, then time. five_hour first.
	if got[0].Window != "five_hour" || got[1].Utilization != 0.10 || got[2].Utilization != 0.13 || got[1].ResetsAt == nil {
		t.Fatalf("samples = %+v", got)
	}

	// A window without a utilisation makes no sample.
	if err := s.RecordRateLimitsAt(ctx, device, []RateLimit{{Type: "seven_day", Status: "allowed"}}, base.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if len(samples()) != 3 {
		t.Fatalf("a window without a value made a sample: %+v", samples())
	}

	// Old samples go: the current window plus one is two weeks for seven_day, ten hours for five_hour.
	record(base.Add(11*time.Hour), "five_hour", 0.6)
	for _, r := range samples() {
		if r.Window == "five_hour" && r.At.Before(base.Add(time.Hour)) {
			t.Fatalf("old five_hour sample kept: %+v", r)
		}
	}
	record(base.Add(15*24*time.Hour), "seven_day", 0.2)
	for _, r := range samples() {
		if r.Window == "seven_day" && r.At.Before(base.Add(24*time.Hour)) {
			t.Fatalf("old seven_day sample kept: %+v", r)
		}
	}

	// A clock that ran backwards: samples from the future of the new reading are removed.
	back := base.Add(15*24*time.Hour - 2*time.Hour)
	record(back, "seven_day", 0.19)
	for _, r := range samples() {
		if r.Window == "seven_day" && r.At.After(back) {
			t.Fatalf("future sample kept: %+v", r)
		}
	}
}

func TestRateSamplesExpireAcrossNamesAndNamesAreCapped(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	_, device, _ := fixture(t, s)
	base := time.Now().UTC().Truncate(time.Second)
	record := func(at time.Time, window string) {
		t.Helper()
		u := 0.1
		if err := s.RecordRateLimitsAt(ctx, device, []RateLimit{{Type: window, Status: "allowed", Utilization: &u}}, at); err != nil {
			t.Fatal(err)
		}
	}
	names := func() map[string]int {
		t.Helper()
		got, err := s.ListRateSamples(ctx)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]int{}
		for _, r := range got {
			out[r.Window]++
		}
		return out
	}

	// A write for one name removes the expired samples of another name.
	record(base, "five_hour")
	record(base.Add(11*time.Hour), "seven_day")
	if got := names(); got["five_hour"] != 0 || got["seven_day"] != 1 {
		t.Fatalf("samples = %v", got)
	}

	// Alternating names within the interval make one sample per name, and at most
	// MaxRateLimitWindows names keep samples. The name seen longest ago goes.
	at := base.Add(12 * time.Hour)
	for round := 0; round < 3; round++ {
		for i := 0; i < 12; i++ {
			record(at, "w"+string(rune('a'+i)))
			at = at.Add(10 * time.Second)
		}
	}
	got := names()
	if len(got) > MaxRateLimitWindows {
		t.Fatalf("names with samples = %d: %v", len(got), got)
	}
	for name, n := range got {
		if n != 1 {
			t.Fatalf("%s has %d samples within one interval", name, n)
		}
	}
	// The newest name is kept, the oldest are not.
	if got["wl"] != 1 || got["wa"] != 0 || got["seven_day"] != 0 {
		t.Fatalf("names = %v", got)
	}
}

func TestRateSamplesHaveAHardCap(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	_, device, _ := fixture(t, s)
	// Insert more rows than the cap directly, then let one write trim them.
	if _, err := s.pool.Exec(ctx, `INSERT INTO rate_limit_sample (workspace_id, device_id, window_name, sampled_at, utilization)
		SELECT $1, $2, 'seven_day', now() - make_interval(secs => g * 60 + 600), 0.1 FROM generate_series(1, $3) g`,
		s.workspaceID, device, MaxSamplesPerDevice+50); err != nil {
		t.Fatal(err)
	}
	u := 0.2
	if err := s.RecordRateLimitsAt(ctx, device, []RateLimit{{Type: "seven_day", Status: "allowed", Utilization: &u}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	got, err := s.ListRateSamples(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != MaxSamplesPerDevice {
		t.Fatalf("rows = %d, want %d", len(got), MaxSamplesPerDevice)
	}
	if got[len(got)-1].Utilization != 0.2 {
		t.Fatalf("newest sample was trimmed: %+v", got[len(got)-1])
	}
}
