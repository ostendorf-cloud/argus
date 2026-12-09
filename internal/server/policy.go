package server

import (
	"fmt"
	"path"
	"strings"

	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/knowledge"
)

// skillDirs are the folders that hold skills. A skill lives below .agents/skills, and
// .claude/skills is the link through which the claude CLI finds it.
var skillDirs = []string{".agents/skills", ".claude/skills"}

// agentFileNames are the instruction files of a repository, at any depth.
var agentFileNames = []string{"AGENTS.md", "CLAUDE.md"}

// policyRefusal says why the settings of the repository forbid a slice with these planned
// paths, or returns "". It is checked when the job of a step that changes files is built, so a
// plan that was approved before the settings changed is stopped too.
func policyRefusal(p core.RepositoryPolicy, planned []string) string {
	for _, raw := range planned {
		q := strings.TrimSpace(raw)
		q = strings.TrimPrefix(path.Clean("/"+strings.TrimSuffix(q, "/")), "/")
		if q == "" {
			continue
		}
		if !p.WriteSkills {
			for _, dir := range skillDirs {
				if knowledge.Overlaps(dir, q) || knowledge.Overlaps(q, dir) {
					return fmt.Sprintf("the planned path %q lies in the skills of the repository, and its settings do not allow Argus to write skills", raw)
				}
			}
		}
		if !p.WriteAgentFiles {
			base := path.Base(q)
			for _, name := range agentFileNames {
				if base == name {
					return fmt.Sprintf("the planned path %q is an agent file, and the settings of the repository do not allow Argus to write agent files", raw)
				}
			}
			if q == ".claude/skills" {
				return fmt.Sprintf("the planned path %q is the skills link, and the settings of the repository do not allow Argus to write agent files", raw)
			}
		}
	}
	return ""
}

// compareHeads returns the two sides of a comparison of the branch of a work item with the
// base of the repository. Without a fork both are plain branch names. With a fork the sides
// name their owners, as the compare endpoint of GitHub wants it across repositories.
func compareHeads(repoName, base, fork, branch string) (baseSpec, headSpec string) {
	if fork == "" {
		return base, branch
	}
	upstreamOwner, _, _ := strings.Cut(repoName, "/")
	forkOwner, _, _ := strings.Cut(fork, "/")
	return upstreamOwner + ":" + base, forkOwner + ":" + branch
}

// pullHead is the head a pull request is opened with: the branch, or owner:branch for a fork.
func pullHead(fork, branch string) string {
	if fork == "" {
		return branch
	}
	owner, _, _ := strings.Cut(fork, "/")
	return owner + ":" + branch
}

// compareURL is the page at GitHub that compares the branch with the base of the repository.
func compareURL(repoName, base, fork, branch string) string {
	spec := branch
	if fork != "" {
		owner, _, _ := strings.Cut(fork, "/")
		spec = owner + ":" + branch
	}
	return "https://github.com/" + repoName + "/compare/" + base + "..." + spec
}
