package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/scheduler"
)

var (
	// ErrPlanStale means the work item is not at a plan gate, or the round of the request
	// is not the open one.
	ErrPlanStale = errors.New("the plan is not open at this round")
	// ErrConceptStale means the concept of the repository changed after the plan session
	// read it. The owner can reject the change or send the plan back.
	ErrConceptStale = errors.New("the concept changed since the plan session read it")
	// ErrConceptDecision means the plan proposes a concept change and the request does not
	// say accept or reject, or it decides on a change that does not exist.
	ErrConceptDecision = errors.New("the concept decision does not fit the plan")
)

// ConceptHash is the hash a concept document is known by: SHA-256, hex.
func ConceptHash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// PlanRow is one round of the plan of a work item.
type PlanRow struct {
	ID         string
	WorkItemID string
	Round      int
	RunID      string
	BaseSHA    string
	Summary    string
	// Plan holds the current version: after an owner edit it is the edited one. Its
	// ConceptChange is set while the concept state is not none.
	Plan      api.Plan
	State     string
	Edited    bool
	Comment   string
	CreatedAt time.Time
	DecidedAt *time.Time
	// ConceptState is none, proposed, accepted or rejected.
	ConceptState string
	// ConceptBase is the hash of the concept the plan session read.
	ConceptBase string
	// ADRStates holds one state per proposal of Plan.ADRs: proposed, accepted, rejected or
	// discarded.
	ADRStates []api.ADRState
}

const planColumns = `id, work_item_id, round, run_id, base_sha, summary, text, slices, state, edited, comment,
	created_at, decided_at, concept_reason, concept_text, concept_base, concept_state, records`

func scanPlan(row pgx.Row) (PlanRow, error) {
	var p PlanRow
	var slices, records []byte
	var reason, text string
	err := row.Scan(&p.ID, &p.WorkItemID, &p.Round, &p.RunID, &p.BaseSHA, &p.Summary, &p.Plan.Text, &slices,
		&p.State, &p.Edited, &p.Comment, &p.CreatedAt, &p.DecidedAt, &reason, &text, &p.ConceptBase, &p.ConceptState, &records)
	if err != nil {
		return p, err
	}
	p.CreatedAt = p.CreatedAt.UTC()
	p.DecidedAt = utcPtr(p.DecidedAt)
	if err := json.Unmarshal(slices, &p.Plan.Slices); err != nil {
		return p, fmt.Errorf("decode the slices of plan %s: %w", p.ID, err)
	}
	var slots []recordSlot
	if err := json.Unmarshal(records, &slots); err != nil {
		return p, fmt.Errorf("decode the record proposals of plan %s: %w", p.ID, err)
	}
	p.ADRStates = []api.ADRState{}
	for _, sl := range slots {
		p.Plan.ADRs = append(p.Plan.ADRs, sl.ADRProposal)
		p.ADRStates = append(p.ADRStates, api.ADRState{State: sl.State})
	}
	if p.ConceptState != api.ConceptNone {
		p.Plan.ConceptChange = &api.ConceptChange{Reason: reason, Text: text}
	}
	return p, nil
}

// LatestPlan returns the newest round of the plan of a work item, or ErrNotFound.
func (s *Store) LatestPlan(ctx context.Context, workItemID string) (PlanRow, error) {
	p, err := scanPlan(s.pool.QueryRow(ctx, `SELECT `+planColumns+` FROM plan
		WHERE work_item_id = $1 AND workspace_id = $2 ORDER BY round DESC LIMIT 1`, workItemID, s.workspaceID))
	if err != nil {
		return PlanRow{}, fmt.Errorf("latest plan of %s: %w", workItemID, notFound(err))
	}
	return p, nil
}

// SetRunConceptBase stores the hash of the concept the session of a plan run was given.
func (s *Store) SetRunConceptBase(ctx context.Context, runID, hash string) error {
	_, err := s.pool.Exec(ctx, `UPDATE run SET concept_base = $3 WHERE id = $1 AND workspace_id = $2`,
		runID, s.workspaceID, hash)
	if err != nil {
		return fmt.Errorf("set concept base of run %s: %w", runID, err)
	}
	return nil
}

