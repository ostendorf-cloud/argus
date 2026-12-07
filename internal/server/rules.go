package server

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/github"
	"github.com/ostendorf-cloud/argus/internal/precheck"
)

// This file holds the rules of the owner that the server enforces or checks in code:
// commits carry only the configured identity, a sign-off and a signature, no co-author
// and no tool attribution, and a pull request becomes one squash commit.

// maxSubject is the longest subject line of a commit.
const maxSubject = 72

// subjectRoom is what " (#12345)" takes, which GitHub and the server append to the title
// of a pull request for the squash commit.
const subjectRoom = len(" (#12345)")

// ValidGitIdentity checks the name and email every commit of Argus carries. Both go into
// git configuration and into trailers, so nothing that could break a line or the
// "Name <email>" form passes.
func ValidGitIdentity(id api.GitIdentity) error {
	bad := func(r rune) bool { return r == '<' || r == '>' || r == '\n' || r == '\r' || r < 0x20 || r == 0x7f }
	switch {
	case strings.TrimSpace(id.Name) == "" || id.Name != strings.TrimSpace(id.Name) || strings.ContainsFunc(id.Name, bad):
		return errors.New("the git author name must not be empty and has no line break, < or >")
	case id.Email != strings.TrimSpace(id.Email) || strings.ContainsFunc(id.Email, bad) ||
		strings.ContainsAny(id.Email, " \t") || strings.Count(id.Email, "@") != 1 ||
		strings.HasPrefix(id.Email, "@") || strings.HasSuffix(id.Email, "@"):
		return errors.New("the git author email must be one address: no space, no line break, < or >, exactly one @")
	}
	return nil
}

// signOff is the trailer that signs a commit off for the identity.
func signOff(id api.GitIdentity) string {
	return "Signed-off-by: " + id.Name + " <" + id.Email + ">"
}

// prTitle turns the title of a work item into the title of its pull request. GitHub uses
// it as the subject of the squash commit, so it is one line and leaves room for the
// number. The owner writes the title: nothing is added to it.
func prTitle(title string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(title), "\n")
	return truncate(strings.Join(strings.Fields(line), " "), maxSubject-subjectRoom)
}

// squashCommit returns the subject and the body of the squash commit of a pull request.
// The body names the work item and signs off. The plan is not copied: it lives in Argus.
func squashCommit(prTitleNow string, number int, workItemID string, id api.GitIdentity) (title, message string) {
	return fmt.Sprintf("%s (#%d)", prTitle(prTitleNow), number), "Argus work item " + workItemID + "\n\n" + signOff(id)
}

// attribution matches a line that credits a tool for a commit, such as
// "Generated with [Claude Code](https://claude.com/claude-code)".
var attribution = regexp.MustCompile(`(?i)(\x{1F916}|\b(generated|created|written|authored)\s+(with|by)\b.*\b(claude|anthropic|copilot|codex|cursor|gemini|chatgpt|openai|aider)\b)`)

// commitFindings checks the commits of a pull request against the rules of the owner.
// Every finding names the short hash of its commit. pending lists what GitHub could not
// verify yet: that is neither a pass nor a failure.
func commitFindings(commits []github.Commit, id api.GitIdentity) (red []precheck.Finding, pending []string) {
	add := func(c github.Commit, format string, args ...any) {
		red = append(red, precheck.Finding{Check: "commits", Severity: precheck.SeverityRed,
			Message: "commit " + shortSHA(c.SHA) + " " + fmt.Sprintf(format, args...)})
	}
	want := signOff(id)
	for _, c := range commits {
		switch {
		case c.VerificationPending():
			pending = append(pending, fmt.Sprintf("commit %s: GitHub could not verify the signature yet (%s)", shortSHA(c.SHA), c.Reason))
		case !c.Verified:
			add(c, "has no signature GitHub verifies (%s)", orDefault(c.Reason, "no reason given"))
		}
		signed, coAuthor, credit := false, false, false
		for line := range strings.SplitSeq(c.Message, "\n") {
			line = strings.TrimSpace(line)
			signed = signed || line == want
			coAuthor = coAuthor || strings.HasPrefix(strings.ToLower(line), "co-authored-by:")
			credit = credit || attribution.MatchString(line)
		}
		if !signed {
			add(c, "lacks the line %q", want)
		}
		if coAuthor {
			add(c, "has a Co-authored-by line")
		}
		if credit {
			add(c, "credits a tool in its message")
		}
		if !strings.EqualFold(c.AuthorEmail, id.Email) {
			add(c, "has the author email %q, not %q", c.AuthorEmail, id.Email)
		}
		if !strings.EqualFold(c.CommitterEmail, id.Email) {
			add(c, "has the committer email %q, not %q", c.CommitterEmail, id.Email)
		}
	}
	return red, pending
}

// shortSHA is the hash as people quote it.
func shortSHA(sha string) string {
	return sha[:min(7, len(sha))]
}
