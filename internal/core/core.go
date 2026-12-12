// Package core holds the domain types of Argus. It has no dependencies and no I/O.
package core

import "time"

// Priority orders work items in the queue. A higher value runs first.
type Priority int

const (
	PriorityLow Priority = iota
	PriorityNormal
	PriorityHigh
)

// StepType names one kind of pipeline step.
type StepType string

const (
	StepPlan      StepType = "plan"
	StepImplement StepType = "implement"
	StepPrecheck  StepType = "precheck"
	StepReview    StepType = "review"
	StepRework    StepType = "rework"
	StepMerge     StepType = "merge"
	// StepSessionRead and StepSessionWrite are an own session step of a pipeline of the
	// configuration repository. The first only reads like a review, the second may push to the
	// branch like an implement. WorkItem.StageID says which own step it is.
	StepSessionRead  StepType = "session_read"
	StepSessionWrite StepType = "session_write"
	// StepLearnings runs once per finished work item, after the merge. It is not a step of the
	// scheduler: it never moves a work item, it only reads the merged code and proposes
	// reusable knowledge.
	StepLearnings StepType = "learnings"
	// StepResign signs the commits of the branch again, on a device and without a session. The
	// owner chooses it on the card of a commit signature. It is no step of a pipeline.
	StepResign StepType = "resign"
)

// OnDevice reports whether the scheduler hands a step to a device: a step with a session and
// the re-sign job, which has none.
func (t StepType) OnDevice() bool { return t.NeedsSession() || t == StepResign }

// Signs reports whether a step makes signed commits, so its job needs the signing key of the
// profile and a device that offers it, and its token may write.
func (t StepType) Signs() bool { return t.Pushes() || t == StepResign }

// NeedsSession reports whether a step runs as an agent session on a device.
// Precheck and merge are done by the scheduler itself.
func (t StepType) NeedsSession() bool {
	return t == StepPlan || t == StepImplement || t == StepReview || t == StepRework || t == StepLearnings || t.IsOwn()
}

// Pushes reports whether a step pushes commits. Only such a step gets a git token that can
// write. Plan, review, learnings and a read only own step only read.
func (t StepType) Pushes() bool {
	return t == StepImplement || t == StepRework || t == StepSessionWrite
}

// IsOwn reports whether a step is an own session step of a pipeline.
func (t StepType) IsOwn() bool {
	return t == StepSessionRead || t == StepSessionWrite
}

// OwnStage is an own session step of the pipeline of a work item, as the scheduler reads it.
type OwnStage struct {
	ID string `json:"id"`
	// After is the fixed step the stage follows in the pipeline: implement, precheck or review,
	// or plan for a stage of a refinement pipeline, which checks the plan before the plan gate.
	// A rework step in the definition does not count, rework has no fixed place.
	After StepType `json:"after"`
	// Write is true when the step may push to the branch.
	Write bool `json:"write"`
	// Blocking is true when findings of the step send the work item into a rework round.
	Blocking bool `json:"blocking"`
}

// Step is the step type a stage runs as.
func (o OwnStage) Step() StepType {
	if o.Write {
		return StepSessionWrite
	}
	return StepSessionRead
}

// Phase is the state of a work item.
type Phase string

const (
	// PhaseTriage holds a work item that came from outside and waits for the owner.
	PhaseTriage Phase = "triage"
	// PhaseReady means the next step may start.
	PhaseReady Phase = "ready"
	// PhaseRunning means a step is in progress.
	PhaseRunning Phase = "running"
	// PhaseWaitingCI means the scheduler waits for CI on the head commit.
	PhaseWaitingCI Phase = "waiting_ci"
	// PhaseWaitingOwner means an inbox card is open.
	PhaseWaitingOwner Phase = "waiting_owner"
	// PhaseWaitingChildren means the slices of the work item are in work. The item is done
	// when they are finished.
	PhaseWaitingChildren Phase = "waiting_children"
	// PhaseDone means the change is merged.
	PhaseDone Phase = "done"
	// PhaseCancelled means the owner stopped the work item.
	PhaseCancelled Phase = "cancelled"
)

// Gate is the result of a check. Unavailable is neither a pass nor a failure.
type Gate string

const (
	GateGreen       Gate = "green"
	GateRed         Gate = "red"
	GateUnavailable Gate = "unavailable"
)

// Limits are the thresholds of a work item. They are settings, not constants.
type Limits struct {
	// MaxChangedLines is the largest diff of one pull request, without generated files.
	MaxChangedLines int
	// MaxContextTokens is the largest context of one session.
	MaxContextTokens int
	// MaxReworkRounds is the number of rework rounds before the owner is called.
	MaxReworkRounds int
	// MaxAttempts is how often one step is retried after a lost or failed run.
	MaxAttempts int
	// MaxCIReruns is how often a failed CI run is started again before an agent fixes the code.
	MaxCIReruns int
	// MaxPlanRounds is how often the owner may send a plan back before only approve, edit
	// or cancel are left.
	MaxPlanRounds int
}

