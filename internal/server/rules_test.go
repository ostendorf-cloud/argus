package server

import (
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/github"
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
	for in, want := range map[string]string{
		"feat: add the named sum":           "feat: add the named sum",
		"  Named   sum \t now  ":            "Named sum now",
		"first line\nsecond line":           "first line",
		strings.Repeat("a", 63):             strings.Repeat("a", 63),
		strings.Repeat("a", 64):             strings.Repeat("a", 60) + "...",
		strings.Repeat("ü", 100) + "\nrest": strings.Repeat("ü", 60) + "...",
	} {
		got := prTitle(in)
		if got != want {
			t.Errorf("prTitle(%q) = %q, want %q", in, got, want)
		}
		// With the number GitHub appends, the subject fits the usual 72 characters.
		if n := utf8.RuneCountInString(got + " (#12345)"); n > 72 {
			t.Errorf("prTitle(%q) leaves a subject of %d characters", in, n)
		}
	}

	title, message := squashCommit("feat: add the named sum", 12, "item-1", testIdentity)
	if title != "feat: add the named sum (#12)" || message != "Argus work item item-1\n\nSigned-off-by: Ada Owner <ada@example.com>" {
		t.Errorf("squash commit = %q, %q", title, message)
	}
	// A title the owner changed on GitHub to something unusable is still one bounded line.
	title, _ = squashCommit(strings.Repeat("x", 200)+"\nbody", 7, "item-1", testIdentity)
	if title != strings.Repeat("x", 60)+"... (#7)" {
		t.Errorf("long title = %q", title)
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
		}), []string{"no signature", "lacks the line", "Co-authored-by", "author email", "committer email"}, 0},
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
	bad.Verified, bad.Reason = false, "unsigned"
	bad.Message = "feat: named sum\n\nCo-authored-by: Claude <noreply@anthropic.com>"
	e.gh.commits, e.gh.commitsErr = []github.Commit{bad}, nil
	e.ticks(2)
	d := e.state(item.ID, "ready", "rework")
	for _, want := range []string{"commits: commit 1111111 has no signature GitHub verifies (unsigned)",
		"commit 1111111 lacks the line", "commit 1111111 has a Co-authored-by line"} {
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
	long := "feat: " + strings.Repeat("a very long title ", 6)
	var repo api.Repository
	e.must(http.StatusOK, http.MethodPost, "/api/v1/repositories", api.NewRepository{Name: "acme/app"}, &repo)
	var item api.WorkItem
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items", api.NewWorkItem{RepositoryID: repo.ID, Title: long,
		Body: "The plan, which must not end up in the commit.", ReadySlice: true, PlannedPaths: []string{"internal/foo"}}, &item)

	e.implemented(dev, e.job(dev), sha1)
	e.gh.setCI(sha1, github.CIResult{State: github.CIGreen})
	e.ticks(2)
	// The draft pull request gets a title that works as the subject of the squash commit.
	opened := e.gh.titles[1]
	if opened != prTitle(long) || utf8.RuneCountInString(opened) > 63 || strings.Contains(opened, "\n") {
		t.Fatalf("pull request title = %q", opened)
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
	if message != "Argus work item "+item.ID+"\n\nSigned-off-by: Ada Owner <ada@example.com>" || strings.Contains(message, "plan") {
		t.Errorf("squash message = %q", message)
	}
}

func TestSettingsShowTheGitIdentityReadOnly(t *testing.T) {
	e := newEnv(t)
	var got api.Settings
	e.must(http.StatusOK, http.MethodGet, "/api/v1/settings", nil, &got)
	if got.GitIdentity != testIdentity || got.GlobalPause {
		t.Fatalf("settings = %+v", got)
	}
	// A PUT changes the pause and ignores the identity it carries.
	e.must(http.StatusOK, http.MethodPut, "/api/v1/settings", api.Settings{GlobalPause: true,
		GitIdentity: api.GitIdentity{Name: "Eve", Email: "eve@example.com"}}, &got)
	if got.GitIdentity != testIdentity || !got.GlobalPause {
		t.Fatalf("settings after the PUT = %+v", got)
	}
	e.must(http.StatusOK, http.MethodGet, "/api/v1/settings", nil, &got)
	if got.GitIdentity != testIdentity || !got.GlobalPause {
		t.Fatalf("settings read again = %+v", got)
	}
}

func TestSigningKeyIsStoredAndBounded(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	key := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIBmockmockmockmockmockmockmockmockmockmockmock argus@mac"
	seen := func(sent string) string {
		t.Helper()
		if status := e.runner(dev, "/runner/v1/poll", api.PollRequest{Inventory: api.Inventory{OS: "darwin", SigningKey: sent}}, nil); status != http.StatusOK {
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
