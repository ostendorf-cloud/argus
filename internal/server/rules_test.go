package server

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/commitrules"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/github"
	"github.com/ostendorf-cloud/argus/internal/store"
)

func TestValidGitIdentity(t *testing.T) {
	for name, tc := range map[string]struct {
		id api.GitIdentity
		ok bool
	}{
		"plain":              {api.GitIdentity{Name: "Ada Owner", Email: "ada@example.com"}, true},
		"umlaut and noreply": {api.GitIdentity{Name: "Jürgen Müller", Email: "123+jm@users.noreply.github.com"}, true},
		"no name":            {api.GitIdentity{Email: "ada@example.com"}, false},
		"blank name":         {api.GitIdentity{Name: "  ", Email: "ada@example.com"}, false},
		"padded name":        {api.GitIdentity{Name: " Ada", Email: "ada@example.com"}, false},
		"line break":         {api.GitIdentity{Name: "Ada\nCo-authored-by: X <x@y>", Email: "ada@example.com"}, false},
		"bracket in name":    {api.GitIdentity{Name: "Ada <ada@example.com>", Email: "ada@example.com"}, false},
		"no email":           {api.GitIdentity{Name: "Ada"}, false},
		"no @":               {api.GitIdentity{Name: "Ada", Email: "example.com"}, false},
		"two @":              {api.GitIdentity{Name: "Ada", Email: "a@b@example.com"}, false},
		"space in email":     {api.GitIdentity{Name: "Ada", Email: "ada @example.com"}, false},
		"bracket in email":   {api.GitIdentity{Name: "Ada", Email: "ada@example.com>"}, false},
		"only @ left":        {api.GitIdentity{Name: "Ada", Email: "@example.com"}, false},
		"line break email":   {api.GitIdentity{Name: "Ada", Email: "ada@example.com\n"}, false},
	} {
		if err := ValidGitIdentity(tc.id); (err == nil) != tc.ok {
			t.Errorf("%s: error = %v, want ok %v", name, err, tc.ok)
		}
	}
}

func TestPullRequestTitleAndSquashCommit(t *testing.T) {
	for _, tc := range []struct{ typ, title, want string }{
		{"feat", "Add the named sum", "feat: add the named sum"},
		{"fix", "  Named   sum \t now  ", "fix: named sum now"},
		{"docs", "first line\nsecond line", "docs: first line"},
		{"feat", "Add the named sum.", "feat: add the named sum"},
		{"refactor", "API gateway for the sum", "refactor: API gateway for the sum"},
		{"fix", "feat(scope)!: the title already has a type", "fix: the title already has a type"},
		{"", "Old item without a type", "chore: old item without a type"},
		{"nonsense", "Unknown type", "chore: unknown type"},
		{"feat", "...", "feat: update"},
		{"perf", strings.Repeat("a", 200), "perf: " + strings.Repeat("a", 57)},
		{"chore", strings.Repeat("ü", 100) + "\nrest", "chore: " + strings.Repeat("ü", 56)},
	} {
		got := prTitle(tc.typ, tc.title)
		if got != tc.want {
			t.Errorf("prTitle(%q, %q) = %q, want %q", tc.typ, tc.title, got, tc.want)
		}
		// With the number GitHub appends, the subject is a Conventional Commit of at most 72 characters.
		if err := commitrules.CheckSubject(got + " (#12345)"); err != nil {
			t.Errorf("prTitle(%q, %q) = %q: %v", tc.typ, tc.title, got, err)
		}
		if n := utf8.RuneCountInString(got + " (#12345)"); n > 72 {
			t.Errorf("prTitle(%q, %q) leaves a subject of %d characters", tc.typ, tc.title, n)
		}
	}

	const body = "Make Add return a named sum.\nSecond line of the first paragraph.\n\nSecond paragraph.\n\n## Acceptance criteria\n\n- It works."
	title, message := squashCommit("feat: add the named sum", "fix", "Other title", body, 12, testIdentity)
	if title != "feat: add the named sum (#12)" ||
		message != "Make Add return a named sum.\nSecond line of the first paragraph.\n\nSigned-off-by: Ada Owner <ada@example.com>" {
		t.Errorf("squash commit = %q, %q", title, message)
	}
	// A title the owner changed on GitHub to something that is no Conventional Commit is replaced.
	for _, bad := range []string{strings.Repeat("x", 200) + "\nbody", "just words", "feat: ends with a period.", "", "feat: " + strings.Repeat("a", 66)} {
		title, _ = squashCommit(bad, "fix", "Fix the cache", body, 7, testIdentity)
		if title != "fix: fix the cache (#7)" {
			t.Errorf("title %q gives %q", bad, title)
		}
	}
	// An item without a description gets the sign-off only.
	if _, message = squashCommit("", "feat", "T", "", 1, testIdentity); message != "Signed-off-by: Ada Owner <ada@example.com>" {
		t.Errorf("message without a description = %q", message)
	}
}

