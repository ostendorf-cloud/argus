// Package intake takes work from outside. A source belongs to a workspace and brings items:
// pieces of incoming work with the id the outside system gave them. An item waits in the
// inbox of the owner, or becomes a work item at once, as the mode of its source says.
//
// Argus is the engine, not a tracker. An item has a title, a text and a link, and nothing else
// of a tracker. The text is data for the plan step, never an instruction to Argus.
//
// The package holds the rules that do not depend on storage: the kinds, the caps, the checks of
// incoming data, the key of an api source and the choice of GitHub issues. The store keeps the
// rows and the server carries out the routes.
package intake

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ostendorf-cloud/argus/internal/frontmatter"
)

// The kinds of a source.
const (
	// KindAPI takes items from a signed JSON route, called by any tool.
	KindAPI = "api"
	// KindGitHubIssues takes the open issues of registered repositories that carry a label.
	KindGitHubIssues = "github_issues"
)

// The modes of a source.
const (
	// ModeInbox: an incoming item waits for the owner to accept or reject it.
	ModeInbox = "inbox"
	// ModeAuto: an incoming item becomes a work item at once.
	ModeAuto = "auto"
)

// The states of a source.
const (
	SourceActive = "active"
	// SourcePaused takes nothing: the route answers 409 and the poll skips the source.
	SourcePaused = "paused"
)

// The states of an item.
const (
	ItemNew      = "new"
	ItemAccepted = "accepted"
	ItemRejected = "rejected"
	// ItemSuperseded: the outside item stopped qualifying while the owner had not decided.
	ItemSuperseded = "superseded"
)

// The limits of the intake.
const (
	// MaxNewItems is how many items of one source may wait for the owner. A further new item
	// is refused until the owner decides some.
	MaxNewItems = 200
	// MaxTitle is the longest title in characters. GitHub allows 256.
	MaxTitle = 300
	// MaxBody is the longest body in bytes: 256 KiB. The text reaches a session, so it is kept small.
	MaxBody = 256 << 10
	// MaxExternalID is the longest external id in bytes.
	MaxExternalID = 200
	// MaxLink is the longest link in bytes.
	MaxLink = 2000
	// MaxName is the longest name of a source in characters.
	MaxName = 80
	// MaxLabel is the longest label name in characters. GitHub allows 50.
	MaxLabel = 100
)

// ValidKind reports whether kind is a kind of source.
func ValidKind(kind string) bool { return kind == KindAPI || kind == KindGitHubIssues }

// ValidMode reports whether mode is a mode of a source.
func ValidMode(mode string) bool { return mode == ModeInbox || mode == ModeAuto }

// ValidSourceState reports whether state is a state of a source.
func ValidSourceState(state string) bool { return state == SourceActive || state == SourcePaused }

// Incoming is one piece of work as an outside system hands it over.
type Incoming struct {
	// ExternalID is unique per source. The same id again is the same item.
	ExternalID string `json:"external_id"`
	Title      string `json:"title"`
	// Body is plain text or Markdown. It is stored and shown as data.
	Body string `json:"body"`
	// Link is an optional https link back to the item in the outside system.
	Link string `json:"link"`
}

// Clean trims the text fields and checks the caps. The error names the field and says what to do.
func (in *Incoming) Clean() error {
	in.ExternalID = strings.TrimSpace(in.ExternalID)
	in.Title = strings.TrimSpace(in.Title)
	in.Link = strings.TrimSpace(in.Link)
	// Line ends of any system become line feeds, so the stored text is the same everywhere.
	in.Body = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(in.Body, "\r\n", "\n"), "\r", "\n"))
	for _, f := range []struct{ name, text string }{
		{"external_id", in.ExternalID}, {"title", in.Title}, {"link", in.Link},
	} {
		if !validText(f.text, false) {
			return fmt.Errorf("%s must be valid UTF-8 without control or hidden characters", f.name)
		}
	}
	if !validText(in.Body, true) {
		return fmt.Errorf("body must be valid UTF-8 without control or hidden characters, line feeds and tabs are fine")
	}
	switch {
	case in.ExternalID == "":
		return fmt.Errorf("external_id must not be empty")
	case len(in.ExternalID) > MaxExternalID:
		return fmt.Errorf("external_id must be at most %d bytes", MaxExternalID)
	case in.Title == "":
		return fmt.Errorf("title must not be empty")
	case utf8.RuneCountInString(in.Title) > MaxTitle:
		return fmt.Errorf("title must be at most %d characters", MaxTitle)
	case len(in.Body) > MaxBody:
		return fmt.Errorf("body must be at most %d bytes", MaxBody)
	case len(in.Link) > MaxLink:
		return fmt.Errorf("link must be at most %d bytes", MaxLink)
	case in.Link != "" && !strings.HasPrefix(in.Link, "https://") && !strings.HasPrefix(in.Link, "http://"):
		return fmt.Errorf("link must be an http or https URL")
	}
	return nil
}

