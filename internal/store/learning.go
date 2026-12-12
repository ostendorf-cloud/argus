package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
)

var (
	// ErrLearningStale means the learnings step is not at the state the call needs: no
	// proposals wait for the owner, or the run is not the one of the step.
	ErrLearningStale = errors.New("the learnings step is not in the expected state")
	// ErrLearningDecision means the choices of the owner do not fit the proposals.
	ErrLearningDecision = errors.New("the learning decisions do not fit the proposals")
)

// LearningRow is the learnings step of one finished work item.
type LearningRow struct {
	WorkItemID string
	// State is one of the api.Learning states.
	State   string
	Reason  string
	RunID   string
	Summary string
	// The proposals, each with the state at the same index.
	ADRs        []api.ADRProposal
	ADRStates   []api.ADRState
	Skills      []api.SkillProposal
	SkillStates []api.ADRState
	CreatedAt   time.Time
	UpdatedAt   time.Time
	DecidedAt   *time.Time
}

const learningColumns = `work_item_id, state, reason, COALESCE(run_id, ''), summary, records, skills, created_at, updated_at, decided_at`

func scanLearning(row pgx.Row) (LearningRow, error) {
	var l LearningRow
	var records, skills []byte
	if err := row.Scan(&l.WorkItemID, &l.State, &l.Reason, &l.RunID, &l.Summary, &records, &skills, &l.CreatedAt, &l.UpdatedAt, &l.DecidedAt); err != nil {
		return l, err
	}
	l.CreatedAt, l.UpdatedAt, l.DecidedAt = l.CreatedAt.UTC(), l.UpdatedAt.UTC(), utcPtr(l.DecidedAt)
	var recordSlots []recordSlot
	if err := json.Unmarshal(records, &recordSlots); err != nil {
		return l, fmt.Errorf("decode the record proposals of the learnings of %s: %w", l.WorkItemID, err)
	}
	l.ADRs, l.ADRStates = []api.ADRProposal{}, []api.ADRState{}
	for _, sl := range recordSlots {
		l.ADRs = append(l.ADRs, sl.ADRProposal)
		l.ADRStates = append(l.ADRStates, api.ADRState{State: sl.State})
	}
	var skillSlots []skillSlot
	if err := json.Unmarshal(skills, &skillSlots); err != nil {
		return l, fmt.Errorf("decode the skill proposals of the learnings of %s: %w", l.WorkItemID, err)
	}
	l.Skills, l.SkillStates = []api.SkillProposal{}, []api.ADRState{}
	for _, sl := range skillSlots {
		l.Skills = append(l.Skills, sl.SkillProposal)
		l.SkillStates = append(l.SkillStates, api.ADRState{State: sl.State})
	}
	return l, nil
}

// GetLearning returns the learnings step of a work item, or ErrNotFound.
func (s *Store) GetLearning(ctx context.Context, workItemID string) (LearningRow, error) {
	l, err := scanLearning(s.pool.QueryRow(ctx, `SELECT `+learningColumns+` FROM learning
		WHERE work_item_id = $1 AND workspace_id = $2`, workItemID, s.workspaceID))
	if err != nil {
		return LearningRow{}, fmt.Errorf("get the learnings of %s: %w", workItemID, notFound(err))
	}
	return l, nil
}

// CreateLearning records the learnings step of a work item as pending or skipped, once. It
// reports false when the work item has a row already, so a second call changes nothing. The
// audit entry of the work item says what became of the step.
func (s *Store) CreateLearning(ctx context.Context, workItemID, state, reason, event string, m core.Msg) (bool, error) {
	if state != api.LearningPending && state != api.LearningSkipped {
		return false, fmt.Errorf("create the learnings of %s: state %q is not a start state", workItemID, state)
	}
	created := false
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `INSERT INTO learning (work_item_id, workspace_id, state, reason)
			SELECT id, workspace_id, $3, $4 FROM work_item WHERE id = $1 AND workspace_id = $2 AND deleted_at IS NULL
			ON CONFLICT (work_item_id) DO NOTHING`, workItemID, s.workspaceID, state, reason)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return nil
		}
		created = true
		return appendAudit(ctx, tx, s.workspaceID, workItemID, event, "", reason, m, nil)
	})
	if err != nil {
		return false, fmt.Errorf("create the learnings of %s: %w", workItemID, err)
	}
	return created, nil
}

