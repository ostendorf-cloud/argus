package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
)

var (
	// ErrADRState means the status of a record does not allow the change.
	ErrADRState = errors.New("the status of the ADR does not allow this change")
	// ErrADRLocked means the request edits the decision, context or consequences of a record
	// that is not proposed any more. Such a record is superseded by a new one.
	ErrADRLocked = errors.New("only a proposed ADR can change its text, supersede it with a new one")
	// ErrADRScope means a record replaces one of another scope.
	ErrADRScope = errors.New("a record can only replace a record of its own scope")
	// ErrADRDecisionRepository means a promoted decision belongs to another repository than
	// the record. A global record may come from any decision.
	ErrADRDecisionRepository = errors.New("the decision belongs to another repository than the ADR")
	// ErrADRPromoted means the decision is already the source of a record.
	ErrADRPromoted = errors.New("the decision is already promoted to an ADR")
	// ErrADRDecision means the choices of the owner do not fit the ADR proposals of the plan.
	ErrADRDecision = errors.New("the ADR decisions do not fit the plan")
)

// NewADR is a record to create.
type NewADR struct {
	api.NewADR
	// WorkItemID is the work item the record came from, empty for a record the owner wrote.
	// A promoted decision sets it.
	WorkItemID string
}

const adrSelect = `SELECT a.id, a.number, COALESCE(a.repository_id, ''), COALESCE(p.name, ''), a.title, a.status,
		a.context, a.decision, a.consequences, COALESCE(a.supersedes_id, ''), COALESCE(nx.id, ''),
		COALESCE(a.work_item_id, ''), COALESCE(wi.title, ''), (a.work_item_id IS NOT NULL AND wi.id IS NULL),
		COALESCE(a.decision_id, ''), a.created_at, a.updated_at
	FROM adr a LEFT JOIN repository p ON p.id = a.repository_id
	LEFT JOIN adr nx ON nx.supersedes_id = a.id
	LEFT JOIN work_item wi ON wi.id = a.work_item_id AND wi.deleted_at IS NULL`

func scanADR(row pgx.Row) (api.ADR, error) {
	var a api.ADR
	err := row.Scan(&a.ID, &a.Number, &a.RepositoryID, &a.RepositoryName, &a.Title, &a.Status, &a.Context, &a.Decision,
		&a.Consequences, &a.SupersedesID, &a.SupersededByID, &a.WorkItemID, &a.WorkItemTitle, &a.WorkItemDeleted, &a.DecisionID, &a.CreatedAt, &a.UpdatedAt)
	a.Scope = api.ADRScopeRepository
	if a.RepositoryID == "" {
		a.Scope = api.ADRScopeGlobal
	}
	a.CreatedAt = a.CreatedAt.UTC()
	a.UpdatedAt = a.UpdatedAt.UTC()
	return a, err
}

// ADRFilter narrows ListADRs.
type ADRFilter struct {
	// Scope is repository, global or empty for both.
	Scope string
	// RepositoryID narrows the list to the records of one repository. The global records stay
	// out unless Scope is empty and WithGlobal is set.
	RepositoryID string
	// WithGlobal adds the global records to a RepositoryID filter.
	WithGlobal bool
	// Status is a status or empty for every status.
	Status string
	Query  string
}

// ListADRs returns the newest 200 records that match the filter, newest first.
func (s *Store) ListADRs(ctx context.Context, f ADRFilter) ([]api.ADR, error) {
	rows, err := s.pool.Query(ctx, adrSelect+`
		WHERE a.workspace_id = $1
			AND ($2 = '' OR ($2 = 'global' AND a.repository_id IS NULL) OR ($2 = 'repository' AND a.repository_id IS NOT NULL))
			AND ($3 = '' OR a.repository_id = $3 OR ($4 AND a.repository_id IS NULL))
			AND ($5 = '' OR a.status = $5)
			AND ($6 = '' OR a.search @@ plainto_tsquery('simple', $6))
		ORDER BY a.created_at DESC, a.id LIMIT 200`,
		s.workspaceID, f.Scope, f.RepositoryID, f.WithGlobal, f.Status, f.Query)
	out, err := collect(rows, err, scanADR)
	if err != nil {
		return nil, fmt.Errorf("list ADRs: %w", err)
	}
	return out, nil
}

