package server

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/commitrules"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/github"
	"github.com/ostendorf-cloud/argus/internal/precheck"
)

// This file holds the rules of the owner that the server enforces or checks in code:
// commits carry only the configured identity, a sign-off and a signature, no co-author
// and no tool attribution, every subject is a Conventional Commit, and a pull request
// becomes one squash commit. Nothing the server writes to GitHub names the tool.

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

// legacyType is the Conventional Commits type of an item that has none: one made before the
// naming rule. Its pull request and its squash commit still follow the rule.
const legacyType = "chore"

const (
	// maxSquashBody is the longest description in the body of a squash commit, in characters.
	maxSquashBody = 600
	// maxPRDescription and maxPRDescriptionLines bound the description in the body of a pull
	// request. The briefs ask a session for the same bound, the server enforces it.
	maxPRDescription      = 600
	maxPRDescriptionLines = 8
	// maxPRCriteria is how many acceptance criteria the pull request shows, each cut at
	// maxPRCriterion characters. The work item keeps all of them for the implementer.
	maxPRCriteria  = 5
	maxPRCriterion = 200
)

// commitType returns the type of the item, or legacyType.
func commitType(t string) string {
	if commitrules.ValidType(t) {
		return t
	}
	return legacyType
}

// prTitle builds the title of the pull request of a work item as a Conventional Commit
// subject: the type, a colon and the title with a lower case first letter and no period.
// GitHub uses it as the subject of the squash commit, so it is one line and leaves room for
// the number.
func prTitle(typ, title string) string {
	prefix := commitType(typ) + ": "
	text := commitrules.SubjectText(title, maxSubject-subjectRoom-len(prefix))
	if text == "" {
		text = "update"
	}
	return prefix + text
}

// squashCommit returns the subject and the body of the squash commit of a pull request.
// The subject is the title of the pull request when that is a Conventional Commit, else the
// title built from the type and the title of the item. The body is the first paragraph of the
// description and the sign-off. Nothing names the work item or the tool.
func squashCommit(prTitleNow, typ, itemTitle, itemBody string, number int, id api.GitIdentity) (title, message string) {
	current := strings.TrimSpace(prTitleNow)
	title = fmt.Sprintf("%s (#%d)", current, number)
	if commitrules.CheckSubject(current) != nil || commitrules.CheckSubject(title) != nil {
		title = fmt.Sprintf("%s (#%d)", prTitle(typ, itemTitle), number)
	}
	if desc := firstParagraph(itemBody, maxSquashBody); desc != "" {
		message = desc + "\n\n"
	}
	return title, message + signOff(id)
}

// descriptionOf returns what a work item body says about the change. The sections the
// server adds for the implementer, the context of the other slices and the original request,
// are not part of it.
func descriptionOf(body string) string {
	body = strings.TrimSpace(body)
	for _, heading := range []string{"\n## Context", "\n## Original request"} {
		if i := strings.Index(body, heading); i >= 0 {
			body = body[:i]
		}
	}
	return strings.TrimSpace(body)
}

// firstParagraph returns the first paragraph of the description that is no heading, at most
// max characters, cut at a word end.
func firstParagraph(body string, max int) string {
	for _, p := range strings.Split(descriptionOf(body), "\n\n") {
		if p = strings.TrimSpace(p); p != "" && !strings.HasPrefix(p, "#") {
			return cutWords(p, max)
		}
	}
	return ""
}

// cutWords shortens s to at most max characters at a word end where it can.
func cutWords(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	cut := string(r[:max])
	if r[max] != ' ' && r[max] != '\n' {
		if i := strings.LastIndexAny(cut, " \n"); i > max/2 {
			cut = cut[:i]
		}
	}
	return strings.TrimRight(cut, " \n.,;:") + "..."
}

// criteriaHeading starts the acceptance criteria in the body of a work item.
const criteriaHeading = "## Acceptance criteria"

// prBodyFor is the body of the pull request of a work item. A slice that may change any path
// says so at the end, so the reviewer sees that the scope check did not limit it.
func prBodyFor(itemBody, itemTitle string, paths []string) string {
	body := prBody(itemBody, itemTitle)
	if onlyAnyPath(paths) {
		body += "\n\nThis change may touch any path of the repository."
	}
	return body
}

// prBody is the body of the pull request of a work item: the description and the first
// acceptance criteria of its plan, bounded. The description keeps at most
// maxPRDescriptionLines lines and maxPRDescription characters, cut at a sentence end. A
// session that writes more than that loses the rest here. It names neither the work item
// nor the tool.
func prBody(itemBody, itemTitle string) string {
	desc, criteria, _ := strings.Cut(descriptionOf(itemBody), criteriaHeading)
	var parts []string
	if d := boundText(desc, maxPRDescriptionLines, maxPRDescription); d != "" {
		parts = append(parts, d)
	}
	var lines []string
	for _, l := range strings.Split(criteria, "\n") {
		if l = strings.TrimSpace(l); strings.HasPrefix(l, "- ") && len(lines) < maxPRCriteria {
			lines = append(lines, "- "+cutWords(strings.TrimSpace(l[2:]), maxPRCriterion))
		}
	}
	if len(lines) > 0 {
		parts = append(parts, criteriaHeading+"\n\n"+strings.Join(lines, "\n"))
	}
	if len(parts) == 0 {
		return strings.TrimSpace(itemTitle)
	}
	return strings.Join(parts, "\n\n")
}