// NextPendingLearning returns the work item of the oldest pending learnings step whose work
// item is not deleted and whose repository is neither removed nor paused, or ErrNotFound.
func (s *Store) NextPendingLearning(ctx context.Context) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx, `SELECT l.work_item_id FROM learning l
		JOIN work_item w ON w.id = l.work_item_id AND w.workspace_id = l.workspace_id
		JOIN repository r ON r.id = w.repository_id AND r.workspace_id = w.workspace_id
		WHERE l.workspace_id = $1 AND l.state = 'pending' AND w.deleted_at IS NULL AND r.removed_at IS NULL AND NOT r.paused
		ORDER BY l.created_at, l.work_item_id LIMIT 1`, s.workspaceID).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("next pending learnings: %w", notFound(err))
	}
	return id, nil
}

// StartLearning moves a pending step to running and names its run. A step that is not pending
// gets ErrLearningStale.
func (s *Store) StartLearning(ctx context.Context, workItemID, runID string) error {
	tag, err := s.pool.Exec(ctx, `UPDATE learning SET state = 'running', run_id = $3, updated_at = now()
		WHERE work_item_id = $1 AND workspace_id = $2 AND state = 'pending'`, workItemID, s.workspaceID, runID)
	if err != nil {
		return fmt.Errorf("start the learnings of %s: %w", workItemID, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("start the learnings of %s: %w", workItemID, ErrLearningStale)
	}
	return nil
}

// ReleaseLearning takes a running step back to pending when its run was released before the
// session started. The step keeps no trace of the run, so the next poll starts it again. A step
// that does not run with this run gets ErrLearningStale.
func (s *Store) ReleaseLearning(ctx context.Context, workItemID, runID string) error {
	tag, err := s.pool.Exec(ctx, `UPDATE learning SET state = 'pending', run_id = NULL, updated_at = now()
		WHERE work_item_id = $1 AND workspace_id = $2 AND state = 'running' AND run_id = $3`, workItemID, s.workspaceID, runID)
	if err != nil {
		return fmt.Errorf("release the learnings of %s: %w", workItemID, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("release the learnings of %s: %w", workItemID, ErrLearningStale)
	}
	return nil
}

// LearningOutcome is what a finished learnings run gives. A failure has Error set and no
// proposals. Without proposals and without an error the step found nothing.
type LearningOutcome struct {
	Error   string
	Summary string
	ADRs    []api.ADRProposal
	Skills  []api.SkillProposal
}

// FinishLearning stores the end of the run of a learnings step: failed, nothing or proposed.
// The run must be the one the step started, and the step must be running.
func (s *Store) FinishLearning(ctx context.Context, workItemID, runID string, o LearningOutcome) (state string, err error) {
	state, event, reason, m := api.LearningNothing, "learnings_nothing", o.Summary, core.NewMsg("audit.learningsNothing")
	switch {
	case o.Error != "":
		state, event, reason, m = api.LearningFailed, "learnings_failed", o.Error, core.NewMsg("audit.learningsFailed", "error", o.Error)
	case len(o.ADRs)+len(o.Skills) > 0:
		state, event, reason = api.LearningProposed, "learnings_proposed", o.Summary
		m = core.NewMsg("audit.learningsProposed")
	}
	recordSlots := make([]recordSlot, 0, len(o.ADRs))
	for _, a := range o.ADRs {
		recordSlots = append(recordSlots, recordSlot{ADRProposal: a, State: recordSlotProposed})
	}
	skillSlots := make([]skillSlot, 0, len(o.Skills))
	for _, k := range o.Skills {
		skillSlots = append(skillSlots, skillSlot{SkillProposal: k, State: recordSlotProposed})
	}
	records, err := json.Marshal(recordSlots)
	if err != nil {
		return "", err
	}
	skills, err := json.Marshal(skillSlots)
	if err != nil {
		return "", err
	}
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		stored := o.Error
		if state != api.LearningFailed {
			stored = ""
		}
		tag, err := tx.Exec(ctx, `UPDATE learning SET state = $4, reason = $5, summary = $6, records = $7::jsonb, skills = $8::jsonb,
				updated_at = now()
			WHERE work_item_id = $1 AND workspace_id = $2 AND state = 'running' AND run_id = $3`,
			workItemID, s.workspaceID, runID, state, stored, o.Summary, string(records), string(skills))
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrLearningStale
		}
		return appendAudit(ctx, tx, s.workspaceID, workItemID, event, "", reason, m, nil)
	})
	if err != nil {
		return "", fmt.Errorf("finish the learnings of %s: %w", workItemID, err)
	}
	return state, nil
}

