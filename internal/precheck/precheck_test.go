package precheck

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/core"
)

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func limits(n int) core.Limits {
	l := core.DefaultLimits()
	l.MaxChangedLines = n
	return l
}

type want struct {
	check    string
	severity Severity
	file     string
	line     int // 0 matches any
}

func TestCheck(t *testing.T) {
	cases := []struct {
		name    string
		fixture string
		plan    Plan
		gate    core.Gate
		// findings lists the expected findings in order. Message text is not compared.
		findings []want
		reason   string // substring of Report.Reason
	}{
		{
			name: "clean change with tests", fixture: "clean_with_tests.diff",
			plan: Plan{Paths: []string{"internal/foo"}, Limits: limits(6)},
			gate: core.GateGreen,
		},
		{
			name: "size over limit", fixture: "clean_with_tests.diff",
			plan:     Plan{Limits: limits(5)},
			gate:     core.GateRed,
			findings: []want{{check: CheckSize, severity: SeverityRed}},
		},
		{
			name: "size ignores generated files", fixture: "size_generated.diff",
			plan: Plan{Paths: []string{"."}, Generated: generatedDecl, Limits: limits(6)},
			gate: core.GateGreen,
			findings: []want{
				{check: CheckSize, severity: SeverityInfo, file: "go.sum"},
				{check: CheckSize, severity: SeverityInfo, file: "vendor/example.com/x/x.go"},
				{check: CheckSize, severity: SeverityInfo, file: "api/v1/api.pb.go"},
				{check: CheckSize, severity: SeverityInfo, file: "internal/foo/table.go"},
			},
		},
		{
			name: "size counts a lock file without its manifest", fixture: "size_generated.diff",
			plan: Plan{Generated: generatedDecl, Limits: limits(6)},
			gate: core.GateRed,
			findings: []want{
				{check: CheckSize, severity: SeverityRed},
				{check: CheckSize, severity: SeverityInfo, file: "vendor/example.com/x/x.go"},
				{check: CheckSize, severity: SeverityInfo, file: "api/v1/api.pb.go"},
				{check: CheckSize, severity: SeverityInfo, file: "internal/foo/table.go"},
			},
		},
		{
			name: "size counts everything when nothing is declared", fixture: "size_generated.diff",
			plan:     Plan{Paths: []string{"."}, Limits: limits(6)},
			gate:     core.GateRed,
			findings: []want{{check: CheckSize, severity: SeverityRed}, {check: CheckSize, severity: SeverityInfo, file: "go.sum"}},
		},
		{
			name: "size counts real lines next to generated files", fixture: "size_generated.diff",
			plan: Plan{Paths: []string{"."}, Generated: generatedDecl, Limits: limits(5)},
			gate: core.GateRed,
			findings: []want{
				{check: CheckSize, severity: SeverityRed},
				{check: CheckSize, severity: SeverityInfo, file: "go.sum"},
				{check: CheckSize, severity: SeverityInfo, file: "vendor/example.com/x/x.go"},
				{check: CheckSize, severity: SeverityInfo, file: "api/v1/api.pb.go"},
				{check: CheckSize, severity: SeverityInfo, file: "internal/foo/table.go"},
			},
		},
		{
			name: "size limit zero means unset", fixture: "clean_with_tests.diff",
			plan: Plan{Limits: limits(0)},
			gate: core.GateGreen,
		},
		{
			name: "scope inside directory prefix", fixture: "scope_out.diff",
			plan: Plan{Paths: []string{"cmd/x/"}, Limits: limits(100)},
			gate: core.GateGreen,
		},
		{
			name: "scope inside exact files", fixture: "scope_out.diff",
			plan: Plan{Paths: []string{"cmd/x/main.go", "./cmd/x/main_test.go"}, Limits: limits(100)},
			gate: core.GateGreen,
		},
		{
			name: "scope unknown skips the check", fixture: "scope_out.diff",
			plan: Plan{Limits: limits(100)},
			gate: core.GateGreen,
		},
		{
			name: "scope outside the plan", fixture: "scope_out.diff",
			plan: Plan{Paths: []string{"internal/foo"}, Limits: limits(100)},
			gate: core.GateRed,
			findings: []want{
				{check: CheckScope, severity: SeverityRed, file: "cmd/x/main.go"},
				{check: CheckScope, severity: SeverityRed, file: "cmd/x/main_test.go"},
			},
		},
		{
			name: "scope prefix stops at a path boundary", fixture: "scope_out.diff",
			plan: Plan{Paths: []string{"cmd/xy"}, Limits: limits(100)},
			gate: core.GateRed,
			findings: []want{
				{check: CheckScope, severity: SeverityRed, file: "cmd/x/main.go"},
				{check: CheckScope, severity: SeverityRed, file: "cmd/x/main_test.go"},
			},
		},
		{
			name: "suppression added", fixture: "suppression_added.diff",
			plan:     Plan{Limits: limits(100)},
			gate:     core.GateRed,
			findings: []want{{check: CheckSuppression, severity: SeverityRed, file: "internal/foo/foo.go", line: 2}},
		},
		{
			name: "suppression only removed or in context stays green", fixture: "suppression_removed.diff",
			plan: Plan{Limits: limits(100)},
			gate: core.GateGreen,
		},
		{
			name: "linter config change warns without turning red", fixture: "linter_config.diff",
			plan:     Plan{Limits: limits(100)},
			gate:     core.GateGreen,
			findings: []want{{check: CheckSuppression, severity: SeverityWarn, file: ".golangci.yaml"}},
		},
		{
			name: "production change without test", fixture: "no_tests.diff",
			plan:     Plan{Limits: limits(100)},
			gate:     core.GateRed,
			findings: []want{{check: CheckTests, severity: SeverityRed}},
		},
		{
			name: "docs and config only need no test", fixture: "docs_only.diff",
			plan: Plan{Limits: limits(100)},
			gate: core.GateGreen,
		},
		{
			name: "added skip in a test", fixture: "test_skip.diff",
			plan:     Plan{Limits: limits(100)},
			gate:     core.GateRed,
			findings: []want{{check: CheckTests, severity: SeverityRed, file: "internal/foo/foo_test.go", line: 3}},
		},
		{
			name: "removed test function warns", fixture: "test_removed.diff",
			plan:     Plan{Limits: limits(100)},
			gate:     core.GateGreen,
			findings: []want{{check: CheckTests, severity: SeverityWarn, file: "internal/foo/foo_test.go", line: 2}},
		},
		{
			name: "workflow weakened", fixture: "workflow_weak.diff",
			plan: Plan{Limits: limits(100)},
			gate: core.GateRed,
			findings: []want{
				{check: CheckWorkflow, severity: SeverityRed, file: ".github/workflows/ci.yml", line: 7},
				{check: CheckWorkflow, severity: SeverityRed, file: ".github/workflows/ci.yml", line: 8},
			},
		},
		{
			name: "workflow strengthened, comment ignored", fixture: "workflow_ok.diff",
			plan: Plan{Limits: limits(100)},
			gate: core.GateGreen,
		},
		{
			name: "rename within plan with renamed test", fixture: "rename.diff",
			plan: Plan{Paths: []string{"internal/foo", "internal/bar"}, Limits: limits(100)},
			gate: core.GateGreen,
		},
		{
			name: "rename out of scope reports the old path", fixture: "rename.diff",
			plan: Plan{Paths: []string{"internal/bar"}, Limits: limits(100)},
			gate: core.GateRed,
			findings: []want{
				{check: CheckScope, severity: SeverityRed, file: "internal/foo/foo.go"},
				{check: CheckScope, severity: SeverityRed, file: "internal/foo/foo_test.go"},
			},
		},
		{
			name: "broken diff is unavailable", fixture: "broken.diff",
			plan:   Plan{Limits: limits(100)},
			gate:   core.GateUnavailable,
			reason: "hunk ends early",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := CheckRaw(fixture(t, tc.fixture), tc.plan)
			if r.Gate != tc.gate {
				t.Fatalf("gate = %q, want %q, findings: %+v, reason: %q", r.Gate, tc.gate, r.Findings, r.Reason)
			}
			if tc.reason != "" && !strings.Contains(r.Reason, tc.reason) {
				t.Errorf("reason = %q, want substring %q", r.Reason, tc.reason)
			}
			if tc.gate != core.GateUnavailable && r.Reason != "" {
				t.Errorf("reason = %q on a gate that is not unavailable", r.Reason)
			}
			if len(r.Findings) != len(tc.findings) {
				t.Fatalf("findings = %+v, want %d", r.Findings, len(tc.findings))
			}
			for i, w := range tc.findings {
				g := r.Findings[i]
				if g.Check != w.check || g.Severity != w.severity || g.File != w.file && w.file != "" ||
					g.Line != w.line && w.line != 0 {
					t.Errorf("finding %d = %+v, want %+v", i, g, w)
				}
				if g.Message == "" {
					t.Errorf("finding %d has no message", i)
				}
			}
		})
	}
}

