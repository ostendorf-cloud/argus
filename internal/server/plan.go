package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/scheduler"
	"github.com/ostendorf-cloud/argus/internal/store"
)

// planBriefInput adds what only a plan brief holds: the concept document, the round and the
// plan the owner sent back. It stores the hash of the concept on the run, so a concept change
// of the plan is only applied while the concept is still the one the session reads.
func (s *wsCtx) planBriefInput(ctx context.Context, in *briefInput, run store.Run, item store.WorkItemInfo) error {
	concept, err := s.store.GetConcept(ctx, item.RepositoryID)
	if err != nil {
		return err
	}
	if err := s.store.SetRunConceptBase(ctx, run.ID, store.ConceptHash(concept)); err != nil {
		return err
	}
	in.Concept = concept
	in.PlanRound = item.PlanRounds + 1
	in.MaxPlanRounds = item.Limits.MaxPlanRounds
	in.MaxContextTokens = item.Limits.MaxContextTokens
	prev, err := s.store.LatestPlan(ctx, item.ID)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return err
	case prev.State == "rejected":
		in.PreviousPlan = renderPlanText(prev.Plan)
		in.PreviousComment = prev.Comment
	}
	return nil
}

// renderPlanText shows a plan as text for a later brief.
func renderPlanText(p api.Plan) string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(p.Text))
	for _, sl := range p.Slices {
		fmt.Fprintf(&b, "\n\n- %s: %s (%s, branch %s, about %d changed lines", sl.Key, sl.Title, sl.Type, sl.Branch, sl.EstimatedLines)
		if len(sl.DependsOn) > 0 {
			b.WriteString(", after " + strings.Join(sl.DependsOn, ", "))
		}
		b.WriteString(")")
	}
	return b.String()
}

// planEnded stores a plan the session gave and opens the gate. When the plan cannot be
// stored, the step counts as failed.
func (s *wsCtx) planEnded(ctx context.Context, run store.RunInfo, e scheduler.Event, p api.Plan) {
	before, err := s.store.GetWorkItem(ctx, run.WorkItemID)
	if err != nil {
		s.log.Error("plan ended", "work_item", run.WorkItemID, "error", err)
		return
	}
	if before.Phase == core.PhaseDone || before.Phase == core.PhaseCancelled {
		return
	}
	// A concept change that changes nothing, or that the session could not have written
	// from what it read, never reaches the owner.
	if c := p.ConceptChange; c != nil {
		concept, err := s.store.GetConcept(ctx, before.RepositoryID)
		switch {
		case err != nil:
			s.log.Error("read the concept", "work_item", before.ID, "error", err)
			p.ConceptChange = nil
		case strings.TrimSpace(c.Text) == strings.TrimSpace(concept):
			p.ConceptChange = nil
		case utf8.RuneCountInString(strings.TrimSpace(concept)) > briefConceptRunes:
			p.ConceptChange = nil
			e.Msg = core.NewMsg("note.conceptDropped", "summary", e.Reason)
			e.Reason += " (A concept change was dropped: the concept is longer than a brief shows.)"
		}
	}
	// A skill name that the index does not hold, or that a slice repeats from a stale brief,
	// never reaches the owner. A failed read of the index keeps the names.
	if index, err := s.skillIndex(ctx, before.RepositoryID); err != nil {
		s.log.Error("read the skill index of the plan", "work_item", before.ID, "error", err)
	} else if dropped := dropUnknownSkills(&p, index); len(dropped) > 0 {
		names := strings.Join(dropped, ", ")
		if e.Msg.Key == "" {
			e.Msg = core.NewMsg("note.skillsDropped", "summary", e.Reason, "names", names)
		}
		e.Reason += " (Skills that the index does not hold were dropped from the plan: " + names + ".)"
	}
	p.ADRs = s.freshADRs(ctx, before, p.ADRs)
	d, err := s.store.DecidePlanned(ctx, before.ID, run.ID, e.SHA, e, p)
	if err != nil {
		s.log.Warn("plan not stored, step counts as failed", "work_item", before.ID, "error", err)
		s.stepEnded(ctx, before.ID, scheduler.Event{Kind: scheduler.EventStepFailed, Reason: "the plan could not be stored: " + err.Error(),
			Msg: core.NewMsg("reason.planNotStored", "error", err.Error())})
		return
	}
	s.after(ctx, before, e, d)
}