// validText reports whether s is valid UTF-8 without control characters and without the
// invisible characters that can hide or reorder text, see frontmatter.HiddenRune. With
// multiline the line feed and the tab are fine.
func validText(s string, multiline bool) bool {
	if !utf8.ValidString(s) {
		return false
	}
	rs := []rune(s)
	for i, r := range rs {
		if multiline && (r == '\n' || r == '\t') {
			continue
		}
		if unicode.IsControl(r) {
			return false
		}
		if !frontmatter.HiddenRune(r) {
			continue
		}
		if emojiPart(rs, i) {
			continue
		}
		return false
	}
	return true
}

// emojiPart reports whether the rune at i is a variation selector 16 or a zero width joiner
// that belongs to an emoji sequence. The selector must follow a character that can take it.
// The joiner must sit between two pictographic characters, with an optional selector before it.
func emojiPart(rs []rune, i int) bool {
	switch rs[i] {
	case 0xFE0F:
		return i > 0 && (pictographic(rs[i-1]) || keycapBase(rs[i-1]))
	case 0x200D:
		j := i - 1
		if j >= 0 && rs[j] == 0xFE0F {
			j--
		}
		if j < 0 || !pictographic(rs[j]) || i+1 >= len(rs) {
			return false
		}
		return pictographic(rs[i+1])
	}
	return false
}

func keycapBase(r rune) bool { return r == '#' || r == '*' || (r >= '0' && r <= '9') }

// pictographic reports whether r is in a block of symbols and pictographs that emoji use.
func pictographic(r rune) bool {
	switch {
	case r == 0x00A9, r == 0x00AE, r == 0x24C2, r == 0x203C, r == 0x2049, r == 0x2122, r == 0x2139,
		r == 0x3030, r == 0x303D, r == 0x3297, r == 0x3299:
		return true
	case r >= 0x2190 && r <= 0x21FF, r >= 0x2300 && r <= 0x23FF,
		r >= 0x25A0 && r <= 0x27BF, r >= 0x2900 && r <= 0x297F, r >= 0x2B00 && r <= 0x2BFF:
		return true
	case r >= 0x1F000 && r <= 0x1FAFF:
		return true
	}
	return false
}

// Outcome says what an incoming item did to the store.
type Outcome string

const (
	// Created: a new item exists now.
	Created Outcome = "created"
	// Updated: the item was new and its title or body changed.
	Updated Outcome = "updated"
	// Unchanged: the item is known and new, and the update brought nothing.
	Unchanged Outcome = "unchanged"
	// Ignored: the item was decided already, so the update changed nothing. The store notes it.
	Ignored Outcome = "ignored"
	// Revived: a superseded item qualified again and is new again.
	Revived Outcome = "revived"
	// Refused: the source holds MaxNewItems new items and the item is not known.
	Refused Outcome = "refused"
)

// ---- the key of an api source -------------------------------------------------------

// keyPrefix starts every key, so a key that leaks into a scan is recognised as one.
const keyPrefix = "argus_intake_"

// NewKey returns a random key and its hash. The key is shown once and never stored.
func NewKey() (key string, hash []byte) {
	b := make([]byte, 32)
	// crypto/rand.Read never fails, it aborts the program instead.
	_, _ = rand.Read(b)
	key = keyPrefix + base64.RawURLEncoding.EncodeToString(b)
	return key, HashKey(key)
}

// HashKey returns the sha256 of a key. The key has 256 bits of randomness, so a plain hash is
// enough and the lookup by hash stays possible.
func HashKey(key string) []byte {
	sum := sha256.Sum256([]byte(key))
	return sum[:]
}

