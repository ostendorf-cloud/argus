package forecast

import (
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

func fp(f float64) *float64     { return &f }
func tp(t time.Time) *time.Time { return &t }

// week returns samples of a seven day window that started at start, one per step, with the
// utilisation given by f(hours since start).
func week(start time.Time, step time.Duration, until time.Duration, f func(h float64) float64) []Sample {
	resets := start.Add(7 * 24 * time.Hour)
	var out []Sample
	for d := step; d <= until; d += step {
		out = append(out, Sample{At: start.Add(d), Utilization: f(d.Hours()), ResetsAt: &resets})
	}
	return out
}

func TestCompute(t *testing.T) {
	start := t0.Add(-48 * time.Hour)
	resets := start.Add(7 * 24 * time.Hour)
	week7 := 7 * 24 * time.Hour

	tests := []struct {
		name         string
		in           Input
		verdict      string
		hasRange     bool
		lasts        *bool
		fromAfterNow bool
	}{
		{
			name:    "status rejected",
			in:      Input{Now: t0, Status: "rejected", Utilization: fp(0.4)},
			verdict: Reached,
		},
		{
			name:    "full window",
			in:      Input{Now: t0, Status: "allowed", Utilization: fp(1)},
			verdict: Reached,
		},
		{
			name:    "no samples",
			in:      Input{Now: t0, Status: "allowed", Utilization: fp(0.2), ResetsAt: &resets, Window: week7},
			verdict: Unknown,
		},
		{
			name: "two samples are too few",
			in: Input{Now: t0, Status: "allowed", Utilization: fp(0.2), ResetsAt: &resets, Window: week7,
				Samples: week(start, 24*time.Hour, 24*time.Hour, func(h float64) float64 { return 0.1 })},
			verdict: Unknown,
		},
		{
			name: "span under one hour",
			in: Input{Now: t0, Window: week7, ResetsAt: &resets, Utilization: fp(0.2), Samples: []Sample{
				{At: t0.Add(-40 * time.Minute), Utilization: 0.18},
				{At: t0.Add(-20 * time.Minute), Utilization: 0.19},
			}},
			verdict: Unknown,
		},
		{
			name: "slow pace lasts",
			in: Input{Now: t0, Status: "allowed", Window: week7, ResetsAt: &resets, Utilization: fp(0.24),
				// 0.005 per hour for 48 hours.
				Samples: week(start, 6*time.Hour, 48*time.Hour, func(h float64) float64 { return h * 0.005 })},
			verdict:  OK,
			hasRange: true,
			lasts:    boolp(true),
		},
		{
			name: "fast pace runs out before the reset",
			in: Input{Now: t0, Status: "allowed", Window: week7, ResetsAt: &resets, Utilization: fp(0.48),
				Samples: week(start, 6*time.Hour, 48*time.Hour, func(h float64) float64 { return h * 0.01 })},
			verdict:      Warning,
			hasRange:     true,
			lasts:        boolp(false),
			fromAfterNow: true,
		},
		{
			name: "the status warning alone gives no warning verdict",
			in: Input{Now: t0, Status: "allowed_warning", Window: week7, ResetsAt: &resets, Utilization: fp(0.24),
				Samples: week(start, 6*time.Hour, 48*time.Hour, func(h float64) float64 { return h * 0.005 })},
			verdict:  OK,
			hasRange: true,
			lasts:    boolp(true),
		},
		{
			name: "no use at all lasts and has no range",
			in: Input{Now: t0, Status: "allowed", Window: week7, ResetsAt: &resets, Utilization: fp(0),
				Samples: week(start, 6*time.Hour, 48*time.Hour, func(h float64) float64 { return 0 })},
			verdict: OK,
			lasts:   boolp(true),
		},
		{
			name: "reset time in the past is stale",
			in: Input{Now: t0, Status: "allowed", Window: week7, ResetsAt: tp(t0.Add(-time.Minute)), Utilization: fp(0.5),
				Samples: week(start, 6*time.Hour, 48*time.Hour, func(h float64) float64 { return h * 0.01 })},
			verdict: Unknown,
		},
		{
			name: "without a reset time there is a range but no verdict",
			in: Input{Now: t0, Status: "allowed", Utilization: fp(0.48),
				Samples: week(start, 6*time.Hour, 48*time.Hour, func(h float64) float64 { return h * 0.01 })},
			verdict:  Unknown,
			hasRange: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Compute(tt.in)
			if got.Verdict != tt.verdict {
				t.Fatalf("verdict = %q, want %q (%+v)", got.Verdict, tt.verdict, got)
			}
			if (got.RunsOutFrom != nil) != tt.hasRange || (got.RunsOutTo != nil) != tt.hasRange {
				t.Fatalf("range = %v..%v, want present %v", got.RunsOutFrom, got.RunsOutTo, tt.hasRange)
			}
			if tt.hasRange && got.RunsOutTo.Before(*got.RunsOutFrom) {
				t.Fatalf("range is reversed: %v..%v", got.RunsOutFrom, got.RunsOutTo)
			}
			if tt.fromAfterNow && got.RunsOutFrom.Before(tt.in.Now) {
				t.Fatalf("runs out in the past: %v", got.RunsOutFrom)
			}
			if (got.LastsUntilReset == nil) != (tt.lasts == nil) || (tt.lasts != nil && *got.LastsUntilReset != *tt.lasts) {
				t.Fatalf("lasts = %v, want %v", got.LastsUntilReset, tt.lasts)
			}
		})
	}
}

func boolp(b bool) *bool { return &b }