// DefaultLimits are the start values the owner chose on 2026-12-07.
func DefaultLimits() Limits {
	return Limits{
		MaxChangedLines:  5000,
		MaxContextTokens: 150000,
		MaxReworkRounds:  5,
		MaxAttempts:      3,
		MaxCIReruns:      1,
		MaxPlanRounds:    3,
	}
}

// WorkItem is one unit of intent: a feature, a fix, a dependency update.
type WorkItem struct {
	ID           string
	WorkspaceID  string
	RepositoryID string
	// SigningKey is the key of the identity profile of the repository, "<type> <base64>". The
	// server fills it for the scheduler. Empty means any device. The store does not keep it.
	SigningKey string
	Title      string
	Priority   Priority
	Phase      Phase
	// Next is the step that starts when the phase is ready, and the step in progress otherwise.
	Next StepType
	// PlannedPaths are the paths the plan expects to change. Empty means unknown.
	PlannedPaths []string
	ReworkRounds int
	// Attempts counts failed tries of the current step: lost or failed runs, failed actions
	// and unavailable results.
	Attempts int
	// CIReruns counts reruns of CI on the current head commit.
	CIReruns int
	// CIUnavailable counts consecutive unavailable CI results. It is separate from Attempts,
	// so a green CI between two steps neither hides nor adds to the failures of a step.
	CIUnavailable int
	// Ready is true when the pull request is marked ready for the current head commit.
	Ready bool
	// HeadSHA is the head commit of the pull request. Every gate result is bound to it.
	HeadSHA string
	// ApprovedSHA is the commit a review approved. A merge needs ApprovedSHA == HeadSHA.
	ApprovedSHA string
	// CardReason is why the open card was opened. It is empty when no card is open.
	CardReason CardReason
	Paused     bool
	// ParentID is the work item this one is a slice of. Empty for a top level item.
	ParentID string
	// PlanRounds counts the plans the planning session has proposed so far.
	PlanRounds int
	// WaitsFor lists the ids of the dependencies that are not done. The store fills it and
	// the scheduler only reads it.
	WaitsFor  []string
	CreatedAt time.Time
	// StartedAt is set when the first step started.
	StartedAt *time.Time
	Limits    Limits
	// Handoff is the part of the repository policy the scheduler reads. The store fills it
	// from the repository when it applies an event and does not keep it on the item. The zero
	// value is the default policy.
	Handoff Handoff
	// StageID names the own step of the pipeline that is next or in progress. It is empty
	// unless Next is an own step.
	StageID string
	// Refining is true while the own steps of the refinement pipeline check a proposed plan: from
	// the end of the plan session to the plan gate or to the next plan round. It is false before and
	// after, so an approved plan can never be checked or reopened. The scheduler sets it.
	Refining bool
	// Own lists the own steps of the pipelines the work item runs by, in order: the stages of
	// the refinement pipeline after the plan step first, then those of the development pipeline.
	// The store fills it from the definitions that were stored with the work item.
	Own []OwnStage
	// PipelineProblem is set when the stored pipeline of the work item does not pass its check.
	// The scheduler then stops the item and calls the owner.
	PipelineProblem string
}

// CardReason names why a work item waits for the owner.
type CardReason string

const (
	CardQuestion    CardReason = "question"
	CardBudget      CardReason = "budget"
	CardAttempts    CardReason = "attempts"
	CardReworkCap   CardReason = "rework_cap"
	CardUnavailable CardReason = "unavailable"
	// CardPlanGate asks the owner to approve, edit or send back a plan.
	CardPlanGate CardReason = "plan_gate"
	// CardSignature means a commit of the pull request fails a check that only the owner can
	// fix, such as a signing key that is not registered at GitHub.
	CardSignature CardReason = "commit_signature"
	// CardSubject means a pushed commit of the pull request has a subject that is no
	// Conventional Commit. No session can rewrite a pushed commit, so the owner does.
	CardSubject CardReason = "commit_subject"
	// CardBranchReady means the branch is pushed, checked and reviewed, and no pull request
	// exists. The owner marks the work done, or Argus does when the branch landed upstream.
	CardBranchReady CardReason = "branch_ready"
	// CardConceptStale means docs/concept.md changed in the repository after the owner accepted
	// a change of it. The change would undo the other edit, so the owner drops it or cancels.
	CardConceptStale CardReason = "concept_stale"
)

// Keys of the options the server puts on its own cards. The web app translates them. An
// option of a session has no key.
const (
	OptionContinue = "continue"
	OptionCancel   = "cancel"
	OptionRecheck  = "recheck"
	OptionRewrote  = "rewrote"
	OptionDone     = "done"
	// OptionDropConcept answers a concept_stale card: the work item goes on without the
	// concept change.
	OptionDropConcept = "drop"
	// OptionResign answers a commit_signature card: a device signs the commits of the branch
	// again, without a session. Only a card that the server found eligible offers it.
	OptionResign = "resign"
)