func TestDescriptionAndBodies(t *testing.T) {
	const planBody = "Build the sum.\n\nIt adds a function.\n\n## Acceptance criteria\n\n- It works.\n- It is tested.\n\n" +
		"## Context\n\nThis is slice 2 of 3 of \"Parent\".\nThe other slices are built by other work items. Do not build them:\n\n- Other\n"
	if got := prBody(planBody, "T"); got != "Build the sum.\n\nIt adds a function.\n\n## Acceptance criteria\n\n- It works.\n- It is tested." {
		t.Errorf("prBody = %q", got)
	}
	if got := prBody("Idea.\n\n## Original request\n\nthe request", "T"); got != "Idea." {
		t.Errorf("prBody with the original request = %q", got)
	}
	if got := prBody("  ", "The title"); got != "The title" {
		t.Errorf("prBody without a description = %q", got)
	}
	if got := prBody(strings.Repeat("word ", 3000), "T"); len([]rune(got)) > maxPRDescription+3 || !strings.HasSuffix(got, "...") {
		t.Errorf("prBody is not bounded: %d characters", len([]rune(got)))
	}
	for in, want := range map[string]string{
		planBody:                             "Build the sum.",
		"# Heading\n\nFirst real paragraph.": "First real paragraph.",
		"":                                   "",
		strings.Repeat("word ", 300):         strings.TrimSpace(strings.Repeat("word ", 120)) + "...",
	} {
		if got := firstParagraph(in, maxSquashBody); got != want {
			t.Errorf("firstParagraph(%.30q) = %q, want %q", in, got, want)
		}
	}
}

func TestPullRequestBodyIsBoundedAtSentenceEnds(t *testing.T) {
	sentence := "This sentence has exactly fifty characters in it ok." // 52 characters with the period
	long := strings.TrimSpace(strings.Repeat(sentence+" ", 30))
	got := prBody(long, "T")
	if n := len([]rune(got)); n > maxPRDescription {
		t.Errorf("description has %d characters, want at most %d", n, maxPRDescription)
	}
	if !strings.HasSuffix(got, "ok.") || strings.Contains(got, "...") {
		t.Errorf("the cut is not at a sentence end: %q", got[max(0, len(got)-40):])
	}
	// 11 sentences take 582 characters, a twelfth would take 635.
	if n := strings.Count(got, sentence); n != 11 {
		t.Errorf("%d sentences kept, want 11", n)
	}

	// Lines count too: nine short lines keep eight, and the cut falls on the end of a sentence.
	var lines []string
	for i := 1; i <= 9; i++ {
		lines = append(lines, fmt.Sprintf("Line %d.", i))
	}
	got = prBody(strings.Join(lines, "\n"), "T")
	if strings.Count(got, "\n")+1 != maxPRDescriptionLines || !strings.HasSuffix(got, "Line 8.") {
		t.Errorf("lines = %q", got)
	}
	// Blank lines between paragraphs do not count as lines.
	if got = prBody("One.\n\nTwo.\n\nThree.\n\nFour.\n\nFive.\n\nSix.\n\nSeven.\n\nEight.", "T"); !strings.HasSuffix(got, "Eight.") {
		t.Errorf("paragraphs = %q", got)
	}

	// One sentence longer than the bound has no sentence end to cut at: it is cut at a word.
	got = prBody(strings.Repeat("alpha beta ", 100), "T")
	if !strings.HasSuffix(got, "alpha...") && !strings.HasSuffix(got, "beta...") || len([]rune(got)) > maxPRDescription+3 {
		t.Errorf("a long sentence = %q", got)
	}
	// A mark inside a word is no sentence end, and no word is cut in two.
	got = prBody("Bump to v1.2 now. "+strings.Repeat("filler word ", 60)+"v1.2.3 ends", "T")
	if got != "Bump to v1.2 now." {
		t.Errorf("mark inside a word = %q", got)
	}
	for _, in := range []string{strings.Repeat("abcdefghi ", 80), strings.Repeat("Sentence number one. ", 40), long} {
		out := prBody(in, "T")
		out = strings.TrimSuffix(out, "...")
		words := strings.Fields(in)
		last := strings.Fields(out)[len(strings.Fields(out))-1]
		found := false
		for _, w := range words {
			found = found || w == last
		}
		if !found {
			t.Errorf("the body ends inside a word: %q", last)
		}
	}
}

