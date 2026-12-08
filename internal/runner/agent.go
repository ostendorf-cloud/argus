package runner

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ostendorf-cloud/argus/internal/api"
)

// Files the agent CLI writes into ARGUS_OUT and the runner reads after the session.
const (
	outDirName   = ".argus"
	questionFile = "question.md"
	reportFile   = "report.json"
)

// Verdicts of a review.
const (
	verdictApprove = "approve"
	verdictRework  = "rework"
)

// defaultMaxChangedLines is the size limit of a slice when the session names none. It is
// the default limit of a work item.
const defaultMaxChangedLines = 5000

const agentUsage = `usage:
  argus ask "<question>"
  argus report --summary "<text>" [--verdict approve|rework] [--finding "<text>"]... [--plan <file>]`

// usageError is a wrong call. The usage text follows its message.
type usageError string

func (e usageError) Error() string { return string(e) }

// AgentCLI is the command `argus` inside a session. It returns the exit code.
func AgentCLI(args []string, stdout, stderr io.Writer) int {
	err := agentCLI(args, stdout)
	if err == nil {
		return 0
	}
	_, _ = fmt.Fprintln(stderr, "argus:", err)
	var ue usageError
	if errors.As(err, &ue) {
		_, _ = fmt.Fprintln(stderr, agentUsage)
	}
	return 1
}

func agentCLI(args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return usageError("no command")
	}
	switch args[0] {
	case "ask":
		question := strings.TrimSpace(strings.Join(args[1:], " "))
		if question == "" {
			return usageError("the question is empty")
		}
		if err := writeOut(questionFile, []byte(question+"\n")); err != nil {
			return err
		}
		_, _ = fmt.Fprintln(stdout, "Question stored. Stop now. The owner will answer.")
		return nil
	case "report":
		var res api.RunResult
		fs := flag.NewFlagSet("argus report", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		fs.StringVar(&res.Summary, "summary", "", "what was done")
		fs.StringVar(&res.Verdict, "verdict", "", "approve or rework")
		fs.Func("finding", "one finding, repeatable", func(v string) error {
			res.Findings = append(res.Findings, v)
			return nil
		})
		var planFile string
		fs.StringVar(&planFile, "plan", "", "the file with the plan of a plan step")
		if err := fs.Parse(args[1:]); err != nil {
			return usageError(err.Error())
		}
		if fs.NArg() > 0 {
			return usageError(fmt.Sprintf("unexpected argument %q", fs.Arg(0)))
		}
		if strings.TrimSpace(res.Summary) == "" {
			return usageError("--summary is required")
		}
		if res.Verdict != "" && !validVerdict(res.Verdict) {
			return usageError(fmt.Sprintf("verdict %q is not approve or rework", res.Verdict))
		}
		if planFile != "" {
			p, err := readPlanFile(planFile)
			if err != nil {
				return err
			}
			res.Plan = &p
		}
		b, err := json.Marshal(res)
		if err != nil {
			return err
		}
		if err := writeOut(reportFile, b); err != nil {
			return err
		}
		_, _ = fmt.Fprintln(stdout, "Report stored. End your work now with a short final message.")
		return nil
	}
	return usageError(fmt.Sprintf("unknown command %q", args[0]))
}

// readPlanFile reads and checks the plan file of a plan step. A plan that breaks a rule is an
// error, so the session fixes the file in the same run.
func readPlanFile(name string) (api.Plan, error) {
	var p api.Plan
	f, err := os.Open(name)
	if err != nil {
		return p, fmt.Errorf("read the plan: %w", err)
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, api.MaxPlanBytes+1))
	if err != nil {
		return p, fmt.Errorf("read the plan: %w", err)
	}
	if len(b) > api.MaxPlanBytes {
		return p, fmt.Errorf("the plan file is larger than %d bytes", api.MaxPlanBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return api.Plan{}, fmt.Errorf("the plan file is not a valid plan: %w", err)
	}
	if dec.More() {
		return api.Plan{}, errors.New("the plan file holds more than one JSON value")
	}
	maxLines := defaultMaxChangedLines
	if v, err := strconv.Atoi(os.Getenv("ARGUS_MAX_CHANGED_LINES")); err == nil && v > 0 {
		maxLines = v
	}
	if err := p.Validate(maxLines); err != nil {
		return api.Plan{}, fmt.Errorf("the plan is invalid: %w", err)
	}
	return p, nil
}

func validVerdict(v string) bool { return v == verdictApprove || v == verdictRework }

func writeOut(name string, data []byte) error {
	dir := os.Getenv("ARGUS_OUT")
	if dir == "" {
		return errors.New("ARGUS_OUT is not set. This command only works inside an Argus session")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, name), data, 0o644)
}