// GetADR returns one record with its events, or ErrNotFound.
func (s *Store) GetADR(ctx context.Context, id string) (api.ADR, error) {
	a, err := scanADR(s.pool.QueryRow(ctx, adrSelect+` WHERE a.id = $1 AND a.workspace_id = $2`, id, s.workspaceID))
	if err != nil {
		return api.ADR{}, fmt.Errorf("get ADR %s: %w", id, notFound(err))
	}
	rows, err := s.pool.Query(ctx, `SELECT at, status, note FROM adr_event
		WHERE adr_id = $1 AND workspace_id = $2 ORDER BY id`, id, s.workspaceID)
	a.Events, err = collect(rows, err, func(row pgx.Row) (api.ADREvent, error) {
		var e api.ADREvent
		err := row.Scan(&e.At, &e.Status, &e.Note)
		e.At = e.At.UTC()
		return e, err
	})
	if err != nil {
		return api.ADR{}, fmt.Errorf("list the events of ADR %s: %w", id, err)
	}
	return a, nil
}

// CreateADR creates a record. The number is the next one of the scope. A record that
// replaces another one marks it superseded in the same transaction. A promoted decision
// becomes kind adr.
func (s *Store) CreateADR(ctx context.Context, n NewADR) (api.ADR, error) {
	var id string
	err := s.inTx(ctx, func(tx pgx.Tx) (err error) {
		id, err = s.createADR(ctx, tx, n)
		return err
	})
	if err != nil {
		return api.ADR{}, err
	}
	return s.GetADR(ctx, id)
}

