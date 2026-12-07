package session

import (
	"bytes"
	"encoding/json"
)

// The field names below come from the Agent SDK reference
// (https://code.claude.com/docs/en/agent-sdk/typescript, SDKSystemMessage,
// SDKAssistantMessage, SDKResultMessage, SDKPermissionDenial) and from the jq paths in
// scripts/probe-headless.sh. The shape of the usage object (input_tokens, output_tokens,
// cache_read_input_tokens, cache_creation_input_tokens) is verified only through that
// script and the Anthropic message format. The docs page does not define NonNullableUsage.
// Nothing here was recorded from a live run.

// EventKind names the kind of a parsed stream line that Run reports.
type EventKind string

const (
	// EventStarted is the system/init line. It carries the session id.
	EventStarted EventKind = "started"
	// EventUsage is an assistant line of the main conversation with a usage object that
	// is not all zero.
	EventUsage EventKind = "usage"
	// EventResult is the final result line.
	EventResult EventKind = "result"
)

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
	Subtype           string
	IsError           bool
	Text              string
	StopReason        string
	TerminalReason    string
	TotalCostUSD      float64
	NumTurns          int
	Usage             Usage
	PermissionDenials []PermissionDenial
	Errors            []string
}

// Event is one parsed stream line.
type Event struct {
	Kind      EventKind
	SessionID string
	// Usage is set for EventUsage.
	Usage Usage
	// Result is set for EventResult.
	Result *ResultMessage
}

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
	TotalCostUSD      float64            `json:"total_cost_usd"`
	NumTurns          int                `json:"num_turns"`
	Usage             *wireUsage         `json:"usage"`
	PermissionDenials []PermissionDenial `json:"permission_denials"`
	Errors            []string           `json:"errors"`
}

type wireMessage struct {
	Usage *wireUsage `json:"usage"`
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
		// Subagent messages carry a parent id and count toward another context.
		if w.ParentToolUseID != nil && *w.ParentToolUseID != "" {
			return Event{}, false
		}
		var m wireMessage
		if len(w.Message) == 0 || json.Unmarshal(w.Message, &m) != nil || m.Usage == nil {
			return Event{}, false
		}
		// A line with an all zero usage carries no measurement, for example a synthetic
		// message. It must not reset the context size.
		if m.Usage.usage() == (Usage{}) {
			return Event{}, false
		}
		return Event{Kind: EventUsage, SessionID: w.SessionID, Usage: m.Usage.usage()}, true
	case "result":
		r := &ResultMessage{
			Subtype:           w.Subtype,
			IsError:           w.IsError || (w.Subtype != "" && w.Subtype != "success"),
			Text:              w.Result,
			TerminalReason:    w.TerminalReason,
			TotalCostUSD:      w.TotalCostUSD,
			NumTurns:          w.NumTurns,
			Usage:             w.Usage.usage(),
			PermissionDenials: w.PermissionDenials,
			Errors:            w.Errors,
		}
		if w.StopReason != nil {
			r.StopReason = *w.StopReason
		}
		return Event{Kind: EventResult, SessionID: w.SessionID, Result: r}, true
	}
	return Event{}, false
}
