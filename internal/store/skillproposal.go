package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
)

// ErrSkillDecision means the decisions on the skill proposals of a plan do not fit the plan.
var ErrSkillDecision = errors.New("the skill decisions do not fit the plan")

// GlobalSkillsPath is the directory in the configuration repository that holds the global
// skills, one directory per skill.
const GlobalSkillsPath = "skills"

// SkillFilePath is the path of the SKILL.md of a global skill in the configuration repository.
func SkillFilePath(name string) string { return GlobalSkillsPath + "/" + name + "/SKILL.md" }

// skillSlot is one skill proposal of a plan as the plan row stores it.
type skillSlot struct {
	api.SkillProposal
	State  string `json:"state"`
	FileID string `json:"file_id,omitempty"`
}

// PlanSkill is the decision of the owner on one skill proposal of a plan. The server renders
// nothing: the text is the SKILL.md that the owner saw.
type PlanSkill struct {
	Accept bool
	// Proposal is the skill the owner accepted, or the stored proposal for a rejected one.
	Proposal api.SkillProposal
	// Item is set for an accepted skill: the work item in the configuration repository.
	Item *RecordWorkItem
}

// decideSkills applies the choices of the owner on the skill proposals of a plan. An accepted
// skill gets a work item of its own in the configuration repository, with the SKILL.md attached.
// The caller holds the work item lock.
func (s *Store) decideSkills(ctx context.Context, tx pgx.Tx, item core.WorkItem, stored PlanRow, a PlanDecision) ([]skillSlot, error) {
	if len(a.Skills) != len(stored.Plan.GlobalSkills) {
		return nil, ErrSkillDecision
	}
	slots := make([]skillSlot, len(a.Skills))
	for i, c := range a.Skills {
		p, state := stored.Plan.GlobalSkills[i], "rejected"
		key, event := "audit.skillRejected", "skill_rejected"
		if c.Accept {
			if c.Item == nil {
				return nil, ErrSkillDecision
			}
			state, p = "accepted", c.Proposal
			key, event = "audit.skillAccepted", "skill_accepted"
		}
		slots[i] = skillSlot{SkillProposal: p, State: state}
		if c.Accept {
			_, file, err := s.createRecordWorkItemTx(ctx, tx, *c.Item)
			if err != nil {
				return nil, err
			}
			slots[i].FileID = file.ID
		}
		if !c.Accept {
			if err := s.rememberSkillRejectionTx(ctx, tx, item.RepositoryID, item.ID, p.Name); err != nil {
				return nil, err
			}
		}
		if err := appendAudit(ctx, tx, s.workspaceID, item.ID, event, "",
			"the owner "+state+" the skill proposal: "+p.Name, core.NewMsg(key, "name", p.Name), nil); err != nil {
			return nil, err
		}
	}
	return slots, nil
}

// rememberSkillRejectionTx stores the name of a global skill the owner rejected for a work
// item, so a later plan or learnings step of the same work item does not propose it again.
func (s *Store) rememberSkillRejectionTx(ctx context.Context, tx pgx.Tx, repositoryID, workItemID, name string) error {
	_, err := tx.Exec(ctx, `INSERT INTO skill_proposal (workspace_id, repository_id, work_item_id, name)
		SELECT $1::text, $2::text, $3::text, $4::text
		WHERE NOT EXISTS (SELECT 1 FROM skill_proposal
			WHERE workspace_id = $1 AND repository_id = $2 AND work_item_id = $3 AND name = $4)`,
		s.workspaceID, repositoryID, workItemID, name)
	return err
}

// RejectedSkillNamesOf returns the names of the global skills the owner rejected for the work
// item, newest first and at most limit.
func (s *Store) RejectedSkillNamesOf(ctx context.Context, repositoryID, workItemID string, limit int) ([]string, error) {
	// The write checks before it inserts and no unique index backs that, so two requests at once
	// can store a name twice. Each name is listed once, at the time of its newest row.
	rows, err := s.pool.Query(ctx, `SELECT name FROM (
			SELECT name, max(created_at) AS newest FROM skill_proposal
			WHERE workspace_id = $1 AND repository_id = $2 AND work_item_id = $3 GROUP BY name) t
		ORDER BY newest DESC, name LIMIT $4`,
		s.workspaceID, repositoryID, workItemID, limit)
	out, err := collect(rows, err, func(row pgx.Row) (string, error) {
		var n string
		err := row.Scan(&n)
		return n, err
	})
	if err != nil {
		return nil, fmt.Errorf("list the rejected skills of %s: %w", workItemID, err)
	}
	return out, nil
}