var generatedDecl = []string{"vendor/example.com", "api/v1/", "./internal/foo/table.go"}

func TestSizeMessageCountsOnlyRealLines(t *testing.T) {
	r := CheckRaw(fixture(t, "size_generated.diff"), Plan{Paths: []string{"."}, Generated: generatedDecl, Limits: limits(5)})
	if len(r.Findings) != 5 || !strings.Contains(r.Findings[0].Message, "6 changed lines") ||
		!strings.Contains(r.Findings[1].Message, "4 changed lines") {
		t.Fatalf("findings = %+v", r.Findings)
	}
}

func TestCheckEmptyAndGarbage(t *testing.T) {
	for _, in := range []string{"", "  \n", "hello world\n", "@@ -1 +1 @@\n-a\n+b\n"} {
		r := CheckRaw(in, Plan{Limits: limits(100)})
		if r.Gate != core.GateUnavailable || r.Reason == "" {
			t.Errorf("input %q: gate = %q reason = %q, want unavailable with reason", in, r.Gate, r.Reason)
		}
	}
	if r := Check(Diff{}, Plan{}); r.Gate != core.GateUnavailable {
		t.Errorf("empty Diff gate = %q", r.Gate)
	}
	if _, err := Parse(""); !errors.Is(err, ErrEmpty) {
		t.Errorf("Parse(\"\") err = %v, want ErrEmpty", err)
	}
}