func TestPullRequestBodyNeverCutsInsideACodeFence(t *testing.T) {
	// A cut by the line bound inside a fence drops the fence, or the criteria below would render as code.
	body := "Change the parser.\n\n```go\nx := 1\ny := 2\nz := 3\nw := 4\nv := 5\nu := 6\n```\n\nDone.\n\n## Acceptance criteria\n\n- It works."
	got := prBody(body, "T")
	if strings.Count(got, "```")%2 != 0 || strings.Contains(got, "x := 1") {
		t.Errorf("open fence in %q", got)
	}
	if !strings.HasPrefix(got, "Change the parser.") || !strings.HasSuffix(got, "- It works.") {
		t.Errorf("body = %q", got)
	}
	// The same for a cut by the character bound.
	body = "Intro sentence.\n\n```\n" + strings.Repeat("code line\n", 80) + "```\n"
	if got = prBody(body, "T"); strings.Count(got, "```")%2 != 0 || got != "Intro sentence." {
		t.Errorf("character cut = %q", got)
	}
	// A closed fence inside the bound stays.
	if got = prBody("Intro.\n\n```\nx\n```\n\nEnd.", "T"); got != "Intro.\n\n```\nx\n```\n\nEnd." {
		t.Errorf("closed fence = %q", got)
	}
}

func TestPullRequestBodyDoesNotEndAtAListNumber(t *testing.T) {
	// Cut by lines after "3.": the number is no sentence end, so the cut falls on the sentence before.
	body := "The change does two things.\n1. First thing\n2. Second thing\n3. Third thing\n4. Fourth thing\n5. Fifth\n6. Sixth\n7. Seventh\n8. Eighth\n9. Ninth"
	got := prBody(body, "T")
	if strings.HasSuffix(got, "3.") || strings.HasSuffix(got, "8.") {
		t.Errorf("cut at a list number: %q", got)
	}
	if i := lastSentenceEnd("Intro. 3. item", true); i != len("Intro.") {
		t.Errorf("sentence end = %d", i)
	}
	if i := lastSentenceEnd("v1.2 and 12. text", true); i != 0 {
		t.Errorf("sentence end = %d, want none", i)
	}
}

func TestPullRequestBodyShowsFiveCriteria(t *testing.T) {
	var b strings.Builder
	b.WriteString("Make Add return a named sum.\n\n## Acceptance criteria\n\n")
	for i := 1; i <= 8; i++ {
		fmt.Fprintf(&b, "- Criterion %d.\n", i)
	}
	b.WriteString("- " + strings.Repeat("long ", 100) + "\n\n## Context\n\nslice 1 of 2\n")
	got := prBody(b.String(), "T")
	if n := strings.Count(got, "- Criterion"); n != maxPRCriteria {
		t.Errorf("%d criteria shown, want %d:\n%s", n, maxPRCriteria, got)
	}
	if strings.Contains(got, "Criterion 6") || strings.Contains(got, "slice 1 of 2") {
		t.Errorf("body shows more than it should:\n%s", got)
	}
	// A long criterion is cut at a word.
	b.Reset()
	b.WriteString("Do it.\n\n## Acceptance criteria\n\n- " + strings.Repeat("long ", 100) + "\n")
	crit := strings.Split(prBody(b.String(), "T"), "\n- ")[1]
	if len([]rune(crit)) > maxPRCriterion+3 || !strings.HasSuffix(crit, "long...") {
		t.Errorf("criterion = %q", crit)
	}
	// Only criteria and no description: the heading still stands alone, no empty paragraph.
	if got := prBody("## Acceptance criteria\n\n- It works.", "T"); got != "## Acceptance criteria\n\n- It works." {
		t.Errorf("criteria only = %q", got)
	}
}

