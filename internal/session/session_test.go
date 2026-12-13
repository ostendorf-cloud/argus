//go:build unix

package session

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fakeClaude writes a shell script that stands in for the claude binary.
// It records its arguments, its process id and its standard input, prints the fixture and
// then follows mode:
// "" exits 0, "exit3" exits 3, "sleep" waits, "ignore" waits and ignores SIGTERM.
func fakeClaude(t *testing.T, fixture, mode string) Spec {
	t.Helper()
	dir := t.TempDir()
	script := filepath.Join(dir, "claude")
	body := `#!/bin/sh
printf '%s\n' "$@" > "$ARGS_FILE"
echo $$ > "$PID_FILE"
cat > "$PROMPT_FILE"
[ -z "$ENV_FILE" ] || env > "$ENV_FILE"
cat "$FIXTURE"
case "$MODE" in
  exit3) exit 3 ;;
  sleep) sleep 30 ;;
  ignore) trap '' TERM; : > "$READY_FILE"; sleep 30 ;;
esac
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	abs, err := filepath.Abs(fixture)
	if err != nil {
		t.Fatal(err)
	}
	return Spec{
		WorkDir:    t.TempDir(),
		Prompt:     "do the thing",
		Model:      "sonnet",
		Effort:     "xhigh",
		ClaudePath: script,
		KillGrace:  300 * time.Millisecond,
		Env: map[string]string{
			"ARGS_FILE": filepath.Join(dir, "args"),
			"PID_FILE":  filepath.Join(dir, "pid"),
			// Created by mode "ignore" as soon as its TERM trap is installed.
			"READY_FILE":  filepath.Join(dir, "ready"),
			"PROMPT_FILE": filepath.Join(dir, "prompt"),
			"FIXTURE":     abs,
			"MODE":        mode,
		},
	}
}

func readPrompt(t *testing.T, s Spec) string {
	t.Helper()
	b, err := os.ReadFile(s.Env["PROMPT_FILE"])
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// writeFixture stores stream lines in a temporary fixture file.
func writeFixture(t *testing.T, lines ...string) string {
	t.Helper()
	fixture := filepath.Join(t.TempDir(), "stream.jsonl")
	if err := os.WriteFile(fixture, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return fixture
}

func readArgs(t *testing.T, s Spec) []string {
	t.Helper()
	b, err := os.ReadFile(s.Env["ARGS_FILE"])
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}

func run(t *testing.T, ctx context.Context, s Spec) (Result, []Event) {
	t.Helper()
	var evs []Event
	res, err := Run(ctx, s, func(e Event) { evs = append(evs, e) })
	if err != nil {
		t.Fatal(err)
	}
	return res, evs
}

func TestRunNormal(t *testing.T) {
	s := fakeClaude(t, "testdata/normal.jsonl", "")
	s.SettingsJSON = `{"permissions":{"allow":["Read"]}}`
	res, evs := run(t, context.Background(), s)

	if res.Stop != StopCompleted || res.IsError {
		t.Fatalf("stop = %s, is_error = %v", res.Stop, res.IsError)
	}
	if res.SessionID != "sess-123" || res.Text != "all done" || res.CostUSD != 0.0123 || res.CostKind != CostReported {
		t.Fatalf("result = %+v", res)
	}
	if want := (Usage{30, 12, 2200, 200}); res.Usage != want {
		t.Fatalf("usage = %+v, want %+v", res.Usage, want)
	}
	if res.ContextTokens != 1220 {
		t.Fatalf("context = %d, want 1220", res.ContextTokens)
	}
	if len(res.PermissionDenials) != 1 || res.PermissionDenials[0].ToolName != "Bash" {
		t.Fatalf("denials = %+v", res.PermissionDenials)
	}
	if res.ExitCode != 0 || res.WallTime <= 0 {
		t.Fatalf("exit = %d, wall = %v", res.ExitCode, res.WallTime)
	}
	if len(evs) != 4 || evs[0].Kind != EventStarted || evs[3].Kind != EventResult {
		t.Fatalf("events = %+v", evs)
	}

	args := strings.Join(readArgs(t, s), " ")
	want := "-p --output-format stream-json --verbose --model sonnet --effort xhigh --setting-sources user --permission-mode acceptEdits --permission-prompts none --settings " + s.SettingsJSON
	if args != want {
		t.Fatalf("args = %q\nwant   %q", args, want)
	}
	// The repository instructions travel as a file, after the setting sources.
	s.AppendSystemPromptFile = "/state/tmp/run.instructions.md"
	run(t, context.Background(), s)
	args = strings.Join(readArgs(t, s), " ")
	if want := "--permission-prompts none --append-system-prompt-file /state/tmp/run.instructions.md --settings "; !strings.Contains(args, want) {
		t.Fatalf("args = %q\nlack   %q", args, want)
	}
	// The skills directory of the run is a plugin directory, one flag for each.
	s.PluginDirs = []string{"/state/runskills/run-1"}
	run(t, context.Background(), s)
	args = strings.Join(readArgs(t, s), " ")
	if want := "--settings " + s.SettingsJSON + " --plugin-dir /state/runskills/run-1"; !strings.Contains(args, want) {
		t.Fatalf("args = %q\nlack   %q", args, want)
	}
	if got := readPrompt(t, s); got != "do the thing" {
		t.Fatalf("prompt on stdin = %q", got)
	}
	if entries, err := os.ReadDir(s.WorkDir); err != nil || len(entries) != 0 {
		t.Fatalf("work directory was written to: %v, %v", entries, err)
	}
}

func TestRunWithoutSettings(t *testing.T) {
	s := fakeClaude(t, "testdata/normal.jsonl", "")
	run(t, context.Background(), s)
	for _, a := range readArgs(t, s) {
		if a == "--settings" {
			t.Fatal("--settings passed without settings")
		}
	}
}

func TestRunBaseEnv(t *testing.T) {
	t.Setenv("SESSION_TEST_LEAK", "secret")
	envFile := filepath.Join(t.TempDir(), "env")

	s := fakeClaude(t, "testdata/normal.jsonl", "")
	s.Env["ENV_FILE"] = envFile
	run(t, context.Background(), s)
	if b, _ := os.ReadFile(envFile); !strings.Contains(string(b), "SESSION_TEST_LEAK=secret") {
		t.Fatal("without BaseEnv the process does not inherit the environment")
	}

	s = fakeClaude(t, "testdata/normal.jsonl", "")
	s.Env["ENV_FILE"] = envFile
	s.BaseEnv = []string{"PATH=" + os.Getenv("PATH"), "KEPT=yes"}
	if res, _ := run(t, context.Background(), s); res.Stop != StopCompleted {
		t.Fatalf("stop = %s", res.Stop)
	}
	b, _ := os.ReadFile(envFile)
	if env := string(b); strings.Contains(env, "SESSION_TEST_LEAK") || !strings.Contains(env, "KEPT=yes") || !strings.Contains(env, "MODE=") {
		t.Fatalf("environment = %q", env)
	}
}

func TestRunDashPrompt(t *testing.T) {
	s := fakeClaude(t, "testdata/normal.jsonl", "")
	s.Prompt = "--help\n- first step\n"
	res, _ := run(t, context.Background(), s)
	if res.Stop != StopCompleted {
		t.Fatalf("stop = %s", res.Stop)
	}
	if got := readPrompt(t, s); got != s.Prompt {
		t.Fatalf("prompt on stdin = %q", got)
	}
	for _, a := range readArgs(t, s) {
		if strings.Contains(a, "first step") {
			t.Fatalf("prompt in argv: %q", a)
		}
	}
}

func TestRunZeroUsageKeepsContext(t *testing.T) {
	s := fakeClaude(t, writeFixture(t,
		`{"type":"system","subtype":"init","session_id":"s"}`,
		`{"type":"assistant","session_id":"s","message":{"usage":{"input_tokens":10,"output_tokens":5,"cache_read_input_tokens":1000,"cache_creation_input_tokens":200}}}`,
		`{"type":"assistant","session_id":"s","message":{"usage":{"input_tokens":0,"output_tokens":0,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}`,
		`{"type":"result","subtype":"success","session_id":"s","result":"ok"}`,
	), "")
	res, evs := run(t, context.Background(), s)
	if res.Stop != StopCompleted || res.ContextTokens != 1210 || len(evs) != 3 {
		t.Fatalf("stop = %s, context = %d, events = %d", res.Stop, res.ContextTokens, len(evs))
	}
}

func TestRunPanicInCallbackKillsProcess(t *testing.T) {
	s := fakeClaude(t, "testdata/over_budget.jsonl", "ignore")
	func() {
		defer func() {
			if p := recover(); p != "boom" {
				t.Fatalf("recovered %v, want the panic of the callback", p)
			}
		}()
		_, _ = Run(context.Background(), s, func(Event) { panic("boom") })
		t.Fatal("Run returned")
	}()

	b, err := os.ReadFile(s.Env["PID_FILE"])
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	// The script ignores SIGTERM, so only a kill of the group ends it.
	deadline := time.Now().Add(5 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
			t.Fatalf("process %d still runs after the panic", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestRunResumeFlag(t *testing.T) {
	s := fakeClaude(t, "testdata/normal.jsonl", "")
	s.ResumeID = "sess-old"
	res, _ := run(t, context.Background(), s)
	if res.Stop != StopCompleted {
		t.Fatalf("stop = %s", res.Stop)
	}
	args := readArgs(t, s)
	n := len(args)
	if n < 2 || args[n-2] != "--resume" || args[n-1] != "sess-old" {
		t.Fatalf("args = %v", args)
	}
}

func TestRunTokenBudget(t *testing.T) {
	s := fakeClaude(t, "testdata/over_budget.jsonl", "ignore")
	s.MaxContextTokens = 150000
	start := time.Now()
	res, _ := run(t, context.Background(), s)
	if res.Stop != StopOverTokenBudget {
		t.Fatalf("stop = %s", res.Stop)
	}
	if res.ContextTokens != 155100 || res.SessionID != "sess-big" {
		t.Fatalf("result = %+v", res)
	}
	// The script ignores SIGTERM, so only SIGKILL after the grace period ends it.
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("took %v", d)
	}
}

func TestRunTokenBudgetNotExceeded(t *testing.T) {
	s := fakeClaude(t, "testdata/normal.jsonl", "")
	s.MaxContextTokens = 1220 // equal is allowed
	res, _ := run(t, context.Background(), s)
	if res.Stop != StopCompleted {
		t.Fatalf("stop = %s", res.Stop)
	}
}

func TestRunWallTime(t *testing.T) {
	s := fakeClaude(t, "testdata/over_budget.jsonl", "sleep")
	s.MaxWallTime = 300 * time.Millisecond
	start := time.Now()
	res, _ := run(t, context.Background(), s)
	if res.Stop != StopOverWallTime {
		t.Fatalf("stop = %s", res.Stop)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("took %v", d)
	}
}

func TestRunWallTimeKillsStubbornProcess(t *testing.T) {
	// A fresh script can take a second to start, for example while the system scans it. A
	// SIGTERM before the script installed its trap ends it at once and shows no grace
	// period. The ready file proves the trap was in place, and a run without it is not a
	// measurement: it is repeated with a fresh script.
	for attempt := 1; attempt <= 5; attempt++ {
		s := fakeClaude(t, "testdata/over_budget.jsonl", "ignore")
		s.MaxWallTime = 500 * time.Millisecond
		start := time.Now()
		res, _ := run(t, context.Background(), s)
		d := time.Since(start)
		if _, err := os.Stat(s.Env["READY_FILE"]); err != nil {
			t.Logf("attempt %d: the trap was not installed before the wall time, trying again", attempt)
			continue
		}
		if res.Stop != StopOverWallTime {
			t.Fatalf("stop = %s", res.Stop)
		}
		if d < 800*time.Millisecond || d > 10*time.Second {
			t.Fatalf("took %v, want SIGKILL after wall time plus grace", d)
		}
		return
	}
	t.Fatal("the script never installed its TERM trap before the wall time")
}

func TestRunContextCancel(t *testing.T) {
	s := fakeClaude(t, "testdata/over_budget.jsonl", "sleep")
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(300*time.Millisecond, cancel)
	res, _ := run(t, ctx, s)
	if res.Stop != StopCancelled {
		t.Fatalf("stop = %s", res.Stop)
	}
}

func TestRunCancelledBeforeStart(t *testing.T) {
	s := fakeClaude(t, "testdata/normal.jsonl", "")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, _ := run(t, ctx, s)
	if res.Stop != StopCancelled {
		t.Fatalf("stop = %s", res.Stop)
	}
	if _, err := os.Stat(s.Env["ARGS_FILE"]); err == nil {
		t.Fatal("process started")
	}
}

func TestRunGarbageLines(t *testing.T) {
	s := fakeClaude(t, "testdata/garbage.jsonl", "")
	res, evs := run(t, context.Background(), s)
	if res.Stop != StopCompleted || res.Text != "fine" || res.SessionID != "sess-9" {
		t.Fatalf("result = %+v", res)
	}
	// started, the subagent usage line and the result. The subagent has no main context.
	if len(evs) != 3 || !evs[1].Subagent || res.ContextTokens != 0 {
		t.Fatalf("events = %+v, context = %d", evs, res.ContextTokens)
	}
}

func TestRunNonZeroExit(t *testing.T) {
	s := fakeClaude(t, "testdata/over_budget.jsonl", "exit3")
	res, _ := run(t, context.Background(), s)
	if res.Stop != StopFailed || res.ExitCode != 3 {
		t.Fatalf("stop = %s, exit = %d", res.Stop, res.ExitCode)
	}
}

func TestRunErrorResult(t *testing.T) {
	s := fakeClaude(t, "testdata/error_result.jsonl", "")
	res, _ := run(t, context.Background(), s)
	if res.Stop != StopFailed || !res.IsError || res.Subtype != "error_during_execution" {
		t.Fatalf("result = %+v", res)
	}
}

func TestRunWithoutResultCountsEachMessageOnce(t *testing.T) {
	s := fakeClaude(t, "testdata/killed_repeated_ids.jsonl", "")
	// The subagent message has a context of 50003. Only the main thread counts.
	s.MaxContextTokens = 12000
	res, evs := run(t, context.Background(), s)
	if res.Stop != StopFailed {
		t.Fatalf("stop = %s", res.Stop)
	}
	// msg_A (latest line), msg_S1 of the subagent and msg_B (latest line), each once.
	if want := (Usage{7, 600, 71000, 1500}); res.Usage != want {
		t.Fatalf("usage = %+v, want %+v", res.Usage, want)
	}
	if res.ContextTokens != 11502 {
		t.Fatalf("context = %d, want the latest main thread message, 11502", res.ContextTokens)
	}
	if res.CostKind != CostEstimated || math.Abs(res.CostUSD-0.019114) > 1e-9 {
		t.Fatalf("cost = %v %v", res.CostKind, res.CostUSD)
	}
	if len(res.RateLimits) != 1 || res.RateLimits[0].Type != "seven_day" || res.RateLimits[0].Status != "allowed_warning" {
		t.Fatalf("rate limits = %+v", res.RateLimits)
	}
	// The running total after the first line of msg_A is partial, the second line replaces it.
	var outputs []int64
	for _, e := range evs {
		if e.Kind == EventUsage {
			outputs = append(outputs, e.Totals.Usage.OutputTokens)
		}
	}
	if want := []int64{8, 300, 400, 405, 600}; !reflect.DeepEqual(outputs, want) {
		t.Fatalf("running output tokens = %v, want %v", outputs, want)
	}
}

func TestRunResultIsAuthoritative(t *testing.T) {
	s := fakeClaude(t, "testdata/real_ok.jsonl", "")
	res, _ := run(t, context.Background(), s)
	if res.Stop != StopCompleted || res.CostKind != CostReported || res.CostUSD != 0.0418797 {
		t.Fatalf("result = %+v", res)
	}
	if want := (Usage{2, 4, 11837, 10163}); res.Usage != want {
		t.Fatalf("usage = %+v", res.Usage)
	}
	if len(res.RateLimits) != 1 || res.RateLimits[0].Utilization == nil || *res.RateLimits[0].Utilization != 0.24 {
		t.Fatalf("rate limits = %+v", res.RateLimits)
	}
}

func TestRunUnknownModelHasUnknownCost(t *testing.T) {
	s := fakeClaude(t, writeFixture(t,
		`{"type":"system","subtype":"init","session_id":"s"}`,
		`{"type":"assistant","session_id":"s","message":{"id":"m1","model":"claude-future-9","usage":{"input_tokens":10,"output_tokens":5}}}`,
	), "")
	res, _ := run(t, context.Background(), s)
	if res.CostKind != CostUnknown || res.CostUSD != 0 || res.Usage.OutputTokens != 5 {
		t.Fatalf("result = %+v", res)
	}
}

func TestRunReportsTheModelOfTheMainThread(t *testing.T) {
	s := fakeClaude(t, writeFixture(t,
		`{"type":"system","subtype":"init","session_id":"s"}`,
		`{"type":"assistant","session_id":"s","message":{"id":"m1","model":"claude-opus-5-5","usage":{"input_tokens":10,"output_tokens":5}}}`,
		`{"type":"assistant","session_id":"s","parent_tool_use_id":"t1","message":{"id":"m2","model":"claude-haiku-5-5","usage":{"input_tokens":1,"output_tokens":1}}}`,
	), "")
	res, _ := run(t, context.Background(), s)
	if res.Model != "claude-opus-5-5" {
		t.Fatalf("model = %q, want the one of the main thread", res.Model)
	}
}

func TestBuildArgsLeavesOutEmptyModelAndEffort(t *testing.T) {
	args := strings.Join(buildArgs(Spec{}), " ")
	if strings.Contains(args, "--model") || strings.Contains(args, "--effort") {
		t.Fatalf("args = %q", args)
	}
	args = strings.Join(buildArgs(Spec{Model: "opus", Effort: "max"}), " ")
	if !strings.Contains(args, "--model opus --effort max") {
		t.Fatalf("args = %q", args)
	}
}

func TestRunNoResultLine(t *testing.T) {
	s := fakeClaude(t, "testdata/over_budget.jsonl", "")
	res, _ := run(t, context.Background(), s)
	if res.Stop != StopFailed {
		t.Fatalf("stop = %s", res.Stop)
	}
}

func TestRunHugeLine(t *testing.T) {
	huge := strings.Repeat("x", 2<<20)
	lines := []any{
		map[string]any{"type": "system", "subtype": "init", "session_id": "sess-huge"},
		map[string]any{"type": "assistant", "session_id": "sess-huge", "parent_tool_use_id": nil,
			"message": map[string]any{"content": []any{map[string]any{"type": "text", "text": huge}},
				"usage": map[string]any{"input_tokens": 7}}},
		map[string]any{"type": "result", "subtype": "success", "session_id": "sess-huge", "result": huge},
	}
	var sb strings.Builder
	for _, l := range lines {
		b, err := json.Marshal(l)
		if err != nil {
			t.Fatal(err)
		}
		sb.Write(b)
		sb.WriteByte('\n')
	}
	s := fakeClaude(t, writeFixture(t, strings.TrimSuffix(sb.String(), "\n")), "")
	res, evs := run(t, context.Background(), s)
	if res.Stop != StopCompleted || len(res.Text) != len(huge) || res.ContextTokens != 7 || len(evs) != 3 {
		t.Fatalf("stop = %s, text = %d, ctx = %d, events = %d", res.Stop, len(res.Text), res.ContextTokens, len(evs))
	}
}

func TestRunStartErrors(t *testing.T) {
	good := fakeClaude(t, "testdata/normal.jsonl", "")
	tests := map[string]func(*Spec){
		"no workdir":     func(s *Spec) { s.WorkDir = "" },
		"missing dir":    func(s *Spec) { s.WorkDir = filepath.Join(s.WorkDir, "nope") },
		"empty prompt":   func(s *Spec) { s.Prompt = " " },
		"bad settings":   func(s *Spec) { s.SettingsJSON = "{" },
		"missing claude": func(s *Spec) { s.ClaudePath = filepath.Join(s.WorkDir, "absent") },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			s := good
			mutate(&s)
			if _, err := Run(context.Background(), s, nil); err == nil {
				t.Fatal("want error")
			}
		})
	}
}
