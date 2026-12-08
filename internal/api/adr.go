package api

import (
	"errors"
	"fmt"
	"time"
)

// Kinds of a decision. The server sets the kind when it writes the row.
const (
	// DecisionRoutine is a fixed option with no content of its own.
	DecisionRoutine = "routine"
	// DecisionDecision is an answer in which the owner wrote or changed something.
	DecisionDecision = "decision"
	// DecisionADR is a decision that the owner promoted to an architecture decision record.
	DecisionADR = "adr"
)

// Statuses of an architecture decision record.
const (
	ADRProposed   = "proposed"
	ADRAccepted   = "accepted"
	ADRSuperseded = "superseded"
	ADRRejected   = "rejected"
)

// Scopes of an architecture decision record.
const (
	ADRScopeRepository = "repository"
	ADRScopeGlobal     = "global"
)

// Limits of the text of a record. Session output is untrusted, so the plan checks them too.
const (
	// MaxADRProposals is the largest number of records one plan proposes.
	MaxADRProposals = 5
	// MaxADRTitle is the longest title in characters.
	MaxADRTitle = 120
	// MaxADRText is the longest context, decision or consequences text in characters.
	MaxADRText = 8000
)

// ADRProposal is the text of a record: what a plan proposes and what the owner writes.
type ADRProposal struct {
	Title        string `json:"title"`
	Context      string `json:"context"`
	Decision     string `json:"decision"`
	Consequences string `json:"consequences"`
}

// Validate checks the text of a record. The title and the decision are required, the context
// and the consequences are optional.
func (a ADRProposal) Validate() error {
	if err := text("the ADR title", a.Title, 1, MaxADRTitle, false); err != nil {
		return err
	}
	if err := text("the ADR decision", a.Decision, 1, MaxADRText, true); err != nil {
		return err
	}
	for _, f := range []struct{ name, value string }{{"context", a.Context}, {"consequences", a.Consequences}} {
		if f.value == "" {
			continue
		}
		if err := text("the ADR "+f.name, f.value, 1, MaxADRText, true); err != nil {
			return err
		}
	}
	return nil
}

// validateADRs checks the records a plan proposes.
func validateADRs(list []ADRProposal) error {
	if len(list) > MaxADRProposals {
		return fmt.Errorf("the plan proposes %d ADRs, the limit is %d", len(list), MaxADRProposals)
	}
	for i, a := range list {
		if err := a.Validate(); err != nil {
			return fmt.Errorf("ADR proposal %d: %w", i+1, err)
		}
	}
	return nil
}

// Decisions of the owner on a proposed record at the plan gate.
const (
	ADRAccept = "accept"
	ADRReject = "reject"
)

// ADRChoice is the decision of the owner on one proposal of a plan.
type ADRChoice struct {
	// Decision is accept or reject.
	Decision string `json:"decision"`
	// Proposal is the record as the owner edited it, only read on accept. Nil means the
	// proposal as it is.
	Proposal *ADRProposal `json:"proposal,omitempty"`
}

// ADRState is the state of one proposal of a plan after the gate: proposed, accepted or
// rejected. ID is the record that an accepted or rejected proposal became.
type ADRState struct {
	State string `json:"state"`
	ID    string `json:"id,omitempty"`
}

// Decision is a recorded answer.
type Decision struct {
	ID             string `json:"id"`
	RepositoryName string `json:"repository_name"`
	RepositoryID   string `json:"repository_id"`
	WorkItemID     string `json:"work_item_id"`
	// WorkItemDeleted is true when the work item was deleted. The link would answer 404.
	WorkItemDeleted bool `json:"work_item_deleted,omitempty"`
	// Kind is routine, decision or adr.
	Kind     string `json:"kind"`
	Question string `json:"question"`
	// Msg is Question as a message key with parameters, absent for a row without one.
	Msg    *Msg   `json:"msg,omitempty"`
	Answer string `json:"answer"`
	// CardReason is why the card that the answer closed was opened.
	CardReason string `json:"card_reason"`
	// ADRID is the record the decision was promoted to, empty when it was not.
	ADRID     string    `json:"adr_id,omitempty"`
	DecidedAt time.Time `json:"decided_at"`
}

// ADR is an architecture decision record.
type ADR struct {
	ID string `json:"id"`
	// Number counts per scope: one sequence per repository and one for the workspace.
	Number int `json:"number"`
	// Scope is repository or global. A global record has no repository.
	Scope          string `json:"scope"`
	RepositoryID   string `json:"repository_id"`
	RepositoryName string `json:"repository_name"`
	Title          string `json:"title"`
	// Status is proposed, accepted, superseded or rejected.
	Status       string `json:"status"`
	Context      string `json:"context"`
	Decision     string `json:"decision"`
	Consequences string `json:"consequences"`
	// SupersedesID is the record this one replaces. SupersededByID is the record that
	// replaces this one.
	SupersedesID   string `json:"supersedes_id,omitempty"`
	SupersededByID string `json:"superseded_by_id,omitempty"`
	// WorkItemID and DecisionID name the work and the decision the record came from.
	WorkItemID string `json:"work_item_id,omitempty"`
	// WorkItemTitle is the title of the source work item, empty when it is gone.
	WorkItemTitle string `json:"work_item_title,omitempty"`
	// WorkItemDeleted is true when the source work item was deleted. The id stays for the record.
	WorkItemDeleted bool      `json:"work_item_deleted,omitempty"`
	DecisionID      string    `json:"decision_id,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
	// Events lists the statuses of the record in order. Only the detail has them.
	Events []ADREvent `json:"events,omitempty"`
}

// ADREvent is one status of a record.
type ADREvent struct {
	At     time.Time `json:"at"`
	Status string    `json:"status"`
	Note   string    `json:"note,omitempty"`
}

// NewADR is the body of POST /adrs.
type NewADR struct {
	ADRProposal
	// RepositoryID is the repository the record belongs to. Empty means global.
	RepositoryID string `json:"repository_id"`
	// Status is proposed or accepted. Empty means accepted.
	Status string `json:"status"`
	// SupersedesID names an accepted record of the same scope that the new one replaces. The
	// new record must then be accepted.
	SupersedesID string `json:"supersedes_id"`
	// DecisionID promotes a decision: the new record remembers it and its work item.
	DecisionID string `json:"decision_id"`
}

// ADRPatch is the body of PATCH /adrs/{id}. A proposed record may change every field. Any
// other record may only change the title: the decision is superseded by a new record.
type ADRPatch struct {
	Title        *string `json:"title"`
	Context      *string `json:"context"`
	Decision     *string `json:"decision"`
	Consequences *string `json:"consequences"`
}

// ErrADRStatus is the validation error of an unknown status.
var ErrADRStatus = errors.New("the status must be proposed or accepted")

// Validate checks the body of a new record.
func (n NewADR) Validate() error {
	if err := n.ADRProposal.Validate(); err != nil {
		return err
	}
	switch n.Status {
	case "", ADRProposed, ADRAccepted:
	default:
		return ErrADRStatus
	}
	if n.SupersedesID != "" && n.Status == ADRProposed {
		return errors.New("a record that replaces another one must be accepted")
	}
	return nil
}
