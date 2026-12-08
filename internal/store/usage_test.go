package store

import (
	"math"
	"strings"
	"testing"
	"time"
)

func TestCombineCostKinds(t *testing.T) {
	tests := []struct{ a, b, want string }{
		{"", "", ""},
		{"", CostUnknown, CostUnknown},
		{CostReported, "", CostReported},
		{CostReported, CostReported, CostReported},
		{CostUnknown, CostUnknown, CostUnknown},
		{CostEstimated, CostEstimated, CostEstimated},
		{CostReported, CostUnknown, CostEstimated},
		{CostUnknown, CostReported, CostEstimated},
		{CostEstimated, CostUnknown, CostEstimated},
		{CostEstimated, CostReported, CostEstimated},
	}
	for _, tt := range tests {
		if got := CombineCostKinds(tt.a, tt.b); got != tt.want {
			t.Errorf("combine(%q, %q) = %q, want %q", tt.a, tt.b, got, tt.want)
		}
	}
}

func TestNormalCostKind(t *testing.T) {
	for in, want := range map[string]string{"reported": CostReported, "estimated": CostEstimated,
		"unknown": CostUnknown, "": CostUnknown, "x": CostUnknown} {
		if got := NormalCostKind(in); got != want {
			t.Errorf("normal(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCleanRateLimit(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	f := func(v float64) *float64 { return &v }
	at := func(d time.Duration) *time.Time { v := now.Add(d); return &v }

	for _, bad := range []RateLimit{
		{Type: "", Status: "allowed"},
		{Type: "Seven-Day", Status: "allowed"},
		{Type: strings.Repeat("a", 33), Status: "allowed"},
		{Type: "seven_day", Status: ""},
		{Type: "seven_day", Status: "allowed\n<b>"},
		{Type: "seven_day", Status: strings.Repeat("a", 33)},
	} {
		if _, ok := CleanRateLimit(bad, now); ok {
			t.Errorf("%+v passed", bad)
		}
	}

	for _, tt := range []struct {
		in   *float64
		want *float64
	}{
		{nil, nil},
		{f(0), f(0)},
		{f(0.24), f(0.24)},
		{f(7), f(1)},
		{f(-3), f(0)},
		{f(math.NaN()), nil},
		{f(math.Inf(1)), nil},
		{f(math.Inf(-1)), nil},
	} {
		got, ok := CleanRateLimit(RateLimit{Type: "seven_day", Status: "allowed", Utilization: tt.in}, now)
		if !ok || (got.Utilization == nil) != (tt.want == nil) || (tt.want != nil && *got.Utilization != *tt.want) {
			t.Errorf("utilisation %v gave %v, want %v", tt.in, got.Utilization, tt.want)
		}
	}

	for _, tt := range []struct {
		in   *time.Time
		keep bool
	}{
		{nil, false},
		{at(-25 * time.Hour), false},
		{at(-23 * time.Hour), true},
		{at(24 * time.Hour), true},
		{at(59 * 24 * time.Hour), true},
		{at(61 * 24 * time.Hour), false},
		{at(100 * 365 * 24 * time.Hour), false},
	} {
		got, _ := CleanRateLimit(RateLimit{Type: "seven_day", Status: "allowed", ResetsAt: tt.in}, now)
		if (got.ResetsAt != nil) != tt.keep {
			t.Errorf("reset %v kept = %v, want %v", tt.in, got.ResetsAt != nil, tt.keep)
		}
	}
}

func TestDecodeRateLimitsIgnoresBadJSON(t *testing.T) {
	if got := decodeRateLimits([]byte(`[1]`)); got != nil {
		t.Fatalf("got %+v", got)
	}
	got := decodeRateLimits([]byte(`{"b":{"status":"allowed"},"a":{"status":"rejected"}}`))
	if len(got) != 2 || got[0].Type != "a" || got[1].Type != "b" {
		t.Fatalf("got %+v", got)
	}
}