// createADR is CreateADR inside a transaction. It returns the id of the new record.
func (s *Store) createADR(ctx context.Context, tx pgx.Tx, n NewADR) (string, error) {
	status := n.Status
	if status == "" {
		status = api.ADRAccepted
	}
	var repo any
	scope := "global"
	if n.RepositoryID != "" {
		var found string
		if err := tx.QueryRow(ctx, `SELECT id FROM repository WHERE id = $1 AND workspace_id = $2 AND removed_at IS NULL`,
			n.RepositoryID, s.workspaceID).Scan(&found); err != nil {
			return "", notFound(err)
		}
		repo, scope = n.RepositoryID, n.RepositoryID
	}
	var decision, workItem, supersedes any
	workItem = nilIfEmpty(n.WorkItemID)
	if n.DecisionID != "" {
		var wi, decisionRepo string
		if err := tx.QueryRow(ctx, `SELECT work_item_id, repository_id FROM decision WHERE id = $1 AND workspace_id = $2 FOR UPDATE`,
			n.DecisionID, s.workspaceID).Scan(&wi, &decisionRepo); err != nil {
			return "", notFound(err)
		}
		if n.RepositoryID != "" && n.RepositoryID != decisionRepo {
			return "", ErrADRDecisionRepository
		}
		var taken bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM adr
			WHERE decision_id = $1 AND workspace_id = $2 AND status <> 'rejected')`,
			n.DecisionID, s.workspaceID).Scan(&taken); err != nil {
			return "", err
		}
		if taken {
			return "", ErrADRPromoted
		}
		decision, workItem = n.DecisionID, wi
	}
	if n.SupersedesID != "" {
		var oldStatus string
		var oldRepo *string
		if err := tx.QueryRow(ctx, `SELECT status, repository_id FROM adr WHERE id = $1 AND workspace_id = $2 FOR UPDATE`,
			n.SupersedesID, s.workspaceID).Scan(&oldStatus, &oldRepo); err != nil {
			return "", notFound(err)
		}
		switch {
		case oldStatus != api.ADRAccepted:
			return "", ErrADRState
		case (oldRepo == nil) != (n.RepositoryID == "") || (oldRepo != nil && *oldRepo != n.RepositoryID):
			return "", ErrADRScope
		case status != api.ADRAccepted:
			return "", ErrADRState
		}
		supersedes = n.SupersedesID
	}
	// One lock per scope keeps two creations from taking the same number.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, "adr:"+s.workspaceID+":"+scope); err != nil {
		return "", err
	}
	var id string
	err := tx.QueryRow(ctx, `INSERT INTO adr (workspace_id, repository_id, number, title, status, context, decision, consequences,
			supersedes_id, work_item_id, decision_id)
		VALUES ($1, $2, (SELECT COALESCE(MAX(number), 0) + 1 FROM adr WHERE workspace_id = $1 AND repository_id IS NOT DISTINCT FROM $2),
			$3, $4, $5, $6, $7, $8, $9, $10)
		RETURNING id`,
		s.workspaceID, repo, n.Title, status, n.Context, n.ADRProposal.Decision, n.Consequences, supersedes, workItem, decision).Scan(&id)
	if err != nil {
		return "", err
	}
	if err := s.addADREvent(ctx, tx, id, status, ""); err != nil {
		return "", err
	}
	if n.SupersedesID != "" {
		if _, err := tx.Exec(ctx, `UPDATE adr SET status = 'superseded', updated_at = now()
			WHERE id = $1 AND workspace_id = $2`, n.SupersedesID, s.workspaceID); err != nil {
			return "", err
		}
		if err := s.addADREvent(ctx, tx, n.SupersedesID, api.ADRSuperseded, id); err != nil {
			return "", err
		}
	}
	if n.DecisionID != "" && status != api.ADRRejected {
		if _, err := tx.Exec(ctx, `UPDATE decision SET kind = 'adr' WHERE id = $1 AND workspace_id = $2`,
			n.DecisionID, s.workspaceID); err != nil {
			return "", err
		}
	}
	return id, nil
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (s *Store) addADREvent(ctx context.Context, tx pgx.Tx, id, status, note string) error {
	_, err := tx.Exec(ctx, `INSERT INTO adr_event (workspace_id, adr_id, status, note) VALUES ($1, $2, $3, $4)`,
		s.workspaceID, id, status, note)
	return err
}

// PatchADR changes the text of a record. A proposed record may change every field. Any
// other record may only change the title, to fix a typo: a field that differs from the stored
// text answers ErrADRLocked.
func (s *Store) PatchADR(ctx context.Context, id string, p api.ADRPatch) (api.ADR, error) {
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var status string
		cur := api.ADRProposal{}
		if err := tx.QueryRow(ctx, `SELECT status, title, context, decision, consequences FROM adr
			WHERE id = $1 AND workspace_id = $2 FOR UPDATE`, id, s.workspaceID).
			Scan(&status, &cur.Title, &cur.Context, &cur.Decision, &cur.Consequences); err != nil {
			return notFound(err)
		}
		next := cur
		set := func(dst *string, src *string) bool {
			if src == nil || *src == *dst {
				return false
			}
			*dst = *src
			return true
		}
		textChanged := set(&next.Context, p.Context)
		textChanged = set(&next.Decision, p.Decision) || textChanged
		textChanged = set(&next.Consequences, p.Consequences) || textChanged
		set(&next.Title, p.Title)
		if textChanged && status != api.ADRProposed {
			return ErrADRLocked
		}
		if next == cur {
			return nil
		}
		if err := next.Validate(); err != nil {
			return &ADRInvalid{err}
		}
		_, err := tx.Exec(ctx, `UPDATE adr SET title = $2, context = $3, decision = $4, consequences = $5, updated_at = now()
			WHERE id = $1 AND workspace_id = $6`, id, next.Title, next.Context, next.Decision, next.Consequences, s.workspaceID)
		return err
	})
	if err != nil {
		return api.ADR{}, err
	}
	return s.GetADR(ctx, id)
}

// ADRInvalid wraps the validation error of a record that a change would leave.
type ADRInvalid struct{ Err error }

func (e *ADRInvalid) Error() string { return e.Err.Error() }
func (e *ADRInvalid) Unwrap() error { return e.Err }

// SetADRStatus moves a proposed record to accepted or rejected and records it. A record in
// any other status answers ErrADRState. Rejecting a promoted decision takes its kind back to
// decision.
func (s *Store) SetADRStatus(ctx context.Context, id, status string) (api.ADR, error) {
	if status != api.ADRAccepted && status != api.ADRRejected {
		return api.ADR{}, ErrADRState
	}
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var current string
		var decision *string
		if err := tx.QueryRow(ctx, `SELECT status, decision_id FROM adr WHERE id = $1 AND workspace_id = $2 FOR UPDATE`,
			id, s.workspaceID).Scan(&current, &decision); err != nil {
			return notFound(err)
		}
		if current != api.ADRProposed {
			return ErrADRState
		}
		if _, err := tx.Exec(ctx, `UPDATE adr SET status = $2, updated_at = now()
			WHERE id = $1 AND workspace_id = $3`, id, status, s.workspaceID); err != nil {
			return err
		}
		if status == api.ADRRejected && decision != nil {
			if _, err := tx.Exec(ctx, `UPDATE decision SET kind = 'decision' WHERE id = $1 AND workspace_id = $2 AND kind = 'adr'
				AND NOT EXISTS (SELECT 1 FROM adr WHERE decision_id = $1 AND workspace_id = $2 AND status <> 'rejected')`,
				*decision, s.workspaceID); err != nil {
				return err
			}
		}
		return s.addADREvent(ctx, tx, id, status, "")
	})
	if err != nil {
		return api.ADR{}, err
	}
	return s.GetADR(ctx, id)
}

// Bounds of what a brief carries of the records.
const (
	// BriefADRLimit is the number of accepted records a brief reads.
	BriefADRLimit = 50
	// BriefRejectedLimit is the number of rejected titles a brief reads.
	BriefRejectedLimit = 20
)

// BriefADRs returns what a brief says of the records of a repository: its accepted records
// and the global accepted ones, newest first and at most BriefADRLimit, and the titles of the
// records the owner rejected for the repository, newest first and at most BriefRejectedLimit.
// More says that older accepted records were left out.
func (s *Store) BriefADRs(ctx context.Context, repositoryID string) (accepted []api.ADR, rejected []string, more bool, err error) {
	rows, err := s.pool.Query(ctx, adrSelect+`
		WHERE a.workspace_id = $1 AND a.status = 'accepted' AND (a.repository_id = $2 OR a.repository_id IS NULL)
		ORDER BY a.created_at DESC, a.id LIMIT $3`, s.workspaceID, repositoryID, BriefADRLimit+1)
	accepted, err = collect(rows, err, scanADR)
	if err != nil {
		return nil, nil, false, fmt.Errorf("list the ADRs of a brief: %w", err)
	}
	if len(accepted) > BriefADRLimit {
		accepted, more = accepted[:BriefADRLimit], true
	}
	rows, err = s.pool.Query(ctx, `SELECT title FROM adr WHERE workspace_id = $1 AND repository_id = $2 AND status = 'rejected'
		ORDER BY created_at DESC, id LIMIT $3`, s.workspaceID, repositoryID, BriefRejectedLimit)
	rejected, err = collect(rows, err, func(row pgx.Row) (string, error) {
		var t string
		err := row.Scan(&t)
		return t, err
	})
	if err != nil {
		return nil, nil, false, fmt.Errorf("list the rejected ADRs of a brief: %w", err)
	}
	return accepted, rejected, more, nil
}

// adrSlot is one proposal of a plan as the plan row stores it.
type adrSlot struct {
	api.ADRProposal
	State string `json:"state"`
	ADRID string `json:"adr_id,omitempty"`
}

// ADR states of a proposal of a plan.
const (
	adrSlotProposed = "proposed"
	// adrSlotDiscarded marks a proposal that went away with a plan sent back.
	adrSlotDiscarded = "discarded"
)

// decideADRs applies the owner's choices on the ADR proposals of a plan and returns the new
// slots. The caller holds the work item lock. An accepted proposal becomes an accepted
// record with the text of the owner, a rejected one becomes a rejected record, so a later
// brief can say the owner did not want it.
func (s *Store) decideADRs(ctx context.Context, tx pgx.Tx, item core.WorkItem, stored PlanRow, a PlanDecision) ([]adrSlot, error) {
	if len(stored.Plan.ADRs) == 0 {
		if len(a.ADRs) != 0 {
			return nil, ErrADRDecision
		}
		return nil, nil
	}
	if len(a.ADRs) != len(stored.Plan.ADRs) {
		return nil, ErrADRDecision
	}
	slots := make([]adrSlot, len(stored.Plan.ADRs))
	for i, p := range stored.Plan.ADRs {
		c := a.ADRs[i]
		status := ""
		switch c.Decision {
		case api.ADRAccept:
			status = api.ADRAccepted
			if c.Proposal != nil {
				p = *c.Proposal
			}
			if err := p.Validate(); err != nil {
				return nil, &ADRInvalid{err}
			}
		case api.ADRReject:
			status = api.ADRRejected
			if c.Proposal != nil {
				return nil, ErrADRDecision
			}
		default:
			return nil, ErrADRDecision
		}
		id, err := s.createADR(ctx, tx, NewADR{
			NewADR:     api.NewADR{ADRProposal: p, RepositoryID: item.RepositoryID, Status: status},
			WorkItemID: item.ID,
		})
		if err != nil {
			return nil, err
		}
		key, event := "audit.adrAccepted", "adr_accepted"
		if status == api.ADRRejected {
			key, event = "audit.adrRejected", "adr_rejected"
		}
		if err := appendAudit(ctx, tx, s.workspaceID, item.ID, event, "",
			"the owner "+status+" the ADR proposal: "+p.Title, core.NewMsg(key, "title", p.Title), nil); err != nil {
			return nil, err
		}
		slots[i] = adrSlot{ADRProposal: p, State: status, ADRID: id}
	}
	return slots, nil
}
