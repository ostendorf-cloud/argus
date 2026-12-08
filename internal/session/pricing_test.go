package session

import (
	"math"
	"testing"
)

func TestEstimateCostMatchesRealRun(t *testing.T) {
	// Recorded run: the result line reported 0.0418797.
	got, ok := EstimateCost("claude-sonnet-5-5", Usage{InputTokens: 2, OutputTokens: 4, CacheReadTokens: 11837, CacheCreationTokens: 10163})
	if !ok || math.Abs(got-0.0418797) > 1e-5 {
		t.Fatalf("cost = %v, %v", got, ok)
	}
}

func TestEstimateCostUnknownModel(t *testing.T) {
	for _, m := range []string{"", "claude-future-9", "<synthetic>", "sonnet"} {
		if c, ok := EstimateCost(m, Usage{InputTokens: 1000}); ok || c != 0 {
			t.Fatalf("model %q: cost = %v, %v", m, c, ok)
		}
	}
}

func TestEstimateCostModelSuffix(t *testing.T) {
	if _, ok := EstimateCost("claude-sonnet-5-5[1m]", Usage{InputTokens: 1}); !ok {
		t.Fatal("the suffix must not hide the model")
	}
}

func TestEstimateCostHaikuLongPrompt(t *testing.T) {
	short, _ := EstimateCost("claude-haiku-5-5", Usage{InputTokens: 100_000})
	if math.Abs(short-0.01) > 1e-9 {
		t.Fatalf("short prompt = %v", short)
	}
	long, _ := EstimateCost("claude-haiku-5-5", Usage{InputTokens: 100_001})
	if math.Abs(long-0.0500005) > 1e-9 {
		t.Fatalf("long prompt = %v", long)
	}
}

func TestTallyKeepsLatestUsagePerMessage(t *testing.T) {
	var tl tally
	tl.add(Event{MessageID: "a", Model: "claude-opus-5-5", Usage: Usage{OutputTokens: 5}})
	tl.add(Event{MessageID: "a", Model: "claude-opus-5-5", Usage: Usage{OutputTokens: 50}})
	tl.add(Event{MessageID: "", Usage: Usage{OutputTokens: 1}})
	tl.add(Event{MessageID: "", Usage: Usage{OutputTokens: 2}})
	got := tl.totals()
	if got.Usage.OutputTokens != 53 {
		t.Fatalf("output = %d, want 53", got.Usage.OutputTokens)
	}
	if got.CostKind != CostUnknown {
		t.Fatalf("a message without a model must make the cost unknown, got %s", got.CostKind)
	}
}

func TestTallyEmptyIsUnknown(t *testing.T) {
	var tl tally
	if got := tl.totals(); got.CostKind != CostUnknown {
		t.Fatalf("kind = %s", got.CostKind)
	}
}
