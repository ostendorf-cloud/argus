package knowledge

import (
	"reflect"
	"strings"
	"testing"
)

func skillFiles(skill string, extra map[string]string) map[string][]byte {
	m := map[string][]byte{SkillFile: []byte(skill)}
	for k, v := range extra {
		m[k] = []byte(v)
	}
	return m
}

const goodSkill = "---\nname: go-style\ndescription: How Go code is written here.\nlicense: MIT\ncompatibility: Needs Go 1.27\nmetadata:\n  argus-paths: \"**/*.go\"\n  argus-tags: go, style\n  argus-ci-job: lint\n  author: me\n---\n# Go style\n\nUse gofmt.\n"

func TestParseSkillValid(t *testing.T) {
	sk, ps := ParseSkill("go-style", skillFiles(goodSkill, map[string]string{"scripts/check.sh": "#!/bin/sh\n"}), true)
	if len(ps) != 0 {
		t.Fatalf("problems: %v", ps)
	}
	want := Skill{
		Dir: "go-style", Name: "go-style", Description: "How Go code is written here.", License: "MIT", Compatibility: "Needs Go 1.27",
		Metadata: map[string]string{"argus-paths": "**/*.go", "argus-tags": "go, style", "argus-ci-job": "lint", "author": "me"},
		Meta:     Meta{Paths: []string{"**/*.go"}, Tags: []string{"go", "style"}, CIJob: "lint"},
		Body:     []byte("# Go style\n\nUse gofmt.\n"),
	}
	sk.Files = nil
	if !reflect.DeepEqual(sk, want) {
		t.Fatalf("got %+v\nwant %+v", sk, want)
	}
}

func TestParseSkillMinimal(t *testing.T) {
	sk, ps := ParseSkill("x", skillFiles("---\nname: x\ndescription: d\n---\n", nil), true)
	if len(ps) != 0 || sk.Name != "x" || len(sk.Body) != 0 {
		t.Fatalf("got %+v %v", sk, ps)
	}
	// An empty "metadata:" is an empty map.
	if _, ps := ParseSkill("x", skillFiles("---\nname: x\ndescription: d\nmetadata:\n---\n", nil), true); len(ps) != 0 {
		t.Fatalf("problems: %v", ps)
	}
}

