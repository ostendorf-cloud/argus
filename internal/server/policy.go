package server

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path"
	"strings"

	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/github"
	"github.com/ostendorf-cloud/argus/internal/knowledge"
	"github.com/ostendorf-cloud/argus/internal/store"
)

// skillDirs are the folders that hold skills. A skill lives below .agents/skills, and
// .claude/skills is the link through which the claude CLI finds it.
var skillDirs = []string{".agents/skills", ".claude/skills"}

// agentFileNames are the instruction files of a repository, at any depth.
var agentFileNames = []string{"AGENTS.md", "CLAUDE.md"}

// policyRefusal says why the settings of the repository forbid a slice with these planned
// paths, or returns "". It is checked when the job of a step that changes files is built, so a
// plan that was approved before the settings changed is stopped too.
//
// existing says which of the root instruction files the last read of the repository found.
func policyRefusal(p core.RepositoryPolicy, planned []string, existing existingFiles) string {
	for _, raw := range planned {
		q := normalPath(raw)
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
		if why := instructionRefusal(p, raw, q, existing); why != "" {
			return why
		}
	}
	return ""
}

// normalPath makes a path comparable the way the pre-check compares it: backslashes are
// separators, a leading "./" and a trailing slash go, dot segments are resolved, and case does
// not count, as on a file system that ignores it.
func normalPath(raw string) string {
	q := strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/")
	q = strings.TrimPrefix(path.Clean("/"+q), "/")
	return strings.ToLower(q)
}

// isInstructionName reports whether the last element of a planned path is the name of an
// instruction file, or a wildcard that can name one.
func isInstructionName(base string) bool {
	for _, name := range agentFileNames {
		lower := strings.ToLower(name)
		if base == lower {
			return true
		}
		if strings.ContainsAny(base, "*?[") {
			if ok, _ := path.Match(base, lower); ok {
				return true
			}
		}
	}
	return false
}

// existingFiles tells which root instruction files exist. Known is false before the first
// read of the repository, and then nothing is known.
type existingFiles struct {
	known                bool
	agents, claude, link bool
}

// instructionRefusal checks one planned path against the settings for the instruction files.
// A root file or the skills link is created or changed, as the last read says. A file whose
// existence is not known, a nested one or any file before the first read, counts as both, so
// either setting being off refuses it.
func instructionRefusal(p core.RepositoryPolicy, raw, q string, ex existingFiles) string {
	if p.WriteAgentFiles && p.ChangeInstructionFiles {
		return ""
	}
	name := ""
	switch {
	case q == ".claude/skills":
		name = "the skills link"
	case isInstructionName(path.Base(q)):
		name = "an instruction file"
	default:
		return ""
	}
	exists, known := false, false
	if ex.known {
		switch q {
		case "agents.md":
			exists, known = ex.agents, true
		case "claude.md":
			exists, known = ex.claude, true
		case ".claude/skills":
			exists, known = ex.link, true
		}
	}
	creates := !known || !exists
	changes := !known || exists
	if creates && !p.WriteAgentFiles {
		return fmt.Sprintf("the planned path %q is %s that would be created, and the settings of the repository do not allow Argus to write instruction files", raw, name)
	}
	if changes && !p.ChangeInstructionFiles {
		return fmt.Sprintf("the planned path %q is %s that may exist, and the settings of the repository do not allow Argus to change instruction files", raw, name)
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
	return "https://github.com/" + repoName + "/compare/" + escapeRef(base) + "..." + escapeRef(spec)
}

// escapeRef escapes the parts of a branch name for a URL path. The slashes of the name stay.
func escapeRef(ref string) string {
	parts := strings.Split(ref, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

// checkFork reads the fork of the repository again and fails unless it still is a fork of the
// repository that the token may push to. It runs before a job is built and before a push token
// is handed out, so a fork that was deleted, or recreated as another repository, gets nothing.
func (s *wsCtx) checkFork(ctx context.Context, repo store.Repository) error {
	fork := repo.Policy.Fork
	if fork == "" {
		return nil
	}
	info, err := s.gh.Repo(ctx, fork)
	switch {
	case errors.Is(err, github.ErrNotFound):
		return fmt.Errorf("the fork %s of the settings does not exist or the token cannot see it, nothing is pushed", fork)
	case err != nil:
		return fmt.Errorf("the fork %s could not be checked, nothing is pushed: %w", fork, err)
	case !info.Fork || !strings.EqualFold(info.Parent, repo.Name):
		return fmt.Errorf("the fork %s of the settings is not a fork of %s any more, nothing is pushed", fork, repo.Name)
	case !info.CanPush:
		return fmt.Errorf("the token cannot push to the fork %s, nothing is pushed", fork)
	}
	return nil
}