// DecidePlanned applies EventPlanned and stores the plan of the run as a new round, in one
// transaction. A concept change of the plan is stored as proposed, with the hash of the
// concept the session of the run read.
func (s *Store) DecidePlanned(ctx context.Context, itemID, runID, baseSHA string, e scheduler.Event, p api.Plan) (scheduler.Decision, error) {
	slices, err := json.Marshal(p.Slices)
	if err != nil {
		return scheduler.Decision{}, fmt.Errorf("encode the slices: %w", err)
	}
	var d scheduler.Decision
	err = s.inTx(ctx, func(tx pgx.Tx) (err error) {
		if d, err = s.applyInTx(ctx, tx, itemID, e); err != nil {
			return err
		}
		var base string
		if err := tx.QueryRow(ctx, `SELECT concept_base FROM run WHERE id = $1 AND workspace_id = $2`,
			runID, s.workspaceID).Scan(&base); err != nil {
			return notFound(err)
		}
		state, reason, text := api.ConceptNone, "", ""
		if c := p.ConceptChange; c != nil {
			state, reason, text = api.ConceptProposed, c.Reason, c.Text
		}
		slots := make([]recordSlot, 0, len(p.ADRs))
		for _, a := range p.ADRs {
			slots = append(slots, recordSlot{ADRProposal: a, State: recordSlotProposed})
		}
		records, err := json.Marshal(slots)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO plan (workspace_id, work_item_id, round, run_id, base_sha, summary, text, slices,
				concept_reason, concept_text, concept_base, concept_state, records)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13::jsonb)`,
			s.workspaceID, itemID, d.Item.PlanRounds, runID, baseSHA, e.Reason, p.Text, slices,
			reason, text, base, state, string(records))
		return err
	})
	return s.decideResult(d, err, e, itemID)
}

// PlanDecision is the owner's approval of a plan.
type PlanDecision struct {
	// Round is the round the owner looked at.
	Round int
	// Plan is the plan to approve: as proposed, or as the owner edited it. Edited says which.
	Plan   api.Plan
	Edited bool
	// Bodies holds the body of each work item the plan creates: one per slice, in order.
	Bodies []string
	// Concept is accept or reject, empty when the plan proposes no concept change.
	Concept string
	// ConceptText is the concept to write on accept. Empty means the proposed text.
	ConceptText string
	// Records holds one decision per record proposal of the plan, in order.
	Records []PlanRecord
	// Rewrote is true when the owner edited the concept change or a record proposal. It makes
	// the decision a decision and not a routine approval. The slices have Edited.
	Rewrote bool
}

// ApprovePlan applies EventPlanApproved in one transaction. One slice makes the work item
// itself the slice: it gets the body and the paths of the slice and goes on to implement.
// Several slices become child work items with their dependencies. A concept change of the
// plan is written to the repository in the same transaction when the owner accepts it. The
// round must be the open one (ErrPlanStale), and the concept must still be the one the
// session read (ErrConceptStale).
func (s *Store) ApprovePlan(ctx context.Context, itemID string, a PlanDecision) (scheduler.Decision, error) {
	reason := "Approved"
	if a.Edited || a.Rewrote {
		reason = "Approved with edits"
	}
	e := scheduler.Event{Kind: scheduler.EventPlanApproved, Slices: len(a.Plan.Slices), Reason: reason,
		Edited: a.Edited || a.Rewrote}
	if len(a.Bodies) != len(a.Plan.Slices) {
		return scheduler.Decision{}, errors.New("approve plan: every slice needs a body")
	}
	var d scheduler.Decision
	err := s.inTx(ctx, func(tx pgx.Tx) (err error) {
		if d, err = s.applyInTx(ctx, tx, itemID, e); err != nil {
			return err
		}
		stored, err := s.lockOpenPlan(ctx, tx, itemID, a.Round)
		if err != nil {
			return err
		}
		conceptState, err := s.decideConcept(ctx, tx, d.Item, stored, a)
		if err != nil {
			return err
		}
		// decideRecords may add a planned path to a slice, so it runs before the slices exist.
		slots, files, err := s.decideRecords(ctx, tx, d.Item, stored, &a)
		if err != nil {
			return err
		}
		ids, err := s.createSlices(ctx, tx, d.Item, a)
		if err != nil {
			return err
		}
		// The one place where a record is attached to a slice.
		if err := s.attachRecords(ctx, tx, d.Item, slots, files, ids); err != nil {
			return err
		}
		slices, err := json.Marshal(a.Plan.Slices)
		if err != nil {
			return err
		}
		records, err := json.Marshal(append([]recordSlot{}, slots...))
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE plan SET state = 'approved', text = $2, slices = $3, edited = $4,
				concept_state = $5, concept_text = $6, records = $7::jsonb, decided_at = now()
			WHERE id = $1 AND workspace_id = $8`, stored.ID, a.Plan.Text, slices, a.Edited, conceptState,
			conceptTextOf(stored, a, conceptState), string(records), s.workspaceID)
		return err
	})
	return s.decideResult(d, err, e, itemID)
}