func TestSuppressionNames(t *testing.T) {
	hit := []string{
		"x := f() //nolint:errcheck",
		"x := f() // nolint",
		"h := md5.New() // #nosec G401",
		"x = 1 # nosec",
		"// eslint-disable-next-line no-console",
		"/* eslint-disable */",
		"// @ts-ignore",
		"// @ts-expect-error because",
		"// @ts-nocheck",
		"import os  # noqa: F401",
		"x = y  # type: ignore[attr-defined]",
		"# shellcheck disable=SC2086",
		"# tflint-ignore: terraform_required_version",
		"# trivy:ignore:AVD-AWS-0001",
		"# yamllint disable-line rule:line-length",
		"<!-- markdownlint-disable MD013 -->",
		"h := md5.New() // nosec",
		"h := md5.New() //nosec G104",
		"//lint:ignore SA1019 legacy",
		"//lint:file-ignore ST1000 generated",
		"<!-- eslint-disable-next-line no-console -->",
		`s := "a" // nolint`,
		`s := "it's" //nolint:errcheck`,
		"it's fine // nolint",
		// Fail open: a marker in a string counts. The first three are the last line of a
		// multi-line string, which a single line scan cannot tell from code.
		"` // nolint",
		`""" # noqa: F401`,
		`echo \' # shellcheck disable=SC2086`,
		`s := "// nolint"`,
		"s := `//nolint:errcheck`",
		`s := '# noqa'`,
		`html := "<!-- eslint-disable -->"`,
	}
	for _, l := range hit {
		if suppressionName(l) == "" {
			t.Errorf("no suppression found in %q", l)
		}
	}
	miss := []string{
		"// eslint-enable",
		"x := nolintFree()",
		"// the word noqa without a hash",
		"plain code",
	}
	for _, l := range miss {
		if n := suppressionName(l); n != "" {
			t.Errorf("suppression %q found in %q", n, l)
		}
	}
}