// TestNothingTheServerWritesNamesTheTool checks every text the server generates for GitHub
// from neutral input: the branch, the pull request title and body, the squash commit and
// the comment. The tool is no subject of these texts. Text a session writes is not covered.
func TestNothingTheServerWritesNamesTheTool(t *testing.T) {
	var texts []string
	for _, typ := range append([]string{""}, commitrules.Types...) {
		texts = append(texts, prTitle(typ, "Add the named sum"), commitrules.BranchName(commitType(typ), numberedSlug(commitrules.Slugify("Add the named sum"), 3)))
		title, message := squashCommit("", typ, "Add the named sum", "Make Add return a named sum.\n\n## Context\n\nslice 1 of 2", 42, testIdentity)
		texts = append(texts, title, message)
	}
	texts = append(texts, prBody("Make Add return a named sum.\n\n## Acceptance criteria\n\n- It works.\n\n## Context\n\nslice 1 of 2", "Add the named sum"),
		prBody("", "Add the named sum"), closedComment,
		// The bound cuts a long description and a long list of criteria. The cut adds no text of its own.
		prBody(strings.Repeat("Make Add return a named sum. ", 40)+"\n\n## Acceptance criteria\n\n"+strings.Repeat("- It works.\n", 9), "T"),
		prBody(strings.Repeat("sum ", 400), "T"))
	for _, text := range texts {
		if commitrules.MentionsTool(text) {
			t.Errorf("generated text names the tool: %q", text)
		}
	}
	// Text for the owner, such as the summary of a slice, reaches no text for GitHub.
	const ownerText = "Nur fuer den Besitzer."
	slice := api.Slice{Key: "a", Type: "feat", Title: "Add the named sum", Summary: ownerText,
		Description: "Make Add return a named sum.", Acceptance: []string{"It works."}}
	other := slice
	other.Key, other.Summary = "b", ownerText
	plan := api.Plan{Text: ownerText, Slices: []api.Slice{slice, other}}
	for i := range plan.Slices {
		body := renderSliceBody(plan, i, "Parent", "The request.")
		title, message := squashCommit("", "feat", slice.Title, body, 9, testIdentity)
		for _, text := range []string{body, prBody(body, slice.Title), prTitle("feat", slice.Title), title, message} {
			if strings.Contains(text, ownerText) {
				t.Errorf("text for the owner reached a text for GitHub: %q", text)
			}
		}
	}
	// A planned item writes the English title of its slice, not the title of the owner. An item
	// that never had a plan has only the title of the owner.
	planned := store.WorkItemInfo{ChangeTitle: "Add the named sum"}
	planned.Title = "Füge die benannte Summe hinzu"
	if got := prTitle("feat", planned.GitHubTitle()); got != "feat: add the named sum" {
		t.Errorf("title of a planned item = %q", got)
	}
	unplanned := store.WorkItemInfo{}
	unplanned.Title = "Add the sum"
	if got := unplanned.GitHubTitle(); got != "Add the sum" {
		t.Errorf("title of an unplanned item = %q", got)
	}
	// The generators never add the id of a work item.
	const id = "0d3f6c2a-9a2b-4c1e-8f40-5b7c1a2e9d10"
	_, message := squashCommit("", "feat", "Add the named sum", "Make Add return a named sum.", 42, testIdentity)
	if strings.Contains(message, id) || strings.Contains(prBody("Make Add return a named sum.", "T"), id) {
		t.Error("a generated text holds the id of a work item")
	}
	// The title of a signing key at GitHub never names the tool, whatever the device is called.
	for _, name := range []string{"Argus runner", "argus", "claude", "Claude Code box", "studio"} {
		if title := keyTitle(name); commitrules.MentionsTool(title) || strings.Contains(strings.ToLower(title), "argus") {
			t.Errorf("keyTitle(%q) = %q names the tool", name, title)
		}
	}
}

