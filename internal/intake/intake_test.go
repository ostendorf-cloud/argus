package intake

import (
	"bytes"
	"strings"
	"testing"
)

func TestCleanTrimsAndChecksTheCaps(t *testing.T) {
	in := Incoming{ExternalID: " A-1 ", Title: "  Fix it  ", Body: "\n text \n", Link: " https://x.example/1 "}
	if err := in.Clean(); err != nil {
		t.Fatal(err)
	}
	if in.ExternalID != "A-1" || in.Title != "Fix it" || in.Body != "text" || in.Link != "https://x.example/1" {
		t.Fatalf("cleaned = %+v", in)
	}
	crlf := Incoming{ExternalID: "1", Title: "t", Body: "a\r\nb\tc"}
	if err := crlf.Clean(); err != nil || crlf.Body != "a\nb\tc" {
		t.Fatalf("a body with CRLF and a tab: %q, %v", crlf.Body, err)
	}
	for name, bad := range map[string]Incoming{
		"no id":         {Title: "t"},
		"long id":       {ExternalID: strings.Repeat("i", MaxExternalID+1), Title: "t"},
		"no title":      {ExternalID: "1"},
		"long title":    {ExternalID: "1", Title: strings.Repeat("t", MaxTitle+1)},
		"two lines":     {ExternalID: "1", Title: "a\nb"},
		"nul in title":  {ExternalID: "1", Title: "a\x00b"},
		"nul in id":     {ExternalID: "1\x00", Title: "t"},
		"bidi in title": {ExternalID: "1", Title: "a" + string(rune(0x202e)) + "b"},
		"nul in body":   {ExternalID: "1", Title: "t", Body: "a\x00b"},
		"zero width":    {ExternalID: "1", Title: "t", Body: "a" + string(rune(0x200b)) + "b"},
		"bad utf8":      {ExternalID: "1", Title: "t", Body: "a\xffb"},
		"control link":  {ExternalID: "1", Title: "t", Link: "https://x.example/\x07"},
		"long body":     {ExternalID: "1", Title: "t", Body: strings.Repeat("b", MaxBody+1)},
		"script link":   {ExternalID: "1", Title: "t", Link: "javascript:alert(1)"},
		"long link":     {ExternalID: "1", Title: "t", Link: "https://x.example/" + strings.Repeat("l", MaxLink)},
		"relative link": {ExternalID: "1", Title: "t", Link: "/issues/1"},
	} {
		if err := bad.Clean(); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	long := Incoming{ExternalID: "1", Title: strings.Repeat("é", MaxTitle)}
	if err := long.Clean(); err != nil {
		t.Errorf("a title of %d characters: %v", MaxTitle, err)
	}
}

func TestCleanAcceptsEmojiSequencesAndRefusesHiddenControls(t *testing.T) {
	for name, text := range map[string]string{
		"warning sign":    "check \U000026A0\U0000FE0F first",
		"heart":           "\U00002764\U0000FE0F",
		"keycap":          "1\U0000FE0F\U000020E3",
		"family":          "\U0001F468\U0000200D\U0001F469\U0000200D\U0001F467",
		"woman scientist": "\U0001F469\U0001F3FD\U0000200D\U0001F52C",
		"heart joined":    "\U00002764\U0000FE0F\U0000200D\U0001F525",
		"flag":            "\U0001F1E9\U0001F1EA",
		"skin tone":       "\U0001F44D\U0001F3FD",
		"hash keycap":     "#\U0000FE0F\U000020E3",
		"star keycap":     "*\U0000FE0F\U000020E3",
		"rainbow flag":    "\U0001F3F3\U0000FE0F\U0000200D\U0001F308",
	} {
		in := Incoming{ExternalID: "1", Title: "t " + text, Body: text}
		if err := in.Clean(); err != nil {
			t.Errorf("%s was refused: %v", name, err)
		}
		if in.Body != text {
			t.Errorf("%s changed to %q", name, in.Body)
		}
	}
	for name, text := range map[string]string{
		"joiner between letters":   "a\U0000200Db",
		"selector after a letter":  "a\U0000FE0F",
		"selector first":           "\U0000FE0F\U000026A0",
		"joiner at the end":        "\U0001F468\U0000200D",
		"joiner before a letter":   "\U0001F468\U0000200Db",
		"bidi control":             "a\U0000202Eb",
		"bidi isolate":             "\U000026A0\U0000FE0F\U00002066x",
		"zero width space":         "\U0001F468\U0000200B\U0001F469",
		"tag character":            "\U0001F3F4\U000E0067\U000E007F",
		"selector 1":               "\U000026A0\U0000FE01",
		"digit selector no keycap": "1\U0000FE0F",
		"hash selector then text":  "#\U0000FE0Fx",
		"star selector at the end": "*\U0000FE0F",
		"digit selector wrong end": "7\U0000FE0F\U000020E4",
		"arrow block not emoji":    "\U000021A0\U0000FE0F",
		"box drawing selector":     "\U000025A0\U0000FE0F",
		"dingbat gap selector":     "\U00002704\U0000200D\U000027C0",
		"math symbol selector":     "\U00002900\U0000FE0F",
		"regional indicator":       "\U0001F1E9\U0000FE0F",
		"skin tone selector":       "\U0001F3FD\U0000FE0F",
		"joiner after a digit":     "1\U0000200D\U0001F525",
	} {
		in := Incoming{ExternalID: "1", Title: "t", Body: text}
		if err := in.Clean(); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestAKeyIsRandomPrefixedAndHashedWithoutTheKey(t *testing.T) {
	a, ha := NewKey()
	b, hb := NewKey()
	if a == b || bytes.Equal(ha, hb) {
		t.Fatal("two keys are equal")
	}
	if !strings.HasPrefix(a, "argus_intake_") || len(a) < 40 {
		t.Fatalf("key = %q", a)
	}
	if !bytes.Equal(HashKey(a), ha) || bytes.Equal(HashKey(b), ha) {
		t.Fatal("the hash does not belong to its key")
	}
	if KeyHint(a) != a[len(a)-4:] || KeyHint("abc") != "" {
		t.Fatalf("hint = %q", KeyHint(a))
	}
}

func TestGitHubSettingsNeedALabelAndKnowTheirRepositories(t *testing.T) {
	s := GitHubSettings{}
	if s.Clean() == nil {
		t.Fatal("an empty label was accepted")
	}
	s = GitHubSettings{Label: " ready ", Repositories: []string{"a", " a ", "", "b"}}
	if err := s.Clean(); err != nil || s.Label != "ready" || len(s.Repositories) != 2 {
		t.Fatalf("settings = %+v, %v", s, err)
	}
	if !s.Applies("a") || s.Applies("c") || !(GitHubSettings{}).Applies("c") {
		t.Fatal("Applies is wrong")
	}
}

func TestWantsTakesOpenLabelledIssuesOfTheOwner(t *testing.T) {
	base := Issue{Repository: "acme/app", Number: 3, Title: "T", Open: true, Author: "Octocat", AuthorID: 7, Labels: []string{"Ready", "x"}}
	s := GitHubSettings{Label: "ready"}
	owner := Owner{Login: "octocat", ID: 7}
	if !s.Wants(base, owner) {
		t.Fatal("an issue of the owner with the label was not taken, case aside")
	}
	for name, mutate := range map[string]func(*Issue){
		"closed":      func(i *Issue) { i.Open = false },
		"pull":        func(i *Issue) { i.IsPull = true },
		"no label":    func(i *Issue) { i.Labels = []string{"bug"} },
		"stranger":    func(i *Issue) { i.Author, i.AuthorID = "mallory", 8 },
		"empty title": func(i *Issue) { i.Title = "  " },
	} {
		i := base
		mutate(&i)
		if s.Wants(i, owner) {
			t.Errorf("%s was taken", name)
		}
	}
	stranger := base
	stranger.Author, stranger.AuthorID = "mallory", 8
	if !(GitHubSettings{Label: "ready", OtherAuthors: true}).Wants(stranger, owner) {
		t.Error("the switch for other authors did not take a stranger")
	}
	if s.Wants(base, Owner{}) {
		t.Error("an unknown owner account took an issue")
	}
	// The id decides when it is stored: a renamed owner still counts, and a stranger who took
	// over the old login does not.
	renamed := base
	renamed.Author = "new-name"
	impostor := base
	impostor.AuthorID = 99
	if !s.Wants(renamed, owner) || s.Wants(impostor, owner) {
		t.Error("the numeric id did not decide")
	}
	// Without a stored id the login decides.
	if !s.Wants(base, Owner{Login: "OCTOCAT"}) || s.Wants(stranger, Owner{Login: "octocat"}) {
		t.Error("the login did not decide without an id")
	}
	if base.ExternalID() != "acme/app#3" {
		t.Errorf("external id = %q", base.ExternalID())
	}
}

func TestAnIssueBecomesAnIncomingItemThatPassesTheChecks(t *testing.T) {
	i := Issue{Repository: "acme/app", Number: 3, Title: "Two\nlines", Body: strings.Repeat("b", MaxBody+10), URL: "https://github.com/acme/app/issues/3"}
	in := i.Incoming()
	if err := in.Clean(); err != nil {
		t.Fatalf("the incoming item fails its own checks: %v", err)
	}
	if in.Title != "Two lines" || in.ExternalID != "acme/app#3" {
		t.Fatalf("incoming = %+v", in)
	}
}