// FailLearningOfRun ends the learnings step that the run started as failed, for a run that
// was lost. It does nothing for a run that is no learnings run or whose step ended already.
func (s *Store) FailLearningOfRun(ctx context.Context, runID, reason string) error {
	var itemID string
	err := s.pool.QueryRow(ctx, `SELECT work_item_id FROM learning WHERE run_id = $1 AND workspace_id = $2 AND state = 'running'`,
		runID, s.workspaceID).Scan(&itemID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("find the learnings of run %s: %w", runID, err)
	}
	if _, err := s.FinishLearning(ctx, itemID, runID, LearningOutcome{Error: reason}); err != nil && !errors.Is(err, ErrLearningStale) {
		return err
	}
	return nil
}

// RejectedSkillNames returns the names of the skills the owner rejected as a learning,
// newest first, at most limit. A later learnings step does not propose them again.
func (s *Store) RejectedSkillNames(ctx context.Context, limit int) ([]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT k->>'name' FROM learning l, jsonb_array_elements(l.skills) k
		WHERE l.workspace_id = $1 AND k->>'state' = 'rejected'
		ORDER BY l.decided_at DESC NULLS LAST, l.work_item_id LIMIT $2`, s.workspaceID, limit)
	out, err := collect(rows, err, func(row pgx.Row) (string, error) {
		var n string
		err := row.Scan(&n)
		return n, err
	})
	if err != nil {
		return nil, fmt.Errorf("list the rejected skill learnings: %w", err)
	}
	return out, nil
}

// LearningProposalInfo is a finished work item whose learnings wait for the owner, with the names
// the inbox shows.
type LearningProposalInfo struct {
	WorkItemID     string
	WorkItemTitle  string
	RepositoryName string
	// Proposals is the number of record and skill proposals.
	Proposals int
	// Since is when the proposals arrived.
	Since time.Time
}

// ListLearningProposals returns the learnings steps with open proposals of work items that are
// not deleted, oldest first. The decision covers every proposal at once, so a step is open as
// long as its state is proposed.
func (s *Store) ListLearningProposals(ctx context.Context) ([]LearningProposalInfo, error) {
	rows, err := s.pool.Query(ctx, `SELECT l.work_item_id, w.title, p.name,
			jsonb_array_length(l.records) + jsonb_array_length(l.skills), l.updated_at
		FROM learning l JOIN work_item w ON w.id = l.work_item_id AND w.workspace_id = l.workspace_id
			JOIN repository p ON p.id = w.repository_id AND p.workspace_id = w.workspace_id
		WHERE l.workspace_id = $1 AND l.state = 'proposed' AND w.deleted_at IS NULL
		ORDER BY l.updated_at, l.work_item_id`, s.workspaceID)
	out, err := collect(rows, err, func(row pgx.Row) (LearningProposalInfo, error) {
		var i LearningProposalInfo
		err := row.Scan(&i.WorkItemID, &i.WorkItemTitle, &i.RepositoryName, &i.Proposals, &i.Since)
		i.Since = i.Since.UTC()
		return i, err
	})
	if err != nil {
		return nil, fmt.Errorf("list the open learning proposals: %w", err)
	}
	return out, nil
}

// ErrLearningSkillTaken means an accepted skill has the name of a skill of the active
// configuration state. The check runs inside the transaction of the decision.
var ErrLearningSkillTaken = errors.New("a skill of that name exists already")

// SkillTakenError is ErrLearningSkillTaken with the name of the skill.
type SkillTakenError struct{ Name string }

func (e *SkillTakenError) Error() string        { return "a skill named " + e.Name + " exists already" }
func (e *SkillTakenError) Is(target error) bool { return target == ErrLearningSkillTaken }

// OrphanLearnings returns the learnings steps that run according to their row while their run
// has ended for more than grace, or that have no run at all. The end of a run and the write of
// its learnings are two steps, so a short grace keeps the sweep out of a write in flight.
func (s *Store) OrphanLearnings(ctx context.Context, grace time.Duration) ([]LearningRow, error) {
	rows, err := s.pool.Query(ctx, `SELECT l.work_item_id, l.state, l.reason, COALESCE(l.run_id, ''), l.summary, l.records, l.skills,
			l.created_at, l.updated_at, l.decided_at
		FROM learning l LEFT JOIN run r ON r.id = l.run_id
		WHERE l.workspace_id = $1 AND l.state = 'running'
			AND ((r.id IS NULL AND l.updated_at < now() - make_interval(secs => $2::float8))
				OR (r.status <> 'running' AND r.finished_at < now() - make_interval(secs => $2::float8)))
		ORDER BY l.created_at LIMIT 20`, s.workspaceID, grace.Seconds())
	out, err := collect(rows, err, scanLearning)
	if err != nil {
		return nil, fmt.Errorf("list the orphan learnings: %w", err)
	}
	return out, nil
}

// OverdueLearningRuns returns the running learnings runs that started more than age ago.
func (s *Store) OverdueLearningRuns(ctx context.Context, age time.Duration) ([]Run, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+runColumns+` FROM run
		WHERE workspace_id = $1 AND status = 'running' AND step_type = 'learnings'
			AND started_at < now() - make_interval(secs => $2::float8) ORDER BY started_at LIMIT 20`, s.workspaceID, age.Seconds())
	out, err := collect(rows, err, scanRun)
	if err != nil {
		return nil, fmt.Errorf("list the overdue learnings runs: %w", err)
	}
	return out, nil
}

// LearningCandidates returns the done work items without a parent that have no learnings row
// and finished (their last audit entry) after since, oldest first, at most limit. Items from
// before the step existed are not found because of since.
func (s *Store) LearningCandidates(ctx context.Context, since time.Time, limit int) ([]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT w.id FROM work_item w
		WHERE w.workspace_id = $1 AND w.phase = 'done' AND w.parent_id IS NULL AND w.deleted_at IS NULL
			AND NOT EXISTS (SELECT 1 FROM learning l WHERE l.work_item_id = w.id)
			AND (SELECT max(a.at) FROM audit_log a WHERE a.work_item_id = w.id) > $2
		ORDER BY w.created_at LIMIT $3`, s.workspaceID, since, limit)
	out, err := collect(rows, err, func(row pgx.Row) (string, error) {
		var id string
		err := row.Scan(&id)
		return id, err
	})
	if err != nil {
		return nil, fmt.Errorf("list the learnings candidates: %w", err)
	}
	return out, nil
}

