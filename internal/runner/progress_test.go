package runner

import (
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/session"
)

func TestProgressReportsRunningTotalsAndLimits(t *testing.T) {
	p := &progress{start: time.Now()}
	util := 0.24
	p.onEvent(session.Event{Kind: session.EventUsage, SessionID: "s", Usage: session.Usage{InputTokens: 2, CacheReadTokens: 10},
		Totals: &session.Totals{Usage: session.Usage{InputTokens: 2, OutputTokens: 7, CacheReadTokens: 10}, CostUSD: 0.01, CostKind: session.CostEstimated}})
	// A subagent adds to the totals and leaves the context of the main thread alone.
	p.onEvent(session.Event{Kind: session.EventUsage, Subagent: true, Usage: session.Usage{InputTokens: 90000},
		Totals: &session.Totals{Usage: session.Usage{InputTokens: 90002, OutputTokens: 9, CacheReadTokens: 10}, CostUSD: 0.05, CostKind: session.CostEstimated}})
	p.onEvent(session.Event{Kind: session.EventRateLimit, RateLimit: &session.RateLimit{Type: "seven_day", Status: "allowed", Utilization: &util}})
	util2 := 0.5
	p.onEvent(session.Event{Kind: session.EventRateLimit, RateLimit: &session.RateLimit{Type: "seven_day", Status: "allowed_warning", Utilization: &util2}})

	hb := p.heartbeat()
	if hb.SessionID != "s" || hb.ContextTokens != 12 {
		t.Fatalf("heartbeat = %+v", hb)
	}
	u := hb.Usage
	if u.InputTokens != 90002 || u.OutputTokens != 9 || u.EstimatedCostUSD != 0.05 || u.CostKind != api.CostEstimated || u.WallSeconds <= 0 {
		t.Fatalf("usage = %+v", u)
	}
	if len(hb.RateLimits) != 1 || hb.RateLimits[0].Status != "allowed_warning" || *hb.RateLimits[0].Utilization != 0.5 {
		t.Fatalf("limits = %+v", hb.RateLimits)
	}
}

func TestProgressReportsTheModelOfTheMainThread(t *testing.T) {
	p := &progress{start: time.Now()}
	tot := &session.Totals{CostKind: session.CostEstimated}
	p.onEvent(session.Event{Kind: session.EventUsage, Model: "claude-opus-5-5", Totals: tot})
	p.onEvent(session.Event{Kind: session.EventUsage, Model: "claude-haiku-5-5", Subagent: true, Totals: tot})
	if hb := p.heartbeat(); hb.Model != "claude-opus-5-5" {
		t.Fatalf("model = %q", hb.Model)
	}
}

func TestProgressWithoutEventsIsUnknownCost(t *testing.T) {
	hb := (&progress{start: time.Now()}).heartbeat()
	if hb.Usage.CostKind != api.CostUnknown || hb.Usage.EstimatedCostUSD != 0 || hb.RateLimits != nil {
		t.Fatalf("heartbeat = %+v", hb)
	}
}