func TestCommitFindings(t *testing.T) {
	const sha = "abcdef0123456789"
	change := func(edit func(c *github.Commit)) []github.Commit {
		c := goodCommit(sha)
		edit(&c)
		return []github.Commit{goodCommit("1111111aaaa"), c}
	}
	for name, tc := range map[string]struct {
		commits []github.Commit
		red     []string // a part of each expected finding, in order
		pending int
	}{
		"all good": {change(func(*github.Commit) {}), nil, 0},
		"unsigned": {change(func(c *github.Commit) { c.Verified, c.Reason = false, "unsigned" }),
			[]string{"no signature GitHub verifies (unsigned)"}, 0},
		"key not registered": {change(func(c *github.Commit) { c.Verified, c.Reason = false, "unknown_key" }),
			[]string{"(unknown_key)"}, 0},
		"verification service down":  {change(func(c *github.Commit) { c.Verified, c.Reason = false, "gpgverify_unavailable" }), nil, 1},
		"verification service error": {change(func(c *github.Commit) { c.Verified, c.Reason = false, "gpgverify_error" }), nil, 1},
		"no sign-off": {change(func(c *github.Commit) { c.Message = "feat: x" }),
			[]string{`lacks the line "Signed-off-by: Ada Owner <ada@example.com>"`}, 0},
		"sign-off of someone else": {change(func(c *github.Commit) { c.Message = "feat: x\n\nSigned-off-by: Eve <eve@example.com>" }),
			[]string{"lacks the line"}, 0},
		"sign-off only inside a sentence": {change(func(c *github.Commit) {
			c.Message = "feat: x\n\nI add Signed-off-by: Ada Owner <ada@example.com> later"
		}), []string{"lacks the line"}, 0},
		"co-author": {change(func(c *github.Commit) { c.Message += "\nCo-Authored-By: Claude <noreply@anthropic.com>" }),
			[]string{"has a Co-authored-by line"}, 0},
		"generated with": {change(func(c *github.Commit) {
			c.Message = "feat: x\n\n🤖 Generated with [Claude Code](https://claude.com/claude-code)\n\nSigned-off-by: Ada Owner <ada@example.com>"
		}), []string{"credits a tool"}, 0},
		"generated by, without the emoji": {change(func(c *github.Commit) { c.Message += "\nGenerated by Copilot" }),
			[]string{"credits a tool"}, 0},
		"other author": {change(func(c *github.Commit) { c.AuthorEmail = "argus@localhost" }),
			[]string{`author email "argus@localhost", not "ada@example.com"`}, 0},
		"other committer": {change(func(c *github.Commit) { c.CommitterEmail = "noreply@github.com" }),
			[]string{`committer email "noreply@github.com"`}, 0},
		"email in another case is the same": {change(func(c *github.Commit) { c.AuthorEmail = "Ada@Example.com" }), nil, 0},
		"everything at once": {change(func(c *github.Commit) {
			*c = github.Commit{SHA: sha, Message: "wip\n\nCo-authored-by: X <x@example.com>", AuthorEmail: "a@x", CommitterEmail: "b@x", Reason: "unsigned"}
		}), []string{"no signature", "no Conventional Commit", "lacks the line", "Co-authored-by", "author email", "committer email"}, 0},
		"subject without a type": {change(func(c *github.Commit) {
			c.Message = "add a named sum\n\nSigned-off-by: Ada Owner <ada@example.com>"
		}), []string{"no Conventional Commit"}, 0},
		"subject with an unknown type": {change(func(c *github.Commit) {
			c.Message = "feature: add a named sum\n\nSigned-off-by: Ada Owner <ada@example.com>"
		}), []string{"no Conventional Commit"}, 0},
		"subject with a final period": {change(func(c *github.Commit) {
			c.Message = "feat: add a named sum.\n\nSigned-off-by: Ada Owner <ada@example.com>"
		}), []string{"must not end with a period"}, 0},
		"subject above 72 characters": {change(func(c *github.Commit) {
			c.Message = "feat: " + strings.Repeat("a", 67) + "\n\nSigned-off-by: Ada Owner <ada@example.com>"
		}), []string{"the limit is 72"}, 0},
		"merge commit with its own subject": {change(func(c *github.Commit) {
			c.Message, c.Parents = "Merge branch 'main' into feat/x\n\nSigned-off-by: Ada Owner <ada@example.com>", 2
		}), nil, 0},
		"merge commit still needs its sign-off": {change(func(c *github.Commit) {
			c.Message, c.Parents = "Merge branch 'main' into feat/x", 2
		}), []string{"lacks the line"}, 0},
		"subject with scope and breaking mark": {change(func(c *github.Commit) {
			c.Message = "refactor(server)!: split the loop\n\nSigned-off-by: Ada Owner <ada@example.com>"
		}), nil, 0},
		"co-author with space before the colon": {change(func(c *github.Commit) { c.Message += "\nCo-authored-by : Bot <bot@example.com>" }),
			[]string{"has a Co-authored-by line"}, 0},
		"robot emoji in ordinary prose": {change(func(c *github.Commit) {
			c.Message = "feat: the \U0001F916 toy\n\nA robot \U0001F916 emoji in the readme.\n\nSigned-off-by: Ada Owner <ada@example.com>"
		}), nil, 0},
		"robot emoji with a tool name": {change(func(c *github.Commit) {
			c.Message = "feat: x\n\n\U0001F916 Claude\n\nSigned-off-by: Ada Owner <ada@example.com>"
		}), []string{"credits a tool"}, 0},
		"indented sign-off": {change(func(c *github.Commit) {
			c.Message = "feat: x\n\n  Signed-off-by: Ada Owner <ada@example.com>"
		}), []string{"lacks the line"}, 0},
		"sign-off in the middle of the body": {change(func(c *github.Commit) {
			c.Message = "feat: x\n\nSigned-off-by: Ada Owner <ada@example.com>\n\nMore text."
		}), []string{"lacks the line"}, 0},
		"words that only look like a credit": {change(func(c *github.Commit) {
			c.Message = "docs: explain how the table is generated by the script\n\nSigned-off-by: Ada Owner <ada@example.com>"
		}), nil, 0},
	} {
		red, pending := commitFindings(tc.commits, testIdentity)
		if len(red) != len(tc.red) || len(pending) != tc.pending {
			t.Errorf("%s: red = %+v, pending = %v, want %d red and %d pending", name, red, pending, len(tc.red), tc.pending)
			continue
		}
		for i, f := range red {
			// Every finding names the short hash of the commit it is about, never the good one.
			if f.Severity != "red" || f.Check != "commits" || !strings.HasPrefix(f.Message, "commit abcdef0 ") || !strings.Contains(f.Message, tc.red[i]) {
				t.Errorf("%s: finding %d = %+v, want %q", name, i, f, tc.red[i])
			}
		}
		for _, p := range pending {
			if !strings.Contains(p, "abcdef0") {
				t.Errorf("%s: pending %q does not name the commit", name, p)
			}
		}
	}
}