func TestGeneratedAndTestFileDetection(t *testing.T) {
	decl := generatedPrefixes([]string{"gen", "api/x.pb.go", ".", " "})
	for _, p := range []string{"gen/a.go", "gen/sub/b.txt", "api/x.pb.go"} {
		if !isGenerated(File{NewPath: p}, decl) {
			t.Errorf("%s not generated although declared", p)
		}
	}
	// Markers and names prove nothing, and a prefix stops at a path boundary.
	for _, f := range []File{
		{NewPath: "a/m.go", Added: []Line{{1, "// Code generated by mockgen. DO NOT EDIT."}}},
		{NewPath: "vendor/a/b.go"}, {NewPath: "web/node_modules/x/y.js"}, {NewPath: "a/x.pb.go"},
		{NewPath: "a/x_gen.go"}, {NewPath: "genx/a.go"}, {NewPath: "go.sum"}, {NewPath: "other.go"},
	} {
		if isGenerated(f, decl) {
			t.Errorf("%s treated as generated", f.NewPath)
		}
	}
	if len(decl) != 2 {
		t.Errorf("prefixes = %v, want . and blanks dropped", decl)
	}
	for _, p := range []string{"a_test.go", "x/a.test.ts", "x/a.spec.ts", "t.bats", "test/x.sh", "a/tests/x.go", "web/e2e/login.ts"} {
		if !isTestFile(p) {
			t.Errorf("%s not a test file", p)
		}
	}
	for _, p := range []string{"a.go", "latest/x.go", "contest.ts", "src/testing.go"} {
		if isTestFile(p) {
			t.Errorf("%s is a test file", p)
		}
	}
}

func TestProductionKinds(t *testing.T) {
	for _, tc := range []struct {
		p    string
		want bool
	}{
		{"a.go", true}, {"a.ts", true}, {"a.vue", true}, {"s.sh", true},
		{"README.md", false}, {"a.yaml", false}, {"vite.config.ts", false}, {"a_test.go", false},
	} {
		got := isProduction(File{NewPath: tc.p}, nil)
		if got != tc.want {
			t.Errorf("isProduction(%q) = %v, want %v", tc.p, got, tc.want)
		}
	}
}