// ResignLabel is the text of the answer OptionResign.
const ResignLabel = "Sign the commits again"

// ResignOption is the option of a signature card that starts the re-sign job.
func ResignOption() CardOption { return CardOption{Key: OptionResign, Label: ResignLabel} }

// DropConceptLabel is the text of the answer OptionDropConcept. The server accepts no other
// answer on a concept_stale card but CancelLabel.
const DropConceptLabel = "Drop the concept change and continue"

// OptionReplacePipeline answers a stale card of an attached pipeline file: the work item goes
// on and the attached file replaces the newer one.
const OptionReplacePipeline = "replace"

// ReplacePipelineLabel is the text of the answer OptionReplacePipeline.
const ReplacePipelineLabel = "Continue and replace the newer file"

// ReplacePipelineOption is the option of a stale pipeline file card that lets the work go on.
func ReplacePipelineOption() CardOption {
	return CardOption{Key: OptionReplacePipeline, Label: ReplacePipelineLabel}
}

// CancelLabel is the text of the option OptionCancel.
const CancelLabel = "Cancel the work item"

// CardOption is one answer an owner card offers.
type CardOption struct {
	// Key is set on the options of a card the server opens itself, empty on the options of a
	// question of a session.
	Key string
	// Label is the text of the option. Choosing it answers the card with this text.
	Label string
}

// FixedOptions returns the options of a card the server opens itself, or nil where the
// answer set is open. Each option has an effect the code implements: continue answers the
// card and the work item goes on, cancel stops the work item, recheck answers a signature
// card so the pull request is checked again.
func FixedOptions(reason CardReason) []CardOption {
	cont := CardOption{Key: OptionContinue, Label: "Continue"}
	cancel := CardOption{Key: OptionCancel, Label: CancelLabel}
	switch reason {
	case CardBudget, CardAttempts, CardUnavailable, CardReworkCap:
		return []CardOption{cont, cancel}
	case CardSignature:
		return []CardOption{{Key: OptionRecheck, Label: "I registered the key, check again"}, cancel}
	case CardBranchReady:
		return []CardOption{{Key: OptionDone, Label: "The work is done"}, cancel}
	case CardSubject:
		return []CardOption{{Key: OptionRewrote, Label: "I rewrote the history, check again"}, cancel}
	case CardConceptStale:
		return []CardOption{{Key: OptionDropConcept, Label: DropConceptLabel}, cancel}
	}
	return nil
}

// PlanStage returns the own step of the refinement pipeline that is next or in progress. Such a
// step checks a plan that the planning session proposed and the owner has not decided on yet.
// ok is false for every other state of the work item. The item says itself whether it is in its
// refinement phase (Refining): the ids of two pipelines may be the same, so no id decides it.
func (w WorkItem) PlanStage() (OwnStage, bool) {
	if !w.Refining || w.Next != StepSessionRead || w.StageID == "" {
		return OwnStage{}, false
	}
	for _, o := range w.Own {
		if o.ID == w.StageID && o.After == StepPlan {
			return o, true
		}
	}
	return OwnStage{}, false
}

// Planning reports whether the work item is in the plan step or in an own step that checks its
// plan. Neither changes a file, so neither holds paths nor starts the work item.
func (w WorkItem) Planning() bool {
	if w.Next == StepPlan {
		return true
	}
	_, ok := w.PlanStage()
	return ok
}

// Started reports whether any step of the work item has run.
func (w WorkItem) Started() bool { return w.StartedAt != nil }

// Device is a registered runner.
type Device struct {
	ID string
	// Slots is the number of sessions the device may run at once.
	Slots int
	// Busy is the number of sessions running now.
	Busy int
	// Repositories lists the repositories the device can work on.
	Repositories map[string]bool
	Online       bool
	Revoked      bool
	// Incompatible is true when the runner protocol of the device does not fit the server.
	// Such a device gets no work.
	Incompatible bool
	// SigningKeys are the public keys the device can sign with, each as "<type> <base64>".
	SigningKeys []string
}

// Offers reports whether the device can sign with the key. An empty key means the own key of
// the device, which every device has.
func (d Device) Offers(key string) bool {
	if key == "" {
		return true
	}
	for _, k := range d.SigningKeys {
		if k == key {
			return true
		}
	}
	return false
}

// DefaultSlots is the default number of parallel sessions: half the CPU cores, at least one.
func DefaultSlots(cpuCores int) int {
	if cpuCores < 2 {
		return 1
	}
	return cpuCores / 2
}

// Free is the number of sessions the device can still take.
func (d Device) Free() int {
	if !d.Online || d.Revoked || d.Incompatible || d.Busy >= d.Slots {
		return 0
	}
	return d.Slots - d.Busy
}
