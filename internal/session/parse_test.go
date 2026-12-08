package session

import (
	"bufio"
	"os"
	"path/filepath"
	"reflect"
	"strings"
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
		{"unknown type", `{"type":"tool_progress","x":1}`, false, Event{}},
		{"other system subtype", `{"type":"system","subtype":"api_retry","session_id":"s"}`, false, Event{}},
		{"init without session", `{"type":"system","subtype":"init"}`, false, Event{}},
		{"init", `{"type":"system","subtype":"init","session_id":"s1"}`, true,
			Event{Kind: EventStarted, SessionID: "s1"}},
		{"assistant usage", `{"type":"assistant","session_id":"s1","parent_tool_use_id":null,"message":{"usage":{"input_tokens":1,"output_tokens":2,"cache_read_input_tokens":3,"cache_creation_input_tokens":4}}}`, true,
			Event{Kind: EventUsage, SessionID: "s1", Usage: Usage{1, 2, 3, 4}}},
		{"assistant without parent field", `{"type":"assistant","message":{"usage":{"input_tokens":5}}}`, true,
			Event{Kind: EventUsage, Usage: Usage{InputTokens: 5}}},
		{"assistant of a subagent", `{"type":"assistant","parent_tool_use_id":"toolu_1","message":{"id":"msg_s","model":"m","usage":{"input_tokens":5}}}`, true,
			Event{Kind: EventUsage, Usage: Usage{InputTokens: 5}, MessageID: "msg_s", Model: "m", Subagent: true}},
		{"assistant with id and model", `{"type":"assistant","message":{"id":"msg_1","model":"claude-sonnet-5-5","usage":{"output_tokens":2}}}`, true,
			Event{Kind: EventUsage, Usage: Usage{OutputTokens: 2}, MessageID: "msg_1", Model: "claude-sonnet-5-5"}},
		{"rate limit without info", `{"type":"rate_limit_event"}`, false, Event{}},
		{"rate limit without type", `{"type":"rate_limit_event","rate_limit_info":{"status":"allowed"}}`, false, Event{}},
		{"assistant without usage", `{"type":"assistant","message":{"content":[]}}`, false, Event{}},
		{"assistant message is a string", `{"type":"assistant","message":"x"}`, false, Event{}},
		{"assistant bad token type", `{"type":"assistant","message":{"usage":{"input_tokens":"x"}}}`, false, Event{}},
		{"assistant zero usage", `{"type":"assistant","message":{"usage":{"input_tokens":0,"output_tokens":0,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}`, false, Event{}},
		{"assistant null usage", `{"type":"assistant","message":{"usage":null}}`, false, Event{}},
		{"result success", `{"type":"result","subtype":"success","session_id":"s1","is_error":false,"result":"ok","stop_reason":"end_turn","total_cost_usd":1.5,"num_turns":3,"usage":{"input_tokens":1,"output_tokens":2,"cache_read_input_tokens":3,"cache_creation_input_tokens":4}}`, true,
			Event{Kind: EventResult, SessionID: "s1", Result: &ResultMessage{
				Subtype: "success", Text: "ok", StopReason: "end_turn", TotalCostUSD: 1.5, HasCost: true, NumTurns: 3, Usage: Usage{1, 2, 3, 4}}}},
		{"result with zero cost", `{"type":"result","subtype":"success","total_cost_usd":0}`, true,
			Event{Kind: EventResult, Result: &ResultMessage{Subtype: "success", HasCost: true}}},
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

func TestParseRealRateLimit(t *testing.T) {
	line := `{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","resetsAt":1797249600,"rateLimitType":"seven_day","overageStatus":"rejected","isUsingOverage":false,"unifiedWindows":{"seven_day":{"utilization":0.24,"resetsAt":1797249600,"status":"allowed"}}},"session_id":"s"}`
	ev, ok := ParseLine([]byte(line))
	if !ok || ev.Kind != EventRateLimit || ev.SessionID != "s" {
		t.Fatalf("event = %+v, ok = %v", ev, ok)
	}
	rl := ev.RateLimit
	if rl.Type != "seven_day" || rl.Status != "allowed" || rl.Utilization == nil || *rl.Utilization != 0.24 {
		t.Fatalf("rate limit = %+v", rl)
	}
	if rl.ResetsAt == nil || rl.ResetsAt.Unix() != 1797249600 {
		t.Fatalf("resets at = %v", rl.ResetsAt)
	}
}

func TestParseRateLimitSeveralWindows(t *testing.T) {
	line := `{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","rateLimitType":"seven_day","unifiedWindows":{` +
		`"seven_day":{"utilization":0.24,"resetsAt":1797249600,"status":"allowed"},` +
		`"five_hour":{"utilization":0.5,"resetsAt":1797000000,"status":"allowed_warning"},` +
		`"seven_day_opus":{"utilization":0.1,"resetsAt":1797249600},` +
		`"Bad Name":{"utilization":0.9,"status":"allowed"},` +
		`"empty":{}}}}`
	ev, ok := ParseLine([]byte(line))
	if !ok {
		t.Fatal("not parsed")
	}
	var names []string
	for _, l := range ev.Limits() {
		names = append(names, l.Type)
	}
	if !reflect.DeepEqual(names, []string{"seven_day", "five_hour", "seven_day_opus"}) {
		t.Fatalf("windows = %v", names)
	}
	five := ev.OtherLimits[0]
	if five.Status != "allowed_warning" || five.Utilization == nil || *five.Utilization != 0.5 || five.ResetsAt == nil {
		t.Fatalf("five_hour = %+v", five)
	}
}

func TestParseRateLimitBoundsUntrustedValues(t *testing.T) {
	parse := func(info string) (*RateLimit, bool) {
		ev, ok := ParseLine([]byte(`{"type":"rate_limit_event","rate_limit_info":` + info + `}`))
		return ev.RateLimit, ok
	}
	for _, name := range []string{`""`, `"Seven Day"`, `"a-b"`, `"<script>"`, `"` + strings.Repeat("a", 33) + `"`} {
		if _, ok := parse(`{"status":"allowed","rateLimitType":` + name + `}`); ok {
			t.Errorf("window %s passed", name)
		}
	}
	if rl, ok := parse(`{"status":"Allowed!","rateLimitType":"seven_day"}`); !ok || rl.Status != "" {
		t.Errorf("odd status = %+v, %v", rl, ok)
	}
	if rl, _ := parse(`{"status":"allowed","rateLimitType":"seven_day","utilization":5}`); *rl.Utilization != 1 {
		t.Errorf("utilisation not clamped: %v", *rl.Utilization)
	}
	if rl, _ := parse(`{"status":"allowed","rateLimitType":"seven_day","utilization":-2}`); *rl.Utilization != 0 {
		t.Errorf("utilisation not clamped: %v", *rl.Utilization)
	}
	if rl, _ := parse(`{"status":"allowed","rateLimitType":"seven_day","resetsAt":1e300}`); rl.ResetsAt != nil {
		t.Errorf("absurd reset kept: %v", rl.ResetsAt)
	}
}

func TestParseRateLimitTopLevelUtilization(t *testing.T) {
	line := `{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","rateLimitType":"five_hour","utilization":1}}`
	ev, ok := ParseLine([]byte(line))
	if !ok || ev.RateLimit.Utilization == nil || *ev.RateLimit.Utilization != 1 || ev.RateLimit.ResetsAt != nil {
		t.Fatalf("event = %+v, ok = %v", ev.RateLimit, ok)
	}
}

func TestParseFixtures(t *testing.T) {
	tests := []struct {
		file  string
		kinds []EventKind
	}{
		{"normal.jsonl", []EventKind{EventStarted, EventUsage, EventUsage, EventResult}},
		{"garbage.jsonl", []EventKind{EventStarted, EventUsage, EventResult}},
		{"over_budget.jsonl", []EventKind{EventStarted, EventUsage}},
		{"error_result.jsonl", []EventKind{EventStarted, EventResult}},
		{"real_ok.jsonl", []EventKind{EventStarted, EventUsage, EventRateLimit, EventResult}},
		{"killed_repeated_ids.jsonl", []EventKind{EventStarted, EventUsage, EventUsage, EventUsage, EventUsage, EventUsage, EventRateLimit}},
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
