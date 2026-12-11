package precheck

import (
	"fmt"
	"path"
	"regexp"
	"strings"

	"github.com/ostendorf-cloud/argus/internal/core"
)

// Check names used in findings.
const (
	CheckSize        = "size"
	CheckScope       = "scope"
	CheckSuppression = "suppression"
	CheckTests       = "tests"
	CheckWorkflow    = "workflow"
)

// Severity decides whether a finding turns the gate red.
type Severity string

const (
	// SeverityRed fails the gate.
	SeverityRed Severity = "red"
	// SeverityWarn is passed on to the review agent and does not fail the gate.
	SeverityWarn Severity = "warn"
	// SeverityInfo tells the reviewer about an exemption. It does not fail the gate.
	SeverityInfo Severity = "info"
)

// Finding is one result of a check. File is empty and Line is zero when it does not apply.
type Finding struct {
	Check    string
	Severity Severity
	File     string
	Line     int
	Message  string
}

// Plan is what the checks compare the diff with.
type Plan struct {
	// Paths are the planned paths: a file or a directory prefix. Empty means unknown and skips the scope check.
	Paths []string
	// Generated are path prefixes of generated output the plan declares. Only files under them
	// are exempt from the size limit and from the tests-touched check. The scope check still applies.
	// A marker or a file name in the diff never proves that a file is generated.
	Generated []string
	Limits    core.Limits
}

// Report is the result of all checks.
type Report struct {
	Gate     core.Gate
	Findings []Finding
	// Reason says why the gate is unavailable. It is empty otherwise.
	Reason string
}

// CheckRaw parses raw and runs Check. A diff that does not parse gives GateUnavailable, never green.
func CheckRaw(raw string, plan Plan) Report {
	d, err := Parse(raw)
	if err != nil {
		return Report{Gate: core.GateUnavailable, Reason: "diff not parsable: " + err.Error()}
	}
	return Check(d, plan)
}

// Check runs all pre-checks. The order of findings is stable: by check, then by file order.
func Check(diff Diff, plan Plan) Report {
	if len(diff.Files) == 0 {
		return Report{Gate: core.GateUnavailable, Reason: "diff contains no files"}
	}
	var fs []Finding
	gen := generatedPrefixes(plan.Generated)
	fs = append(fs, checkSize(diff, plan.Limits, normalizePaths(plan.Paths), gen)...)
	fs = append(fs, checkScope(diff, plan.Paths)...)
	fs = append(fs, checkSuppression(diff)...)
	fs = append(fs, checkTests(diff, gen)...)
	fs = append(fs, checkWorkflow(diff)...)

	gate := core.GateGreen
	for _, f := range fs {
		if f.Severity == SeverityRed {
			gate = core.GateRed
			break
		}
	}
	return Report{Gate: gate, Findings: fs}
}

// --- size -------------------------------------------------------------

// lockManifests maps a lock file name to the manifest that justifies it.
var lockManifests = map[string]string{
	"go.sum":            "go.mod",
	"package-lock.json": "package.json",
	"pnpm-lock.yaml":    "package.json",
	"yarn.lock":         "package.json",
}

// isGenerated reports whether the plan declares the file as generated output.
// Nothing in the diff itself, neither a marker nor a name, can claim this.
func isGenerated(f File, generated []string) bool {
	return inScope(f.Path(), generated)
}

// generatedPrefixes cleans the declared prefixes. "." is dropped, it would exempt the whole repository.
func generatedPrefixes(declared []string) []string {
	var out []string
	for _, p := range normalizePaths(declared) {
		if p != "." {
			out = append(out, p)
		}
	}
	return out
}

// isLockExempt reports whether p is a lock file whose manifest is in scope or changed in the diff.
func isLockExempt(p string, changed map[string]bool, planned []string) bool {
	m, ok := lockManifests[path.Base(p)]
	if !ok {
		return false
	}
	manifest := path.Join(path.Dir(p), m)
	return inScope(manifest, planned) || changed[manifest]
}

