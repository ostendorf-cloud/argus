package api

import (
	"fmt"
	"time"
)

// MaxLearnings is the largest number of proposals one learnings step may give: global skills
// and global records together. The server drops the rest with a note.
const MaxLearnings = 2

// Learnings is the result of a learnings step: knowledge that is reusable beyond the
// repository, in the same format as the global proposals of a plan. Every record is global, so
// the flag need not be set. An empty value is the normal answer.
type Learnings struct {
	GlobalSkills []SkillProposal `json:"global_skills,omitempty"`
	ADRs         []ADRProposal   `json:"adrs,omitempty"`
}

// Empty reports whether the learnings propose nothing.
func (l Learnings) Empty() bool { return len(l.GlobalSkills) == 0 && len(l.ADRs) == 0 }

// Validate checks the learnings as the agent CLI and the runner check them. The count is
// bounded loosely: the server keeps MaxLearnings and drops the rest with a note. A text over
// MaxSkillText is left to the server for the same reason.
func (l Learnings) Validate() error {
	if len(l.ADRs) > maxGlobalSkillsPerPlan {
		return fmt.Errorf("the learnings propose %d records, the limit is %d", len(l.ADRs), maxGlobalSkillsPerPlan)
	}
	for i, a := range l.ADRs {
		if err := a.Validate(); err != nil {
			return fmt.Errorf("record proposal %d: %w", i+1, err)
		}
		if a.Slice != "" {
			return fmt.Errorf("record proposal %d: a learning names no slice", i+1)
		}
	}
	return validateGlobalSkills(l.GlobalSkills)
}

// Global marks every record as global. The server calls it before the proposals are stored, so
// an accepted record always goes to the configuration repository.
func (l Learnings) Global() Learnings {
	out := Learnings{GlobalSkills: l.GlobalSkills, ADRs: make([]ADRProposal, len(l.ADRs))}
	for i, a := range l.ADRs {
		a.Global = true
		out.ADRs[i] = a
	}
	return out
}

// States of the learnings step of a work item, as LearningInfo.State says them.
const (
	// LearningSkipped: the step does not run. Reason says why.
	LearningSkipped = "skipped"
	// LearningPending: the step waits for a runner.
	LearningPending = "pending"
	// LearningRunning: a session works on it.
	LearningRunning = "running"
	// LearningNothing: the session found nothing reusable.
	LearningNothing = "nothing"
	// LearningProposed: proposals wait for the owner.
	LearningProposed = "proposed"
	// LearningDone: the owner decided on every proposal.
	LearningDone = "done"
	// LearningFailed: the session failed or ran out of time. It is not tried again.
	LearningFailed = "failed"
)

// Reasons why the learnings step of a work item is skipped, as LearningInfo.Reason says them.
const (
	LearningSkipSwitch   = "switch_off"
	LearningSkipNoConfig = "no_config_repo"
	LearningSkipConfig   = "config_repo"
	LearningSkipNoMerge  = "no_pull_request"
)

// LearningInfo is the learnings step of a finished work item. The proposals are in the form of
// the global proposals of a plan, so the same parts of the web app show them.
type LearningInfo struct {
	// State is skipped, pending, running, nothing, proposed, done or failed.
	State string `json:"state"`
	// Reason is the cause of a skip (one of the LearningSkip values) or the error of a failure.
	Reason  string `json:"reason"`
	Summary string `json:"summary"`
	// ADRs and GlobalSkills are the proposals, ADRStates and SkillStates their states in the
	// same order: proposed, accepted or rejected.
	ADRs         []ADRProposal   `json:"adrs"`
	ADRStates    []ADRState      `json:"adr_states"`
	GlobalSkills []SkillProposal `json:"global_skills"`
	SkillStates  []ADRState      `json:"skill_states"`
	CreatedAt    time.Time       `json:"created_at"`
	UpdatedAt    time.Time       `json:"updated_at"`
	DecidedAt    *time.Time      `json:"decided_at"`
}

// LearningDecision is the body of POST /work-items/{id}/learnings/decide: one choice per
// proposal, in the order of LearningInfo, like the choices of a plan approval.
type LearningDecision struct {
	ADRs   []ADRChoice   `json:"adrs"`
	Skills []SkillChoice `json:"skills"`
}

// LearningSettings is the body of PUT /settings/learnings and its answer.
type LearningSettings struct {
	// ProposeLearnings is the switch "Propose learnings after a merge" of the workspace.
	ProposeLearnings bool `json:"propose_learnings"`
}
