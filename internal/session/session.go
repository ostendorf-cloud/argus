// Package session runs one agent session of the runner: it starts `claude -p`, reads the
// stream, enforces the context and wall time budgets and reports the outcome.
package session

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"
)

// StopReason says why a session ended.
type StopReason string

const (
	StopCompleted       StopReason = "completed"
	StopFailed          StopReason = "failed"
	StopOverTokenBudget StopReason = "over_token_budget"
	StopOverWallTime    StopReason = "over_wall_time"
	StopCancelled       StopReason = "cancelled"
)

const (
	defaultBinary    = "claude"
	defaultKillGrace = 10 * time.Second
	// maxLineBytes bounds memory for one stream line. Longer lines are skipped.
	maxLineBytes = 64 << 20
	// drainWait is how long Run waits for the last lines after the process exited.
	drainWait  = 2 * time.Second
	stderrTail = 8 << 10
)

// Spec describes one session.
type Spec struct {
	// WorkDir is the worktree the session runs in. It must exist.
	WorkDir string
	// Prompt is the brief. The process reads it from standard input.
	Prompt string
	// Model is passed to --model. Empty leaves the flag out.
	Model string
	// Effort is passed to --effort (low, medium, high, xhigh or max). Empty leaves the flag
	// out. The variable CLAUDE_CODE_EFFORT_LEVEL would override the flag, so the runner does
	// not pass it on to a session.
	Effort string
	// SettingsJSON is passed to --settings. Empty leaves the flag out. Nothing is written
	// into WorkDir. The session reads settings from the configuration directory and from
	// this flag only (--setting-sources user): no settings file, hook or skill of WorkDir
	// takes effect, and neither does its CLAUDE.md or AGENTS.md. Those instructions come
	// through AppendSystemPromptFile.
	SettingsJSON string
	// AppendSystemPromptFile is passed to --append-system-prompt-file. Empty leaves the flag
	// out. It carries the instructions of the repository, which the CLI does not load from
	// WorkDir with the setting source user.
	AppendSystemPromptFile string
	// PluginDirs are passed to --plugin-dir, one flag each. A plugin directory carries the
	// skills of the run, which the CLI loads as <plugin>:<skill>.
	PluginDirs []string
	// ResumeID continues an earlier session when set.
	ResumeID string
	// MaxContextTokens stops the session when the context grows beyond it. Zero means no limit.
	MaxContextTokens int64
	// MaxWallTime stops the session after this time. Zero means no limit.
	MaxWallTime time.Duration
	// ClaudePath is the binary. Empty means `claude` from PATH.
	ClaudePath string
	// BaseEnv is the environment the process starts from, as "NAME=value". Nil means the
	// environment of this process.
	BaseEnv []string
	// Env is added to the environment of the process.
	Env map[string]string
	// KillGrace is the time between SIGTERM and SIGKILL. Zero means 10 seconds.
	KillGrace time.Duration
}

// Result is the outcome of one session.
type Result struct {
	SessionID string
	// Text is the final answer. Empty when the stream had no result line.
	Text    string
	IsError bool
	// Subtype is the subtype of the result line, such as "success".
	Subtype string
	// CostUSD is total_cost_usd of the result line (CostReported). Without one it is
	// estimated from the tokens (CostEstimated), or zero when the model has no price
	// (CostUnknown).
	CostUSD  float64
	CostKind CostKind
	// Usage comes from the result line. Without one, for example after a kill, it is the
	// sum over the messages seen, each counted once.
	Usage             Usage
	PermissionDenials []PermissionDenial
	// RateLimits is the last state seen per subscription limit window.
	RateLimits []RateLimit
	// ContextTokens is the context size of the last assistant message of the main thread.
	ContextTokens int64
	// Model is the model id of the last main thread message, empty when none came.
	Model    string
	WallTime time.Duration
	Stop     StopReason
	// ExitCode is -1 when the process was killed by a signal or did not start.
	ExitCode int
	// Stderr is the tail of the standard error output, for diagnosis.
	Stderr string
}

