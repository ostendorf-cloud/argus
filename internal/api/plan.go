package api

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ostendorf-cloud/argus/internal/commitrules"
)

// Limits of a plan. The agent CLI, the runner, the server and the owner edit all check them
// with Plan.Validate.
const (
	// MaxPlanBytes is the largest plan file and the largest plan JSON.
	MaxPlanBytes = 256 << 10
	// MaxPlanText is the longest plan text in characters.
	MaxPlanText = 20000
	// MaxSlices is the largest number of slices of one plan.
	MaxSlices = 12
	// MaxConceptBytes is the largest text of a concept change. An accepted text goes to the
	// session as a job file, so it is at most MaxJobFile.
	MaxConceptBytes = MaxJobFile
	// MaxConceptReason is the longest reason of a concept change in characters.
	MaxConceptReason = 2000
	// MaxPlanComment is the longest comment of a rejected plan in characters.
	MaxPlanComment = 4000
	// MaxSliceSkills is the largest number of skills the plan names for one slice.
	MaxSliceSkills = 8

	maxSliceTitle       = 120
	maxSliceDescription = 8000
	maxSliceSummary     = 300
	maxAcceptance       = 20
	maxAcceptanceText   = 500
	maxPaths            = 50
	maxPathBytes        = 300
)

// Plan is the result of a plan step. A work item with one slice goes on to implement. One
// with several becomes a parent and one child work item per slice.
type Plan struct {
	// Text is the plan as Markdown: what will change and why.
	Text   string  `json:"plan"`
	Slices []Slice `json:"slices"`
	// ConceptChange proposes a new concept document for the repository. The owner decides
	// on it at the plan gate. Nil means the concept stays as it is.
	ConceptChange *ConceptChange `json:"concept_change,omitempty"`
	// ADRs proposes decision records of the repository. The owner decides on each one at the
	// plan gate, apart from the slices. An accepted record becomes a file in the pull
	// request of the slice that the proposal names.
	ADRs []ADRProposal `json:"adrs,omitempty"`
	// GlobalSkills proposes skills for skills/ of the configuration repository. The owner
	// decides on each one at the plan gate. An accepted skill gets a work item of its own in
	// the configuration repository, and no slice carries it.
	GlobalSkills []SkillProposal `json:"global_skills,omitempty"`
}

// Slice is one planned pull request.
type Slice struct {
	// Key names the slice inside the plan: lowercase letters, digits and "-".
	Key string `json:"key"`
	// Type is the Conventional Commits type of the change: feat, fix, docs, refactor, test,
	// chore, ci, build, perf or style. It starts the branch name and the title of the pull
	// request.
	Type string `json:"type"`
	// Branch is the slug of the branch name: 3 to 50 characters of a-z, 0-9 and "-", with no
	// leading or trailing "-". The branch is Type + "/" + Branch.
	Branch string `json:"branch"`
	// Title is one line: what the change does, as the subject of a commit without the type.
	Title string `json:"title"`
	// Summary is one or two sentences for the owner, in the language of the owner. It is
	// optional, shown at the gate and on the work item, and never sent to GitHub.
	Summary     string   `json:"summary,omitempty"`
	Description string   `json:"description"`
	Acceptance  []string `json:"acceptance"`
	// DependsOn lists the keys of the slices whose merged code this one needs.
	DependsOn      []string `json:"depends_on"`
	EstimatedLines int      `json:"estimated_lines"`
	PlannedPaths   []string `json:"planned_paths"`
	GeneratedPaths []string `json:"generated_paths"`
	// AnyPath is set by the server and true when PlannedPaths is exactly ".", a slice that may
	// change any path of the repository. A value from a client is ignored.
	AnyPath bool `json:"any_path,omitempty"`
	// Skills names the skills the implementer must follow: "global:<name>" or "repo:<name>".
	// At most MaxSliceSkills. The server drops names that its index does not hold.
	Skills []string `json:"skills,omitempty"`
	// Pipeline names the development pipeline the slice runs by, one of the names the brief
	// lists. Empty means the default pipeline. The server replaces a name that the active
	// state does not define with the default. The owner can change it at the plan gate.
	Pipeline string `json:"pipeline,omitempty"`
	// Decisions names the decision records the implementer must keep: "ADR-0003" for a record
	// of the repository, "global ADR-0002" for one of the workspace and "owner ADR-0002" for one
	// that the configuration repository keeps for this repository. At most
	// MaxSliceDecisions. The server drops names that its index does not hold.
	Decisions []string `json:"decisions,omitempty"`
	// References names repositories of the same workspace that the implementer may read, at
	// most MaxSliceReferences. The server drops names that are not registered in the workspace
	// and the target repository itself.
	References []SliceReference `json:"references,omitempty"`
}

