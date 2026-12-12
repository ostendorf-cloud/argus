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

// planBriefInput adds what only a plan brief holds: the round and the plan the owner sent
// back. The brief holds no text of the repository. The session reads docs/concept.md itself.
func (s *wsCtx) planBriefInput(ctx context.Context, in *briefInput, item store.WorkItemInfo) error {
	in.PlanRound = item.PlanRounds + 1
	in.MaxPlanRounds = item.Limits.MaxPlanRounds
	in.MaxContextTokens = item.Limits.MaxContextTokens
	var err error
	if in.EarlierWork, err = s.earlierWork(ctx, item); err != nil {
		return err
	}
	target, err := s.store.GetRepository(ctx, item.RepositoryID)
	if err != nil {
		return err
	}
	if in.ReferenceTargets, _, err = s.referenceTargets(ctx, target.Name); err != nil {
		return err
	}
	prev, err := s.store.LatestPlan(ctx, item.ID)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return err
	case prev.State == "rejected":
		in.PreviousPlan = renderPlanText(prev.Plan)
		in.PreviousComment = prev.Comment
		in.PreviousBy = prev.SentBackBy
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
		s.logger().Error("plan ended", "work_item", run.WorkItemID, "error", err)
		return
	}
	if before.Phase == core.PhaseDone || before.Phase == core.PhaseCancelled {
		return
	}
	// The settings of the repository may forbid a concept change or a decision record. The brief
	// says so, and a session that proposes one anyway is not heard: the proposal never reaches
	// the owner, so nothing of it can be attached to a slice.
	policy, err := s.store.RepositoryPolicy(ctx, before.RepositoryID)
	if err != nil {
		s.logger().Error("read the policy of the plan", "work_item", before.ID, "error", err)
		policy = core.DefaultPolicy()
	}
	if !policy.WriteConcept && p.ConceptChange != nil {
		p.ConceptChange = nil
		e.Msg = addNote(e, "note.conceptNotAllowed")
		e.Reason += " (A concept change was dropped: the settings of the repository do not allow one.)"
	}
	// A concept change is read against the file as it is now. The blob is stored with the plan,
	// and a proposal equal to the cached text never reaches the owner.
	conceptBase := ""
	if c := p.ConceptChange; c != nil {
		k, err := s.freshConcept(ctx, before.RepositoryID)
		if err != nil {
			// The index as stored is the best base there is. The approval reads the file again
			// and refuses a change whose base is out of date.
			s.logger().Warn("read the concept file", "work_item", before.ID, "error", err)
			k, err = s.store.GetRepoKnowledge(ctx, before.RepositoryID)
		}
		switch {
		case err != nil:
			s.logger().Error("read the concept index", "work_item", before.ID, "error", err)
			p.ConceptChange = nil
		case k.ConceptText != "" && strings.TrimSpace(c.Text) == strings.TrimSpace(k.ConceptText):
			p.ConceptChange = nil
		default:
			conceptBase = k.ConceptBlob
		}
	}
	// A skill name that the index does not hold, or that a slice repeats from a stale brief,
	// never reaches the owner. A failed read of the index keeps the names.
	if index, err := s.skillIndex(ctx, before.RepositoryID); err != nil {
		s.logger().Error("read the skill index of the plan", "work_item", before.ID, "error", err)
	} else if dropped := dropUnknownSkills(&p, index); len(dropped) > 0 {
		names := strings.Join(dropped, ", ")
		e.Msg = addNote(e, "note.skillsDropped", "names", names)
		e.Reason += " (Skills that the index does not hold were dropped from the plan: " + names + ".)"
	}
	// A record name that the index does not hold never reaches the owner either.
	if records, _, err := s.recordIndex(ctx, before.RepositoryID); err != nil {
		s.logger().Error("read the records of the plan", "work_item", before.ID, "error", err)
	} else if dropped := dropUnknownDecisions(&p, records); len(dropped) > 0 {
		names := strings.Join(dropped, ", ")
		e.Msg = addNote(e, "note.decisionsDropped", "names", names)
		e.Reason += " (Decision records that the index does not hold were dropped from the plan: " + names + ".)"
	}
	// A reference must be a repository of this workspace, and never the target itself.
	if repos, err := s.store.ListRepositories(ctx); err != nil {
		s.logger().Error("read the repositories of the plan", "work_item", before.ID, "error", err)
	} else if target, err := s.store.GetRepository(ctx, before.RepositoryID); err != nil {
		s.logger().Error("read the target of the plan", "work_item", before.ID, "error", err)
	} else if dropped := dropUnknownReferences(&p, repos, target.Name); len(dropped) > 0 {
		names := strings.Join(dropped, ", ")
		e.Msg = addNote(e, "note.referencesDropped", "names", names)
		e.Reason += " (Reference repositories that are not registered in the workspace were dropped from the plan: " + names + ".)"
	}
	// A pipeline name that the active state does not define falls back to the default, with a note.
	if set, err := s.loadPipelines(ctx); err != nil {
		s.logger().Error("read the pipelines of the plan", "work_item", before.ID, "error", err)
	} else if unknown := resolveSlicePipelines(&p, set); len(unknown) > 0 {
		names := strings.Join(unknown, ", ")
		e.Msg = addNote(e, "note.pipelinesDropped", "names", names)
		e.Reason += " (Pipelines that the active state does not define were replaced by the default: " + names + ".)"
	}
	p.ADRs = s.freshRecords(ctx, before, p.ADRs)
	// Global proposals that are invalid, taken or over the limit never reach the owner.
	if dropped := s.dropGlobalProposals(ctx, before, &p, api.MaxGlobalProposals); len(dropped) > 0 {
		names := strings.Join(dropped, ", ")
		e.Msg = addNote(e, "note.globalDropped", "names", names)
		e.Reason += " (Global proposals that are invalid, taken or over the limit were dropped from the plan: " + names + ".)"
	}
	d, err := s.store.DecidePlanned(ctx, before.ID, run.ID, e.SHA, conceptBase, e, p)
	if err != nil {
		s.logger().Warn("plan not stored, step counts as failed", "work_item", before.ID, "error", err)
		s.stepEnded(ctx, before.ID, scheduler.Event{Kind: scheduler.EventStepFailed, Reason: "the plan could not be stored: " + err.Error(),
			Msg: core.NewMsg("reason.planNotStored", "error", err.Error())})
		return
	}
	s.after(ctx, before, e, d)
}

