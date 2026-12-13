package api

import "time"

// Kinds of the check error of the configuration repository.
const (
	// ConfigErrUnreachable: GitHub does not show the repository to the token of the user.
	ConfigErrUnreachable = "unreachable"
	// ConfigErrToken: the user has no usable token.
	ConfigErrToken = "token"
	// ConfigErrFailed: any other failure, for example GitHub is not reachable.
	ConfigErrFailed = "failed"
)

// ConfigRef is a tag or the head of the default branch that names a commit.
type ConfigRef struct {
	Name string `json:"name"`
	// Kind is "tag" or "head".
	Kind string `json:"kind"`
}

// ConfigProblem is something wrong with a file of a state. A warning does not invalidate it.
type ConfigProblem struct {
	Path    string `json:"path,omitempty"`
	Line    int    `json:"line,omitempty"`
	Message string `json:"message"`
	Warning bool   `json:"warning,omitempty"`
}

// ConfigState is one commit of the configuration repository, checked.
type ConfigState struct {
	ID        string `json:"id"`
	CommitSHA string `json:"commit_sha"`
	// Refs name the commit now. They are empty when a tag moved away or the head moved on.
	Refs []ConfigRef `json:"refs"`
	// RefName is the ref that named the commit when it was found.
	RefName string `json:"ref_name"`
	// Untagged is true when only the head of the default branch names the commit, or when no
	// ref does any more.
	Untagged  bool      `json:"untagged"`
	FetchedAt time.Time `json:"fetched_at"`
	// Valid is false for a state with an error in a file. It can never be activated.
	Valid       bool            `json:"valid"`
	Problems    []ConfigProblem `json:"problems"`
	Description string          `json:"description"`
	SkillCount  int             `json:"skill_count"`
	// HasInstructions is true when the state holds an AGENTS.md.
	HasInstructions bool `json:"has_instructions"`
	// HookCount is the number of hook scripts of the state.
	HookCount int `json:"hook_count"`
}

// ConfigActivation is one line of the history: an activation or a rollback.
type ConfigActivation struct {
	ID             string    `json:"id"`
	Kind           string    `json:"kind"`
	CommitSHA      string    `json:"commit_sha"`
	RefName        string    `json:"ref_name"`
	FromCommitSHA  string    `json:"from_commit_sha"`
	At             time.Time `json:"at"`
	UserID         string    `json:"user_id"`
	LooseningCount int       `json:"loosening_count"`
}

// ConfigOverview is the answer of GET /knowledge/config.
type ConfigOverview struct {
	// Repository is "owner/repo", empty when the user named none.
	Repository string       `json:"repository"`
	Active     *ConfigState `json:"active"`
	Previous   *ConfigState `json:"previous"`
	// Candidates are the other valid and invalid states that a ref names now, newest first.
	Candidates []ConfigState `json:"candidates"`
	CheckedAt  *time.Time    `json:"checked_at"`
	// CheckError is the reason the last check failed, empty after a good check. The active
	// state stays whatever it says. CheckErrorKind is one of the ConfigErr constants.
	CheckError     string             `json:"check_error"`
	CheckErrorKind string             `json:"check_error_kind"`
	History        []ConfigActivation `json:"history"`
	// TagsTruncated is true when the repository has more than 100 tags. Argus reads the
	// first 100 that GitHub lists.
	TagsTruncated bool `json:"tags_truncated"`
	// Syncing is true while a check runs.
	Syncing bool `json:"syncing"`
	// SyncStartedAt is the start of the check that runs now, null while none runs. A client
	// compares it with its own clock to tell a stuck check from a running one. The loop gives
	// up a check after 15 minutes and stores the reason in CheckError.
	SyncStartedAt *time.Time `json:"sync_started_at"`
}

// ConfigRepositoryUpdate is the body of PUT /knowledge/config/repository.
type ConfigRepositoryUpdate struct {
	Repository string `json:"repository"`
}

// ConfigSkill is a skill of a state, for the list in the state view.
type ConfigSkill struct {
	Name string `json:"name"`
	// Repository is the lower case owner/name of the repository the skill belongs to, empty
	// for a global skill.
	Repository  string   `json:"repository"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
	Paths       []string `json:"paths"`
	CIJob       string   `json:"ci_job"`
	FileCount   int      `json:"file_count"`
	Bytes       int      `json:"bytes"`
}

// ConfigFile is a file of a state in the list of its files.
type ConfigFile struct {
	Path   string `json:"path"`
	Size   int    `json:"size"`
	Binary bool   `json:"binary"`
}

// ConfigStateDetail is the answer of GET /knowledge/config/states/{id}.
type ConfigStateDetail struct {
	ConfigState
	Skills []ConfigSkill `json:"skills"`
	Files  []ConfigFile  `json:"files"`
}

// File diff statuses.
const (
	FileAdded   = "added"
	FileRemoved = "removed"
	FileChanged = "changed"
)

// FileDiff is one file that differs between the active state and another one. Old and New hold
// the text of the side. A side is empty when the file is missing there or when its content is
// not shown: Omitted is true then, for a binary file and for one above the cap.
type FileDiff struct {
	Path   string `json:"path"`
	Status string `json:"status"`
	Old    string `json:"old"`
	New    string `json:"new"`
	// Omitted is true when at least one side has content that is not shown.
	Omitted bool `json:"omitted"`
	Binary  bool `json:"binary"`
}

// LooseItem is one change that makes the sandbox, the permissions or the hooks weaker.
type LooseItem struct {
	// Kind is one of network-allow-added, network-deny-removed, permission-allow-added,
	// permission-deny-removed, write-allow-added, write-deny-removed, read-deny-removed,
	// hook-added, hook-removed, hook-file-added, hook-file-removed, hook-file-changed.
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

// ConfigDiff is the answer of GET /knowledge/config/states/{id}/diff: what changes when the
// state replaces the active one.
type ConfigDiff struct {
	// Against is the commit of the active state, empty on a first activation.
	Against string     `json:"against"`
	Files   []FileDiff `json:"files"`
	// Loosening lists what makes the state weaker than the active one. It is empty for an
	// invalid state, which cannot be activated.
	Loosening []LooseItem `json:"loosening"`
	// LooseningToken is what the owner sends back to confirm exactly this list. It is empty
	// when the list is.
	LooseningToken string `json:"loosening_token"`
	// Gates lists the changes of the pipelines that can weaken a gate, apart from the file
	// diff. It is empty for an invalid state.
	Gates []GateChange `json:"gates"`
	// GateTokens maps each group of Gates that has entries to the token that confirms it.
	GateTokens map[string]string `json:"gate_tokens"`
}

// GateChange is one change of a pipeline that can weaken a gate. Group is review, own-steps or
// pipelines. Old and New are plain text. An empty model or effort means the setting of the
// workspace.
type GateChange struct {
	Group    string `json:"group"`
	Kind     string `json:"kind"`
	Pipeline string `json:"pipeline"`
	Step     string `json:"step,omitempty"`
	Old      string `json:"old"`
	New      string `json:"new"`
}

// ConfigConfirm is the body of the activation and of the rollback. ConfirmLoosening is the
// LooseningToken of the diff the owner saw. It is needed only when the diff has loosening items.
// ConfirmGates maps a group to its token from GateTokens. Every group that the state changes
// needs its token.
type ConfigConfirm struct {
	ConfirmLoosening string            `json:"confirm_loosening"`
	ConfirmGates     map[string]string `json:"confirm_gates,omitempty"`
}