// AnyPathMarker is the planned path that stands for the whole repository.
const AnyPathMarker = "."

// CheckAnyPath refuses planned paths that name "." together with other paths. The marker stands
// for the whole repository, so it is only meaningful as the single planned path.
func CheckAnyPath(where string, paths []string) error {
	if len(paths) > 1 && slices.Contains(paths, AnyPathMarker) {
		return fmt.Errorf("%s names %q together with other planned paths, %q may only be the single planned path of a slice", where, AnyPathMarker, AnyPathMarker)
	}
	return nil
}

// MayChangeAnyPath reports whether the slice names "." as its only planned path. The scope
// check of the pre-checks then accepts every path of the diff.
func (s Slice) MayChangeAnyPath() bool {
	return len(s.PlannedPaths) == 1 && s.PlannedPaths[0] == AnyPathMarker
}

// SliceReference is one repository a slice may read: "owner/name" and one line why.
type SliceReference struct {
	Repository string `json:"repository"`
	Why        string `json:"why"`
}

// Limits of the reference repositories of a slice.
const (
	// MaxSliceReferences is the largest number of reference repositories of one slice.
	MaxSliceReferences = 2
	// MaxReferenceWhy is the longest reason of a reference in characters.
	MaxReferenceWhy = 200
)

// ReferenceRepoRE is the form of a repository name in a reference: "owner/name".
var ReferenceRepoRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*/[A-Za-z0-9][A-Za-z0-9._-]*$`)

// ConceptChange is a proposal for a new concept document.
type ConceptChange struct {
	// Reason says why the concept has to change.
	Reason string `json:"reason"`
	// Text is the full new concept document, Markdown.
	Text string `json:"text"`
}

// Concept states of a plan.
const (
	ConceptNone     = "none"
	ConceptProposed = "proposed"
	ConceptAccepted = "accepted"
	ConceptRejected = "rejected"
)

// Decisions of the owner on a concept change.
const (
	ConceptAccept = "accept"
	ConceptReject = "reject"
)

// PlanInfo is one round of the plan of a work item.
type PlanInfo struct {
	Round int `json:"round"`
	// State is proposed, approved or rejected.
	State     string     `json:"state"`
	Summary   string     `json:"summary"`
	BaseSHA   string     `json:"base_sha"`
	Edited    bool       `json:"edited"`
	Comment   string     `json:"comment"`
	CreatedAt time.Time  `json:"created_at"`
	DecidedAt *time.Time `json:"decided_at"`
	Plan
	// ConceptState is none, proposed, accepted or rejected. The proposal itself is
	// Plan.ConceptChange.
	ConceptState string `json:"concept_state"`
	// ConceptStale is true while the proposal is open and docs/concept.md of the repository
	// is no longer the file the plan session read, as far as the index shows.
	ConceptStale bool `json:"concept_stale"`
	// ADRStates holds one state per proposal of Plan.ADRs, in the same order.
	ADRStates []ADRState `json:"adr_states"`
	// SkillStates holds one state per proposal of Plan.GlobalSkills, in the same order.
	SkillStates []ADRState `json:"skill_states"`
	// RecordsInConfig is true while the settings of the repository keep decision records out of
	// it. An accepted record then goes to the configuration repository with a pull request of
	// its own, and no slice carries it.
	RecordsInConfig bool `json:"records_in_config"`
	// Pipelines are the development pipelines of the active state that a slice may run by. It
	// is empty when the state defines at most one: there is nothing to choose then.
	Pipelines []PipelineChoice `json:"pipelines"`
	// Checks are the own steps of the refinement pipeline for this round, in order. Empty when
	// the pipeline of the work item has none. All text is plain text.
	Checks []PlanCheck `json:"checks"`
	// SentBackBy is the id of the own step whose findings sent this round back. Empty when the
	// owner sent it back or the round was not sent back.
	SentBackBy string `json:"sent_back_by"`
}

// States of a PlanCheck.
const (
	CheckPending = "pending"
	CheckRunning = "running"
	CheckDone    = "done"
	CheckFailed  = "failed"
	// CheckSkipped is a step that did not run in a round that is decided, because an earlier
	// step sent the plan back.
	CheckSkipped = "skipped"
)

// PlanCheck is one own step of the refinement pipeline, for one round of the plan.
type PlanCheck struct {
	StepID string `json:"step_id"`
	// State is pending, running, done, failed or skipped. A failed step blocked nothing.
	State string `json:"state"`
	// Blocking is true when findings of the step send the plan back. A step with notes is not.
	Blocking bool `json:"blocking"`
	// Verdict is approve or rework, set by a blocking step that is done.
	Verdict string `json:"verdict"`
	// Summary is the notes of the step, and Findings its findings.
	Summary  string   `json:"summary"`
	Findings []string `json:"findings"`
	// Error is why the step failed.
	Error string `json:"error"`
	RunID string `json:"run_id"`
}

// PlanApproval is the body of POST /work-items/{id}/plan/approve.
type PlanApproval struct {
	// Round is the round the owner looked at. Another round answers 409.
	Round int `json:"round"`
	// Plan is the plan as the owner edited it. Nil means the plan as proposed.
	Plan *Plan `json:"plan"`
	// Concept is accept or reject. It is required when the plan proposes a concept change
	// and refused otherwise.
	Concept string `json:"concept"`
	// ConceptText is the concept the owner edited before accepting. Empty means the text
	// as proposed.
	ConceptText string `json:"concept_text"`
	// ADRs holds one choice per proposed ADR of the plan, in the same order. It is required
	// when the plan proposes ADRs and refused otherwise.
	ADRs []ADRChoice `json:"adrs"`
	// Skills holds one choice per skill proposal of the plan, in the same order. It is
	// required when the plan proposes skills and refused otherwise.
	Skills []SkillChoice `json:"skills"`
}

// PlanRejection is the body of POST /work-items/{id}/plan/reject. The plan goes back to the
// planning session. A concept change of the round is discarded with it.
type PlanRejection struct {
	Round   int    `json:"round"`
	Comment string `json:"comment"`
}

// WorkItemRef points to another work item.
type WorkItemRef struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Phase string `json:"phase"`
}

// PipelineNameRE is the form of the name of a pipeline, the same as the configuration
// repository checks.
var PipelineNameRE = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,38}[a-z0-9])?$`)

var sliceKeyRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// Validate checks a plan against every limit. It returns the first problem as one sentence.
// maxChangedLines is the largest slice the work item allows.
func (p Plan) Validate(maxChangedLines int) error {
	if err := text("the plan text", p.Text, 1, MaxPlanText, true); err != nil {
		return err
	}
	if len(p.Slices) < 1 {
		return errors.New("the plan needs at least one slice")
	}
	if len(p.Slices) > MaxSlices {
		return fmt.Errorf("the plan has %d slices, the limit is %d", len(p.Slices), MaxSlices)
	}
	keys := make(map[string]bool, len(p.Slices))
	branches := make(map[string]string, len(p.Slices))
	for i, s := range p.Slices {
		if err := s.validate(i+1, maxChangedLines, keys); err != nil {
			return err
		}
		name := commitrules.BranchName(s.Type, s.Branch)
		if other, taken := branches[name]; taken {
			return fmt.Errorf("slice %q has the branch %q, which slice %q has too", s.Key, name, other)
		}
		branches[name] = s.Key
	}
	for _, s := range p.Slices {
		if len(s.DependsOn) > MaxSlices-1 {
			return fmt.Errorf("slice %q depends on %d slices, the limit is %d", s.Key, len(s.DependsOn), MaxSlices-1)
		}
		seen := map[string]bool{}
		for _, d := range s.DependsOn {
			switch {
			case d == s.Key:
				return fmt.Errorf("slice %q depends on itself", s.Key)
			case !keys[d]:
				return fmt.Errorf("slice %q depends on %q, which is no slice of the plan", s.Key, d)
			case seen[d]:
				return fmt.Errorf("slice %q names the dependency %q twice", s.Key, d)
			}
			seen[d] = true
		}
	}
	if cycle := dependencyCycle(p.Slices); len(cycle) > 0 {
		return fmt.Errorf("the slices depend on each other in a cycle: %s", strings.Join(cycle, " -> "))
	}
	if c := p.ConceptChange; c != nil {
		if err := c.Validate(); err != nil {
			return err
		}
	}
	if err := validateADRs(p.ADRs, keys); err != nil {
		return err
	}
	return validateGlobalSkills(p.GlobalSkills)
}

// Validate checks the reason and the text of a concept change.
func (c ConceptChange) Validate() error {
	if err := text("the reason of the concept change", c.Reason, 1, MaxConceptReason, true); err != nil {
		return err
	}
	return ValidateConceptText(c.Text)
}

// ValidateConceptText checks a concept document: 1 byte up to MaxConceptBytes, valid UTF-8,
// no NUL and no control character except newline and tab.
func ValidateConceptText(s string) error {
	if strings.TrimSpace(s) == "" {
		return errors.New("the concept text must not be empty")
	}
	if len(s) > MaxConceptBytes {
		return fmt.Errorf("the concept text has %d bytes, the limit is %d", len(s), MaxConceptBytes)
	}
	return characters("the concept text", s, true)
}