// A burst in the last day makes the recent pace faster than the average. The range has two ends.
func TestComputeRange(t *testing.T) {
	start := t0.Add(-4 * 24 * time.Hour)
	resets := start.Add(7 * 24 * time.Hour)
	var samples []Sample
	// Quiet for three days at 0.1, then 0.2 more in the last day.
	for h := 6; h <= 96; h += 6 {
		u := 0.1
		if h > 72 {
			u = 0.1 + float64(h-72)/24*0.2
		}
		samples = append(samples, Sample{At: start.Add(time.Duration(h) * time.Hour), Utilization: u, ResetsAt: &resets})
	}
	got := Compute(Input{Now: t0, Status: "allowed", Window: 7 * 24 * time.Hour, ResetsAt: &resets, Utilization: fp(0.3), Samples: samples})
	if got.RunsOutFrom == nil || got.RunsOutTo == nil {
		t.Fatalf("no range: %+v", got)
	}
	if !got.RunsOutFrom.Before(*got.RunsOutTo) {
		t.Fatalf("the two estimates should differ: %v %v", got.RunsOutFrom, got.RunsOutTo)
	}
	// The recent pace is 0.2 per day: 0.7 left takes 3.5 days from the last sample.
	want := t0.Add(84 * time.Hour)
	if d := got.RunsOutFrom.Sub(want); d < -time.Minute || d > time.Minute {
		t.Fatalf("from = %v, want about %v", got.RunsOutFrom, want)
	}
}

func TestComputeNewWindow(t *testing.T) {
	// The old window ended 3 hours ago. Its samples are high, the new ones start low.
	oldResets := t0.Add(-3 * time.Hour)
	newResets := oldResets.Add(7 * 24 * time.Hour)
	samples := []Sample{
		{At: t0.Add(-10 * time.Hour), Utilization: 0.9, ResetsAt: &oldResets},
		{At: t0.Add(-5 * time.Hour), Utilization: 0.95, ResetsAt: &oldResets},
		{At: t0.Add(-2 * time.Hour), Utilization: 0.01, ResetsAt: &newResets},
	}
	got := Compute(Input{Now: t0, Status: "allowed", Window: 7 * 24 * time.Hour, ResetsAt: &newResets, Utilization: fp(0.02), Samples: samples})
	// Two points in the new window: not enough.
	if got.Verdict != Unknown {
		t.Fatalf("verdict = %q, want unknown", got.Verdict)
	}
	// A drop of the utilisation with no change of the reset time also starts a new window.
	same := []Sample{
		{At: t0.Add(-6 * time.Hour), Utilization: 0.9},
		{At: t0.Add(-5 * time.Hour), Utilization: 0.02},
		{At: t0.Add(-3 * time.Hour), Utilization: 0.03},
		{At: t0.Add(-1 * time.Hour), Utilization: 0.04},
	}
	got = Compute(Input{Now: t0, Status: "allowed", Utilization: fp(0.05), Samples: same})
	if got.Verdict != Unknown || got.RunsOutFrom == nil {
		t.Fatalf("got %+v", got)
	}
	// The old 0.9 must not count: 0.03 in 5 hours leaves 0.95 for about 158 hours.
	if got.RunsOutFrom.Before(t0.Add(100 * time.Hour)) {
		t.Fatalf("the old window leaked in: %v", got.RunsOutFrom)
	}
}

func TestComputeClockJump(t *testing.T) {
	start := t0.Add(-48 * time.Hour)
	resets := start.Add(7 * 24 * time.Hour)
	samples := week(start, 6*time.Hour, 48*time.Hour, func(h float64) float64 { return h * 0.005 })
	// Samples stamped in the future of Now by a clock that ran ahead, and one repeated time.
	samples = append(samples,
		Sample{At: t0.Add(30 * 24 * time.Hour), Utilization: 0.0, ResetsAt: &resets},
		Sample{At: t0.Add(2 * time.Hour), Utilization: 0.9, ResetsAt: &resets},
		samples[2],
	)
	got := Compute(Input{Now: t0, Status: "allowed", Window: 7 * 24 * time.Hour, ResetsAt: &resets, Utilization: fp(0.24), Samples: samples})
	if got.Verdict != OK || got.RunsOutFrom == nil {
		t.Fatalf("got %+v", got)
	}
	// Samples in a shuffled order give the same result.
	shuffled := append([]Sample(nil), samples...)
	for i, j := 0, len(shuffled)-1; i < j; i, j = i+1, j-1 {
		shuffled[i], shuffled[j] = shuffled[j], shuffled[i]
	}
	again := Compute(Input{Now: t0, Status: "allowed", Window: 7 * 24 * time.Hour, ResetsAt: &resets, Utilization: fp(0.24), Samples: shuffled})
	if !again.RunsOutFrom.Equal(*got.RunsOutFrom) || again.Verdict != got.Verdict {
		t.Fatalf("order changed the result: %+v vs %+v", again, got)
	}
}

func TestWindowHelpers(t *testing.T) {
	for window, want := range map[string]time.Duration{
		"five_hour": 5 * time.Hour, "seven_day": 7 * 24 * time.Hour, "seven_day_opus": 7 * 24 * time.Hour, "other": 0,
	} {
		if got := WindowLength(window); got != want {
			t.Errorf("WindowLength(%q) = %v, want %v", window, got, want)
		}
	}
	for window, want := range map[string]string{"seven_day": "", "seven_day_opus": "opus", "five_hour": "", "seven_day_": ""} {
		if got := Model(window); got != want {
			t.Errorf("Model(%q) = %q, want %q", window, got, want)
		}
	}
	if Retention("five_hour") != 10*time.Hour || Retention("zzz") != 14*24*time.Hour {
		t.Errorf("retention wrong")
	}
}