func TestParseSkillProblems(t *testing.T) {
	long := func(n int) string { return strings.Repeat("a", n) }
	tests := []struct {
		name  string
		dir   string
		files map[string][]byte
		line  int
		msg   string
	}{
		{name: "missing SKILL.md", dir: "x", files: map[string][]byte{"a.md": []byte("x")}, msg: "file is missing"},
		{name: "no front matter", dir: "x", files: skillFiles("# x\n", nil), line: 1, msg: "must start with a front matter"},
		{name: "unclosed front matter", dir: "x", files: skillFiles("---\nname: x\n", nil), line: 1, msg: "not closed"},
		{name: "parse error line is a line of the file", dir: "x", files: skillFiles("---\nname: x\nbad\n---\n", nil), line: 3, msg: "key: value"},
		{name: "missing name", dir: "x", files: skillFiles("---\ndescription: d\n---\n", nil), msg: "name is required"},
		{name: "missing description", dir: "x", files: skillFiles("---\nname: x\n---\n", nil), msg: "description is required"},
		{name: "name differs from directory", dir: "x", files: skillFiles("---\nname: y\ndescription: d\n---\n", nil), line: 2, msg: "equal the directory name"},
		{name: "name upper case", dir: "Xy", files: skillFiles("---\nname: Xy\ndescription: d\n---\n", nil), msg: "lower case"},
		{name: "name double hyphen", dir: "a--b", files: skillFiles("---\nname: a--b\ndescription: d\n---\n", nil), msg: "single hyphens"},
		{name: "name leading hyphen", dir: "-a", files: skillFiles("---\nname: -a\ndescription: d\n---\n", nil), msg: "single hyphens"},
		{name: "name too long", dir: long(65), files: skillFiles("---\nname: "+long(65)+"\ndescription: d\n---\n", nil), msg: "at most 64"},
		{name: "reserved name", dir: ReservedSkillName, files: skillFiles("---\nname: argus-decisions\ndescription: d\n---\n", nil), line: 2, msg: "reserved"},
		{name: "empty description", dir: "x", files: skillFiles("---\nname: x\ndescription: \"\"\n---\n", nil), line: 3, msg: "1 to 1024"},
		{name: "description too long", dir: "x", files: skillFiles("---\nname: x\ndescription: "+long(1025)+"\n---\n", nil), line: 3, msg: "1 to 1024"},
		{name: "compatibility too long", dir: "x", files: skillFiles("---\nname: x\ndescription: d\ncompatibility: "+long(501)+"\n---\n", nil), line: 4, msg: "compatibility is longer than 500"},
		{name: "allowed-tools", dir: "x", files: skillFiles("---\nname: x\ndescription: d\nallowed-tools: Bash\n---\n", nil), line: 4, msg: "allowed-tools is not supported"},
		{name: "hooks key", dir: "x", files: skillFiles("---\nname: x\ndescription: d\nhooks: x\n---\n", nil), line: 4, msg: "key hooks is not allowed"},
		{name: "model key", dir: "x", files: skillFiles("---\nname: x\ndescription: d\nmodel: x\n---\n", nil), line: 4, msg: "key model is not allowed"},
		{name: "paths key", dir: "x", files: skillFiles("---\nname: x\ndescription: d\npaths: x\n---\n", nil), line: 4, msg: "key paths is not allowed"},
		{name: "metadata is text", dir: "x", files: skillFiles("---\nname: x\ndescription: d\nmetadata: x\n---\n", nil), line: 4, msg: "map of text"},
		{name: "name is a map", dir: "x", files: skillFiles("---\nname:\n  a: b\ndescription: d\n---\n", nil), line: 2, msg: "name must be text"},
		{name: "unknown argus key", dir: "x", files: skillFiles("---\nname: x\ndescription: d\nmetadata:\n  argus-scope: global\n---\n", nil), line: 4, msg: "argus-scope"},
		{name: "bad glob", dir: "x", files: skillFiles("---\nname: x\ndescription: d\nmetadata:\n  argus-paths: ../x\n---\n", nil), line: 4, msg: "argus-paths"},
		{name: "SKILL.md too large", dir: "x", files: skillFiles("---\nname: x\ndescription: d\n---\n"+long(MaxSkillFile), nil), msg: "larger than 64 KiB"},
		{name: "too many files", dir: "x", files: manyFiles(MaxSkillDirFiles), msg: "has 21 files"},
		{name: "files too large", dir: "x", files: skillFiles("---\nname: x\ndescription: d\n---\n", map[string]string{"big.bin": long(MaxSkillDirBytes)}), msg: "larger than 512 KiB"},
		{name: "too deep", dir: "x", files: skillFiles("---\nname: x\ndescription: d\n---\n", map[string]string{"a/b/c/d.md": "x"}), msg: "deeper than 3"},
		{name: "traversal in file name", dir: "x", files: skillFiles("---\nname: x\ndescription: d\n---\n", map[string]string{"../x": "x"}), msg: "name with characters other than"},
		{name: "invalid directory", dir: "a b", files: skillFiles("---\nname: x\ndescription: d\n---\n", nil), msg: "directory name"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			for _, strict := range []bool{true, false} {
				sk, ps := ParseSkill(tc.dir, tc.files, strict)
				if len(ps) == 0 {
					t.Fatalf("strict=%v: no problem", strict)
				}
				found := false
				for _, p := range ps {
					if strings.Contains(p.Message, tc.msg) && p.Line == tc.line {
						found = true
					}
					if p.Warning {
						t.Fatalf("a skill problem must not be a warning: %v", p)
					}
					if !strings.HasPrefix(p.Path, tc.dir+"/") {
						t.Fatalf("problem path %q does not start with the directory", p.Path)
					}
				}
				if !found {
					t.Fatalf("strict=%v: want a problem on line %d with %q, got %v", strict, tc.line, tc.msg, ps)
				}
				if sk.Problem == "" && !strict {
					t.Fatal("the skill must carry its problem")
				}
				if strict && !reflect.DeepEqual(sk, Skill{}) {
					t.Fatalf("a strict skill with problems must be the zero value, got %+v", sk)
				}
			}
		})
	}
}

func manyFiles(n int) map[string][]byte {
	m := skillFiles("---\nname: x\ndescription: d\n---\n", nil)
	for i := 0; i < n; i++ {
		m["f"+string(rune('a'+i))+".md"] = []byte("x")
	}
	return m
}

func TestParseSkillLenientKeepsWhatItRead(t *testing.T) {
	src := "---\nname: x\ndescription: Useful text\nallowed-tools: Bash\n---\nbody"
	sk, ps := ParseSkill("x", skillFiles(src, nil), false)
	if len(ps) != 1 {
		t.Fatalf("problems: %v", ps)
	}
	if sk.Name != "x" || sk.Description != "Useful text" || sk.Problem == "" {
		t.Fatalf("got %+v", sk)
	}
}

func TestParseSkillCaps(t *testing.T) {
	// Exactly at the caps is fine.
	files := skillFiles("---\nname: x\ndescription: d\n---\n", nil)
	for i := 0; i < MaxSkillDirFiles-1; i++ {
		files["f"+string(rune('a'+i))] = []byte("x")
	}
	files["a/b/c"] = nil
	delete(files, "fa")
	if _, ps := ParseSkill("x", files, true); len(ps) != 0 {
		t.Fatalf("problems at the cap: %v", ps)
	}
}

func TestParseSkillErrorsCarryNoContent(t *testing.T) {
	secret := "topsecretvalue"
	src := "---\nname: x\ndescription: d\nmetadata:\n  argus-paths: " + secret + "[\n  argus-" + secret + ": 1\n---\n"
	_, ps := ParseSkill("x", skillFiles(src, nil), false)
	for _, p := range ps {
		if strings.Contains(p.Message, secret) && !strings.Contains(p.Message, "argus-"+secret) {
			t.Fatalf("message repeats content: %q", p.Message)
		}
	}
}