// FailPendingLearning ends a pending step as failed without a run, for a step that cannot be
// started. It does nothing for a step that is not pending.
func (s *Store) FailPendingLearning(ctx context.Context, workItemID, reason string) error {
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE learning SET state = 'failed', reason = $3, updated_at = now()
			WHERE work_item_id = $1 AND workspace_id = $2 AND state = 'pending'`, workItemID, s.workspaceID, reason)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		return appendAudit(ctx, tx, s.workspaceID, workItemID, "learnings_failed", "", reason, core.NewMsg("audit.learningsFailed", "error", reason), nil)
	})
	if err != nil {
		return fmt.Errorf("fail the pending learnings of %s: %w", workItemID, err)
	}
	return nil
}

// skillTakenTx reports whether a skill of that name is taken, see ActiveSkillNames. Names are
// unique across the global skills and the skills of every repository.
func (s *Store) skillTakenTx(ctx context.Context, tx pgx.Tx, name string) (bool, error) {
	var taken bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM (`+takenSkillNames+`) t WHERE t.name = $2)`,
		s.workspaceID, name).Scan(&taken)
	return taken, err
}

// DecideLearning applies the choices of the owner on the proposals of a learnings step: an
// accepted proposal gets a work item in the configuration repository, a rejected one is
// remembered. Records are remembered by title in the list of decided proposals of the
// repository, skills by name in the learnings row. The step is done afterwards. Every proposal
// needs a choice.
func (s *Store) DecideLearning(ctx context.Context, workItemID string, records []PlanRecord, skills []PlanSkill) error {
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var repositoryID string
		if err := tx.QueryRow(ctx, `SELECT repository_id FROM work_item WHERE id = $1 AND workspace_id = $2 AND deleted_at IS NULL FOR UPDATE`,
			workItemID, s.workspaceID).Scan(&repositoryID); err != nil {
			return notFound(err)
		}
		stored, err := scanLearning(tx.QueryRow(ctx, `SELECT `+learningColumns+` FROM learning
			WHERE work_item_id = $1 AND workspace_id = $2 AND state = 'proposed' FOR UPDATE`, workItemID, s.workspaceID))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrLearningStale
		}
		if err != nil {
			return err
		}
		if len(records) != len(stored.ADRs) || len(skills) != len(stored.Skills) {
			return ErrLearningDecision
		}
		recordSlots := make([]recordSlot, len(records))
		for i, c := range records {
			p, state := stored.ADRs[i], "rejected"
			key, event := "audit.adrRejected", "adr_rejected"
			var fileID any
			if c.Accept {
				if c.Item == nil {
					return ErrLearningDecision
				}
				p, state = c.Proposal, "accepted"
				key, event = "audit.adrAccepted", "adr_accepted"
				_, file, err := s.createRecordWorkItemTx(ctx, tx, *c.Item)
				if err != nil {
					return err
				}
				recordSlots[i].FileID, fileID = file.ID, file.ID
			}
			recordSlots[i].ADRProposal, recordSlots[i].State = p, state
			if err := appendAudit(ctx, tx, s.workspaceID, workItemID, event, "",
				"the owner "+state+" the record proposal: "+p.Title, core.NewMsg(key, "title", p.Title), nil); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO decision_proposal (workspace_id, repository_id, plan_work_item_id, title, state, work_item_file_id)
				VALUES ($1, $2, $3, $4, $5, $6)`, s.workspaceID, repositoryID, workItemID, p.Title, state, fileID); err != nil {
				return err
			}
		}
		skillSlots := make([]skillSlot, len(skills))
		for i, c := range skills {
			p, state := stored.Skills[i], "rejected"
			key, event := "audit.skillRejected", "skill_rejected"
			if c.Accept {
				if c.Item == nil {
					return ErrLearningDecision
				}
				p, state = c.Proposal, "accepted"
				key, event = "audit.skillAccepted", "skill_accepted"
				taken, err := s.skillTakenTx(ctx, tx, p.Name)
				if err != nil {
					return err
				}
				if taken {
					return &SkillTakenError{Name: p.Name}
				}
				_, file, err := s.createRecordWorkItemTx(ctx, tx, *c.Item)
				if err != nil {
					return err
				}
				skillSlots[i].FileID = file.ID
			} else if err := s.rememberSkillRejectionTx(ctx, tx, repositoryID, workItemID, p.Name); err != nil {
				return err
			}
			skillSlots[i].SkillProposal, skillSlots[i].State = p, state
			if err := appendAudit(ctx, tx, s.workspaceID, workItemID, event, "",
				"the owner "+state+" the skill proposal: "+p.Name, core.NewMsg(key, "name", p.Name), nil); err != nil {
				return err
			}
		}
		recordsJSON, err := json.Marshal(recordSlots)
		if err != nil {
			return err
		}
		skillsJSON, err := json.Marshal(skillSlots)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE learning SET state = 'done', records = $3::jsonb, skills = $4::jsonb, updated_at = now(), decided_at = now()
			WHERE work_item_id = $1 AND workspace_id = $2`, workItemID, s.workspaceID, string(recordsJSON), string(skillsJSON))
		return err
	})
	if err != nil {
		return fmt.Errorf("decide the learnings of %s: %w", workItemID, err)
	}
	return nil
}
