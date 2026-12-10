package knowledge

import (
	"fmt"
	"sort"
	"strings"
)

// State is a checked configuration repository at one commit.
type State struct {
	Commit       string
	Manifest     Manifest
	Instructions string
	// Skills are sorted by name.
	Skills       []Skill
	Settings     ToolSettings
	SettingsJSON []byte
	// Hooks maps a file name inside tools/claude/hooks to its content.
	Hooks map[string][]byte
	// Records are the decision records that apply everywhere, sorted by number. A file that
	// does not parse is a warning in the problems and is not in this list.
	Records []Record
	// Rules are the rules of the owner for target repositories, sorted by key. A directory
	// without instructions and without a valid skill is not listed.
	Rules []RepositoryRules
	// Pipelines are the valid pipeline definitions, sorted by name. A file with an error is
	// a problem and is not in this list.
	Pipelines []Pipeline
}

// Validate checks every part of a tree. The problems carry the file and the line where they
// have one. The state is valid when HasErrors reports false for the problems. The returned
// State is complete only for a valid state.
func Validate(tree Tree) (State, []Problem) {
	st := State{Commit: tree.Commit, Hooks: map[string][]byte{}}
	var ps []Problem
	fail := func(path string, msg string) { ps = append(ps, Problem{Path: path, Message: msg}) }
	warn := func(path string, msg string) {
		ps = append(ps, Problem{Path: path, Message: msg, Warning: true})
	}

	if src, ok := tree.Files[ManifestFile]; !ok {
		fail("", ManifestFile+" is missing, the repository needs a file with the line version: 1")
	} else if m, err := ParseManifest(src); err != nil {
		fail("", err.Error())
	} else {
		st.Manifest = m
	}

	if src, ok := tree.Files["AGENTS.md"]; ok {
		switch line, msg := checkText(src, 0); {
		case msg != "":
			ps = append(ps, Problem{Path: "AGENTS.md", Line: line, Message: msg})
			st.Instructions = ""
		default:
			st.Instructions = string(src)
			if n := strings.Count(st.Instructions, "\n") + 1; n > WarnInstructionLines {
				warn("AGENTS.md", fmt.Sprintf("the file has %d lines, every session reads it, keep it under %d", n, WarnInstructionLines))
			}
		}
	}

	st.Skills, ps = validateSkills(tree, ps)
	st.Rules, ps = validateRules(tree, st.Skills, ps)
	st.Pipelines, ps = validatePipelines(tree, ps)

	for p, b := range tree.Files {
		if dir, name, ok := cutLast(p); ok && dir == HooksDir {
			if !hookFilePattern.MatchString(name) {
				fail("", "a hook file name must start with a letter or digit and hold only letters, digits, . _ - and at most 64 characters")
				continue
			}
			if line, msg := checkTextFile(b); msg != "" {
				ps = append(ps, Problem{Path: p, Line: line, Message: msg})
				continue
			}
			st.Hooks[name] = b
		}
		if strings.HasPrefix(p, GlobalRecordDir+"/") {
			if line, msg := checkTextFile(b); msg != "" {
				ps = append(ps, Problem{Path: p, Line: line, Message: msg})
			}
		}
	}
	if src, ok := tree.Files[SettingsFile]; ok {
		if s, err := ParseToolSettings(src); err != nil {
			fail(SettingsFile, err.Error())
		} else if err := CheckHookFiles(s, st.Hooks); err != nil {
			fail(SettingsFile, err.Error())
		} else {
			st.Settings = s
		}
	}
	st.SettingsJSON = st.Settings.MarshalCanonical()

	seen := map[int]string{}
	for _, p := range sortedPaths(tree.Files) {
		if !strings.HasPrefix(p, GlobalRecordDir+"/") {
			continue
		}
		rec, err := ParseRecord(p, tree.Files[p])
		if err != nil {
			warn("", err.Error())
			continue
		}
		if prev, dup := seen[rec.Number]; dup {
			warn(p, fmt.Sprintf("the number %04d is also used by %s", rec.Number, prev))
			continue
		}
		seen[rec.Number] = p
		st.Records = append(st.Records, rec)
	}
	return st, ps
}

func validateSkills(tree Tree, ps []Problem) ([]Skill, []Problem) {
	dirs := map[string]map[string][]byte{}
	for p, b := range tree.Files {
		rest, ok := strings.CutPrefix(p, "skills/")
		if !ok {
			continue
		}
		name, rel, ok := strings.Cut(rest, "/")
		if !ok {
			continue
		}
		if dirs[name] == nil {
			dirs[name] = map[string][]byte{}
		}
		dirs[name][rel] = b
	}
	names := make([]string, 0, len(dirs))
	for n := range dirs {
		names = append(names, n)
	}
	sort.Strings(names)
	if len(names) > MaxSkillsPerState {
		ps = append(ps, Problem{Path: "skills", Message: fmt.Sprintf("the repository has %d skills, the limit is %d", len(names), MaxSkillsPerState)})
		return nil, ps
	}
	var skills []Skill
	for _, n := range names {
		sk, sps := ParseSkill(n, dirs[n], true)
		for i := range sps {
			sps[i].Path = "skills/" + sps[i].Path
		}
		ps = append(ps, sps...)
		if !HasErrors(sps) {
			sk.SourcePath = "skills/" + n + "/" + SkillFile
			skills = append(skills, sk)
		}
	}
	return skills, ps
}

// cutLast splits "a/b/c" into "a/b" and "c".
func cutLast(p string) (dir, name string, ok bool) {
	i := strings.LastIndexByte(p, '/')
	if i < 0 {
		return "", p, false
	}
	return p[:i], p[i+1:], true
}

func sortedPaths(m map[string][]byte) []string {
	out := make([]string, 0, len(m))
	for p := range m {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}