// freshADRs drops the proposals of a plan whose title is the title of a record the owner
// rejected for the repository, or of an accepted one the brief showed. The brief asks the
// session not to propose them again, and this keeps a session that ignores it from asking
// the owner twice. A failed read keeps the proposals.
func (s *wsCtx) freshADRs(ctx context.Context, item core.WorkItem, in []api.ADRProposal) []api.ADRProposal {
	if len(in) == 0 {
		return in
	}
	accepted, rejected, _, err := s.store.BriefADRs(ctx, item.RepositoryID)
	if err != nil {
		s.log.Error("read the ADRs of the plan", "work_item", item.ID, "error", err)
		return in
	}
	known := map[string]bool{}
	for _, t := range rejected {
		known[strings.ToLower(strings.TrimSpace(t))] = true
	}
	for _, a := range accepted {
		known[strings.ToLower(strings.TrimSpace(a.Title))] = true
	}
	var out []api.ADRProposal
	for _, p := range in {
		if !known[strings.ToLower(strings.TrimSpace(p.Title))] {
			out = append(out, p)
		}
	}
	return out
}

// ---- owner routes -------------------------------------------------------------------

// openGate loads the work item and its latest plan for a decision at the plan gate. It
// answers 404 or 409 and returns false when the gate is not open at the given round.
func (s *wsCtx) openGate(w http.ResponseWriter, r *http.Request, round int) (core.WorkItem, store.PlanRow, bool) {
	ctx := r.Context()
	item, err := s.store.GetWorkItem(ctx, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return item, store.PlanRow{}, false
	}
	row, err := s.store.LatestPlan(ctx, item.ID)
	if errors.Is(err, store.ErrNotFound) {
		writeErrorMsg(w, http.StatusConflict, "the work item has no plan", core.NewMsg("err.noPlan"))
		return item, row, false
	}
	if err != nil {
		s.fail(w, r, err)
		return item, row, false
	}
	switch {
	case item.Phase != core.PhaseWaitingOwner || item.CardReason != core.CardPlanGate || row.State != "proposed":
		writeErrorMsg(w, http.StatusConflict, "the work item is not waiting at a plan gate", core.NewMsg("err.notAtGate"))
		return item, row, false
	case row.Round != round:
		writeErrorMsg(w, http.StatusConflict, fmt.Sprintf("the plan is at round %d, not round %d, reload the page", row.Round, round),
			core.NewMsg("err.planRound", "have", row.Round, "asked", round))
		return item, row, false
	}
	return item, row, true
}

