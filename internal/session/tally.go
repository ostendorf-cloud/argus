package session

import "strconv"

// CostKind says where a cost figure comes from.
type CostKind string

const (
	// CostReported is total_cost_usd of the result line.
	CostReported CostKind = "reported"
	// CostEstimated is computed from the tokens with the price table.
	CostEstimated CostKind = "estimated"
	// CostUnknown means no result line came and the model has no price. The amount is zero.
	CostUnknown CostKind = "unknown"
)

// Totals is the usage of a whole session so far.
type Totals struct {
	Usage    Usage
	CostUSD  float64
	CostKind CostKind
}

type tallyMessage struct {
	usage    Usage
	model    string
	subagent bool
}

// tally sums the usage of a session per API message. The stream repeats one message on
// several lines, one per content block, and the usage on the early lines can be partial.
// The latest line of a message wins, and every message counts once. Subagent messages
// count too, because they cost tokens.
type tally struct {
	order []string
	msgs  map[string]*tallyMessage
	anon  int
}

// add records one usage event.
func (t *tally) add(ev Event) {
	if t.msgs == nil {
		t.msgs = map[string]*tallyMessage{}
	}
	id := ev.MessageID
	if id == "" {
		// A line without an id cannot repeat, so it counts as its own message.
		t.anon++
		id = "anonymous:" + strconv.Itoa(t.anon)
	}
	m, ok := t.msgs[id]
	if !ok {
		m = &tallyMessage{}
		t.msgs[id] = m
		t.order = append(t.order, id)
	}
	m.usage, m.subagent = ev.Usage, ev.Subagent
	if ev.Model != "" {
		m.model = ev.Model
	}
}

// totals sums all messages. The cost is estimated from the price table. It is unknown as
// soon as one message has a model without a price, because a partial sum would mislead.
func (t *tally) totals() Totals {
	out := Totals{CostKind: CostEstimated}
	for _, id := range t.order {
		m := t.msgs[id]
		out.Usage.InputTokens += m.usage.InputTokens
		out.Usage.OutputTokens += m.usage.OutputTokens
		out.Usage.CacheReadTokens += m.usage.CacheReadTokens
		out.Usage.CacheCreationTokens += m.usage.CacheCreationTokens
		c, ok := EstimateCost(m.model, m.usage)
		if !ok {
			out.CostKind = CostUnknown
			continue
		}
		out.CostUSD += c
	}
	if out.CostKind == CostUnknown {
		out.CostUSD = 0
	}
	if len(t.order) == 0 {
		out.CostKind = CostUnknown
	}
	return out
}