// openFileClash looks for an accepted skill or record that goes to the configuration repository
// and whose file another open work item of that repository holds already, or that another
// accepted proposal of the same approval repeats. Such a file would fail late at the pre-check
// of the second work item, so the approval is refused now. It returns nil when nothing clashes.
func (s *wsCtx) openFileClash(ctx context.Context, records []store.PlanRecord, skills []store.PlanSkill) (*recordChoiceError, error) {
	type key struct{ repo, kind, target, slug string }
	seen := map[key]bool{}
	var items []*store.RecordWorkItem
	var names []string
	for _, k := range skills {
		if k.Accept && k.Item != nil {
			items, names = append(items, k.Item), append(names, k.Proposal.Name)
		}
	}
	for _, rec := range records {
		if rec.Accept && rec.Item != nil {
			items, names = append(items, rec.Item), append(names, strings.TrimSpace(rec.Proposal.Title))
		}
	}
	for i, it := range items {
		f := it.File
		k := key{it.RepositoryID, f.Kind, f.Target, f.Slug}
		clash := seen[k]
		seen[k] = true
		if !clash {
			var err error
			if clash, err = s.store.OpenFileClash(ctx, it.RepositoryID, f.Kind, f.Target, f.Slug); err != nil {
				return nil, err
			}
		}
		if !clash {
			continue
		}
		if f.Kind == store.FileKindSkill {
			m := core.NewMsg("err.skillPending", "name", names[i])
			return &recordChoiceError{text: "another open work item proposes a skill named " + names[i], msg: &m}, nil
		}
		m := core.NewMsg("err.recordPending", "title", names[i])
		return &recordChoiceError{text: "another open work item proposes a decision record titled " + names[i], msg: &m}, nil
	}
	return nil, nil
}

// addNote returns the message of the event with one more note. The first note takes the reason
// as its summary. A later note nests the message so far, so the card shows every note.
func addNote(e scheduler.Event, key string, args ...any) core.Msg {
	var summary any = e.Reason
	if e.Msg.Key != "" {
		summary = e.Msg
	}
	return core.NewMsg(key, append([]any{"summary", summary}, args...)...)
}

// freshConcept reads the files of the repository from GitHub now and returns the index row, so
// the blob of docs/concept.md is the one of the default branch. A read that runs already counts
// as current. A failed read is an error: the caller then does not trust the index.
func (s *wsCtx) freshConcept(ctx context.Context, repositoryID string) (store.RepoKnowledge, error) {
	repo, err := s.store.GetRepository(ctx, repositoryID)
	if err != nil {
		return store.RepoKnowledge{}, err
	}
	if err := s.refreshRecords(ctx, repo); err != nil {
		return store.RepoKnowledge{}, err
	}
	return s.store.GetRepoKnowledge(ctx, repositoryID)
}

