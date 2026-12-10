package core

import (
	"regexp"
	"strings"
)

// PullRequestMode says what Argus does at GitHub with the branch of a work item.
type PullRequestMode string

const (
	// PullRequestReady opens a pull request and marks it ready after the review approved. It is the default.
	PullRequestReady PullRequestMode = "ready"
	// PullRequestDraft opens a draft and never marks it ready.
	PullRequestDraft PullRequestMode = "draft"
	// PullRequestNone pushes the branch and opens no pull request.
	PullRequestNone PullRequestMode = "none"
)

// BranchDone says how a work item without a pull request ends.
type BranchDone string

const (
	// BranchDoneOwner waits until the owner marks the work done.
	BranchDoneOwner BranchDone = "owner"
	// BranchDoneUpstream checks once a day whether the branch landed upstream.
	BranchDoneUpstream BranchDone = "upstream"
)

// forkRE is the shape of a fork name: "owner/name" with the characters GitHub allows.
var forkRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}/[A-Za-z0-9._-]{1,100}$`)

// ValidFork reports whether name is empty or looks like "owner/name".
func ValidFork(name string) bool {
	if name == "" {
		return true
	}
	if !forkRE.MatchString(name) {
		return false
	}
	_, repo, _ := strings.Cut(name, "/")
	return repo != "." && repo != ".." && !strings.HasSuffix(repo, ".git")
}

// RepositoryPolicy holds the advanced settings of one repository. The defaults are what Argus
// did before the settings existed.
type RepositoryPolicy struct {
	// WriteAgentFiles allows "Prepare this repository" and the creation of AGENTS.md, CLAUDE.md
	// and the skills link.
	WriteAgentFiles bool
	// ChangeInstructionFiles allows a change to an AGENTS.md, a CLAUDE.md or the skills link
	// that exists already.
	ChangeInstructionFiles bool
	// WriteSkills allows changes below .agents/skills and .claude/skills.
	WriteSkills bool
	// WriteDecisions allows decision records in the repository. Off: no record is proposed
	// for it and none is made through the API.
	WriteDecisions bool
	// WriteConcept allows a concept file in the repository. Off: no concept change is
	// proposed, applied or generated for it.
	WriteConcept bool
	// UseRepositoryKnowledge allows briefs to name the skills and the decision records the
	// repository carries.
	UseRepositoryKnowledge bool
	// ArgusMerges allows Argus to merge a pull request. It has an effect only in the mode ready.
	ArgusMerges     bool
	PullRequestMode PullRequestMode
	BranchDone      BranchDone
	// Fork is "owner/name" of the fork that receives the branches, or empty.
	Fork string
}

// DefaultPolicy is the policy of a repository that was never changed.
func DefaultPolicy() RepositoryPolicy {
	return RepositoryPolicy{WriteAgentFiles: true, ChangeInstructionFiles: true, WriteSkills: true, WriteDecisions: true, WriteConcept: true,
		UseRepositoryKnowledge: true, ArgusMerges: true, PullRequestMode: PullRequestReady, BranchDone: BranchDoneOwner}
}

// Merges reports whether Argus may merge. A draft is never merged and without a pull request
// there is nothing to merge, so only the mode ready counts.
func (p RepositoryPolicy) Merges() bool {
	return p.ArgusMerges && p.PullRequestMode == PullRequestReady
}

// PushRepository is the repository that receives the branches: the fork, or the repository itself.
func (p RepositoryPolicy) PushRepository(name string) string {
	if p.Fork != "" {
		return p.Fork
	}
	return name
}

// Handoff is the part of the policy the scheduler reads. The zero value means the behaviour
// of a repository with the default policy.
type Handoff struct {
	// Mode is the pull request mode. Empty means ready.
	Mode PullRequestMode
	// NoMerge is true when Argus never merges.
	NoMerge bool
	// BranchDone is how a branch without a pull request ends. Empty means owner.
	BranchDone BranchDone
}

// Handoff returns the part of the policy the scheduler reads.
func (p RepositoryPolicy) Handoff() Handoff {
	return Handoff{Mode: p.PullRequestMode, NoMerge: !p.Merges(), BranchDone: p.BranchDone}
}

// NoPullRequest reports whether the work ends with a pushed branch.
func (h Handoff) NoPullRequest() bool { return h.Mode == PullRequestNone }

// KeepsDraft reports whether the pull request stays a draft.
func (h Handoff) KeepsDraft() bool { return h.Mode == PullRequestDraft }