// boundText keeps at most maxLines lines with text and maxChars characters of s. When it
// has to cut, it cuts at a sentence end, and at a word end only when no sentence ends
// within the bound. It never cuts inside a word.
func boundText(s string, maxLines, maxChars int) string {
	var kept []string
	n, cut := 0, false
	for _, l := range strings.Split(strings.TrimSpace(s), "\n") {
		if strings.TrimSpace(l) != "" {
			if n == maxLines {
				cut = true
				break
			}
			n++
		}
		kept = append(kept, strings.TrimRight(l, " \t"))
	}
	text := strings.TrimSpace(strings.Join(kept, "\n"))
	over := utf8.RuneCountInString(text) > maxChars
	if !cut && !over {
		return text
	}
	head, atBoundary := text, true
	if over {
		r := []rune(text)
		head = string(r[:maxChars])
		// A mark at the very end of the head ends a sentence only when white space follows.
		atBoundary = unicode.IsSpace(r[maxChars])
	}
	if i := lastSentenceEnd(head, atBoundary); i > 0 {
		return beforeOpenFence(strings.TrimSpace(head[:i]))
	}
	if over {
		return beforeOpenFence(cutWords(text, maxChars))
	}
	return beforeOpenFence(head)
}

// beforeOpenFence drops a code fence that the cut left open, with the code after it. A
// fence that stays open would turn the text below the description into code.
func beforeOpenFence(s string) string {
	lines := strings.Split(s, "\n")
	open := -1
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			if open < 0 {
				open = i
			} else {
				open = -1
			}
		}
	}
	if open < 0 {
		return s
	}
	return strings.TrimSpace(strings.Join(lines[:open], "\n"))
}

// isListNumber reports whether the "." at index i of s ends a list number such as "3.": digits
// that start a line or follow white space.
func isListNumber(s string, i int) bool {
	j := i
	for j > 0 && s[j-1] >= '0' && s[j-1] <= '9' {
		j--
	}
	return j < i && (j == 0 || s[j-1] == ' ' || s[j-1] == '\n' || s[j-1] == '\t')
}

// lastSentenceEnd returns the byte index after the last ".", "!" or "?" of s that ends a
// sentence: a mark followed by white space, or by the end of s when that is a boundary.
// It returns 0 when there is none. A mark inside a word, such as "v1.2", does not count.
func lastSentenceEnd(s string, endIsBoundary bool) int {
	end := 0
	for i, r := range s {
		if r != '.' && r != '!' && r != '?' {
			continue
		}
		if r == '.' && isListNumber(s, i) {
			continue
		}
		next := i + 1
		if (next == len(s) && endIsBoundary) || (next < len(s) && (s[next] == ' ' || s[next] == '\n' || s[next] == '\t')) {
			end = next
		}
	}
	return end
}

// closedComment is what the pull request of a cancelled item gets.
const closedComment = "Closed without merging."

// subjectFindingText names the finding for a subject that is no Conventional Commit.
const subjectFindingText = "subject that is no Conventional Commit"

// subjectCardText is the text of the card for commits whose subject breaks the rule, or ""
// when none does. A pushed commit cannot be rewritten by a session, so the owner decides.
func subjectCardText(red []precheck.Finding) string {
	var lines []string
	for _, f := range red {
		if strings.Contains(f.Message, subjectFindingText) {
			lines = append(lines, "- "+f.Message)
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return "A commit of the pull request has a subject that breaks the Conventional Commits rule:\n" + strings.Join(lines, "\n") +
		"\n\nNo session can rewrite a pushed commit. Rewrite the history of the branch so every subject follows `type(scope): subject` " +
		"and push it, then choose \"I rewrote the history, check again\". Or cancel the work item."
}

// subjectCardMsg is the card of subjectCardText as a message for the web app: the same
// commits, found with the same rule.
func subjectCardMsg(commits []github.Commit, id api.GitIdentity) core.Msg {
	var lines []any
	for _, c := range commits {
		p := commitrules.Check(c.Message, id.Name, id.Email)
		if p.Subject != "" && c.Parents < 2 {
			lines = append(lines, core.NewMsg("finding.commitSubject", "sha", shortSHA(c.SHA), "subject", p.Subject))
		}
	}
	return core.NewMsg("card.subject", "commits", lines)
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
		// A merge commit carries the subject git or GitHub gave it, not one of a session.
		if p.Subject != "" && c.Parents < 2 {
			add(c, "has a "+subjectFindingText+": %s", p.Subject)
		}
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