// Run executes one session and blocks until it ends. It returns an error only when the
// session could not start. A failed or stopped session is a Result with the matching Stop.
// onEvent runs on the calling goroutine and may be nil.
func Run(ctx context.Context, spec Spec, onEvent func(Event)) (Result, error) {
	if onEvent == nil {
		onEvent = func(Event) {}
	}
	if err := validate(spec); err != nil {
		return Result{}, err
	}
	if ctx.Err() != nil {
		return Result{Stop: StopCancelled, ExitCode: -1}, nil
	}

	cmd := exec.Command(binary(spec), buildArgs(spec)...)
	cmd.Dir = spec.WorkDir
	// The prompt goes through stdin, so it never shows in the process list and may start
	// with a dash.
	cmd.Stdin = strings.NewReader(spec.Prompt)
	cmd.Env = os.Environ()
	if spec.BaseEnv != nil {
		cmd.Env = append([]string{}, spec.BaseEnv...)
	}
	for _, k := range sortedKeys(spec.Env) {
		cmd.Env = append(cmd.Env, k+"="+spec.Env[k])
	}
	setProcessGroup(cmd)

	// An os.File as stdout means exec starts no copy goroutine, so Wait never blocks on a
	// helper process that still holds the pipe.
	pr, pw, err := os.Pipe()
	if err != nil {
		return Result{}, err
	}
	// Close errors on the pipe carry no information the caller can act on.
	defer func() { _ = pr.Close() }()
	cmd.Stdout = pw
	stderr := &tailBuffer{max: stderrTail}
	cmd.Stderr = stderr
	// A helper that holds stderr open, or a child that never reads stdin, must not block Wait.
	cmd.WaitDelay = 2 * time.Second

	start := time.Now()
	if err := cmd.Start(); err != nil {
		_ = pw.Close()
		return Result{}, fmt.Errorf("start %s: %w", cmd.Path, err)
	}
	_ = pw.Close()

	// A panic in onEvent must not leave the session running without a supervisor. The
	// panic itself continues to the caller.
	finished := false
	defer func() {
		if !finished {
			signalGroup(cmd, true)
		}
	}()

	exitCh := make(chan error, 1)
	go func() { exitCh <- cmd.Wait() }()

	events := make(chan Event, 64)
	quit := make(chan struct{})
	defer close(quit)
	go readEvents(pr, events, quit)

	var (
		res        = Result{SessionID: spec.ResumeID, ExitCode: -1}
		stop       StopReason
		gotResult  bool
		exitErr    error
		graceTimer *time.Timer
		graceC     <-chan time.Time
		wallC      <-chan time.Time
		ctxDone    = ctx.Done()
		grace      = spec.KillGrace
	)
	if grace <= 0 {
		grace = defaultKillGrace
	}
	if spec.MaxWallTime > 0 {
		t := time.NewTimer(spec.MaxWallTime)
		defer t.Stop()
		wallC = t.C
	}
	defer func() {
		if graceTimer != nil {
			graceTimer.Stop()
		}
	}()

	terminate := func(why StopReason) {
		if stop != "" {
			return
		}
		stop = why
		signalGroup(cmd, false)
		graceTimer = time.NewTimer(grace)
		graceC = graceTimer.C
	}

	var (
		sum       tally
		rateIndex = map[string]int{}
	)
	handle := func(ev Event) {
		switch ev.Kind {
		case EventUsage:
			sum.add(ev)
			t := sum.totals()
			ev.Totals = &t
		case EventResult:
			t := resultTotals(ev.Result, sum.totals())
			ev.Totals = &t
		}
		onEvent(ev)
		switch ev.Kind {
		case EventStarted:
			res.SessionID = ev.SessionID
		case EventUsage:
			res.Usage, res.CostUSD, res.CostKind = ev.Totals.Usage, ev.Totals.CostUSD, ev.Totals.CostKind
			// Only the main thread counts toward the context limit. A subagent has a context
			// of its own, and the sum over messages is not a context size.
			if ev.Subagent {
				return
			}
			res.ContextTokens = ev.Usage.ContextTokens()
			if ev.Model != "" {
				res.Model = ev.Model
			}
			if spec.MaxContextTokens > 0 && res.ContextTokens > spec.MaxContextTokens {
				terminate(StopOverTokenBudget)
			}
		case EventRateLimit:
			for _, l := range ev.Limits() {
				if i, ok := rateIndex[l.Type]; ok {
					res.RateLimits[i] = l
				} else {
					rateIndex[l.Type] = len(res.RateLimits)
					res.RateLimits = append(res.RateLimits, l)
				}
			}
		case EventResult:
			gotResult = true
			r := ev.Result
			if ev.SessionID != "" {
				res.SessionID = ev.SessionID
			}
			res.Text, res.IsError, res.Subtype = r.Text, r.IsError, r.Subtype
			res.Usage, res.CostUSD, res.CostKind = ev.Totals.Usage, ev.Totals.CostUSD, ev.Totals.CostKind
			res.PermissionDenials = r.PermissionDenials
		}
	}

loop:
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			handle(ev)
		case exitErr = <-exitCh:
			break loop
		case <-ctxDone:
			ctxDone = nil
			terminate(StopCancelled)
		case <-wallC:
			wallC = nil
			terminate(StopOverWallTime)
		case <-graceC:
			graceC = nil
			signalGroup(cmd, true)
		}
	}

	// The process is gone. Collect lines still in the pipe, but do not wait for a stray
	// helper that kept the pipe open.
	if events != nil {
		drain := time.NewTimer(drainWait)
	drain:
		for {
			select {
			case ev, ok := <-events:
				if !ok {
					break drain
				}
				handle(ev)
			case <-drain.C:
				_ = pr.Close()
				break drain
			}
		}
		drain.Stop()
	}
	// A helper may outlive the child. Kill what is left of the group.
	signalGroup(cmd, true)
	finished = true

	res.WallTime = time.Since(start)
	res.Stderr = stderr.String()
	if cmd.ProcessState != nil && cmd.ProcessState.Exited() {
		res.ExitCode = cmd.ProcessState.ExitCode()
	}
	switch {
	case stop != "":
		res.Stop = stop
	case exitErr == nil && gotResult && !res.IsError:
		res.Stop = StopCompleted
	default:
		res.Stop = StopFailed
	}
	return res, nil
}

