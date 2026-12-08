package store

import "testing"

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

func TestDecodeRateLimitsIgnoresBadJSON(t *testing.T) {
	if got := decodeRateLimits([]byte(`[1]`)); got != nil {
		t.Fatalf("got %+v", got)
	}
	got := decodeRateLimits([]byte(`{"b":{"status":"allowed"},"a":{"status":"rejected"}}`))
	if len(got) != 2 || got[0].Type != "a" || got[1].Type != "b" {
		t.Fatalf("got %+v", got)
	}
}