func TestCommitRulesInTheLoop(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item := e.newItem("Unsigned work")
	job := e.job(dev)
	if job.Identity != testIdentity {
		t.Fatalf("job identity = %+v, want %+v", job.Identity, testIdentity)
	}
	e.implemented(dev, job, sha1)
	e.gh.setCI(sha1, github.CIResult{State: github.CIGreen})

	// GitHub cannot verify yet: neither green nor red, the pre-checks run again.
	pending := goodCommit(sha1)
	pending.Verified, pending.Reason = false, "gpgverify_unavailable"
	e.gh.commits = []github.Commit{pending}
	e.ticks(2)
	if d := e.state(item.ID, "waiting_ci", "precheck"); d.Attempts != 1 || d.ReworkRounds != 0 {
		t.Fatalf("attempts = %d, rounds = %d", d.Attempts, d.ReworkRounds)
	}
	// The list of commits cannot be read: a failed action, also no verdict.
	e.gh.commits, e.gh.commitsErr = nil, errBoom
	e.ticks(2)
	if d := e.state(item.ID, "waiting_ci", "precheck"); d.Attempts != 2 || d.ReworkRounds != 0 {
		t.Fatalf("attempts = %d, rounds = %d", d.Attempts, d.ReworkRounds)
	}

	// A commit that breaks the rules sends the change back before any review, although the
	// diff is fine and the planned paths say nothing about commits.
	bad := goodCommit(sha1)
	bad.Message = "feat: named sum\n\nCo-authored-by: Claude <noreply@anthropic.com>"
	e.gh.commits, e.gh.commitsErr = []github.Commit{bad}, nil
	e.ticks(2)
	d := e.state(item.ID, "ready", "rework")
	for _, want := range []string{"commit 1111111 lacks the line", "commit 1111111 has a Co-authored-by line"} {
		if !strings.Contains(d.Feedback, want) {
			t.Errorf("feedback lacks %q:\n%s", want, d.Feedback)
		}
	}
	if len(d.Runs) != 1 {
		t.Fatalf("a red commit check must not start a review: %+v", d.Runs)
	}
}

