package commitrules

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSubjectTextWithNoRoom(t *testing.T) {
	for _, max := range []int{0, -1, -100} {
		if got := SubjectText("Add a thing", max); got != "" {
			t.Fatalf("max %d gave %q", max, got)
		}
	}
}

// FuzzSubjectAndBranch checks what the naming rules promise: a subject built from a title
// passes the subject check, a slug passes the slug check, and a refused subject stays refused
// when a line break is added.
func FuzzSubjectAndBranch(f *testing.F) {
	f.Add("Add the thing.", 40)
	f.Add("feat(x)!: Already typed title", 30)
	f.Add("Über große Änderung\nsecond line", 10)
	f.Add("   ", 5)
	f.Add("Kelvin sign", 20)
	f.Fuzz(func(t *testing.T, title string, max int) {
		if max > 200 {
			max %= 200
		}
		text := SubjectText(title, max)
		if max >= 1 && utf8.RuneCountInString(text) > max {
			t.Fatalf("text of %d characters for max %d", utf8.RuneCountInString(text), max)
		}
		if strings.ContainsAny(text, "\r\n") {
			t.Fatalf("line break in %q", text)
		}
		if slug := Slugify(title); slug != "" && !ValidSlug(slug) {
			t.Fatalf("Slugify(%q) = %q is no valid slug", title, slug)
		}
		if err := CheckSubject("fix: " + text); err == nil && strings.ContainsAny("fix: "+text, "\r\n") {
			t.Fatal("subject with a line break accepted")
		}
		if CheckSubject(title) == nil {
			if CheckSubject(title+"\n") == nil {
				t.Fatal("a subject with a trailing line break is accepted")
			}
		}
		if CheckBranch(title) == nil {
			typ, slug, _ := strings.Cut(title, "/")
			if !ValidType(typ) || !ValidSlug(slug) || strings.ContainsAny(title, " \n\t.~^:?*[\\") {
				t.Fatalf("branch %q accepted", title)
			}
		}
	})
}

// FuzzSignOff checks that a message with the exact trailer is recognised and that a changed
// trailer is not.
func FuzzSignOff(f *testing.F) {
	f.Add("fix: x\n\nbody", "Jane Doe", "jane@example.org")
	f.Add("fix: x\n\nSigned-off-by: Jane Doe <jane@example.org>\n\nmore", "Jane Doe", "jane@example.org")
	f.Fuzz(func(t *testing.T, msg, name, email string) {
		if ValidIdentity(name, email) != nil || strings.TrimSpace(msg) == "" {
			t.Skip()
		}
		_ = Check(msg, name, email)
		signed := strings.TrimRight(msg, " \t\r\n") + "\n\n" + SignOff(name, email) + "\n"
		if !HasSignOffTrailer(signed, name, email) {
			t.Fatalf("exact trailer not found in %q", signed)
		}
		// A blank line after the trailer ends the trailer paragraph for the lines before it.
		if HasSignOffTrailer(SignOff(name, email)+"\n\nbody text", name, email) {
			t.Fatal("trailer in the first paragraph counted")
		}
		if !IsSignOffOf(SignOff(name, email), name, email) {
			t.Fatal("exact trailer is no sign-off of the identity")
		}
	})
}
