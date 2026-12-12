package server

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/commitrules"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/knowledge"
	"github.com/ostendorf-cloud/argus/internal/store"
)

// rejectedSkillLimit is the number of rejected skill names of one work item that the server reads.
const rejectedSkillLimit = 100

// checkSkillProposal checks a skill proposal as a skill of the configuration repository and
// returns it with the text in the form of the file: no trailing blank lines and one final line
// feed. The text is session output and the owner edit, so nothing is trusted: the same parser
// that reads the configuration repository must accept it. An empty description is taken from
// the front matter, so an edit of the text needs no second edit of the description.
func checkSkillProposal(p api.SkillProposal) (api.SkillProposal, error) {
	p.Text = strings.TrimRight(p.Text, "\n") + "\n"
	sk, problems := knowledge.ParseSkill(p.Name, map[string][]byte{knowledge.SkillFile: []byte(p.Text)}, true)
	if len(problems) > 0 {
		return p, errors.New(problems[0].Message)
	}
	if strings.TrimSpace(p.Description) == "" {
		p.Description = sk.Description
	}
	if err := p.Validate(); err != nil {
		return p, err
	}
	if sk.Description != strings.TrimSpace(p.Description) {
		return p, errors.New("the description of the proposal differs from the description in the front matter of the text")
	}
	return p, nil
}

// dropGlobalProposals removes the global proposals of a plan that cannot go to the owner: a
// skill that is no valid skill, whose name is taken or repeated, or a text over the limit, and
// every global proposal over limit together. It returns the names of the dropped ones. A failed
// read of the skill index keeps the names check out and logs it. The learnings step uses it
// with a limit of its own, on a plan that holds only its proposals.
func (s *wsCtx) dropGlobalProposals(ctx context.Context, item core.WorkItem, p *api.Plan, limit int) []string {
	var dropped []string
	taken := map[string]bool{}
	if index, err := s.skillIndex(ctx, item.RepositoryID); err != nil {
		s.logger().Error("read the skill index for the global skills of the plan", "work_item", item.ID, "error", err)
	} else {
		for _, k := range index {
			taken[k.Ref[strings.Index(k.Ref, ":")+1:]] = true
		}
	}
	// A name of a skill in any scope of the active state is taken, also one kept for another repository.
	if names, err := s.store.ActiveSkillNames(ctx); err != nil {
		s.logger().Error("read the skill names of the active state for the global skills of the plan", "work_item", item.ID, "error", err)
	} else {
		for _, n := range names {
			taken[n] = true
		}
	}
	// A skill the owner rejected for this work item is not proposed again, like a rejected title.
	if len(p.GlobalSkills) > 0 {
		if rejected, err := s.store.RejectedSkillNamesOf(ctx, item.RepositoryID, item.ID, rejectedSkillLimit); err != nil {
			s.logger().Error("read the rejected skills of the work item", "work_item", item.ID, "error", err)
		} else {
			for _, n := range rejected {
				taken[n] = true
			}
		}
	}
	var skills []api.SkillProposal
	for _, k := range p.GlobalSkills {
		checked, err := checkSkillProposal(k)
		if err != nil || taken[k.Name] {
			dropped = append(dropped, k.Name)
			continue
		}
		taken[k.Name] = true
		skills = append(skills, checked)
	}
	// The limit counts the global records and skills together. Records come first.
	left := limit
	var adrs []api.ADRProposal
	for _, a := range p.ADRs {
		if a.Global {
			if left == 0 {
				dropped = append(dropped, a.Title)
				continue
			}
			left--
		}
		adrs = append(adrs, a)
	}
	var kept []api.SkillProposal
	for _, k := range skills {
		if left == 0 {
			dropped = append(dropped, k.Name)
			continue
		}
		left--
		kept = append(kept, k)
	}
	p.ADRs, p.GlobalSkills = adrs, kept
	return dropped
}

// skillTaken reports whether a skill of that name exists in the active state of the
// configuration repository in any scope: skill names are unique across the global skills and
// the skills of every repository.
func (s *wsCtx) skillTaken(ctx context.Context, name string) (bool, error) {
	names, err := s.store.ActiveSkillNames(ctx)
	if err != nil {
		return false, err
	}
	return slices.Contains(names, name), nil
}

func needsSkillDecision() *recordChoiceError {
	m := core.NewMsg("err.skillNeedsDecision")
	return &recordChoiceError{text: "decide on every skill proposal of the plan", msg: &m}
}

// planSkills checks the choices of the owner on the skill proposals of a plan and builds the
// work item of every accepted one, in the configuration repository globalRepo. The text of the
// file is the text the owner saw, so an edit of the owner is in it. The name cannot change.
// rewrote says that the owner changed a text.
func planSkills(stored []api.SkillProposal, choices []api.SkillChoice, globalRepo string) (out []store.PlanSkill, rewrote bool, err error) {
	switch {
	case len(stored) == 0 && len(choices) > 0:
		m := core.NewMsg("err.noSkillProposals")
		return nil, false, &recordChoiceError{text: "the plan proposes no skill", msg: &m}
	case len(stored) > 0 && len(choices) != len(stored):
		return nil, false, needsSkillDecision()
	}
	for i, c := range choices {
		p := stored[i]
		switch c.Decision {
		case api.ADRAccept:
			if c.Proposal != nil {
				edit := *c.Proposal
				edit.Name = p.Name
				// The description is the one of the front matter of the edited text.
				if edit.Text != p.Text && edit.Description == p.Description {
					edit.Description = ""
				}
				p = edit
			}
			p, cerr := checkSkillProposal(p)
			if cerr != nil {
				return nil, false, &recordChoiceError{text: cerr.Error()}
			}
			if p != stored[i] {
				rewrote = true
			}
			out = append(out, store.PlanSkill{Accept: true, Proposal: p, Item: &store.RecordWorkItem{
				RepositoryID: globalRepo, Title: "Add skill: " + p.Name,
				ChangeTitle: "add skill " + cutWords(p.Name, 48),
				Body:        skillWorkItemBody(p.Name), Target: store.GlobalSkillsPath + "/" + p.Name, BranchSlug: skillBranchSlug(p.Name),
				File: store.NewWorkItemFile{Kind: store.FileKindSkill, Target: store.SkillFilePath(p.Name), Slug: p.Name, Content: p.Text},
			}})
		case api.ADRReject:
			if c.Proposal != nil {
				return nil, false, &recordChoiceError{text: "a skill proposal that is rejected takes no text"}
			}
			out = append(out, store.PlanSkill{Proposal: p})
		default:
			return nil, false, needsSkillDecision()
		}
	}
	return out, rewrote, nil
}

// skillBranchSlug is the branch slug of the work item of a skill.
func skillBranchSlug(name string) string {
	out := commitrules.CutSlug("skill-"+name, commitrules.MaxSlug)
	if !commitrules.ValidSlug(out) {
		return "skill-add"
	}
	return out
}

// skillWorkItemBody is the body of the work item of a skill. The text of the skill itself
// travels as the attached file.
func skillWorkItemBody(name string) string {
	return fmt.Sprintf("Add one skill to `%s/%s/`. The file `SKILL.md` is attached to this job and holds the exact text.\n\nChange no other file.\n",
		store.GlobalSkillsPath, name)
}
