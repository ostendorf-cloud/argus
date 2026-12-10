package server

import (
	"path"
	"strings"

	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/precheck"
)

// policyFindings checks the real diff of a change against the settings of the repository. The
// plan may name no path at all, or a path that the check at job build did not catch, so what a
// session really changed decides: a skill below the skills folders when skills are off, a new
// instruction file when creating them is off, and a changed or removed one when changing them
// is off. Paths compare case folded, like the pre-check of the agent configuration does.
func policyFindings(raw string, p core.RepositoryPolicy) []precheck.Finding {
	if p.WriteSkills && p.WriteAgentFiles && p.ChangeInstructionFiles {
		return nil
	}
	diff, err := precheck.Parse(raw)
	if err != nil {
		// precheck.CheckRaw reports a diff that does not parse as unavailable.
		return nil
	}
	var out []precheck.Finding
	seen := map[string]bool{}
	add := func(file, msg string) {
		if !seen[file+"\n"+msg] {
			seen[file+"\n"+msg] = true
			out = append(out, precheck.Finding{Check: "repository-settings", Severity: precheck.SeverityRed, File: file, Message: msg})
		}
	}
	check := func(file string, created bool) {
		q := normalPath(file)
		if q == "" {
			return
		}
		if !p.WriteSkills {
			for _, dir := range skillDirs {
				if q == dir || strings.HasPrefix(q, dir+"/") {
					add(file, "the settings of the repository do not allow Argus to write skills")
				}
			}
		}
		if q != ".claude/skills" && !isInstructionName(path.Base(q)) {
			return
		}
		switch {
		case created && !p.WriteAgentFiles:
			add(file, "the settings of the repository do not allow Argus to create instruction files")
		case !created && !p.ChangeInstructionFiles:
			add(file, "the settings of the repository do not allow Argus to change instruction files")
		}
	}
	for _, f := range diff.Files {
		copied := f.Status == precheck.StatusAdded && f.OldPath != ""
		if f.NewPath != "" {
			check(f.NewPath, f.Status == precheck.StatusAdded || f.Status == precheck.StatusRenamed)
		}
		// A rename takes the old path away, a copy leaves it where it is.
		if f.OldPath != "" && !copied && f.OldPath != f.NewPath {
			check(f.OldPath, false)
		}
	}
	return out
}
