package api

import "time"

// IntakeGitHubSettings are the settings of a source of the kind github_issues.
type IntakeGitHubSettings struct {
	// Label marks the issues to take. It has no default.
	Label string `json:"label"`
	// Repositories are ids of registered repositories. Empty means all of them.
	Repositories []string `json:"repositories"`
	// OtherAuthors also takes issues of other accounts than the owner.
	OtherAuthors bool `json:"other_authors"`
}

// IntakeSource is a source of incoming work. The key is never in it, only its hint.
type IntakeSource struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Name string `json:"name"`
	// RepositoryID is the fixed repository of an api source. Empty for github_issues.
	RepositoryID   string `json:"repository_id"`
	RepositoryName string `json:"repository_name"`
	// Mode is inbox or auto.
	Mode string `json:"mode"`
	// State is active or paused.
	State  string                `json:"state"`
	GitHub *IntakeGitHubSettings `json:"github,omitempty"`
	// HasKey and KeyHint describe the key of an api source. KeyHint is its last four characters.
	HasKey       bool       `json:"has_key"`
	KeyHint      string     `json:"key_hint"`
	KeyCreatedAt *time.Time `json:"key_created_at"`
	// NewItems is the number of items that wait for the owner.
	NewItems  int       `json:"new_items"`
	CreatedAt time.Time `json:"created_at"`
	// HooksWithoutIssues names the repositories of a github_issues source whose webhook was made
	// before the event issues existed. The poll covers them. Making the webhook again fixes it.
	HooksWithoutIssues []string `json:"hooks_without_issues"`
	// Skipped says what the polls of a github_issues source left out.
	Skipped IntakeSkipped `json:"skipped"`
}

// IntakeSkipped is the running count of the issues a source left out because their text broke a
// rule or the store kept failing on them, with the last reason and its time. Link is the
// address of the last skipped issue, empty when unknown. The reason holds no text of an issue.
type IntakeSkipped struct {
	Count  int        `json:"count"`
	Reason string     `json:"reason"`
	At     *time.Time `json:"at"`
	Link   string     `json:"link"`
}

// NewIntakeSource is the body of POST /intake/sources.
type NewIntakeSource struct {
	Kind         string                `json:"kind"`
	Name         string                `json:"name"`
	RepositoryID string                `json:"repository_id"`
	Mode         string                `json:"mode"`
	GitHub       *IntakeGitHubSettings `json:"github"`
}

// IntakeSourcePatch is the body of PATCH /intake/sources/{id}. A missing field stays.
type IntakeSourcePatch struct {
	Name         *string               `json:"name"`
	RepositoryID *string               `json:"repository_id"`
	Mode         *string               `json:"mode"`
	State        *string               `json:"state"`
	GitHub       *IntakeGitHubSettings `json:"github"`
}

// IntakeSourceCreated is a new source. Key holds the key of an api source, this once.
type IntakeSourceCreated struct {
	IntakeSource
	Key string `json:"key,omitempty"`
}

// IntakeKey is a new key of an api source, shown once.
type IntakeKey struct {
	Source IntakeSource `json:"source"`
	Key    string       `json:"key"`
}

// IntakeItem is one piece of incoming work. The title and the body are data of the outside
// system, shown as text.
type IntakeItem struct {
	ID             string `json:"id"`
	SourceID       string `json:"source_id"`
	SourceName     string `json:"source_name"`
	SourceKind     string `json:"source_kind"`
	RepositoryID   string `json:"repository_id"`
	RepositoryName string `json:"repository_name"`
	ExternalID     string `json:"external_id"`
	Title          string `json:"title"`
	Body           string `json:"body"`
	// BodyTruncated is true when the list cut the body.
	BodyTruncated bool   `json:"body_truncated"`
	Link          string `json:"link"`
	// State is new, accepted, rejected or superseded.
	State      string     `json:"state"`
	WorkItemID string     `json:"work_item_id"`
	ReceivedAt time.Time  `json:"received_at"`
	DecidedAt  *time.Time `json:"decided_at"`
	// IgnoredUpdates counts the updates that came after the owner decided and changed nothing.
	IgnoredUpdates int `json:"ignored_updates"`
	// Version counts the changes of the title and the text. An accept names the version it saw.
	Version int `json:"version"`
}

// IntakeAccept is the body of POST /intake/items/{id}/accept. It may be empty.
type IntakeAccept struct {
	// Priority is 0, 1 or 2. Missing means normal.
	Priority *int `json:"priority"`
	// Version is the version of the item the owner saw. It is required. An item that changed
	// since then answers 409 and the owner looks again.
	Version int `json:"version"`
}

// IntakeAccepted is the answer to an accept.
type IntakeAccepted struct {
	Item     IntakeItem `json:"item"`
	WorkItem WorkItem   `json:"work_item"`
}

// IntakeSummary is what the sidebar needs.
type IntakeSummary struct {
	// New is the number of items that wait for the owner.
	New int `json:"new"`
}

// IntakeOrigin says that a work item was made from an intake item.
type IntakeOrigin struct {
	SourceName string `json:"source_name"`
	SourceKind string `json:"source_kind"`
	ExternalID string `json:"external_id"`
	// Link is the link back to the item in the outside system. It may be empty.
	Link string `json:"link"`
}

// IntakeIncoming is the body of POST /intake/{source}/items.
type IntakeIncoming struct {
	ExternalID string `json:"external_id"`
	Title      string `json:"title"`
	Body       string `json:"body"`
	Link       string `json:"link"`
}

// IntakeReceipt is the answer of the route of an api source.
type IntakeReceipt struct {
	ID string `json:"id"`
	// Status is created, updated, unchanged, ignored or revived.
	Status string `json:"status"`
	// State is the state of the item: new, accepted, rejected or superseded.
	State      string `json:"state"`
	WorkItemID string `json:"work_item_id,omitempty"`
}
