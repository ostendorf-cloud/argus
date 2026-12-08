package session

import (
	"bytes"
	"encoding/json"
	"math"
	"sort"
	"time"
)

// The field names below come from the Agent SDK reference
// (https://code.claude.com/docs/en/agent-sdk/typescript, SDKSystemMessage,
// SDKAssistantMessage, SDKResultMessage, SDKRateLimitEvent, SDKPermissionDenial) and from a
// real stream recorded with claude 2.1.x (see testdata/real_*.jsonl). The real stream shows
// two things the docs do not: an API message is emitted as one assistant line per content
// block with the same message id, and the rate_limit_event carries rateLimitType and
// unifiedWindows next to the documented fields.

// EventKind names the kind of a parsed stream line that Run reports.
type EventKind string

const (
	// EventStarted is the system/init line. It carries the session id.
	EventStarted EventKind = "started"
	// EventUsage is an assistant line with a usage object that is not all zero. It comes from
	// the main conversation or, with Subagent set, from a subagent.
	EventUsage EventKind = "usage"
	// EventResult is the final result line.
	EventResult EventKind = "result"
	// EventRateLimit is a rate_limit_event line about a subscription limit.
	EventRateLimit EventKind = "rate_limit"
)

// RateLimit is the state of one subscription limit window as the stream reports it.
type RateLimit struct {
	// Type is the window, such as "five_hour" or "seven_day".
	Type string
	// Status is "allowed", "allowed_warning" or "rejected" (SDKRateLimitEvent).
	Status string
	// Utilization is the used share of the window as the stream reports it, a fraction of 1.
	// The docs do not state the unit, the owner confirmed it against the CLI display.
	Utilization *float64
	ResetsAt    *time.Time
}

// Usage holds the token counters of one message or of a whole run.
type Usage struct {
	InputTokens         int64
	OutputTokens        int64
	CacheReadTokens     int64
	CacheCreationTokens int64
}

// ContextTokens is the size of the context the message was sent with.
func (u Usage) ContextTokens() int64 {
	return u.InputTokens + u.CacheReadTokens + u.CacheCreationTokens
}

// PermissionDenial is one tool call that the permission rules denied.
type PermissionDenial struct {
	ToolName  string          `json:"tool_name"`
	ToolUseID string          `json:"tool_use_id"`
	ToolInput json.RawMessage `json:"tool_input"`
}

// ResultMessage is the content of the final result line.
type ResultMessage struct {
	Subtype        string
	IsError        bool
	Text           string
	StopReason     string
	TerminalReason string
	TotalCostUSD   float64
	// HasCost is true when the line carried total_cost_usd.
	HasCost           bool
	NumTurns          int
	Usage             Usage
	PermissionDenials []PermissionDenial
	Errors            []string
}

// Event is one parsed stream line.
type Event struct {
	Kind      EventKind
	SessionID string
	// Usage is set for EventUsage. It is the usage of one message, possibly partial.
	Usage Usage
	// MessageID is the id of the API message of an EventUsage. One message appears on
	// several lines.
	MessageID string
	// Model is the model of the message of an EventUsage.
	Model string
	// Subagent is true for an EventUsage of a subagent. Its context is not the main one.
	Subagent bool
	// Totals is set by Run on EventUsage and EventResult. It is the running total of the
	// session after this line.
	Totals *Totals
	// Result is set for EventResult.
	Result *ResultMessage
	// RateLimit is set for EventRateLimit. It is the window the event is about.
	RateLimit *RateLimit
	// OtherLimits are the further windows of unifiedWindows in the same event, by name.
	OtherLimits []RateLimit
}

// Limits returns every window of an EventRateLimit: the one the event is about first.
func (e Event) Limits() []RateLimit {
	if e.RateLimit == nil {
		return nil
	}
	return append([]RateLimit{*e.RateLimit}, e.OtherLimits...)
}

// maxWindows bounds how many windows of one event are read.
const maxWindows = 8

type wireUsage struct {
	InputTokens         int64 `json:"input_tokens"`
	OutputTokens        int64 `json:"output_tokens"`
	CacheReadTokens     int64 `json:"cache_read_input_tokens"`
	CacheCreationTokens int64 `json:"cache_creation_input_tokens"`
}

func (w *wireUsage) usage() Usage {
	if w == nil {
		return Usage{}
	}
	return Usage{w.InputTokens, w.OutputTokens, w.CacheReadTokens, w.CacheCreationTokens}
}

// wireLine is a loose union of the lines Run cares about. Every field is optional.
// message stays raw because its type differs between line types.
type wireLine struct {
	Type              string             `json:"type"`
	Subtype           string             `json:"subtype"`
	SessionID         string             `json:"session_id"`
	ParentToolUseID   *string            `json:"parent_tool_use_id"`
	Message           json.RawMessage    `json:"message"`
	IsError           bool               `json:"is_error"`
	Result            string             `json:"result"`
	StopReason        *string            `json:"stop_reason"`
	TerminalReason    string             `json:"terminal_reason"`
	TotalCostUSD      *float64           `json:"total_cost_usd"`
	NumTurns          int                `json:"num_turns"`
	Usage             *wireUsage         `json:"usage"`
	PermissionDenials []PermissionDenial `json:"permission_denials"`
	Errors            []string           `json:"errors"`
	RateLimitInfo     *wireRateLimit     `json:"rate_limit_info"`
}

type wireMessage struct {
	ID    string     `json:"id"`
	Model string     `json:"model"`
	Usage *wireUsage `json:"usage"`
}