func (s *wsCtx) approvePlan(w http.ResponseWriter, r *http.Request) {
	// An approval creates the work items of the slices, so the same setup rule as for a new work item.
	if !s.requireSetup(w, r) {
		return
	}
	var req api.PlanApproval
	if !decode(w, r, &req) {
		return
	}
	ctx := r.Context()
	item, row, ok := s.openGate(w, r, req.Round)
	if !ok {
		return
	}

	plan := row.Plan
	edited, rewrote := false, false
	if req.Plan != nil {
		// The concept change is decided apart from the slices: what the client sends for it
		// is ignored and the stored proposal stays.
		edit := *req.Plan
		edit.ConceptChange = row.Plan.ConceptChange
		edit.ADRs = row.Plan.ADRs
		edited = !reflect.DeepEqual(normalisePlan(edit), normalisePlan(plan))
		plan = edit
	}
	if err := plan.Validate(item.Limits.MaxChangedLines); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if row.ConceptState == api.ConceptProposed {
		if req.Concept != api.ConceptAccept && req.Concept != api.ConceptReject {
			writeErrorMsg(w, http.StatusBadRequest, "the plan proposes a concept change, set concept to accept or reject",
				core.NewMsg("err.conceptNeedsDecision"))
			return
		}
		if req.ConceptText != "" {
			if req.Concept != api.ConceptAccept {
				writeError(w, http.StatusBadRequest, "concept_text belongs to accept")
				return
			}
			if err := api.ValidateConceptText(req.ConceptText); err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			// The text of the proposal is no edit. It stays out, so the decision stays routine.
			if req.ConceptText == row.Plan.ConceptChange.Text {
				req.ConceptText = ""
			} else {
				rewrote = true
			}
		}
	} else if req.Concept != "" || req.ConceptText != "" {
		writeErrorMsg(w, http.StatusBadRequest, "the plan proposes no concept change", core.NewMsg("err.noConceptChange"))
		return
	}
	switch {
	case len(row.Plan.ADRs) == 0 && len(req.ADRs) > 0:
		writeErrorMsg(w, http.StatusBadRequest, "the plan proposes no ADR", core.NewMsg("err.noADRProposals"))
		return
	case len(row.Plan.ADRs) > 0 && len(req.ADRs) != len(row.Plan.ADRs):
		writeErrorMsg(w, http.StatusBadRequest, "decide on every ADR proposal of the plan", core.NewMsg("err.adrNeedsDecision"))
		return
	}
	for i, c := range req.ADRs {
		switch c.Decision {
		case api.ADRAccept:
			if c.Proposal == nil {
				continue
			}
			if err := c.Proposal.Validate(); err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			if *c.Proposal != row.Plan.ADRs[i] {
				rewrote = true
			}
		case api.ADRReject:
			if c.Proposal != nil {
				writeError(w, http.StatusBadRequest, "an ADR proposal that is rejected takes no text")
				return
			}
		default:
			writeErrorMsg(w, http.StatusBadRequest, "decide on every ADR proposal of the plan", core.NewMsg("err.adrNeedsDecision"))
			return
		}
	}

	full, err := s.store.GetWorkItemInfo(ctx, item.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d, err := s.store.ApprovePlan(ctx, item.ID, store.PlanDecision{
		Round: row.Round, Plan: plan, Edited: edited, Bodies: renderSliceBodies(plan, full.Title, full.Body),
		Concept: req.Concept, ConceptText: req.ConceptText, ADRs: req.ADRs, Rewrote: rewrote,
	})
	var invalid *store.ADRInvalid
	switch {
	case errors.Is(err, store.ErrADRDecision):
		writeErrorMsg(w, http.StatusBadRequest, "the ADR decisions do not fit the plan", core.NewMsg("err.adrNeedsDecision"))
		return
	case errors.As(err, &invalid):
		writeError(w, http.StatusBadRequest, invalid.Error())
		return
	case errors.Is(err, store.ErrPlanStale):
		writeErrorMsg(w, http.StatusConflict, "the plan was decided in the meantime, reload the page", core.NewMsg("err.planDecided"))
		return
	case errors.Is(err, store.ErrConceptStale):
		writeErrorMsg(w, http.StatusConflict, "the concept of the repository changed after the plan session read it, "+
			"so the change cannot be applied. Reject the concept change, or send the plan back.", core.NewMsg("err.conceptStale"))
		return
	case errors.Is(err, store.ErrConceptDecision):
		writeErrorMsg(w, http.StatusBadRequest, "the concept decision does not fit the plan", core.NewMsg("err.conceptDecision"))
		return
	case err != nil:
		s.fail(w, r, err)
		return
	}
	e := scheduler.Event{Kind: scheduler.EventPlanApproved, Slices: len(plan.Slices), Reason: "Approved",
		Msg: core.NewMsg("reason.approved")}
	s.after(ctx, item, e, d)
	s.writeWorkItem(w, r, item.ID)
}

func (s *wsCtx) rejectPlan(w http.ResponseWriter, r *http.Request) {
	var req api.PlanRejection
	if !decode(w, r, &req) {
		return
	}
	ctx := r.Context()
	item, row, ok := s.openGate(w, r, req.Round)
	if !ok {
		return
	}
	comment := strings.TrimSpace(req.Comment)
	if n := utf8.RuneCountInString(comment); n < 1 || n > api.MaxPlanComment || !utf8.ValidString(comment) ||
		strings.ContainsFunc(comment, func(c rune) bool { return c != '\n' && c != '\t' && unicode.IsControl(c) }) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("comment must have 1 to %d characters and no control characters", api.MaxPlanComment))
		return
	}
	if item.PlanRounds >= item.Limits.MaxPlanRounds {
		writeErrorMsg(w, http.StatusConflict, fmt.Sprintf("the plan round limit of %d is reached, approve, edit or cancel instead", item.Limits.MaxPlanRounds),
			core.NewMsg("err.roundLimit", "max", item.Limits.MaxPlanRounds))
		return
	}
	d, err := s.store.RejectPlan(ctx, item.ID, row.Round, comment)
	switch {
	case errors.Is(err, store.ErrPlanStale):
		writeErrorMsg(w, http.StatusConflict, "the plan was decided in the meantime, reload the page", core.NewMsg("err.planDecided"))
		return
	case err != nil:
		s.fail(w, r, err)
		return
	}
	s.after(ctx, item, scheduler.Event{Kind: scheduler.EventPlanRejected, Reason: comment}, d)
	s.writeWorkItem(w, r, item.ID)
}