// changedPaths is the set of paths the diff changes, one entry per file. A lookup in it keeps
// the lock file check linear in the number of files.
func changedPaths(d Diff) map[string]bool {
	set := make(map[string]bool, len(d.Files))
	for _, f := range d.Files {
		set[f.Path()] = true
	}
	return set
}

func normalizePaths(planned []string) []string {
	var norm []string
	for _, p := range planned {
		p = strings.TrimSpace(p)
		if p != "" {
			norm = append(norm, path.Clean(p))
		}
	}
	return norm
}

// checkSize counts changed lines. Declared generated files and lock files with their manifest
// are exempt. Each exempt file is listed as an informational finding so the reviewer sees it.
func checkSize(d Diff, lim core.Limits, planned, generated []string) []Finding {
	var out, info []Finding
	changed := changedPaths(d)
	n := 0
	for _, f := range d.Files {
		lines := len(f.Added) + len(f.Removed)
		switch {
		case isGenerated(f, generated):
			info = append(info, Finding{
				Check: CheckSize, Severity: SeverityInfo, File: f.Path(),
				Message: fmt.Sprintf("%d changed lines exempt from the size limit: declared generated output", lines),
			})
		case isLockExempt(f.Path(), changed, planned):
			info = append(info, Finding{
				Check: CheckSize, Severity: SeverityInfo, File: f.Path(),
				Message: fmt.Sprintf("%d changed lines exempt from the size limit: lock file with its manifest", lines),
			})
		default:
			n += lines
		}
	}
	if lim.MaxChangedLines > 0 && n > lim.MaxChangedLines {
		out = append(out, Finding{
			Check:    CheckSize,
			Severity: SeverityRed,
			Message:  fmt.Sprintf("%d changed lines without exempt files, limit is %d", n, lim.MaxChangedLines),
		})
	}
	return append(out, info...)
}

// --- scope ------------------------------------------------------------

func checkScope(d Diff, planned []string) []Finding {
	norm := normalizePaths(planned)
	if len(norm) == 0 {
		return nil // plan does not name paths
	}
	var out []Finding
	changed := changedPaths(d)
	for _, f := range d.Files {
		for _, p := range uniquePaths(f) {
			// A lock file is exempt on its own path, so a move of one out of scope still shows.
			if isCleanRelative(p) && isLockExempt(p, changed, norm) {
				continue
			}
			if !isCleanRelative(p) || !inScope(p, norm) {
				out = append(out, Finding{
					Check: CheckScope, Severity: SeverityRed, File: p,
					Message: "file is outside the planned paths",
				})
			}
		}
	}
	return out
}

// uniquePaths returns the old and the new path, so a move out of scope shows up.
// The source of a copy is only read, so it is left out.
func uniquePaths(f File) []string {
	var ps []string
	isCopy := f.Status == StatusAdded && f.OldPath != ""
	if f.OldPath != "" && !isCopy {
		ps = append(ps, f.OldPath)
	}
	if f.NewPath != "" && (f.NewPath != f.OldPath || isCopy) {
		ps = append(ps, f.NewPath)
	}
	return ps
}

// isCleanRelative reports whether a path from a diff is relative and already in its shortest
// form. Git never writes any other path, so a path with "..", "." or a doubled slash is never
// in scope, even when a planned prefix matches its start.
func isCleanRelative(p string) bool {
	return p != "" && p == path.Clean(p) && !strings.HasPrefix(p, "/") && p != ".." && !strings.HasPrefix(p, "../")
}

func inScope(p string, planned []string) bool {
	for _, pl := range planned {
		if pl == "." || p == pl || strings.HasPrefix(p, pl+"/") {
			return true
		}
	}
	return false
}

// --- lint suppression -------------------------------------------------

type suppression struct {
	name string
	re   *regexp.Regexp
}

