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
	// questionJSONFile holds a question with options: a questionAsked.
	questionJSONFile = "question.json"
	reportFile       = "report.json"
)

// questionAsked is the content of question.json.
type questionAsked struct {
	Question  string   `json:"question"`
	Options   []string `json:"options,omitempty"`
	Recommend int      `json:"recommend,omitempty"`
}

// parseAsk reads the words after `argus ask`. Flag parsing is off for the command, so a
// question may start with a dash. Only --option and --recommend are read, each as a flag
// with a value ("--option x" or "--option=x"), and "--" ends the flags. Every other word
// belongs to the question. The options are checked and cleaned.
func parseAsk(args []string) (questionAsked, error) {
	var q questionAsked
	var words []string
	flagsDone := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		name, value, hasValue := strings.Cut(a, "=")
		if flagsDone || (name != "--option" && name != "--recommend") {
			if a == "--" && !flagsDone {
				flagsDone = true
				continue
			}
			words = append(words, a)
			continue
		}
		if !hasValue {
			if i+1 >= len(args) {
				return q, usageError(name + " needs a value")
			}
			i++
			value = args[i]
		}
		if name == "--option" {
			q.Options = append(q.Options, value)
			continue
		}
		n, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil {
			return q, usageError(fmt.Sprintf("--recommend needs the number of an option, got %q", value))
		}
		q.Recommend = n
	}
	q.Question = strings.TrimSpace(strings.Join(words, " "))
	var err error
	if q.Options, q.Recommend, err = api.CleanOptions(q.Options, q.Recommend); err != nil {
		return q, usageError(err.Error())
	}
	return q, nil
}

// Verdicts of a review.
const (
	verdictApprove = "approve"
	verdictRework  = "rework"
)

// defaultMaxChangedLines is the size limit of a slice when the session names none. It is
// the default limit of a work item.
const defaultMaxChangedLines = 5000

const agentUsage = `usage:
  argus ask "<question>" [--option "<label>"]... [--recommend <n>]
  argus report --summary "<text>" [--verdict approve|rework] [--finding "<text>"]... [--plan <file>] [--learnings <file>]`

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
		q, err := parseAsk(args[1:])
		if err != nil {
			return err
		}
		if q.Question == "" {
			return usageError("the question is empty")
		}
		// The plain form stays what it was: question.md holds the question. A question with
		// options goes to question.json. A later ask replaces the earlier one, so the other
		// file goes away.
		name, stale, data := questionFile, questionJSONFile, []byte(q.Question+"\n")
		if len(q.Options) > 0 {
			name, stale = questionJSONFile, questionFile
			if data, err = json.Marshal(q); err != nil {
				return err
			}
		}
		if err := writeOut(name, data); err != nil {
			return err
		}
		if err := removeOut(stale); err != nil {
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
		var planFile, learningsFile string
		fs.StringVar(&planFile, "plan", "", "the file with the plan of a plan step")
		fs.StringVar(&learningsFile, "learnings", "", "the file with the proposals of a learnings step")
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
		if learningsFile != "" {
			l, err := readLearningsFile(learningsFile)
			if err != nil {
				return err
			}
			res.Learnings = &l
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

// readLearningsFile reads and checks the proposals file of a learnings step. A file that breaks
// a rule is an error, so the session fixes it in the same run.
func readLearningsFile(name string) (api.Learnings, error) {
	var l api.Learnings
	f, err := os.Open(name)
	if err != nil {
		return l, fmt.Errorf("read the learnings: %w", err)
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, api.MaxPlanBytes+1))
	if err != nil {
		return l, fmt.Errorf("read the learnings: %w", err)
	}
	if len(b) > api.MaxPlanBytes {
		return l, fmt.Errorf("the learnings file is larger than %d bytes", api.MaxPlanBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&l); err != nil {
		return api.Learnings{}, fmt.Errorf("the learnings file is not valid: %w", err)
	}
	if dec.More() {
		return api.Learnings{}, errors.New("the learnings file holds more than one JSON value")
	}
	if err := l.Validate(); err != nil {
		return api.Learnings{}, fmt.Errorf("the learnings are invalid: %w", err)
	}
	return l, nil
}

func validVerdict(v string) bool { return v == verdictApprove || v == verdictRework }

func removeOut(name string) error {
	dir := os.Getenv("ARGUS_OUT")
	if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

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