func (s Slice) validate(n, maxChangedLines int, keys map[string]bool) error {
	where := fmt.Sprintf("slice %d", n)
	if !sliceKeyRE.MatchString(s.Key) {
		return fmt.Errorf("%s has the key %q, which is not 1 to 32 characters of a-z, 0-9 and \"-\" starting with a letter or digit", where, s.Key)
	}
	if keys[s.Key] {
		return fmt.Errorf("the key %q is used by more than one slice", s.Key)
	}
	keys[s.Key] = true
	where = fmt.Sprintf("slice %q", s.Key)
	if !commitrules.ValidType(s.Type) {
		return fmt.Errorf("%s has the type %q, which is none of %s", where, s.Type, commitrules.TypeList())
	}
	if !commitrules.ValidSlug(s.Branch) {
		return fmt.Errorf("%s has the branch %q, which is not %d to %d characters of a-z, 0-9 and \"-\" without a leading, trailing or doubled \"-\"",
			where, s.Branch, commitrules.MinSlug, commitrules.MaxSlug)
	}
	if err := text(where+" title", s.Title, 1, maxSliceTitle, false); err != nil {
		return err
	}
	if s.Summary != "" {
		if err := text(where+" summary", s.Summary, 1, maxSliceSummary, true); err != nil {
			return err
		}
	}
	if err := text(where+" description", s.Description, 1, maxSliceDescription, true); err != nil {
		return err
	}
	if len(s.Acceptance) < 1 || len(s.Acceptance) > maxAcceptance {
		return fmt.Errorf("%s needs 1 to %d acceptance criteria, it has %d", where, maxAcceptance, len(s.Acceptance))
	}
	for _, a := range s.Acceptance {
		if err := text(where+" acceptance criterion", a, 1, maxAcceptanceText, false); err != nil {
			return err
		}
	}
	if s.EstimatedLines < 1 || s.EstimatedLines > maxChangedLines {
		return fmt.Errorf("%s estimates %d changed lines, it must be between 1 and %d", where, s.EstimatedLines, maxChangedLines)
	}
	if len(s.PlannedPaths) < 1 || len(s.PlannedPaths) > maxPaths {
		return fmt.Errorf("%s needs 1 to %d planned paths, it has %d", where, maxPaths, len(s.PlannedPaths))
	}
	if len(s.GeneratedPaths) > maxPaths {
		return fmt.Errorf("%s has %d generated paths, the limit is %d", where, len(s.GeneratedPaths), maxPaths)
	}
	for _, list := range [][]string{s.PlannedPaths, s.GeneratedPaths} {
		for _, p := range list {
			if err := validPath(where, p); err != nil {
				return err
			}
		}
	}
	if err := CheckAnyPath(where, s.PlannedPaths); err != nil {
		return err
	}
	if s.Pipeline != "" && !PipelineNameRE.MatchString(s.Pipeline) {
		return fmt.Errorf("%s names the pipeline %q, which is not 1 to 40 characters of a-z, 0-9 and \"-\"", where, s.Pipeline)
	}
	if len(s.Skills) > MaxSliceSkills {
		return fmt.Errorf("%s names %d skills, the limit is %d", where, len(s.Skills), MaxSliceSkills)
	}
	seen := map[string]bool{}
	for _, k := range s.Skills {
		if !SkillRefRE.MatchString(k) {
			return fmt.Errorf("%s names the skill %q, which is not global:<name> or repo:<name> with a name of 1 to 64 characters of a-z, 0-9 and \"-\"", where, k)
		}
		if seen[k] {
			return fmt.Errorf("%s names the skill %q twice", where, k)
		}
		seen[k] = true
	}
	if len(s.Decisions) > MaxSliceDecisions {
		return fmt.Errorf("%s names %d decision records, the limit is %d", where, len(s.Decisions), MaxSliceDecisions)
	}
	seenRecord := map[string]bool{}
	for _, d := range s.Decisions {
		if !DecisionRefRE.MatchString(d) {
			return fmt.Errorf("%s names the decision record %q, which is not ADR-NNNN, global ADR-NNNN or owner ADR-NNNN", where, d)
		}
		if seenRecord[d] {
			return fmt.Errorf("%s names the decision record %q twice", where, d)
		}
		seenRecord[d] = true
	}
	if len(s.References) > MaxSliceReferences {
		return fmt.Errorf("%s names %d reference repositories, the limit is %d", where, len(s.References), MaxSliceReferences)
	}
	seenRef := map[string]bool{}
	for _, ref := range s.References {
		if !ReferenceRepoRE.MatchString(ref.Repository) || strings.Contains(ref.Repository, "..") {
			return fmt.Errorf("%s names the reference repository %q, which is not owner/name", where, shortText(ref.Repository))
		}
		key := strings.ToLower(ref.Repository)
		if seenRef[key] {
			return fmt.Errorf("%s names the reference repository %q twice", where, ref.Repository)
		}
		seenRef[key] = true
		if err := text(where+" reference reason", ref.Why, 1, MaxReferenceWhy, false); err != nil {
			return err
		}
	}
	return nil
}

