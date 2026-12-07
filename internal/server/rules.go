package server

import (
	"fmt"
	"strings"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/commitrules"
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
	return commitrules.ValidIdentity(id.Name, id.Email)
}

// signOff is the trailer that signs a commit off for the identity.
func signOff(id api.GitIdentity) string {
	return commitrules.SignOff(id.Name, id.Email)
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
		// The runner cleans messages with the same rules.
		p := commitrules.Check(c.Message, id.Name, id.Email)
		if p.NoSignOff {
			add(c, "lacks the line %q", want)
		}
		if p.CoAuthor {
			add(c, "has a Co-authored-by line")
		}
		if p.Credit {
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
