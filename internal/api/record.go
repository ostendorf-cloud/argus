package api

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/ostendorf-cloud/argus/internal/frontmatter"
)

// Kinds of a decision. The server sets the kind when it writes the row.
const (
	// DecisionRoutine is a fixed option with no content of its own.
	DecisionRoutine = "routine"
	// DecisionDecision is an answer in which the owner wrote or changed something.
	DecisionDecision = "decision"
)

// Scopes of a decision record.
const (
	RecordScopeRepository = "repository"
	RecordScopeGlobal     = "global"
)

// The three headings that give a record its structure. Text inside a record must not hold a
// line that equals one of them.
const (
	RecordHeadingContext      = "## Context and Problem Statement"
	RecordHeadingDecision     = "## Decision Outcome"
	RecordHeadingConsequences = "### Consequences"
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

// ADRProposal is the text of a record: what a plan proposes and what the owner writes. The
// text becomes a file in English, so every part is required.
type ADRProposal struct {
	Title        string `json:"title"`
	Context      string `json:"context"`
	Decision     string `json:"decision"`
	Consequences string `json:"consequences"`
	// Slice is the key of the slice whose pull request carries the file. Empty means the
	// first slice of the plan.
	Slice string `json:"slice,omitempty"`
}

// Validate checks the text of a record against what its file can hold: single lines for the
// title, no heading of the record format inside a text, no text that starts or ends with a
// blank line.
func (a ADRProposal) Validate() error {
	if err := text("the record title", a.Title, 1, MaxADRTitle, false); err != nil {
		return err
	}
	if a.Title != strings.TrimSpace(a.Title) {
		return errors.New("the record title must not start or end with white space")
	}
	if !frontmatter.ValidText(a.Title) {
		return errors.New("the record title holds a character that a record file cannot hold")
	}
	for _, f := range []struct{ name, value string }{{"context", a.Context}, {"decision", a.Decision}, {"consequences", a.Consequences}} {
		if err := text("the record "+f.name, f.value, 1, MaxADRText, true); err != nil {
			return err
		}
		if !frontmatter.ValidText(f.value) {
			return fmt.Errorf("the record %s holds a character that a record file cannot hold", f.name)
		}
		for _, l := range strings.Split(f.value, "\n") {
			switch strings.TrimRight(l, " ") {
			case RecordHeadingContext, RecordHeadingDecision, RecordHeadingConsequences:
				return fmt.Errorf("the record %s holds a line that is a heading of the record format", f.name)
			}
		}
	}
	return nil
}

// validateADRs checks the records a plan proposes. keys are the slice keys of the plan.
func validateADRs(list []ADRProposal, keys map[string]bool) error {
	if len(list) > MaxADRProposals {
		return fmt.Errorf("the plan proposes %d records, the limit is %d", len(list), MaxADRProposals)
	}
	for i, a := range list {
		if err := a.Validate(); err != nil {
			return fmt.Errorf("record proposal %d: %w", i+1, err)
		}
		if a.Slice != "" && !keys[a.Slice] {
			return fmt.Errorf("record proposal %d: the slice %q is no slice of the plan", i+1, a.Slice)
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
// rejected.
type ADRState struct {
	State string `json:"state"`
}

// Decision is a recorded answer.
type Decision struct {
	ID             string `json:"id"`
	RepositoryName string `json:"repository_name"`
	RepositoryID   string `json:"repository_id"`
	WorkItemID     string `json:"work_item_id"`
	// WorkItemDeleted is true when the work item was deleted. The link would answer 404.
	WorkItemDeleted bool `json:"work_item_deleted,omitempty"`
	// Kind is routine or decision.
	Kind     string `json:"kind"`
	Question string `json:"question"`
	// Msg is Question as a message key with parameters, absent for a row without one.
	Msg    *Msg   `json:"msg,omitempty"`
	Answer string `json:"answer"`
	// CardReason is why the card that the answer closed was opened.
	CardReason string `json:"card_reason"`
	// RecordWorkItemID is the work item that adds the record the decision was promoted to,
	// empty when it was not promoted or that work item was cancelled.
	RecordWorkItemID string    `json:"record_work_item_id,omitempty"`
	DecidedAt        time.Time `json:"decided_at"`
}

// DecisionRecord is a decision record file as the index read it. The file is the truth, this
// is a cache of it.
type DecisionRecord struct {
	ID string `json:"id"`
	// Scope is repository or global. A global record has no repository.
	Scope          string `json:"scope"`
	RepositoryID   string `json:"repository_id"`
	RepositoryName string `json:"repository_name"`
	Number         int    `json:"number"`
	Title          string `json:"title"`
	// Status is proposed, accepted, rejected, deprecated or superseded. It is empty when the
	// file does not parse.
	Status string `json:"status"`
	// SupersededBy is the number of the newer record of a superseded record, else 0.
	SupersededBy int `json:"superseded_by"`
	// SupersededByID is the id of that record when the index holds it.
	SupersededByID string `json:"superseded_by_id,omitempty"`
	Date           string `json:"date"`
	// Summary is the first line of the decision.
	Summary string `json:"summary"`
	// Body is the Markdown after the front matter. Only the detail has it.
	Body string `json:"body,omitempty"`
	Path string `json:"path"`
	// SourceURL is the GitHub URL of the file at the commit it was read at.
	SourceURL string `json:"source_url"`
	// Version is that commit.
	Version string `json:"version"`
	// Problem says why the file does not parse. Duplicate is true when another file has the
	// same number.
	Problem   string `json:"problem"`
	Duplicate bool   `json:"duplicate"`
	// FromConfig is true for a record that the configuration repository keeps for a repository
	// of other people, in repositories/<owner>/<name>/decisions. RepositoryID and
	// RepositoryName then name the repository it belongs to, and SourceURL points into the
	// configuration repository.
	FromConfig bool `json:"from_config"`
}

// NewDecisionRecord is the body of POST /decision-records. It creates a work item that adds
// the record as a file.
type NewDecisionRecord struct {
	ADRProposal
	// RepositoryID is the repository the record belongs to. Empty with Scope global means the
	// configuration repository.
	RepositoryID string `json:"repository_id"`
	// Scope is global for a record that holds for the whole workspace, else empty.
	Scope string `json:"scope"`
	// Supersedes is the number of an accepted record of the same scope that the new one
	// replaces, 0 for none.
	Supersedes int `json:"supersedes"`
	// DecisionID promotes an owner decision: the new work item remembers it.
	DecisionID string `json:"decision_id"`
}

// Validate checks the body of a new record.
func (n NewDecisionRecord) Validate() error {
	if err := n.ADRProposal.Validate(); err != nil {
		return err
	}
	if n.Slice != "" {
		return errors.New("slice is not part of this request")
	}
	switch {
	case n.Scope != "" && n.Scope != RecordScopeGlobal:
		return errors.New("scope must be empty or global")
	case n.Scope == RecordScopeGlobal && n.RepositoryID != "":
		return errors.New("a global record has no repository")
	case n.Scope == "" && n.RepositoryID == "":
		return errors.New("name a repository or set the scope to global")
	case n.Supersedes < 0 || n.Supersedes > 9999:
		return errors.New("supersedes must be a record number")
	}
	return nil
}

// DecisionRecordCreated is the answer of POST /decision-records.
type DecisionRecordCreated struct {
	WorkItemID string `json:"work_item_id"`
}

// Limits of the files that a job hands to the session, shared by the server and the runner.
const (
	// MaxJobFiles is the largest number of files of one job.
	MaxJobFiles = 16
	// MaxJobFile is the largest file of a job in bytes.
	MaxJobFile = 64 << 10
)

// JobFileNameRE is what the name of a job file must match.
var JobFileNameRE = regexp.MustCompile(`^[a-z0-9-]{1,80}\.md$`)

// JobFile is a file that the runner writes below the out directory of the session, in
// files/<Name>. The session copies it into the work tree unchanged.
type JobFile struct {
	Name    string `json:"name"`
	Content string `json:"content"`
}