// shortText cuts a text that goes into an error message.
func shortText(s string) string {
	if r := []rune(s); len(r) > 60 {
		return string(r[:60]) + "..."
	}
	return s
}

// SkillRefRE is the form of a skill name in a plan.
var SkillRefRE = regexp.MustCompile(`^(global|repo):[a-z0-9-]{1,64}$`)

// DecisionRefRE is the form of the name of a decision record in a plan.
var DecisionRefRE = regexp.MustCompile(`^((global|owner) )?ADR-\d{4}$`)

// MaxSliceDecisions is the largest number of decision records the plan names for one slice.
const MaxSliceDecisions = 8

// validPath accepts a path relative to the repository root.
func validPath(where, p string) error {
	switch {
	case strings.TrimSpace(p) == "" || len(p) > maxPathBytes:
		return fmt.Errorf("%s has a path that is empty or longer than %d bytes", where, maxPathBytes)
	case strings.Contains(p, "\\"):
		return fmt.Errorf("%s has the path %q, which holds a backslash", where, p)
	case strings.HasPrefix(p, "/"):
		return fmt.Errorf("%s has the path %q, which is not relative to the repository root", where, p)
	case slices.Contains(strings.Split(p, "/"), ".."):
		return fmt.Errorf("%s has the path %q, which leaves the repository", where, p)
	}
	return characters(where+" path", p, false)
}

// text checks the length in characters and the character rules of one string.
func text(what, s string, lo, hi int, multiline bool) error {
	if n := utf8.RuneCountInString(s); n < lo || n > hi {
		if strings.TrimSpace(s) == "" {
			return fmt.Errorf("%s must not be empty", what)
		}
		return fmt.Errorf("%s has %d characters, it must have %d to %d", what, n, lo, hi)
	}
	if strings.TrimSpace(s) == "" {
		return fmt.Errorf("%s must not be blank", what)
	}
	return characters(what, s, multiline)
}

// characters allows valid UTF-8 without NUL and without control characters. A multiline
// string may hold newlines, and every string may hold tabs.
func characters(what, s string, multiline bool) error {
	if !utf8.ValidString(s) {
		return fmt.Errorf("%s is not valid UTF-8", what)
	}
	for _, r := range s {
		switch {
		case r == '\n' && multiline, r == '\t':
		case r == 0 || unicode.IsControl(r):
			return fmt.Errorf("%s holds a control character", what)
		}
	}
	return nil
}

// dependencyCycle returns the keys of one cycle in the order of the dependencies, the first
// key repeated at the end, or nil. It runs Kahn's algorithm and then follows the edges of
// what is left.
func dependencyCycle(ss []Slice) []string {
	deps := make(map[string][]string, len(ss))
	open := make(map[string]int, len(ss))
	for _, s := range ss {
		deps[s.Key] = s.DependsOn
		open[s.Key] = len(s.DependsOn)
	}
	users := map[string][]string{}
	for _, s := range ss {
		for _, d := range s.DependsOn {
			users[d] = append(users[d], s.Key)
		}
	}
	var queue []string
	for _, s := range ss {
		if open[s.Key] == 0 {
			queue = append(queue, s.Key)
		}
	}
	done := map[string]bool{}
	for len(queue) > 0 {
		k := queue[0]
		queue = queue[1:]
		done[k] = true
		for _, u := range users[k] {
			if open[u]--; open[u] == 0 {
				queue = append(queue, u)
			}
		}
	}
	// Every slice that is left depends on another slice that is left. Walk until a key repeats.
	var start string
	for _, s := range ss {
		if !done[s.Key] {
			start = s.Key
			break
		}
	}
	if start == "" {
		return nil
	}
	var walk []string
	index := map[string]int{}
	for k := start; ; {
		if i, ok := index[k]; ok {
			return append(walk[i:], k)
		}
		index[k] = len(walk)
		walk = append(walk, k)
		next := ""
		for _, d := range deps[k] {
			if !done[d] {
				next = d
				break
			}
		}
		k = next
	}
}
