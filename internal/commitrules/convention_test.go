package commitrules

import (
	"strings"
	"testing"
)

func TestCheckSubject(t *testing.T) {
	for _, tc := range []struct {
		subject string
		ok      bool
	}{
		{"feat: add a thing", true},
		{"fix(runner): stop the leak", true},
		{"refactor(server/api)!: drop the old route", true},
		{"feat!: break it", true},
		{"chore(deps.dev): bump x", true},
		{"feat: " + strings.Repeat("x", 66), true},
		{"feat: " + strings.Repeat("x", 67), false},
		{"feat: ends with a period.", false},
		{"feat: ", false},
		{"feat:no space", false},
		{"feat : space before the colon", false},
		{"Feat: upper case type", false},
		{"feature: not in the list", false},
		{"wip: not in the list", false},
		{"add a thing", false},
		{"feat(): empty scope", false},
		{"feat(a b): space in scope", false},
		{"feat: one\ntwo", false},
		{"", false},
	} {
		if err := CheckSubject(tc.subject); (err == nil) != tc.ok {
			t.Errorf("CheckSubject(%q) = %v, want ok %v", tc.subject, err, tc.ok)
		}
	}
}

func TestEveryTypeIsAccepted(t *testing.T) {
	for _, typ := range Types {
		if err := CheckSubject(typ + ": x"); err != nil {
			t.Errorf("type %s: %v", typ, err)
		}
		if !ValidType(typ) {
			t.Errorf("ValidType(%q) is false", typ)
		}
	}
	for _, typ := range []string{"", "Feat", "feat ", "release", "merge"} {
		if ValidType(typ) {
			t.Errorf("ValidType(%q) is true", typ)
		}
	}
}

func TestValidSlugAndBranch(t *testing.T) {
	for _, tc := range []struct {
		name string
		ok   bool
	}{
		{"feat/add-the-thing", true},
		{"fix/abc", true},
		{"chore/v2-bump-1", true},
		{"feat/" + strings.Repeat("a", 50), true},
		{"feat/" + strings.Repeat("a", 51), false},
		{"feat/ab", false},
		{"feat/-abc", false},
		{"feat/abc-", false},
		{"feat/a--b", false},
		{"feat/Abc", false},
		{"feat/a_b", false},
		{"feat/a.b", false},
		{"feat/a/b", false},
		{"feat/ä-ü-x", false},
		{"feat/", false},
		{"feat", false},
		{"/abc", false},
		{"argus/abc-def", false},
		{"release/1-2-3", false},
		{"main", false},
		{"feat/abc def", false},
	} {
		if err := CheckBranch(tc.name); (err == nil) != tc.ok {
			t.Errorf("CheckBranch(%q) = %v, want ok %v", tc.name, err, tc.ok)
		}
	}
	if BranchName("fix", "a-b-c") != "fix/a-b-c" {
		t.Error("BranchName is wrong")
	}
}

func TestProtected(t *testing.T) {
	for _, tc := range []struct {
		branch, def string
		want        bool
	}{
		{"main", "main", true},
		{"trunk", "trunk", true},
		{"main", "trunk", true},
		{"master", "main", true},
		{"develop", "main", true},
		{"release/1.0", "main", true},
		{"release", "main", true},
		{"", "main", true},
		{"feat/add-it", "main", false},
		{"feat/add-it", "feat/add-it", true},
	} {
		if got := Protected(tc.branch, tc.def); got != tc.want {
			t.Errorf("Protected(%q, %q) = %v", tc.branch, tc.def, got)
		}
	}
}

func TestSlugify(t *testing.T) {
	for _, tc := range []struct{ title, want string }{
		{"Add a named sum", "add-a-named-sum"},
		{"  Fix: the  CI   cache! ", "fix-the-ci-cache"},
		{"Prüfung der Größe", "pruefung-der-groesse"},
		{"v2.0 release notes", "v2-0-release-notes"},
		{"---", ""},
		{"ab", ""},
		{"日本語", ""},
		{"Add " + strings.Repeat("long ", 20), "add-long-long-long-long-long-long-long-long-long"},
		{strings.Repeat("a", 80), strings.Repeat("a", 50)},
		{"line one\nline two", "line-one-line-two"},
	} {
		got := Slugify(tc.title)
		if got != tc.want {
			t.Errorf("Slugify(%q) = %q, want %q", tc.title, got, tc.want)
		}
		if got != "" && !ValidSlug(got) {
			t.Errorf("Slugify(%q) = %q is no valid slug", tc.title, got)
		}
		if got != Slugify(tc.title) {
			t.Errorf("Slugify(%q) is not deterministic", tc.title)
		}
	}
}

func TestCutSlug(t *testing.T) {
	for _, tc := range []struct {
		slug string
		n    int
		want string
	}{
		{"abc-def", 20, "abc-def"},
		{"abc-def-ghi", 9, "abc-def"},
		{"abc-def-ghi", 7, "abc-def"},
		{"abcdefghij", 5, "abcde"},
		{"ab-cdefghij", 4, "ab-c"},
		{"ab-cdefghij", 2, ""},
	} {
		if got := CutSlug(tc.slug, tc.n); got != tc.want {
			t.Errorf("CutSlug(%q, %d) = %q, want %q", tc.slug, tc.n, got, tc.want)
		}
	}
}

func TestSubjectText(t *testing.T) {
	for _, tc := range []struct {
		title string
		max   int
		want  string
	}{
		{"Add a named sum", 60, "add a named sum"},
		{"add a named sum.", 60, "add a named sum"},
		{"API gateway for the sum", 60, "API gateway for the sum"},
		{"GitHub client retries", 60, "GitHub client retries"},
		{"  Spaces   inside \n second line", 60, "spaces inside"},
		{"Add the whole named sum feature", 20, "add the whole named"},
		{"Supercalifragilisticexpialidocious", 10, "supercalif"},
		{"Fix it...", 60, "fix it"},
		{"feat: Already typed", 60, "already typed"},
		{"fix(runner)!: Already typed", 60, "already typed"},
		{"Feature: not a type", 60, "feature: not a type"},
	} {
		if got := SubjectText(tc.title, tc.max); got != tc.want {
			t.Errorf("SubjectText(%q, %d) = %q, want %q", tc.title, tc.max, got, tc.want)
		}
	}
}

func TestMentionsTool(t *testing.T) {
	for _, tc := range []struct {
		text string
		want bool
	}{
		{"argus", true},
		{"Argus work item 12", true},
		{"ARGUS", true},
		{"feat/argus-runner", true},
		{"fix(runner): handle xargus", true},
		{"Closed without merging.", false},
		{"feat: add a named sum", false},
		{"", false},
	} {
		if got := MentionsTool(tc.text); got != tc.want {
			t.Errorf("MentionsTool(%q) = %v", tc.text, got)
		}
	}
}