type wireWindow struct {
	Utilization *float64 `json:"utilization"`
	ResetsAt    *float64 `json:"resetsAt"`
	Status      string   `json:"status"`
}

type wireRateLimit struct {
	Status         string                `json:"status"`
	ResetsAt       *float64              `json:"resetsAt"`
	RateLimitType  string                `json:"rateLimitType"`
	Utilization    *float64              `json:"utilization"`
	UnifiedWindows map[string]wireWindow `json:"unifiedWindows"`
}

// others returns the windows of unifiedWindows other than the primary one, in name order.
// A window without a valid name or without any value is skipped.
func (w *wireRateLimit) others() []RateLimit {
	names := make([]string, 0, len(w.UnifiedWindows))
	for name := range w.UnifiedWindows {
		if name != w.RateLimitType && plainToken(name, true) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	var out []RateLimit
	for _, name := range names {
		if len(out) == maxWindows-1 {
			break
		}
		win := w.UnifiedWindows[name]
		sub := wireRateLimit{Status: win.Status, ResetsAt: win.ResetsAt, RateLimitType: name, Utilization: win.Utilization}
		if rl, ok := sub.rateLimit(); ok && (rl.Utilization != nil || rl.Status != "") {
			out = append(out, rl)
		}
	}
	return out
}

func (w *wireRateLimit) rateLimit() (RateLimit, bool) {
	// The window and the status become keys and labels of the server. Only a short plain
	// token passes, anything else is dropped here and again by the server.
	if w == nil || !plainToken(w.RateLimitType, true) {
		return RateLimit{}, false
	}
	rl := RateLimit{Type: w.RateLimitType, Status: w.Status, Utilization: w.Utilization}
	resets := w.ResetsAt
	if win, ok := w.UnifiedWindows[w.RateLimitType]; ok {
		if rl.Utilization == nil {
			rl.Utilization = win.Utilization
		}
		if resets == nil {
			resets = win.ResetsAt
		}
		if rl.Status == "" {
			rl.Status = win.Status
		}
	}
	if !plainToken(rl.Status, false) {
		rl.Status = ""
	}
	if rl.Utilization != nil {
		u := *rl.Utilization
		if math.IsNaN(u) || math.IsInf(u, 0) {
			rl.Utilization = nil
		} else {
			u = math.Min(math.Max(u, 0), 1)
			rl.Utilization = &u
		}
	}
	// The bound keeps the conversion to int64 defined. The server checks the range by its clock.
	if resets != nil && *resets > 0 && *resets < 1e11 {
		t := time.Unix(int64(*resets), 0).UTC()
		rl.ResetsAt = &t
	}
	return rl, true
}

// plainToken reports whether s is 1 to 32 lower case letters, underscores and, when digits is
// set, digits.
func plainToken(s string, digits bool) bool {
	if s == "" || len(s) > 32 {
		return false
	}
	for _, c := range s {
		if c >= 'a' && c <= 'z' || c == '_' || digits && c >= '0' && c <= '9' {
			continue
		}
		return false
	}
	return true
}

// ParseLine turns one stream line into an event. It returns false for anything it does not
// know: blank lines, text that is not JSON, other message types, malformed fields.
// It never panics and never reports an error, because one odd line must not end a run.
func ParseLine(line []byte) (Event, bool) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 || line[0] != '{' {
		return Event{}, false
	}
	var w wireLine
	if err := json.Unmarshal(line, &w); err != nil {
		return Event{}, false
	}
	switch w.Type {
	case "system":
		if w.Subtype != "init" || w.SessionID == "" {
			return Event{}, false
		}
		return Event{Kind: EventStarted, SessionID: w.SessionID}, true
	case "assistant":
		// Subagent messages carry a parent id. They cost tokens, but they count toward
		// another context.
		subagent := w.ParentToolUseID != nil && *w.ParentToolUseID != ""
		var m wireMessage
		if len(w.Message) == 0 || json.Unmarshal(w.Message, &m) != nil || m.Usage == nil {
			return Event{}, false
		}
		// A line with an all zero usage carries no measurement, for example a synthetic
		// message. It must not reset the context size.
		if m.Usage.usage() == (Usage{}) {
			return Event{}, false
		}
		return Event{Kind: EventUsage, SessionID: w.SessionID, Usage: m.Usage.usage(),
			MessageID: m.ID, Model: m.Model, Subagent: subagent}, true
	case "rate_limit_event":
		rl, ok := w.RateLimitInfo.rateLimit()
		if !ok {
			return Event{}, false
		}
		return Event{Kind: EventRateLimit, SessionID: w.SessionID, RateLimit: &rl, OtherLimits: w.RateLimitInfo.others()}, true
	case "result":
		r := &ResultMessage{
			Subtype:           w.Subtype,
			IsError:           w.IsError || (w.Subtype != "" && w.Subtype != "success"),
			Text:              w.Result,
			TerminalReason:    w.TerminalReason,
			HasCost:           w.TotalCostUSD != nil,
			NumTurns:          w.NumTurns,
			Usage:             w.Usage.usage(),
			PermissionDenials: w.PermissionDenials,
			Errors:            w.Errors,
		}
		if w.StopReason != nil {
			r.StopReason = *w.StopReason
		}
		if w.TotalCostUSD != nil {
			r.TotalCostUSD = *w.TotalCostUSD
		}
		return Event{Kind: EventResult, SessionID: w.SessionID, Result: r}, true
	}
	return Event{}, false
}