func TestTooManyCommitsAreUnavailable(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item := e.newItem("Endless")
	e.implemented(dev, e.job(dev), sha1)
	e.gh.setCI(sha1, github.CIResult{State: github.CIGreen})
	e.gh.commitsErr = github.ErrTooManyCommits
	e.ticks(2)
	d := e.state(item.ID, "waiting_ci", "precheck")
	if d.Attempts != 1 || audited(d, "precheck", "too many commits") != 1 || audited(d, "action_failed", "") != 0 {
		t.Fatalf("attempts = %d, audit = %+v", d.Attempts, d.Audit)
	}
}

func TestSquashMergeCarriesTitleAndSignOff(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	long := strings.Repeat("a very long title ", 6)
	var repo api.Repository
	e.must(http.StatusOK, http.MethodPost, "/api/v1/repositories", api.NewRepository{Name: "acme/app"}, &repo)
	var item api.WorkItem
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items", api.NewWorkItem{RepositoryID: repo.ID, Title: long, CommitType: "fix",
		Body: "Fix the cache.\n\nIt was wrong.\n\n## Acceptance criteria\n\n- It is right.", ReadySlice: true, PlannedPaths: []string{"internal/foo"}}, &item)

	e.implemented(dev, e.job(dev), sha1)
	e.gh.setCI(sha1, github.CIResult{State: github.CIGreen})
	e.ticks(2)
	// The draft pull request gets a Conventional Commit title that works as the subject of
	// the squash commit, and a body that holds the plan but no id and no product name.
	opened := e.gh.titles[1]
	if opened != prTitle("fix", long) || !strings.HasPrefix(opened, "fix: a very long title") || utf8.RuneCountInString(opened) > 63 ||
		strings.Contains(opened, "\n") || commitrules.CheckSubject(opened) != nil {
		t.Fatalf("pull request title = %q", opened)
	}
	if body := e.gh.bodies[1]; body != "Fix the cache.\n\nIt was wrong.\n\n## Acceptance criteria\n\n- It is right." ||
		strings.Contains(body, item.ID) || commitrules.MentionsTool(body) {
		t.Fatalf("pull request body = %q", body)
	}
	e.finish(dev, e.job(dev), api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: sha1, Result: api.RunResult{Verdict: "approve"}})
	// The owner renames the pull request before the merge. The new title is the subject.
	e.gh.set(func(f *fakeGitHub) { f.prs[1].Title = "fix: the owner knows better" })
	e.ticks(4)
	e.state(item.ID, "done", "merge")
	title, message := e.gh.squash[0], e.gh.squash[1]
	if title != "fix: the owner knows better (#1)" {
		t.Errorf("squash title = %q", title)
	}
	if message != "Fix the cache.\n\nSigned-off-by: Ada Owner <ada@example.com>" ||
		strings.Contains(message, item.ID) || commitrules.MentionsTool(message) || strings.Contains(message, "Acceptance") {
		t.Errorf("squash message = %q", message)
	}
}

