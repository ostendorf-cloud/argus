package knowledge

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// RulesDir is the directory of the configuration repository that holds the rules of the owner
// for repositories of other people. Below it lies one directory per target repository:
//
//	repositories/<owner>/<name>/AGENTS.md
//	repositories/<owner>/<name>/skills/<skill>/SKILL.md
//
// <owner>/<name> is matched against the target repository without regard to case.
const RulesDir = "repositories"

// namePartPattern is one half of "owner/name" as the rest of Argus accepts it: letters,
// digits, "-", "_" and ".". An owner starts with a letter or a digit. A repository name may
// also start with "." or "_", as ".github" does, but is never "." or "..".
var (
	ownerPartPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)
	namePartPattern  = regexp.MustCompile(`^[A-Za-z0-9_.][A-Za-z0-9_.-]*$`)
)

// ValidRuleOwner reports whether s may be the owner directory below repositories/.
func ValidRuleOwner(s string, max int) bool {
	return len(s) <= max && ownerPartPattern.MatchString(s)
}

// ValidRuleName reports whether s may be the name directory below repositories/<owner>/.
func ValidRuleName(s string, max int) bool {
	return len(s) <= max && s != "." && s != ".." && namePartPattern.MatchString(s)
}

// RuleKey is the key that matches a target repository: owner/name in lower case. It returns
// false when the name is not a valid owner/name pair.
func RuleKey(repository string) (string, bool) {
	owner, name, ok := strings.Cut(repository, "/")
	if !ok || !ValidRuleOwner(owner, MaxRuleOwner) || !ValidRuleName(name, MaxRuleName) {
		return "", false
	}
	return strings.ToLower(owner + "/" + name), true
}

// rulePath is a path below repositories/ split into its parts.
type rulePath struct {
	// Dir is owner/name as written.
	Dir string
	// Key is Dir in lower case.
	Key string
	// Rest is what lies below the directory, at least one segment.
	Rest []string
}

// splitRulePath splits a path that starts with repositories/. It returns a message for a path
// that cannot be a rule file, and the empty message for a good one. A path that stops above the
// directory of a repository has no Rest.
func splitRulePath(p string) (rulePath, string) {
	segs := strings.Split(p, "/")
	if len(segs) < 3 || segs[0] != RulesDir {
		return rulePath{}, "a path below " + RulesDir + " must be " + RulesDir + "/<owner>/<name>/..."
	}
	if !ValidRuleOwner(segs[1], MaxRuleOwner) {
		return rulePath{}, "the owner directory name is not a GitHub owner name"
	}
	if !ValidRuleName(segs[2], MaxRuleName) {
		return rulePath{}, "the repository directory name is not a GitHub repository name"
	}
	dir := segs[1] + "/" + segs[2]
	return rulePath{Dir: dir, Key: strings.ToLower(dir), Rest: segs[3:]}, ""
}

// RepositoryRules are the rules of the owner for one target repository.
type RepositoryRules struct {
	// Dir is owner/name as written in the configuration repository.
	Dir string
	// Key is Dir in lower case. It is what the runner matches against the job.
	Key string
	// Instructions is the AGENTS.md of the directory, empty when there is none.
	Instructions string
	// Skills are sorted by name. Their Repository is Key.
	Skills []Skill
	// Records are the decision records of the owner for the repository, from the directory
	// decisions, sorted by number. A file that does not parse is a warning and is not listed.
	Records []Record
}

type ruleDir struct {
	dir     string
	instr   []byte
	hasMD   bool
	skills  map[string]map[string][]byte
	records map[string][]byte
}