var suppressions = []suppression{
	{"//nolint", regexp.MustCompile(`//\s*nolint\b`)},
	{"#nosec", regexp.MustCompile(`#\s*nosec\b`)},
	{"// nosec", regexp.MustCompile(`//\s*nosec\b`)},
	{"//lint:ignore", regexp.MustCompile(`//\s*lint:(file-)?ignore\b`)},
	{"eslint-disable", regexp.MustCompile(`(//|/\*|<!--)\s*eslint-disable`)},
	{"@ts-ignore", regexp.MustCompile(`@ts-ignore\b`)},
	{"@ts-expect-error", regexp.MustCompile(`@ts-expect-error\b`)},
	{"@ts-nocheck", regexp.MustCompile(`@ts-nocheck\b`)},
	{"# noqa", regexp.MustCompile(`#\s*noqa\b`)},
	{"# type: ignore", regexp.MustCompile(`#\s*type:\s*ignore\b`)},
	{"# shellcheck disable", regexp.MustCompile(`#\s*shellcheck\s+disable\b`)},
	{"# tflint-ignore", regexp.MustCompile(`#\s*tflint-ignore\b`)},
	{"# trivy:ignore", regexp.MustCompile(`#\s*trivy:ignore\b`)},
	{"# yamllint disable", regexp.MustCompile(`#\s*yamllint\s+disable\b`)},
	{"<!-- markdownlint-disable", regexp.MustCompile(`<!--\s*markdownlint-disable`)},
	// Beyond the required set.
	{"# nosemgrep", regexp.MustCompile(`nosemgrep\b`)},
	{"# pylint: disable", regexp.MustCompile(`#\s*pylint:\s*disable`)},
	{"# checkov:skip", regexp.MustCompile(`#\s*checkov:skip`)},
	{"biome-ignore", regexp.MustCompile(`biome-ignore\b`)},
}

// suppressionName returns the name of the first suppression marker in line, or "".
// The match fails open: a marker inside a string literal also counts.
// A diff holds single lines without context, so no quote scan can tell a string from a comment safely.
func suppressionName(line string) string {
	for _, s := range suppressions {
		if s.re.MatchString(line) {
			return s.name
		}
	}
	return ""
}

// isLinterConfig reports whether the path is a linter configuration file.
func isLinterConfig(p string) bool {
	base := path.Base(p)
	for _, pre := range []string{".golangci.", "eslint.config.", ".eslintrc", ".yamllint", ".markdownlint"} {
		if strings.HasPrefix(base, pre) {
			return true
		}
	}
	return false
}

func checkSuppression(d Diff) []Finding {
	var out []Finding
	for _, f := range d.Files {
		// Only added lines count. A removed marker or one in context is no new suppression.
		for _, l := range f.Added {
			if name := suppressionName(l.Text); name != "" {
				out = append(out, Finding{
					Check: CheckSuppression, Severity: SeverityRed, File: f.Path(), Line: l.Number,
					Message: "added line introduces a lint suppression: " + name,
				})
			}
		}
		if isLinterConfig(f.Path()) || (f.OldPath != "" && isLinterConfig(f.OldPath)) {
			removed := f.Status == StatusDeleted || f.Status == StatusRenamed && !isLinterConfig(f.NewPath)
			switch {
			case removed:
				out = append(out, Finding{
					Check: CheckSuppression, Severity: SeverityRed, File: f.Path(),
					Message: "linter configuration deleted",
				})
			case len(f.Added)+len(f.Removed) > 0 || f.Status != StatusModified:
				out = append(out, Finding{
					Check: CheckSuppression, Severity: SeverityWarn, File: f.Path(),
					Message: "linter configuration changed, the review agent must check that it is not weaker",
				})
			}
		}
	}
	return out
}

// --- tests touched ----------------------------------------------------

