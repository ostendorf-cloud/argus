package session

import "strings"

// price is the cost in USD per million tokens.
type price struct {
	input, cacheWrite, cacheRead, output float64
}

// modelPrice is the price of one model. Haiku 5.5 charges more for a message whose prompt is
// longer than longAbove tokens. Zero longAbove means one price for all.
type modelPrice struct {
	base      price
	longAbove int64
	long      price
}

// prices lists the models the estimate knows. Source:
// https://platform.claude.com/docs/en/about-claude/pricing (model pricing table, read on
// 2026-12-08) and the model ids from
// https://platform.claude.com/docs/en/about-claude/models/overview.
//
// The cache write price is the one for the 1 hour cache. Claude Code writes the 1 hour
// cache: every recorded message has ephemeral_5m_input_tokens 0. The check against a real
// run: 2 input, 10163 cache write, 11837 cache read and 4 output tokens of claude-sonnet-5-5
// give 0.041879, and the result line reported 0.0418797.
//
// A model that is not listed has no estimate. Add a model only with a price from that page.
var prices = map[string]modelPrice{
	"claude-fable-5-2":  {base: price{input: 8, cacheWrite: 16, cacheRead: 0.20, output: 40}},
	"claude-opus-5-5":   {base: price{input: 4, cacheWrite: 8, cacheRead: 0.20, output: 20}},
	"claude-sonnet-5-5": {base: price{input: 2, cacheWrite: 4, cacheRead: 0.10, output: 10}},
	"claude-sonnet-4-6": {base: price{input: 3, cacheWrite: 6, cacheRead: 0.30, output: 15}},
	"claude-haiku-5-5": {
		base:      price{input: 0.10, cacheWrite: 0.20, cacheRead: 0.01, output: 0.50},
		longAbove: 100_000,
		long:      price{input: 0.50, cacheWrite: 1, cacheRead: 0.05, output: 2.50},
	},
}

// EstimateCost returns the cost in USD of one message of the model and false when the model
// has no price. The model id may carry a suffix such as "[1m]".
func EstimateCost(model string, u Usage) (float64, bool) {
	if i := strings.IndexByte(model, '['); i >= 0 {
		model = model[:i]
	}
	mp, ok := prices[model]
	if !ok {
		return 0, false
	}
	p := mp.base
	if mp.longAbove > 0 && u.ContextTokens() > mp.longAbove {
		p = mp.long
	}
	const million = 1_000_000
	return (float64(u.InputTokens)*p.input + float64(u.CacheCreationTokens)*p.cacheWrite +
		float64(u.CacheReadTokens)*p.cacheRead + float64(u.OutputTokens)*p.output) / million, true
}