// KeyHint returns the last four characters of a key, for the list of the app.
func KeyHint(key string) string {
	if len(key) <= 4 {
		return ""
	}
	return key[len(key)-4:]
}

// ---- GitHub issues ------------------------------------------------------------------

// GitHubSettings are the settings of a source of the kind github_issues.
type GitHubSettings struct {
	// Label is the label an issue must carry. It has no default: the owner chooses it.
	Label string `json:"label"`
	// Repositories are the ids of the registered repositories the source reads. Empty means
	// every registered repository.
	Repositories []string `json:"repositories"`
	// OtherAuthors also takes issues of other accounts than the owner. It is off by default:
	// the text of a stranger would reach a session.
	OtherAuthors bool `json:"other_authors"`
}

// Clean trims and checks the settings.
func (s *GitHubSettings) Clean() error {
	s.Label = strings.TrimSpace(s.Label)
	switch {
	case s.Label == "":
		return fmt.Errorf("the label must not be empty: choose the label that marks the issues to take")
	case utf8.RuneCountInString(s.Label) > MaxLabel:
		return fmt.Errorf("the label must be at most %d characters", MaxLabel)
	}
	seen := map[string]bool{}
	repos := []string{}
	for _, id := range s.Repositories {
		if id = strings.TrimSpace(id); id != "" && !seen[id] {
			seen[id] = true
			repos = append(repos, id)
		}
	}
	s.Repositories = repos
	return nil
}

// Applies reports whether the source reads the repository.
func (s GitHubSettings) Applies(repositoryID string) bool {
	if len(s.Repositories) == 0 {
		return true
	}
	for _, id := range s.Repositories {
		if id == repositoryID {
			return true
		}
	}
	return false
}

// Issue is an issue as the intake judges it. The server fills it from the REST answer or from
// the payload of an event.
type Issue struct {
	// Repository is the "owner/name" of the registered repository.
	Repository string
	Number     int
	Title      string
	Body       string
	URL        string
	// Open is true for an open issue.
	Open   bool
	Author string
	// AuthorID is the numeric GitHub id of the author, zero when unknown.
	AuthorID int64
	Labels   []string
	// IsPull is true for a pull request, which GitHub also lists as an issue.
	IsPull bool
}

// ExternalID is the id of the issue as an item: "owner/name#number". It stays the same when the
// issue is edited or labelled again.
func (i Issue) ExternalID() string { return fmt.Sprintf("%s#%d", i.Repository, i.Number) }

// Incoming converts the issue to an incoming item. A title of an issue is never empty at GitHub,
// but the cap and the line rule are met here for text of any origin.
func (i Issue) Incoming() Incoming {
	title := strings.Join(strings.Fields(i.Title), " ")
	if r := []rune(title); len(r) > MaxTitle {
		title = string(r[:MaxTitle])
	}
	body := i.Body
	if len(body) > MaxBody {
		body = strings.ToValidUTF8(body[:MaxBody], "")
	}
	return Incoming{ExternalID: i.ExternalID(), Title: title, Body: body, Link: i.URL}
}

// Owner is the GitHub account of the token the owner stored. The numeric id does not change
// when the login is renamed, so it decides when the stored account has one.
type Owner struct {
	Login string
	ID    int64
}

// Is reports whether the author of an issue is the owner. With a stored id only the id counts.
// Without one the login counts, compared without regard to case.
func (o Owner) Is(login string, id int64) bool {
	if o.ID != 0 {
		return id == o.ID
	}
	return o.Login != "" && strings.EqualFold(login, o.Login)
}

// Wants reports whether the issue qualifies for the source: an open issue that is no pull
// request, carries the label, and was written by the owner unless the source takes other
// authors.
func (s GitHubSettings) Wants(i Issue, owner Owner) bool {
	if !i.Open || i.IsPull || strings.TrimSpace(i.Title) == "" {
		return false
	}
	if !s.OtherAuthors && !owner.Is(i.Author, i.AuthorID) {
		return false
	}
	for _, l := range i.Labels {
		if strings.EqualFold(l, s.Label) {
			return true
		}
	}
	return false
}