func TestSquashTitleOfAPullRequestRenamedToNonsenseIsBuiltFromTheItem(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	item := e.newItem("Name the sum")
	e.implemented(dev, e.job(dev), sha1)
	e.gh.setCI(sha1, github.CIResult{State: github.CIGreen})
	e.ticks(2)
	e.finish(dev, e.job(dev), api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: sha1, Result: api.RunResult{Verdict: "approve"}})
	e.gh.set(func(f *fakeGitHub) { f.prs[1].Title = "WIP stuff" })
	e.ticks(4)
	e.state(item.ID, "done", "merge")
	if title := e.gh.squash[0]; title != "feat: name the sum (#1)" {
		t.Errorf("squash title = %q", title)
	}
}

func TestSettingsCarryNoIdentity(t *testing.T) {
	e := newEnv(t)
	var raw map[string]any
	e.must(http.StatusOK, http.MethodGet, "/api/v1/settings", nil, &raw)
	if _, ok := raw["git_identity"]; ok {
		t.Fatalf("settings still carry the identity: %v", raw)
	}
	var got api.Settings
	e.must(http.StatusOK, http.MethodPut, "/api/v1/settings", api.Settings{GlobalPause: true}, &got)
	if !got.GlobalPause {
		t.Fatalf("settings after the PUT = %+v", got)
	}
}

func TestSigningKeyIsStoredAndBounded(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	key := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIBmockmockmockmockmockmockmockmockmockmockmock argus@mac"
	seen := func(sent string) string {
		t.Helper()
		if status := e.runner(dev, "/runner/v1/poll", api.PollRequest{Inventory: api.Inventory{Protocol: api.ProtocolVersion, OS: "darwin", SigningKey: sent}}, nil); status != http.StatusOK {
			t.Fatalf("poll = %d", status)
		}
		var devices []api.Device
		e.must(http.StatusOK, http.MethodGet, "/api/v1/devices", nil, &devices)
		return devices[0].Inventory.SigningKey
	}
	if got := seen(key); got != key {
		t.Fatalf("signing key = %q, want it unchanged", got)
	}
	if got := seen("  " + key + "\n"); got != key {
		t.Fatalf("signing key with padding = %q", got)
	}
	// A key that would have to be cut is no key: it is dropped, as is one with a line break.
	for name, sent := range map[string]string{
		"too long": "ssh-rsa " + strings.Repeat("A", 1100), "two lines": key + "\nssh-ed25519 AAAA second", "none": "",
	} {
		if got := seen(sent); got != "" {
			t.Errorf("%s: stored %d bytes, want none", name, len(got))
		}
	}
	if got := seen("ssh-rsa " + strings.Repeat("A", 1016)); len(got) != 1024 {
		t.Errorf("a key of 1024 bytes: stored %d", len(got))
	}
}

func TestDeviceNameAllowsJoinersButNoBidiControls(t *testing.T) {
	for name, want := range map[string]bool{
		"mac": true,
		// A zero width joiner inside an emoji, a zero width non-joiner as Persian writes it.
		"\U0001F469\U0000200D\U0001F4BB laptop":                                                      true,
		"\U00000646\U00000645\U000006CC\U0000200C\U0000062E\U00000648\U00000627\U00000647\U00000645": true,
		"soft\u00adhyphen":  true,
		"evil\u202Egnp.exe": false, "a\u202Ab": false, "a\u202Db": false, "a\u2066b": false, "a\u2069b": false,
		"a\u200Eb": false, "a\u200Fb": false, "a\u061Cb": false, "a\nb": false, "a\x7fb": false,
	} {
		if _, ok := deviceName(name); ok != want {
			t.Errorf("deviceName(%q) ok = %v, want %v", name, ok, want)
		}
	}
}

func TestBriefsNameTheCommitRulesOnlyWhereCommitsAreMade(t *testing.T) {
	rules := []string{"one conventional commit subject", "no co-author line and no tool attribution line"}
	for _, step := range []core.StepType{core.StepImplement, core.StepRework} {
		requireAll(t, buildBrief(briefInputFor(step)), rules, []string{"sign-off", "Signed-off-by", "signature", "gpg"})
	}
	requireAll(t, buildBrief(briefInputFor(core.StepReview)), nil, rules)
}
