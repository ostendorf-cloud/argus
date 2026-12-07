package session

import (
	"bufio"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestParseLine(t *testing.T) {
	tests := []struct {
		name string
		line string
		ok   bool
		want Event
	}{
		{"empty", "", false, Event{}},
		{"plain text", "hello", false, Event{}},
		{"truncated json", `{"type":"assistant"`, false, Event{}},
		{"json array", `[1]`, false, Event{}},
		{"unknown type", `{"type":"rate_limit_event","x":1}`, false, Event{}},
		{"other system subtype", `{"type":"system","subtype":"api_retry","session_id":"s"}`, false, Event{}},
		{"init without session", `{"type":"system","subtype":"init"}`, false, Event{}},
		{"init", `{"type":"system","subtype":"init","session_id":"s1"}`, true,
			Event{Kind: EventStarted, SessionID: "s1"}},
		{"assistant usage", `{"type":"assistant","session_id":"s1","parent_tool_use_id":null,"message":{"usage":{"input_tokens":1,"output_tokens":2,"cache_read_input_tokens":3,"cache_creation_input_tokens":4}}}`, true,
			Event{Kind: EventUsage, SessionID: "s1", Usage: Usage{1, 2, 3, 4}}},
		{"assistant without parent field", `{"type":"assistant","message":{"usage":{"input_tokens":5}}}`, true,
			Event{Kind: EventUsage, Usage: Usage{InputTokens: 5}}},
		{"assistant of a subagent", `{"type":"assistant","parent_tool_use_id":"toolu_1","message":{"usage":{"input_tokens":5}}}`, false, Event{}},
		{"assistant without usage", `{"type":"assistant","message":{"content":[]}}`, false, Event{}},
		{"assistant message is a string", `{"type":"assistant","message":"x"}`, false, Event{}},
		{"assistant bad token type", `{"type":"assistant","message":{"usage":{"input_tokens":"x"}}}`, false, Event{}},
		{"assistant zero usage", `{"type":"assistant","message":{"usage":{"input_tokens":0,"output_tokens":0,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}`, false, Event{}},
		{"assistant null usage", `{"type":"assistant","message":{"usage":null}}`, false, Event{}},
		{"result success", `{"type":"result","subtype":"success","session_id":"s1","is_error":false,"result":"ok","stop_reason":"end_turn","total_cost_usd":1.5,"num_turns":3,"usage":{"input_tokens":1,"output_tokens":2,"cache_read_input_tokens":3,"cache_creation_input_tokens":4}}`, true,
			Event{Kind: EventResult, SessionID: "s1", Result: &ResultMessage{
				Subtype: "success", Text: "ok", StopReason: "end_turn", TotalCostUSD: 1.5, NumTurns: 3, Usage: Usage{1, 2, 3, 4}}}},
		{"result error subtype implies error", `{"type":"result","subtype":"error_max_turns","session_id":"s1","stop_reason":null,"errors":["e"]}`, true,
			Event{Kind: EventResult, SessionID: "s1", Result: &ResultMessage{
				Subtype: "error_max_turns", IsError: true, Errors: []string{"e"}}}},
		{"result is_error", `{"type":"result","subtype":"success","is_error":true,"result":"API error"}`, true,
			Event{Kind: EventResult, Result: &ResultMessage{Subtype: "success", IsError: true, Text: "API error"}}},
		{"result with denial", `{"type":"result","subtype":"success","permission_denials":[{"tool_name":"Bash","tool_use_id":"t","tool_input":{"command":"x"}}]}`, true,
			Event{Kind: EventResult, Result: &ResultMessage{Subtype: "success", PermissionDenials: []PermissionDenial{
				{ToolName: "Bash", ToolUseID: "t", ToolInput: []byte(`{"command":"x"}`)}}}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := ParseLine([]byte(tt.line))
			if ok != tt.ok {
				t.Fatalf("ok = %v, want %v", ok, tt.ok)
			}
			if ok && !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %+v (%+v), want %+v (%+v)", got, got.Result, tt.want, tt.want.Result)
			}
		})
	}
}

func TestParseFixtures(t *testing.T) {
	tests := []struct {
		file  string
		kinds []EventKind
	}{
		{"normal.jsonl", []EventKind{EventStarted, EventUsage, EventUsage, EventResult}},
		{"garbage.jsonl", []EventKind{EventStarted, EventResult}},
		{"over_budget.jsonl", []EventKind{EventStarted, EventUsage}},
		{"error_result.jsonl", []EventKind{EventStarted, EventResult}},
	}
	for _, tt := range tests {
		t.Run(tt.file, func(t *testing.T) {
			f, err := os.Open(filepath.Join("testdata", tt.file))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = f.Close() }()
			var kinds []EventKind
			sc := bufio.NewScanner(f)
			for sc.Scan() {
				if ev, ok := ParseLine(sc.Bytes()); ok {
					kinds = append(kinds, ev.Kind)
				}
			}
			if !reflect.DeepEqual(kinds, tt.kinds) {
				t.Fatalf("kinds = %v, want %v", kinds, tt.kinds)
			}
		})
	}
}