// normalisePlan gives every empty list of a plan the same form, so two plans that say the
// same compare equal after a round trip through JSON.
func normalisePlan(p api.Plan) api.Plan {
	out := api.Plan{Text: p.Text, ConceptChange: p.ConceptChange, ADRs: p.ADRs}
	for _, s := range p.Slices {
		if s.Acceptance == nil {
			s.Acceptance = []string{}
		}
		if s.DependsOn == nil {
			s.DependsOn = []string{}
		}
		if s.PlannedPaths == nil {
			s.PlannedPaths = []string{}
		}
		if s.GeneratedPaths == nil {
			s.GeneratedPaths = []string{}
		}
		if s.Skills == nil {
			s.Skills = []string{}
		}
		out.Slices = append(out.Slices, s)
	}
	return out
}

// renderSliceBodies builds the body of each work item an approved plan creates. One slice
// keeps the original request of the owner. Several slices each get the context of the others.
func renderSliceBodies(p api.Plan, parentTitle, parentBody string) []string {
	out := make([]string, len(p.Slices))
	for i := range p.Slices {
		out[i] = renderSliceBody(p, i, parentTitle, parentBody)
	}
	return out
}

// renderSliceBody builds the body of slice i: the description, the acceptance criteria and
// the context. The implementer sees no other slice, so the context names them as not to build.
func renderSliceBody(p api.Plan, i int, parentTitle, parentBody string) string {
	sl := p.Slices[i]
	var b strings.Builder
	b.WriteString(strings.TrimSpace(sl.Description))
	b.WriteString("\n\n## Acceptance criteria\n\n")
	for _, a := range sl.Acceptance {
		b.WriteString("- " + strings.TrimSpace(a) + "\n")
	}
	if len(p.Slices) == 1 {
		if strings.TrimSpace(parentBody) != "" {
			b.WriteString("\n## Original request\n\n" + strings.TrimSpace(parentBody) + "\n")
		}
		return b.String()
	}
	fmt.Fprintf(&b, "\n## Context\n\nThis is slice %d of %d of %q.\n", i+1, len(p.Slices), parentTitle)
	var others []string
	for j, o := range p.Slices {
		if j != i {
			others = append(others, "- "+o.Title)
		}
	}
	b.WriteString("The other slices are built by other work items. Do not build them:\n\n" + strings.Join(others, "\n") + "\n")
	return b.String()
}

// cascadeCancel returns the ids of the open work items that go down with the cancelled one:
// its open slices, and everything that waits for it or for one of them.
func (s *wsCtx) cascadeCancel(ctx context.Context, id string) ([]string, error) {
	children, err := s.store.ListChildren(ctx, id)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{id: true}
	var out []string
	add := func(x string) {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	roots := []string{id}
	for _, c := range children {
		if c.Phase != core.PhaseDone && c.Phase != core.PhaseCancelled {
			add(c.ID)
		}
		roots = append(roots, c.ID)
	}
	for _, root := range roots {
		deps, err := s.store.ListDependants(ctx, root)
		if err != nil {
			return nil, err
		}
		for _, d := range deps {
			add(d)
		}
	}
	return out, nil
}