// resultTotals takes the totals from the result line, which is authoritative. A result line
// without usage or without a cost falls back to what the messages added up to.
func resultTotals(r *ResultMessage, seen Totals) Totals {
	out := Totals{Usage: r.Usage, CostUSD: r.TotalCostUSD, CostKind: CostReported}
	if r.Usage == (Usage{}) {
		out.Usage = seen.Usage
	}
	if !r.HasCost {
		out.CostUSD, out.CostKind = seen.CostUSD, seen.CostKind
	}
	return out
}

func validate(s Spec) error {
	switch {
	case s.WorkDir == "":
		return errors.New("session: WorkDir is empty")
	case strings.TrimSpace(s.Prompt) == "":
		return errors.New("session: Prompt is empty")
	case s.SettingsJSON != "" && !json.Valid([]byte(s.SettingsJSON)):
		return errors.New("session: SettingsJSON is not valid JSON")
	}
	if fi, err := os.Stat(s.WorkDir); err != nil || !fi.IsDir() {
		return fmt.Errorf("session: WorkDir %q is not a directory", s.WorkDir)
	}
	return nil
}

func binary(s Spec) string {
	if s.ClaudePath != "" {
		return s.ClaudePath
	}
	return defaultBinary
}

// buildArgs lists the flags verified against `claude --help` (2.1.332) and the headless docs.
// Without a prompt argument `claude -p` takes the prompt from stdin. acceptEdits allows file
// edits in the work directory, and with no one to prompt everything else that would ask is
// denied.
func buildArgs(s Spec) []string {
	args := []string{
		"-p",
		"--output-format", "stream-json",
		"--verbose",
	}
	if s.Model != "" {
		args = append(args, "--model", s.Model)
	}
	if s.Effort != "" {
		args = append(args, "--effort", s.Effort)
	}
	args = append(args,
		"--setting-sources", "user",
		"--permission-mode", "acceptEdits",
		"--permission-prompts", "none",
	)
	if s.AppendSystemPromptFile != "" {
		args = append(args, "--append-system-prompt-file", s.AppendSystemPromptFile)
	}
	if s.SettingsJSON != "" {
		args = append(args, "--settings", s.SettingsJSON)
	}
	for _, dir := range s.PluginDirs {
		args = append(args, "--plugin-dir", dir)
	}
	if s.ResumeID != "" {
		args = append(args, "--resume", s.ResumeID)
	}
	return args
}

// readEvents parses the stream and sends known events. It closes out at EOF.
// quit releases the goroutine when the consumer is gone.
func readEvents(r io.Reader, out chan<- Event, quit <-chan struct{}) {
	defer close(out)
	br := bufio.NewReaderSize(r, 256<<10)
	var buf []byte
	tooLong := false
	for {
		chunk, err := br.ReadSlice('\n')
		if !tooLong {
			buf = append(buf, chunk...)
			if len(buf) > maxLineBytes {
				tooLong = true
				buf = nil
			}
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if !tooLong && len(bytes.TrimSpace(buf)) > 0 {
			if ev, ok := ParseLine(buf); ok {
				select {
				case out <- ev:
				case <-quit:
					return
				}
			}
		}
		buf, tooLong = buf[:0], false
		if err != nil {
			return
		}
	}
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// tailBuffer keeps the last max bytes written to it.
type tailBuffer struct {
	max int
	buf []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if len(t.buf) > t.max {
		t.buf = t.buf[len(t.buf)-t.max:]
	}
	return len(p), nil
}

func (t *tailBuffer) String() string { return string(t.buf) }