var (
	testSuffixes = []string{
		"_test.go", ".test.ts", ".test.tsx", ".test.js", ".spec.ts", ".spec.tsx", ".spec.js", ".bats",
	}
	prodSuffixes = []string{".go", ".ts", ".tsx", ".vue", ".sh", ".bash"}
	testDirs     = map[string]bool{"test": true, "tests": true, "e2e": true, "__tests__": true}

	testDecl = regexp.MustCompile(`^\s*func\s+(Test|Benchmark|Fuzz)\w*\s*\(|^\s*(it|test|describe)(\.\w+)?\s*\(|^\s*@test\b`)
	testSkip = regexp.MustCompile(`\.Skip(Now|f)?\(|\.skip\(|\.only\(|\bx(it|describe)\(`)
	batsSkip = regexp.MustCompile(`^\s*skip\b`)
)

func isTestFile(p string) bool {
	base := path.Base(p)
	for _, s := range testSuffixes {
		if strings.HasSuffix(base, s) {
			return true
		}
	}
	segs := strings.Split(p, "/")
	for _, seg := range segs[:len(segs)-1] {
		if testDirs[seg] {
			return true
		}
	}
	return false
}

// isProduction reports whether the file is code that needs a test: Go, TypeScript, Vue or shell.
func isProduction(f File, generated []string) bool {
	p := f.Path()
	if isTestFile(p) || isGenerated(f, generated) {
		return false
	}
	base := path.Base(p)
	// Tool configuration written in a script language is no production code.
	if strings.Contains(base, ".config.") {
		return false
	}
	for _, s := range prodSuffixes {
		if strings.HasSuffix(base, s) {
			return true
		}
	}
	return false
}

func checkTests(d Diff, generated []string) []Finding {
	var out []Finding
	prodChanged, testTouched := false, false
	for _, f := range d.Files {
		if isTestFile(f.Path()) {
			if len(f.Added) > 0 {
				testTouched = true
			}
			out = append(out, testWeakening(f)...)
			continue
		}
		if isProduction(f, generated) && len(f.Added)+len(f.Removed) > 0 {
			prodChanged = true
		}
	}
	if prodChanged && !testTouched {
		out = append([]Finding{{
			Check: CheckTests, Severity: SeverityRed,
			Message: "production code changed but no test file changed",
		}}, out...)
	}
	return out
}

func testWeakening(f File) []Finding {
	var out []Finding
	isBats := strings.HasSuffix(f.Path(), ".bats")
	for _, l := range f.Added {
		if testSkip.MatchString(l.Text) || (isBats && batsSkip.MatchString(l.Text)) {
			out = append(out, Finding{
				Check: CheckTests, Severity: SeverityRed, File: f.Path(), Line: l.Number,
				Message: "added line skips or isolates a test",
			})
		}
	}
	if len(f.Removed) > len(f.Added) {
		added, removed := 0, 0
		for _, l := range f.Added {
			if testDecl.MatchString(l.Text) {
				added++
			}
		}
		var first Line
		for _, l := range f.Removed {
			if testDecl.MatchString(l.Text) {
				if removed == 0 {
					first = l
				}
				removed++
			}
		}
		// A renamed test removes and adds a declaration, so only a net loss counts.
		if removed > added {
			out = append(out, Finding{
				Check: CheckTests, Severity: SeverityWarn, File: f.Path(), Line: first.Number,
				Message: fmt.Sprintf("test file loses %d lines net and %d test declaration(s)",
					len(f.Removed)-len(f.Added), removed-added),
			})
		}
	}
	return out
}

// --- workflow weakening -----------------------------------------------

var workflowWeak = regexp.MustCompile(`continue-on-error:\s*true\b|\|\|\s*true\b`)

func checkWorkflow(d Diff) []Finding {
	var out []Finding
	for _, f := range d.Files {
		p := f.Path()
		if !strings.HasPrefix(p, ".github/workflows/") {
			continue
		}
		for _, l := range f.Added {
			// A commented line has no effect.
			if strings.HasPrefix(strings.TrimSpace(l.Text), "#") {
				continue
			}
			if m := workflowWeak.FindString(l.Text); m != "" {
				out = append(out, Finding{
					Check: CheckWorkflow, Severity: SeverityRed, File: p, Line: l.Number,
					Message: "added line weakens a workflow: " + m,
				})
			}
		}
	}
	return out
}
