package api

import "time"

// The scopes of a knowledge item.
const (
	// KnowledgeGlobal is a skill of the active state of the configuration repository.
	KnowledgeGlobal = "global"
	// KnowledgeOwner is a skill of the active state that belongs to one repository of other
	// people, from repositories/<owner>/<name>/skills. RepositoryName is that repository.
	KnowledgeOwner = "owner"
	// KnowledgeRepository is a skill a repository carries under .agents/skills.
	KnowledgeRepository = "repository"
)

// The kinds of a knowledge item.
const (
	KnowledgeKindSkill    = "skill"
	KnowledgeKindDecision = "decision"
)

// The codes of RepoKnowledge.Error. The web app has a text for each.
const (
	// RepoErrNotFound: GitHub does not show the repository or its default branch to the token.
	RepoErrNotFound = "not_found"
	// RepoErrToken: the user has no usable token.
	RepoErrToken = "token"
	// RepoErrRateLimited: GitHub limits the requests of the token.
	RepoErrRateLimited = "rate_limited"
	// RepoErrTruncated: the tree is too large for GitHub to list in one answer.
	RepoErrTruncated = "truncated"
	// RepoErrUnexpected: the read panicked.
	RepoErrUnexpected = "unexpected"
	// RepoErrFailed: any other failure.
	RepoErrFailed = "failed"
)

// RepoKnowledge says what the agent files of a repository look like, as the index read them.
// It is always set on a repository. Indexed is false until the first read ended.
type RepoKnowledge struct {
	Indexed bool `json:"indexed"`
	// RefreshedAt is when the last read ended, good or bad.
	RefreshedAt *time.Time `json:"refreshed_at"`
	// Error is the code of the cause of the last failed read (a RepoErr constant), empty after a
	// good one. It is never text from GitHub. The rest shows the last good read.
	Error string `json:"error"`
	// Note is a remark about the last good read, for example that skills were left out.
	Note      string `json:"note"`
	HasAgents bool   `json:"has_agents_md"`
	HasClaude bool   `json:"has_claude_md"`
	HasLink   bool   `json:"has_skills_link"`
	// InstructionLink is true when AGENTS.md or CLAUDE.md exists as a link. It counts as present,
	// but sessions get only regular files.
	InstructionLink bool `json:"instruction_link"`
	SkillCount      int  `json:"skill_count"`
	SkillIssues     int  `json:"skill_problems"`
	// HasConcept is true when docs/concept.md exists on the default branch.
	HasConcept bool   `json:"has_concept"`
	HeadSHA    string `json:"head_sha"`
	// Refreshing is true while a read of the repository runs.
	Refreshing bool `json:"refreshing"`
	// PrepareOpen is true while an open work item adds the agent files.
	PrepareOpen bool `json:"prepare_open"`
}

// RepoSkill is one skill of a repository in the detail of its knowledge.
type RepoSkill struct {
	Name        string   `json:"name"`
	Path        string   `json:"path"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
	Paths       []string `json:"paths"`
	CIJob       string   `json:"ci_job"`
	Problem     string   `json:"problem"`
	SourceURL   string   `json:"source_url"`
}

// RepoKnowledgeDetail is the answer of the knowledge of one repository.
type RepoKnowledgeDetail struct {
	RepoKnowledge
	Skills []RepoSkill `json:"skills"`
}

// KnowledgeItem is one row of the Knowledge view.
type KnowledgeItem struct {
	Kind  string `json:"kind"`
	Scope string `json:"scope"`
	// RepositoryID and RepositoryName name the repository of a repository skill. They are empty
	// for a global skill.
	RepositoryID   string   `json:"repository_id"`
	RepositoryName string   `json:"repository_name"`
	Name           string   `json:"name"`
	Description    string   `json:"description"`
	Tags           []string `json:"tags"`
	Paths          []string `json:"paths"`
	CIJob          string   `json:"ci_job"`
	// SourceURL is the GitHub URL of the file at the indexed commit.
	SourceURL string `json:"source_url"`
	// Version is the active configuration commit for a global skill, and the commit the
	// repository was read at for a repository skill.
	Version string `json:"version"`
	// Problem says why the skill is never used. It is empty for a skill that is fine.
	Problem string `json:"problem"`
	// The rest is set for a decision record. ID opens the record, Name is "ADR-0003" and
	// Description is the first line of the decision.
	ID     string `json:"id,omitempty"`
	Number int    `json:"number,omitempty"`
	Title  string `json:"title,omitempty"`
	Status string `json:"status,omitempty"`
	// Duplicate is true when another file has the number of the record.
	Duplicate bool `json:"duplicate,omitempty"`
	// FromConfig is true for a decision record that the configuration repository keeps for a
	// repository of other people. Name is then "owner ADR-0003".
	FromConfig bool `json:"from_config,omitempty"`
}

// KnowledgeList is the answer of the search over all knowledge.
type KnowledgeList struct {
	Items []KnowledgeItem `json:"items"`
	// Tags lists every tag of any skill, so the filter can offer them whatever else is selected.
	Tags []string `json:"tags"`
}