// RejectPlan applies EventPlanRejected in one transaction: the plan goes back to the
// planning session with the comment. A concept change of the round is discarded.
func (s *Store) RejectPlan(ctx context.Context, itemID string, round int, comment string) (scheduler.Decision, error) {
	e := scheduler.Event{Kind: scheduler.EventPlanRejected, Reason: comment}
	var d scheduler.Decision
	err := s.inTx(ctx, func(tx pgx.Tx) (err error) {
		if d, err = s.applyInTx(ctx, tx, itemID, e); err != nil {
			return err
		}
		stored, err := s.lockOpenPlan(ctx, tx, itemID, round)
		if err != nil {
			return err
		}
		state := stored.ConceptState
		if state == api.ConceptProposed {
			state = api.ConceptRejected
			if err := appendAudit(ctx, tx, s.workspaceID, itemID, "concept_rejected", "",
				"concept change discarded with the plan sent back", core.NewMsg("audit.conceptDiscarded"), nil); err != nil {
				return err
			}
		}
		// The record proposals of the round go away with it. They are no record: the next round
		// may propose them again.
		slots := make([]recordSlot, 0, len(stored.Plan.ADRs))
		for _, p := range stored.Plan.ADRs {
			slots = append(slots, recordSlot{ADRProposal: p, State: recordSlotDiscarded})
		}
		records, err := json.Marshal(slots)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE plan SET state = 'rejected', comment = $2, concept_state = $3, records = $4::jsonb,
				decided_at = now()
			WHERE id = $1 AND workspace_id = $5`, stored.ID, comment, state, string(records), s.workspaceID)
		return err
	})
	return s.decideResult(d, err, e, itemID)
}

// lockOpenPlan locks the plan row of a round that still waits for the owner.
func (s *Store) lockOpenPlan(ctx context.Context, tx pgx.Tx, itemID string, round int) (PlanRow, error) {
	p, err := scanPlan(tx.QueryRow(ctx, `SELECT `+planColumns+` FROM plan
		WHERE work_item_id = $1 AND round = $2 AND workspace_id = $3 AND state = 'proposed' FOR UPDATE`,
		itemID, round, s.workspaceID))
	if errors.Is(err, pgx.ErrNoRows) {
		return PlanRow{}, ErrPlanStale
	}
	return p, err
}

// decideConcept applies the owner's decision on a concept change and returns the new
// concept state of the plan. The caller holds the work item lock. Accept writes the concept
// of the repository and an audit entry on the work item.
func (s *Store) decideConcept(ctx context.Context, tx pgx.Tx, item core.WorkItem, stored PlanRow, a PlanDecision) (string, error) {
	if stored.ConceptState != api.ConceptProposed {
		if a.Concept != "" || a.ConceptText != "" {
			return "", ErrConceptDecision
		}
		return stored.ConceptState, nil
	}
	switch a.Concept {
	case api.ConceptReject:
		if a.ConceptText != "" {
			return "", ErrConceptDecision
		}
		err := appendAudit(ctx, tx, s.workspaceID, item.ID, "concept_rejected", "", "the owner rejected the concept change",
			core.NewMsg("audit.conceptRejected"), nil)
		return api.ConceptRejected, err
	case api.ConceptAccept:
	default:
		return "", ErrConceptDecision
	}
	text := conceptTextOf(stored, a, api.ConceptAccepted)
	var current string
	err := tx.QueryRow(ctx, `SELECT concept FROM repository WHERE id = $1 AND workspace_id = $2 AND removed_at IS NULL FOR UPDATE`,
		item.RepositoryID, s.workspaceID).Scan(&current)
	if err != nil {
		return "", notFound(err)
	}
	if ConceptHash(current) != stored.ConceptBase {
		return "", ErrConceptStale
	}
	if _, err := tx.Exec(ctx, `UPDATE repository SET concept = $2, concept_updated_at = $3
		WHERE id = $1 AND workspace_id = $4`,
		item.RepositoryID, text, s.now(), s.workspaceID); err != nil {
		return "", err
	}
	note := "the owner accepted the concept change: " + stored.Plan.ConceptChange.Reason
	key := "audit.conceptAccepted"
	if a.ConceptText != "" && a.ConceptText != stored.Plan.ConceptChange.Text {
		note = "the owner accepted the concept change with edits: " + stored.Plan.ConceptChange.Reason
		key = "audit.conceptAcceptedEdited"
	}
	err = appendAudit(ctx, tx, s.workspaceID, item.ID, "concept_updated", "", note,
		core.NewMsg(key, "reason", stored.Plan.ConceptChange.Reason), nil)
	return api.ConceptAccepted, err
}

// conceptTextOf returns the concept text to keep on the plan row: the text of the owner on
// accept, else the proposal.
func conceptTextOf(stored PlanRow, a PlanDecision, state string) string {
	if stored.Plan.ConceptChange == nil {
		return ""
	}
	if state == api.ConceptAccepted && a.ConceptText != "" {
		return a.ConceptText
	}
	return stored.Plan.ConceptChange.Text
}

// createSlices turns an approved plan into work. The caller holds the work item lock.
func (s *Store) createSlices(ctx context.Context, tx pgx.Tx, parent core.WorkItem, a PlanDecision) (map[string]string, error) {
	plan := a.Plan
	if len(plan.Slices) == 1 {
		sl := plan.Slices[0]
		_, err := tx.Exec(ctx, `UPDATE work_item SET body = $2, planned_paths = $3, generated_paths = $4,
				commit_type = $5, branch_slug = $6, summary = $7, change_title = $8, knowledge_skills = $10,
				knowledge_decisions = $11
				WHERE id = $1 AND workspace_id = $9`,
			parent.ID, a.Bodies[0], nonNil(sl.PlannedPaths), nonNil(sl.GeneratedPaths), sl.Type, sl.Branch, sl.Summary, sl.Title,
			s.workspaceID, nonNil(sl.Skills), nonNil(sl.Decisions))
		return map[string]string{sl.Key: parent.ID}, err
	}
	ids := make(map[string]string, len(plan.Slices))
	now := s.now()
	for i, sl := range plan.Slices {
		child, err := s.createWorkItem(ctx, tx, core.WorkItem{
			RepositoryID: parent.RepositoryID, Title: sl.Title, Priority: parent.Priority,
			Phase: core.PhaseReady, Next: core.StepImplement, PlannedPaths: nonNil(sl.PlannedPaths),
			Limits: parent.Limits, ParentID: parent.ID, CreatedAt: now.Add(time.Duration(i) * time.Microsecond),
			// A paused parent gives paused children. Resuming the parent resumes them.
			Paused: parent.Paused,
		})
		if err != nil {
			return nil, err
		}
		ids[sl.Key] = child.ID
		if _, err := tx.Exec(ctx, `UPDATE work_item SET body = $2, generated_paths = $3, slice_key = $4,
				paused_by_parent = $5, commit_type = $6, branch_slug = $7, summary = $8, change_title = $9,
				knowledge_skills = $11, knowledge_decisions = $12
				WHERE id = $1 AND workspace_id = $10`,
			child.ID, a.Bodies[i], nonNil(sl.GeneratedPaths), sl.Key, parent.Paused, sl.Type, sl.Branch, sl.Summary, sl.Title,
			s.workspaceID, nonNil(sl.Skills), nonNil(sl.Decisions)); err != nil {
			return nil, err
		}
		if err := appendAudit(ctx, tx, s.workspaceID, child.ID, "sliced", "",
			fmt.Sprintf("slice %d of %d of %q", i+1, len(plan.Slices), parent.Title),
			core.NewMsg("audit.sliced", "n", i+1, "total", len(plan.Slices), "title", parent.Title), nil); err != nil {
			return nil, err
		}
	}
	for _, sl := range plan.Slices {
		for _, dep := range sl.DependsOn {
			if _, err := tx.Exec(ctx, `INSERT INTO work_item_dependency (workspace_id, work_item_id, depends_on_id)
				VALUES ($1, $2, $3)`, s.workspaceID, ids[sl.Key], ids[dep]); err != nil {
				return nil, err
			}
		}
	}
	return ids, nil
}

func nonNil(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

// ListChildren returns the slices of a parent, oldest first.
func (s *Store) ListChildren(ctx context.Context, parentID string) ([]WorkItemInfo, error) {
	rows, err := s.pool.Query(ctx, workItemInfoSelect+` WHERE workspace_id = $1 AND parent_id = $2 AND deleted_at IS NULL
		ORDER BY created_at, id`, s.workspaceID, parentID)
	out, err := collect(rows, err, scanWorkItemInfo)
	if err != nil {
		return nil, fmt.Errorf("list slices of %s: %w", parentID, err)
	}
	return out, nil
}

// WorkItemRef names another work item.
type WorkItemRef struct {
	ID    string
	Title string
	Phase core.Phase
}

// ListDependencies returns the work items a work item waits for, merged or not.
func (s *Store) ListDependencies(ctx context.Context, id string) ([]WorkItemRef, error) {
	rows, err := s.pool.Query(ctx, `SELECT w.id, w.title, w.phase FROM work_item_dependency d
		JOIN work_item w ON w.id = d.depends_on_id
		WHERE d.work_item_id = $1 AND d.workspace_id = $2 AND w.workspace_id = $2 AND w.deleted_at IS NULL ORDER BY w.created_at, w.id`, id, s.workspaceID)
	out, err := collect(rows, err, func(row pgx.Row) (WorkItemRef, error) {
		var r WorkItemRef
		var phase string
		err := row.Scan(&r.ID, &r.Title, &phase)
		r.Phase = core.Phase(phase)
		return r, err
	})
	if err != nil {
		return nil, fmt.Errorf("list dependencies of %s: %w", id, err)
	}
	return out, nil
}

// GetWorkItemRef returns the id, title and phase of a work item.
func (s *Store) GetWorkItemRef(ctx context.Context, id string) (WorkItemRef, error) {
	var r WorkItemRef
	var phase string
	err := s.pool.QueryRow(ctx, `SELECT id, title, phase FROM work_item WHERE id = $1 AND workspace_id = $2 AND deleted_at IS NULL`,
		id, s.workspaceID).Scan(&r.ID, &r.Title, &phase)
	if err != nil {
		return WorkItemRef{}, fmt.Errorf("get work item %s: %w", id, notFound(err))
	}
	r.Phase = core.Phase(phase)
	return r, nil
}

// ListDependants returns the ids of the open work items that wait for id, directly or through
// other work items.
func (s *Store) ListDependants(ctx context.Context, id string) ([]string, error) {
	rows, err := s.pool.Query(ctx, `WITH RECURSIVE dependants AS (
			SELECT work_item_id FROM work_item_dependency WHERE depends_on_id = $1 AND workspace_id = $2
			UNION
			SELECT x.work_item_id FROM work_item_dependency x JOIN dependants ON x.depends_on_id = dependants.work_item_id
				WHERE x.workspace_id = $2
		)
		SELECT w.id FROM work_item w JOIN dependants ON dependants.work_item_id = w.id
		WHERE w.workspace_id = $2 AND w.phase NOT IN ('done', 'cancelled') ORDER BY w.created_at, w.id`, id, s.workspaceID)
	out, err := collect(rows, err, func(row pgx.Row) (string, error) {
		var x string
		err := row.Scan(&x)
		return x, err
	})
	if err != nil {
		return nil, fmt.Errorf("list dependants of %s: %w", id, err)
	}
	return out, nil
}