func TestParse(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want []File
	}{
		{
			name: "modified with line numbers",
			in: `diff --git a/a.go b/a.go
index 1..2 100644
--- a/a.go
+++ b/a.go
@@ -10,3 +10,4 @@ func x() {
 ctx
-old
+new1
+new2
 ctx2
@@ -30 +31,2 @@
 ctx
+tail
`,
			want: []File{{
				OldPath: "a.go", NewPath: "a.go", Status: StatusModified,
				Added:   []Line{{11, "new1"}, {12, "new2"}, {32, "tail"}},
				Removed: []Line{{11, "old"}},
				Context: []Line{{10, "ctx"}, {12, "ctx2"}, {30, "ctx"}},
			}},
		},
		{
			name: "added file",
			in: `diff --git a/n.txt b/n.txt
new file mode 100644
index 0000000..1111111
--- /dev/null
+++ b/n.txt
@@ -0,0 +1,2 @@
+a
+b
`,
			want: []File{{NewPath: "n.txt", Status: StatusAdded, NewMode: "100644", Added: []Line{{1, "a"}, {2, "b"}}}},
		},
		{
			name: "deleted file",
			in: `diff --git a/d.txt b/d.txt
deleted file mode 100644
index 1111111..0000000
--- a/d.txt
+++ /dev/null
@@ -1,2 +0,0 @@
-a
-b
`,
			want: []File{{OldPath: "d.txt", Status: StatusDeleted, OldMode: "100644", Removed: []Line{{1, "a"}, {2, "b"}}}},
		},
		{
			name: "no newline marker on both sides",
			in: `diff --git a/f b/f
index 1..2 100644
--- a/f
+++ b/f
@@ -1 +1 @@
-old
\ No newline at end of file
+new
\ No newline at end of file
`,
			// The marker after the added line is kept, a byte for byte comparison needs it.
			want: []File{{OldPath: "f", NewPath: "f", Status: StatusModified, Added: []Line{{1, "new"}}, Removed: []Line{{1, "old"}}, AddedNoEOL: true}},
		},
		{
			name: "removed line that looks like a file header",
			in: `diff --git a/f b/f
index 1..2 100644
--- a/f
+++ b/f
@@ -1,2 +1,1 @@
--- not a header
 keep
`,
			want: []File{{OldPath: "f", NewPath: "f", Status: StatusModified, Removed: []Line{{1, "-- not a header"}}, Context: []Line{{2, "keep"}}}},
		},
		{
			name: "mode change only",
			in: `diff --git a/run.sh b/run.sh
old mode 100644
new mode 100755
`,
			want: []File{{OldPath: "run.sh", NewPath: "run.sh", Status: StatusModified, ModeChange: true, OldMode: "100644", NewMode: "100755"}},
		},
		{
			name: "mode change with content",
			in: `diff --git a/run.sh b/run.sh
old mode 100644
new mode 100755
index 1..2
--- a/run.sh
+++ b/run.sh
@@ -1 +1 @@
-a
+b
`,
			want: []File{{OldPath: "run.sh", NewPath: "run.sh", Status: StatusModified, ModeChange: true, OldMode: "100644", NewMode: "100755",
				Added: []Line{{1, "b"}}, Removed: []Line{{1, "a"}}}},
		},
		{
			name: "binary file",
			in: `diff --git a/img.png b/img.png
index 1..2 100644
Binary files a/img.png and b/img.png differ
`,
			want: []File{{OldPath: "img.png", NewPath: "img.png", Status: StatusModified, Binary: true}},
		},
		{
			name: "git binary patch",
			in: `diff --git a/img.png b/img.png
new file mode 100644
index 0000000..1111111
GIT binary patch
literal 12
Tc${NkWMyLzWMOn+0RR9100000

literal 0
HcmV?d00001

diff --git a/b.txt b/b.txt
new file mode 100644
index 0000000..1111111
--- /dev/null
+++ b/b.txt
@@ -0,0 +1 @@
+x
`,
			want: []File{
				{NewPath: "img.png", Status: StatusAdded, NewMode: "100644", Binary: true},
				{NewPath: "b.txt", Status: StatusAdded, NewMode: "100644", Added: []Line{{1, "x"}}},
			},
		},
		{
			name: "rename with edit",
			in: `diff --git a/old name.go b/new name.go
similarity index 80%
rename from old name.go
rename to new name.go
index 1..2 100644
--- a/old name.go
+++ b/new name.go
@@ -1 +1 @@
-a
+b
`,
			want: []File{{OldPath: "old name.go", NewPath: "new name.go", Status: StatusRenamed,
				Added: []Line{{1, "b"}}, Removed: []Line{{1, "a"}}}},
		},
		{
			name: "pure rename with spaces",
			in: `diff --git a/a b/x.go b/c d/y.go
similarity index 100%
rename from a b/x.go
rename to c d/y.go
`,
			want: []File{{OldPath: "a b/x.go", NewPath: "c d/y.go", Status: StatusRenamed}},
		},
		{
			name: "quoted path with octal escapes",
			in: `diff --git "a/dir/na\303\257ve \"q\".go" "b/dir/na\303\257ve \"q\".go"
index 1..2 100644
--- "a/dir/na\303\257ve \"q\".go"
+++ "b/dir/na\303\257ve \"q\".go"
@@ -1 +1 @@
-a
+b
`,
			want: []File{{OldPath: "dir/naïve \"q\".go", NewPath: "dir/naïve \"q\".go", Status: StatusModified,
				Added: []Line{{1, "b"}}, Removed: []Line{{1, "a"}}}},
		},
		{
			name: "pure rename with quoted names",
			in: `diff --git "a/t\303\244b.go" "b/t\303\266b.go"
similarity index 100%
rename from "t\303\244b.go"
rename to "t\303\266b.go"
`,
			want: []File{{OldPath: "täb.go", NewPath: "töb.go", Status: StatusRenamed}},
		},
		{
			name: "empty context line without its space",
			in:   "diff --git a/f b/f\nindex 1..2 100644\n--- a/f\n+++ b/f\n@@ -1,3 +1,3 @@\n a\n\n-b\n+c\n",
			want: []File{{OldPath: "f", NewPath: "f", Status: StatusModified, Added: []Line{{3, "c"}}, Removed: []Line{{3, "b"}}, Context: []Line{{1, "a"}, {2, ""}}}},
		},
		{
			name: "crlf line endings",
			in:   "diff --git a/f b/f\r\nindex 1..2 100644\r\n--- a/f\r\n+++ b/f\r\n@@ -1 +1 @@\r\n-a\r\n+b\r\n",
			want: []File{{OldPath: "f", NewPath: "f", Status: StatusModified, Added: []Line{{1, "b"}}, Removed: []Line{{1, "a"}}, AddedCR: true}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, err := Parse(tc.in)
			if err != nil {
				t.Fatal(err)
			}
			// The mode of the index line has its own test, see link_test.go.
			for i := range d.Files {
				d.Files[i].IndexMode = ""
			}
			if !reflect.DeepEqual(d.Files, tc.want) {
				t.Errorf("files =\n%+v\nwant\n%+v", d.Files, tc.want)
			}
		})
	}
}

