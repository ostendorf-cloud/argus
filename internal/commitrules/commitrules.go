// Package commitrules holds the rules of the owner on a commit message and on the git
// identity. The runner cleans messages with it and the server checks them with it, so both
// sides agree on what counts as attribution and as a sign-off. It uses the standard
// library only.
package commitrules

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
)

const robot = "\U0001F916"

var (
	coAuthorRE = regexp.MustCompile(`(?i)^co-authored-by\s*:`)
	phraseRE   = regexp.MustCompile(`(?i)\b(?:generated|created|written|authored)\s+(?:with|by)\b`)
	toolRE     = regexp.MustCompile(`(?i)\b(?:claude|anthropic|copilot|codex|cursor|gemini|chatgpt|openai|aider)\b`)
	creditRE   = regexp.MustCompile(`(?i)\b(?:generated|created|written|authored)\s+(?:with|by)\b.*\b(?:claude|anthropic|copilot|codex|cursor|gemini|chatgpt|openai|aider)\b`)
	signOffRE  = regexp.MustCompile(`(?i)^signed-off-by\s*:\s*(.*)$`)
	addressRE  = regexp.MustCompile(`^(.*?)\s*<\s*([^<>]*?)\s*>$`)
)

// IsCoAuthor reports whether the line is a co-author trailer, in any case and with
// whitespace before the colon.
func IsCoAuthor(line string) bool {
	return coAuthorRE.MatchString(strings.TrimSpace(line))
}

// IsCredit reports whether the line credits a tool: "generated with Claude Code" and the
// like, or a line with the robot emoji next to such a phrase or a tool name. The emoji
// alone is no credit.
func IsCredit(line string) bool {
	if creditRE.MatchString(line) {
		return true
	}
	return strings.Contains(line, robot) && (phraseRE.MatchString(line) || toolRE.MatchString(line))
}

// IsAttribution reports whether the line is a co-author trailer or a credit.
func IsAttribution(line string) bool {
	return IsCoAuthor(line) || IsCredit(line)
}

// SignOff is the exact trailer line that signs a commit off for the identity.
func SignOff(name, email string) string {
	return "Signed-off-by: " + name + " <" + email + ">"
}

// HasSignOffTrailer reports whether the message carries the exact sign-off as a trailer:
// in the last paragraph, at the start of a line, byte exact after trimming trailing
// whitespace.
func HasSignOffTrailer(message, name, email string) bool {
	want := SignOff(name, email)
	lines := strings.Split(strings.TrimRightFunc(message, unicode.IsSpace), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimRightFunc(lines[i], unicode.IsSpace)
		if strings.TrimSpace(line) == "" {
			return false
		}
		if line == want {
			return true
		}
	}
	return false
}

// IsSignOffOf reports whether the line is a sign-off of the identity in any spelling: the
// same email in another case, or the same name in another case or with other spacing, with
// indentation or whitespace before the colon. The exact line counts too. A sign-off of
// another person does not.
func IsSignOffOf(line, name, email string) bool {
	m := signOffRE.FindStringSubmatch(strings.TrimSpace(line))
	if m == nil {
		return false
	}
	gotName, gotEmail := strings.TrimSpace(m[1]), ""
	if a := addressRE.FindStringSubmatch(gotName); a != nil {
		gotName, gotEmail = a[1], a[2]
	}
	if gotEmail != "" && strings.EqualFold(gotEmail, strings.TrimSpace(email)) {
		return true
	}
	return strings.TrimSpace(name) != "" &&
		strings.EqualFold(strings.Join(strings.Fields(gotName), " "), strings.Join(strings.Fields(name), " "))
}

// Problems says which message rules a commit message breaks.
type Problems struct {
	NoSignOff bool
	CoAuthor  bool
	Credit    bool
	// Subject says why the subject line is no Conventional Commit. Empty when it is one.
	Subject string
}

// Any reports whether a rule is broken.
func (p Problems) Any() bool { return p.NoSignOff || p.CoAuthor || p.Credit || p.Subject != "" }

// String names the broken rules.
func (p Problems) String() string {
	var out []string
	if p.Subject != "" {
		out = append(out, p.Subject)
	}
	if p.NoSignOff {
		out = append(out, "no sign-off trailer of the identity")
	}
	if p.CoAuthor {
		out = append(out, "a co-author line")
	}
	if p.Credit {
		out = append(out, "a line that credits a tool")
	}
	return strings.Join(out, ", ")
}

// Check applies the message rules of the owner to a commit message.
func Check(message, name, email string) Problems {
	p := Problems{NoSignOff: !HasSignOffTrailer(message, name, email)}
	if err := CheckSubject(FirstLine(message)); err != nil {
		p.Subject = err.Error()
	}
	for line := range strings.SplitSeq(message, "\n") {
		p.CoAuthor = p.CoAuthor || IsCoAuthor(line)
		p.Credit = p.Credit || IsCredit(line)
	}
	return p
}

// ValidIdentity checks the name and email every commit of Argus carries. Both go into git
// configuration and into trailers, so nothing that could break a line or the
// "Name <email>" form passes.
func ValidIdentity(name, email string) error {
	bad := func(r rune) bool { return r == '<' || r == '>' || r == '\n' || r == '\r' || r < 0x20 || r == 0x7f }
	switch {
	case strings.TrimSpace(name) == "" || name != strings.TrimSpace(name) || strings.ContainsFunc(name, bad):
		return errors.New("the git author name must not be empty and has no line break, < or >")
	case email != strings.TrimSpace(email) || strings.ContainsFunc(email, bad) ||
		strings.ContainsAny(email, " \t") || strings.Count(email, "@") != 1 ||
		strings.HasPrefix(email, "@") || strings.HasSuffix(email, "@"):
		return errors.New("the git author email must be one address: no space, no line break, < or >, exactly one @")
	}
	return nil
}