// validateRules checks everything below repositories/. global are the valid global skills,
// whose names the rule skills must not use.
func validateRules(tree Tree, global []Skill, ps []Problem) ([]RepositoryRules, []Problem) {
	fail := func(path, msg string) { ps = append(ps, Problem{Path: path, Message: msg}) }
	warn := func(path, msg string) { ps = append(ps, Problem{Path: path, Message: msg, Warning: true}) }

	dirs := map[string]*ruleDir{}
	for _, p := range sortedPaths(tree.Files) {
		if !strings.HasPrefix(p, RulesDir+"/") {
			continue
		}
		rp, msg := splitRulePath(p)
		if msg != "" {
			fail("", msg)
			continue
		}
		d := dirs[rp.Key]
		if d == nil {
			d = &ruleDir{dir: rp.Dir, skills: map[string]map[string][]byte{}, records: map[string][]byte{}}
			dirs[rp.Key] = d
		} else if d.dir != rp.Dir {
			fail(p, "the directory differs from another repository directory only in case")
			continue
		}
		switch {
		case len(rp.Rest) == 0:
			fail(p, "a file must lie in "+RulesDir+"/<owner>/<name>/")
		case rp.Rest[0] == "tools":
			fail(p, "tool settings and hooks per repository are not supported, remove the directory")
		case len(rp.Rest) == 1 && rp.Rest[0] == "AGENTS.md":
			d.instr, d.hasMD = tree.Files[p], true
		case rp.Rest[0] == RuleRecordSub && len(rp.Rest) == 2 && recordFilePattern.MatchString(rp.Rest[1]):
			d.records[p] = tree.Files[p]
		case rp.Rest[0] == RuleRecordSub:
			warn(p, "the file is ignored, a record is "+RuleRecordSub+"/NNNN-slug.md")
		case rp.Rest[0] == "skills" && len(rp.Rest) >= 3:
			sk := d.skills[rp.Rest[1]]
			if sk == nil {
				sk = map[string][]byte{}
				d.skills[rp.Rest[1]] = sk
			}
			sk[strings.Join(rp.Rest[2:], "/")] = tree.Files[p]
		case rp.Rest[0] == "skills":
			warn(p, "the file is ignored, the skills directory holds only skill directories")
		default:
			warn(p, "the file is ignored, a repository directory holds AGENTS.md, skills and decisions only")
		}
	}
	if len(dirs) > MaxRuleDirs {
		fail(RulesDir, fmt.Sprintf("the state has %d directories below %s, the limit is %d", len(dirs), RulesDir, MaxRuleDirs))
		return nil, ps
	}

	used := map[string]string{}
	for _, sk := range global {
		used[sk.Name] = "skills/" + sk.Dir
	}
	keys := make([]string, 0, len(dirs))
	for k := range dirs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	total := len(global)
	var out []RepositoryRules
	for _, key := range keys {
		d := dirs[key]
		base := RulesDir + "/" + d.dir
		rules := RepositoryRules{Dir: d.dir, Key: key}
		if d.hasMD {
			path := base + "/AGENTS.md"
			switch line, msg := checkText(d.instr, 0); {
			case len(d.instr) > MaxRuleInstructions:
				fail(path, fmt.Sprintf("the file is larger than %d KiB", MaxRuleInstructions>>10))
			case msg != "":
				ps = append(ps, Problem{Path: path, Line: line, Message: msg})
			default:
				rules.Instructions = string(d.instr)
				if n := strings.Count(rules.Instructions, "\n") + 1; n > WarnInstructionLines {
					warn(path, fmt.Sprintf("the file has %d lines, every session for this repository reads it, keep it under %d", n, WarnInstructionLines))
				}
			}
		}
		names := make([]string, 0, len(d.skills))
		for n := range d.skills {
			names = append(names, n)
		}
		sort.Strings(names)
		if len(names) > MaxRuleDirSkills {
			fail(base+"/skills", fmt.Sprintf("the directory has %d skills, the limit is %d", len(names), MaxRuleDirSkills))
			continue
		}
		for _, n := range names {
			sk, sps := ParseSkill(n, d.skills[n], true)
			for i := range sps {
				sps[i].Path = base + "/skills/" + sps[i].Path
			}
			ps = append(ps, sps...)
			if HasErrors(sps) {
				continue
			}
			path := base + "/skills/" + n
			if prev, dup := used[sk.Name]; dup {
				fail(path+"/"+SkillFile, fmt.Sprintf("the skill name %s is already used by %s, skill names are unique in a state because every skill is installed next to the others", shortName(sk.Name), prev))
				continue
			}
			used[sk.Name] = path
			sk.Repository = key
			sk.SourcePath = path + "/" + SkillFile
			rules.Skills = append(rules.Skills, sk)
			total++
		}
		seen := map[int]string{}
		recPaths := make([]string, 0, len(d.records))
		for p := range d.records {
			recPaths = append(recPaths, p)
		}
		sort.Strings(recPaths)
		for _, p := range recPaths {
			if line, msg := checkTextFile(d.records[p]); msg != "" {
				ps = append(ps, Problem{Path: p, Line: line, Message: msg})
				continue
			}
			rec, err := ParseRecord(p, d.records[p])
			if err != nil {
				warn("", err.Error())
				continue
			}
			if prev, dup := seen[rec.Number]; dup {
				warn(p, fmt.Sprintf("the number %04d is also used by %s", rec.Number, prev))
				continue
			}
			seen[rec.Number] = p
			rules.Records = append(rules.Records, rec)
		}
		if rules.Instructions != "" || len(rules.Skills) > 0 || len(rules.Records) > 0 {
			out = append(out, rules)
		}
	}
	if total > MaxSkillsPerState {
		fail(RulesDir, fmt.Sprintf("the state has %d skills, the limit is %d", total, MaxSkillsPerState))
	}
	return out, ps
}
