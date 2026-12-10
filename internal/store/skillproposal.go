package store

import (
	"context"
	"errors"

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
		if err := appendAudit(ctx, tx, s.workspaceID, item.ID, event, "",
			"the owner "+state+" the skill proposal: "+p.Name, core.NewMsg(key, "name", p.Name), nil); err != nil {
			return nil, err
		}
	}
	return slots, nil
}