func TestParseErrors(t *testing.T) {
	cases := map[string]string{
		"text before header":     "oops\ndiff --git a/f b/f\n",
		"truncated hunk":         "diff --git a/f b/f\n--- a/f\n+++ b/f\n@@ -1,2 +1,2 @@\n a\n",
		"hunk too long":          "diff --git a/f b/f\n--- a/f\n+++ b/f\n@@ -1 +1 @@\n-a\n+b\n+c\n",
		"bad hunk header":        "diff --git a/f b/f\n--- a/f\n+++ b/f\n@@ nonsense @@\n",
		"bad hunk line":          "diff --git a/f b/f\n--- a/f\n+++ b/f\n@@ -1 +1 @@\n?a\n",
		"minus without plus":     "diff --git a/f b/f\n--- a/f\n",
		"hunk without paths":     "diff --git a/f b/f\n@@ -1 +1 @@\n-a\n+b\n",
		"unknown header":         "diff --git a/f b/f\nsurprise\n",
		"combined diff":          "diff --git a/f b/f\ndiff --cc f\n",
		"unterminated quote":     "diff --git \"a/f b/f\n",
		"missing prefix":         "diff --git a/f b/f\n--- f\n+++ f\n",
		"trailing garbage":       "diff --git a/f b/f\n--- a/f\n+++ b/f\n@@ -1 +1 @@\n-a\n+b\ngarbage\n",
		"blank pads a hunk":      "diff --git a/f b/f\n--- a/f\n+++ b/f\n@@ -1,2 +1,2 @@\n a\n\n",
		"blank pads twice":       "diff --git a/f b/f\n--- a/f\n+++ b/f\n@@ -1,3 +1,3 @@\n a\n\n\n",
		"blank before next file": "diff --git a/f b/f\n--- a/f\n+++ b/f\n@@ -1,2 +1,2 @@\n a\n\ndiff --git a/g b/g\nindex 1..2 100644\n",
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse(in); err == nil {
				t.Error("want an error")
			}
		})
	}
}