// freshRecords drops the proposals of a plan whose title is the title of a record the owner
// rejected for the repository, or of an accepted one that the brief showed or that waits for
// its file. The brief asks the session not to propose them again, and this keeps a session
// that ignores it from asking the owner twice. A failed read keeps the proposals.
func (s *wsCtx) freshRecords(ctx context.Context, item core.WorkItem, in []api.ADRProposal) []api.ADRProposal {
	if len(in) == 0 {
		return in
	}
	own, global, _, err := s.store.BriefRecords(ctx, item.RepositoryID)
	if err == nil {
		var rejected, pending []string
		if rejected, err = s.store.RejectedTitles(ctx, item.RepositoryID); err == nil {
			pending, err = s.store.ProposalTitles(ctx, item.RepositoryID, "accepted", store.BriefRejectedLimit)
		}
		if err == nil {
			return dropKnownTitles(in, own, global, rejected, pending)
		}
	}
	s.logger().Error("read the records of the plan", "work_item", item.ID, "error", err)
	return in
}

// dropKnownTitles removes the proposals whose title equals a title the owner decided on or an
// accepted record already has, ignoring case and outer white space.
func dropKnownTitles(in []api.ADRProposal, own, global []store.RecordRow, rejected, pending []string) []api.ADRProposal {
	known := map[string]bool{}
	norm := func(t string) string { return strings.ToLower(strings.TrimSpace(t)) }
	for _, t := range rejected {
		known[norm(t)] = true
	}
	for _, t := range pending {
		known[norm(t)] = true
	}
	for _, group := range [][]store.RecordRow{own, global} {
		for _, r := range group {
			known[norm(r.Title)] = true
		}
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

// conceptStaleText is the answer when docs/concept.md changed after the plan session read it.
const conceptStaleText = "docs/concept.md changed in the repository after the plan session read it, " +
	"so the change cannot be applied. Reject the concept change, or send the plan back."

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

	policy, err := s.store.RepositoryPolicy(ctx, item.RepositoryID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// With the records switched off, an accepted record goes to the configuration repository. It
	// cannot be accepted without a place there, and it is never written into the repository.
	var recTarget *recordTarget
	if !policy.WriteDecisions {
		for i, c := range req.ADRs {
			// A global record goes to decisions/ of the configuration repository, whatever the settings say.
			if c.Decision != api.ADRAccept || (i < len(row.Plan.ADRs) && row.Plan.ADRs[i].Global) {
				continue
			}
			repo, err := s.store.GetRepository(ctx, item.RepositoryID)
			if err != nil {
				s.fail(w, r, err)
				return
			}
			target, err := s.foreignRecordTarget(ctx, repo)
			var bad *recordChoiceError
			switch {
			case errors.As(err, &bad):
				writeErrorMsg(w, http.StatusConflict, bad.text, *bad.msg)
				return
			case err != nil:
				s.fail(w, r, err)
				return
			}
			recTarget = &target
			break
		}
	}

	// A global proposal that is accepted needs the configuration repository, whatever the settings
	// of the repository say. Without one nothing is accepted and nothing falls back.
	globalRepo := ""
	if acceptsGlobal(row.Plan, req) {
		id, err := s.globalTarget(ctx)
		var bad *recordChoiceError
		switch {
		case errors.As(err, &bad):
			writeErrorMsg(w, http.StatusConflict, bad.text, *bad.msg)
			return
		case err != nil:
			s.fail(w, r, err)
			return
		}
		globalRepo = id
	}

	pipelines, err := s.loadPipelines(ctx)
	if err != nil {
		s.fail(w, r, err)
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
		edit.GlobalSkills = row.Plan.GlobalSkills
		// Both sides name a pipeline the same way before they are compared, so a plan that
		// names the default or none is not an edit.
		resolveSlicePipelines(&edit, pipelines)
		resolveSlicePipelines(&plan, pipelines)
		edited = !reflect.DeepEqual(normalisePlan(edit), normalisePlan(plan))
		plan = edit
	}
	resolveSlicePipelines(&plan, pipelines)
	if err := plan.Validate(item.Limits.MaxChangedLines); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if carefulRepository(policy) {
		for _, sl := range plan.Slices {
			if sl.MayChangeAnyPath() {
				writeError(w, http.StatusConflict, fmt.Sprintf("the slice %q may change any path, which the settings of the repository do not allow: they open no pull request or keep the knowledge of the repository out of briefs. Name the paths of the slice before you approve", sl.Key))
				return
			}
		}
	}
	// An edit may name a repository the plan did not. Only registered ones stay.
	target, err := s.store.GetRepository(ctx, item.RepositoryID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	repos, err := s.store.ListRepositories(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	dropUnknownReferences(&plan, repos, target.Name)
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
		if req.Concept == api.ConceptAccept && !policy.WriteConcept {
			// A plan from before the setting changed. Rejecting the proposal stays possible.
			writeErrorMsg(w, http.StatusConflict, "the settings of the repository do not allow a concept file", core.NewMsg("err.conceptOff"))
			return
		}
		if req.Concept == api.ConceptAccept {
			// The file is read again, so the answer does not rest on an index that is minutes old.
			k, err := s.freshConcept(ctx, item.RepositoryID)
			if err != nil {
				s.logger().Warn("read the concept file for the approval", "work_item", item.ID, "error", err)
				writeErrorMsg(w, http.StatusBadGateway, "docs/concept.md could not be read from GitHub, try again",
					core.NewMsg("err.conceptCheck"))
				return
			}
			if k.ConceptBlob != row.ConceptBaseBlob {
				writeErrorMsg(w, http.StatusConflict, conceptStaleText, core.NewMsg("err.conceptStale"))
				return
			}
		}
	} else if req.Concept != "" || req.ConceptText != "" {
		writeErrorMsg(w, http.StatusBadRequest, "the plan proposes no concept change", core.NewMsg("err.noConceptChange"))
		return
	}
	records, recordsRewrote, err := planRecords(plan, row.Plan.ADRs, req.ADRs, s.now().UTC().Format("2006-01-02"), recTarget, globalRepo)
	if err != nil {
		var bad *recordChoiceError
		if errors.As(err, &bad) && bad.msg != nil {
			writeErrorMsg(w, http.StatusBadRequest, bad.text, *bad.msg)
		} else {
			writeError(w, http.StatusBadRequest, err.Error())
		}
		return
	}
	skills, skillsRewrote, err := planSkills(row.Plan.GlobalSkills, req.Skills, globalRepo)
	if err != nil {
		var bad *recordChoiceError
		if errors.As(err, &bad) && bad.msg != nil {
			writeErrorMsg(w, http.StatusBadRequest, bad.text, *bad.msg)
		} else {
			writeError(w, http.StatusBadRequest, err.Error())
		}
		return
	}
	// An open file of another work item says more than the plain name check does, so it comes first.
	if clash, err := s.openFileClash(ctx, records, skills); err != nil {
		s.fail(w, r, err)
		return
	} else if clash != nil {
		writeErrorMsg(w, http.StatusConflict, clash.text, *clash.msg)
		return
	}
	for _, k := range skills {
		if !k.Accept {
			continue
		}
		taken, err := s.skillTaken(ctx, k.Proposal.Name)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if taken {
			writeErrorMsg(w, http.StatusConflict, "a skill named "+k.Proposal.Name+" exists already", core.NewMsg("err.skillTaken", "name", k.Proposal.Name))
			return
		}
	}
	rewrote = rewrote || recordsRewrote || skillsRewrote

	full, err := s.store.GetWorkItemInfo(ctx, item.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d, err := s.store.ApprovePlan(ctx, item.ID, store.PlanDecision{
		Round: row.Round, Plan: plan, Edited: edited, Bodies: renderSliceBodies(plan, full.Title, full.Body),
		Concept: req.Concept, ConceptText: req.ConceptText, Records: records, Skills: skills, Rewrote: rewrote,
		Pipelines: planSnapshots(plan, pipelines),
	})
	switch {
	case errors.Is(err, store.ErrSkillDecision):
		writeErrorMsg(w, http.StatusBadRequest, "the skill decisions do not fit the plan", core.NewMsg("err.skillNeedsDecision"))
		return
	case errors.Is(err, store.ErrRecordDecision):
		writeErrorMsg(w, http.StatusBadRequest, "the record decisions do not fit the plan", core.NewMsg("err.adrNeedsDecision"))
		return
	case errors.Is(err, store.ErrPlanStale):
		writeErrorMsg(w, http.StatusConflict, "the plan was decided in the meantime, reload the page", core.NewMsg("err.planDecided"))
		return
	case errors.Is(err, store.ErrConceptStale):
		writeErrorMsg(w, http.StatusConflict, conceptStaleText, core.NewMsg("err.conceptStale"))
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

// acceptsGlobal reports whether an approval accepts a global record or a global skill.
func acceptsGlobal(stored api.Plan, req api.PlanApproval) bool {
	for i, c := range req.ADRs {
		if c.Decision == api.ADRAccept && i < len(stored.ADRs) && stored.ADRs[i].Global {
			return true
		}
	}
	for _, c := range req.Skills {
		if c.Decision == api.ADRAccept {
			return true
		}
	}
	return false
}

// normalisePlan gives every empty list of a plan the same form, so two plans that say the
// same compare equal after a round trip through JSON.
func normalisePlan(p api.Plan) api.Plan {
	out := api.Plan{Text: p.Text, ConceptChange: p.ConceptChange, ADRs: p.ADRs, GlobalSkills: p.GlobalSkills}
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
		s.AnyPath = s.MayChangeAnyPath()
		if s.Skills == nil {
			s.Skills = []string{}
		}
		if s.Decisions == nil {
			s.Decisions = []string{}
		}
		if s.References == nil {
			s.References = []api.SliceReference{}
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
			b.WriteString("\n## Original request\n\n" + ideaBlock(parentBody) + "\n")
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
