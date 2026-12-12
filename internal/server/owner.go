package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/auth"
	"github.com/ostendorf-cloud/argus/internal/commitrules"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/github"
	"github.com/ostendorf-cloud/argus/internal/scheduler"
	"github.com/ostendorf-cloud/argus/internal/sshkey"
	"github.com/ostendorf-cloud/argus/internal/store"
	"github.com/ostendorf-cloud/argus/internal/webpush"
)

// enrolmentTokenLife is how long an enrolment token is valid.
const enrolmentTokenLife = time.Hour

// maxSlots is the largest number of parallel sessions the owner can give a device.
const maxSlots = 64

// namePart is one half of "owner/repo": letters, digits, "-", "_" and ".", no leading dash.
var namePart = regexp.MustCompile(`^[A-Za-z0-9_.][A-Za-z0-9_.-]*$`)

// validRepositoryName reports whether name is "owner/repo". The name ends up in URLs and
// in git commands on the devices, so nothing else passes.
func validRepositoryName(name string) bool {
	owner, repo, ok := strings.Cut(name, "/")
	if !ok {
		return false
	}
	for _, part := range []string{owner, repo} {
		if !namePart.MatchString(part) || part == "." || part == ".." {
			return false
		}
	}
	return true
}

// validBranch reports whether name is a branch name git accepts, after git-check-ref-format,
// and that cannot pass as an option of a git command.
func validBranch(name string) bool {
	if name == "" || len(name) > 255 || name == "@" ||
		strings.HasPrefix(name, "-") || strings.HasPrefix(name, "/") ||
		strings.HasSuffix(name, "/") || strings.HasSuffix(name, ".") || strings.HasSuffix(name, ".lock") ||
		strings.Contains(name, "..") || strings.Contains(name, "//") || strings.Contains(name, "@{") ||
		strings.ContainsAny(name, " ~^:?*[\\") {
		return false
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	for part := range strings.SplitSeq(name, "/") {
		if strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}

// ownerRoutes registers the owner API. Every handler runs in the workspace of the user.
func (s *Server) ownerRoutes(mux *http.ServeMux) {
	route(mux, "GET /api/v1/me", (*wsCtx).me)
	route(mux, "GET /api/v1/profile", (*wsCtx).getProfile)
	route(mux, "PUT /api/v1/profile", (*wsCtx).putProfile)
	route(mux, "PUT /api/v1/profile/token", (*wsCtx).putToken)
	route(mux, "DELETE /api/v1/profile/token", (*wsCtx).deleteToken)
	route(mux, "GET /api/v1/profile/emails", (*wsCtx).getEmails)
	route(mux, "POST /api/v1/profile/identities", (*wsCtx).createIdentity)
	route(mux, "PUT /api/v1/profile/identities/{id}", (*wsCtx).putIdentity)
	route(mux, "DELETE /api/v1/profile/identities/{id}", (*wsCtx).deleteIdentity)
	route(mux, "POST /api/v1/profile/identities/{id}/default", (*wsCtx).defaultIdentity)
	route(mux, "GET /api/v1/signing-keys", (*wsCtx).getSigningKeys)
	route(mux, "POST /api/v1/signing-keys", (*wsCtx).postSigningKey)
	route(mux, "GET /api/v1/settings", (*wsCtx).getSettings)
	route(mux, "PUT /api/v1/settings", (*wsCtx).putSettings)
	route(mux, "PUT /api/v1/settings/owner-locale", (*wsCtx).putOwnerLocale)
	route(mux, "PUT /api/v1/settings/learnings", (*wsCtx).putLearningSettings)
	route(mux, "PUT /api/v1/settings/plan-references", (*wsCtx).putPlanReferenceSettings)
	route(mux, "GET /api/v1/settings/steps", (*wsCtx).getStepSettings)
	route(mux, "PUT /api/v1/settings/steps", (*wsCtx).putStepSettings)
	route(mux, "GET /api/v1/repositories", (*wsCtx).listRepositories)
	route(mux, "POST /api/v1/repositories", (*wsCtx).createRepository)
	route(mux, "GET /api/v1/github/repositories", (*wsCtx).listReachableRepositories)
	route(mux, "PATCH /api/v1/repositories/{id}", (*wsCtx).patchRepository)
	route(mux, "DELETE /api/v1/repositories/{id}", (*wsCtx).removeRepository)
	route(mux, "POST /api/v1/repositories/{id}/webhook", (*wsCtx).postWebhook)
	route(mux, "DELETE /api/v1/repositories/{id}/webhook", (*wsCtx).deleteWebhook)
	route(mux, "GET /api/v1/repositories/{id}/concept", (*wsCtx).getConcept)
	route(mux, "POST /api/v1/repositories/{id}/concept/generate", (*wsCtx).generateConcept)
	route(mux, "GET /api/v1/repositories/{id}/knowledge", (*wsCtx).getRepoKnowledge)
	route(mux, "POST /api/v1/repositories/{id}/knowledge/refresh", (*wsCtx).refreshRepoKnowledge)
	route(mux, "POST /api/v1/repositories/{id}/prepare", (*wsCtx).prepareRepository)
	route(mux, "GET /api/v1/knowledge", (*wsCtx).listKnowledge)
	// The configuration repository. The path is not /api/v1/config: that one answers the web
	// app before the login.
	route(mux, "GET /api/v1/knowledge/config", (*wsCtx).getConfig)
	route(mux, "PUT /api/v1/knowledge/config/repository", (*wsCtx).putConfigRepository)
	route(mux, "DELETE /api/v1/knowledge/config/repository", (*wsCtx).deleteConfigRepository)
	route(mux, "POST /api/v1/knowledge/config/check", (*wsCtx).checkConfig)
	route(mux, "GET /api/v1/knowledge/config/states/{id}", (*wsCtx).getConfigState)
	route(mux, "GET /api/v1/knowledge/config/states/{id}/diff", (*wsCtx).diffConfigState)
	route(mux, "POST /api/v1/knowledge/config/states/{id}/activate", (*wsCtx).activateConfigState)
	route(mux, "POST /api/v1/knowledge/config/rollback", (*wsCtx).rollbackConfig)
	route(mux, "GET /api/v1/pipelines", (*wsCtx).listPipelines)
	route(mux, "POST /api/v1/pipelines/change", (*wsCtx).postPipelineChange)
	route(mux, "POST /api/v1/pipelines/preview", (*wsCtx).postPipelinePreview)
	route(mux, "POST /api/v1/pipelines/edit", (*wsCtx).postPipelineEdit)
	route(mux, "GET /api/v1/pipelines/{name}", (*wsCtx).getPipeline)
	route(mux, "GET /api/v1/pipelines/{name}/source", (*wsCtx).getPipelineSource)
	route(mux, "POST /api/v1/pipelines/{name}/remove", (*wsCtx).postPipelineRemove)
	route(mux, "GET /api/v1/work-items", (*wsCtx).listWorkItems)
	route(mux, "POST /api/v1/work-items", (*wsCtx).createWorkItem)
	route(mux, "GET /api/v1/work-items/{id}", (*wsCtx).getWorkItem)
	route(mux, "PUT /api/v1/work-items/{id}/plan-references", (*wsCtx).putPlanReferences)
	route(mux, "POST /api/v1/work-items/{id}/pause", (*wsCtx).pauseWorkItem)
	route(mux, "POST /api/v1/work-items/{id}/cancel", (*wsCtx).cancelWorkItem)
	route(mux, "DELETE /api/v1/work-items/{id}", (*wsCtx).deleteWorkItem)
	route(mux, "POST /api/v1/work-items/{id}/cleanup/retry", (*wsCtx).retryCleanup)
	route(mux, "POST /api/v1/work-items/{id}/plan/approve", (*wsCtx).approvePlan)
	route(mux, "POST /api/v1/work-items/{id}/plan/reject", (*wsCtx).rejectPlan)
	route(mux, "POST /api/v1/work-items/{id}/learnings/decide", (*wsCtx).decideLearning)
	s.intakeRoutes(mux)
	route(mux, "GET /api/v1/cards", (*wsCtx).listCards)
	route(mux, "POST /api/v1/cards/{id}/answer", (*wsCtx).answerCard)
	route(mux, "GET /api/v1/decisions", (*wsCtx).listDecisions)
	route(mux, "GET /api/v1/decision-records", (*wsCtx).listDecisionRecords)
	route(mux, "POST /api/v1/decision-records", (*wsCtx).createDecisionRecord)
	route(mux, "GET /api/v1/decision-records/{id}", (*wsCtx).getDecisionRecord)
	route(mux, "GET /api/v1/devices", (*wsCtx).listDevices)
	route(mux, "PATCH /api/v1/devices/{id}", (*wsCtx).patchDevice)
	route(mux, "POST /api/v1/devices/{id}/revoke", (*wsCtx).revokeDevice)
	route(mux, "DELETE /api/v1/devices/{id}", (*wsCtx).removeDevice)
	route(mux, "POST /api/v1/enrolment-tokens", (*wsCtx).createEnrolmentToken)
	route(mux, "GET /api/v1/usage", (*wsCtx).usage)
	route(mux, "GET /api/v1/limits", (*wsCtx).listLimits)
	route(mux, "GET /api/v1/push/key", (*wsCtx).pushKey)
	route(mux, "POST /api/v1/push/subscriptions", (*wsCtx).subscribePush)
	route(mux, "DELETE /api/v1/push/subscriptions", (*wsCtx).unsubscribePush)
}

// ---- conversions --------------------------------------------------------------------

// toRepository converts a repository. p is the profile it uses.
func toRepository(r store.Repository, p store.Profile, hook api.Webhook, knowledge api.RepoKnowledge) api.Repository {
	return api.Repository{ID: r.ID, Name: r.Name, DefaultBranch: r.DefaultBranch, Paused: r.Paused,
		CreatedAt: r.CreatedAt, ProfileID: p.ID, ProfileLabel: p.Label, Webhook: hook,
		Knowledge: knowledge, Policy: toPolicy(r.Policy)}
}

// toPolicy converts the policy of a repository.
func toPolicy(p core.RepositoryPolicy) api.RepositoryPolicy {
	return api.RepositoryPolicy{WriteAgentFiles: p.WriteAgentFiles, ChangeInstructionFiles: p.ChangeInstructionFiles, WriteSkills: p.WriteSkills, WriteDecisions: p.WriteDecisions,
		WriteConcept: p.WriteConcept, UseRepositoryKnowledge: p.UseRepositoryKnowledge, ArgusMerges: p.ArgusMerges,
		PullRequestMode: string(p.PullRequestMode), BranchDone: string(p.BranchDone), Fork: p.Fork}
}

// knowledgeViews reads the index rows of the repositories and the open prepare items, for the
// status marks of the repository list.
type knowledgeViews struct {
	s       *wsCtx
	rows    map[string]store.RepoKnowledge
	prepare map[string]bool
}

func (s *wsCtx) knowledgeViews(ctx context.Context) (knowledgeViews, error) {
	rows, err := s.store.ListRepoKnowledge(ctx)
	if err != nil {
		return knowledgeViews{}, err
	}
	open, err := s.store.OpenOriginRepositories(ctx, prepareOrigin)
	if err != nil {
		return knowledgeViews{}, err
	}
	return knowledgeViews{s: s, rows: rows, prepare: open}, nil
}

func (v knowledgeViews) of(repositoryID string) api.RepoKnowledge {
	return toRepoKnowledge(v.rows[repositoryID], v.s.repoRefreshing(repositoryID), v.prepare[repositoryID])
}

func toWorkItem(i store.WorkItemInfo) api.WorkItem {
	out := api.WorkItem{
		ID: i.ID, RepositoryID: i.RepositoryID, RepositoryName: i.RepositoryName, Title: i.Title,
		Priority: int(i.Priority), Phase: string(i.Phase), NextStep: string(i.Next),
		ReworkRounds: i.ReworkRounds, Attempts: i.Attempts, Paused: i.Paused, HeadSHA: i.HeadSHA,
		Branch: i.Branch, CommitType: i.CommitType, BranchSlug: i.BranchSlug, PRNumber: i.PRNumber, CardReason: publicCardReason(string(i.CardReason), i.PlannedPaths, nil),
		CreatedAt: i.CreatedAt, StartedAt: i.StartedAt, Usage: api.Usage(i.Usage),
		ParentID: i.ParentID, PlanRounds: i.PlanRounds, WaitsFor: append([]string{}, i.WaitsFor...),
		ChildrenTotal: i.ChildrenTotal, ChildrenDone: i.ChildrenDone,
		CleanupPending: i.CleanupPending, CleanupFailed: i.CleanupFailed, DeleteRequested: i.DeleteRequested,
		Pipeline: i.PipelineName, Stage: i.StageID, OpenProposals: i.OpenProposals,
	}
	if i.PRNumber > 0 {
		out.PRURL = fmt.Sprintf("https://github.com/%s/pull/%d", i.RepositoryName, i.PRNumber)
	}
	return out
}

func toLimits(l core.Limits) api.Limits {
	return api.Limits{MaxChangedLines: l.MaxChangedLines, MaxContextTokens: l.MaxContextTokens,
		MaxReworkRounds: l.MaxReworkRounds, MaxAttempts: l.MaxAttempts, MaxCIReruns: l.MaxCIReruns,
		MaxPlanRounds: l.MaxPlanRounds}
}

func toRun(r store.RunInfo) api.Run {
	out := api.Run{
		ID: r.ID, WorkItemID: r.WorkItemID, Step: string(r.Step), StepID: r.StepID, DeviceID: r.DeviceID, DeviceName: r.DeviceName,
		SessionID: r.SessionID, Model: r.Model, Effort: r.Effort, ModelUsed: r.ModelUsed, ConfigCommit: r.ConfigCommit, Status: string(r.Status), StartedAt: r.StartedAt,
		FinishedAt: r.FinishedAt, Usage: api.Usage(r.Usage), ContextTokens: r.ContextTokens, Error: r.Error,
	}
	// The server wrote the column itself, a result that does not parse stays empty.
	_ = json.Unmarshal(r.Result, &out.Result)
	return out
}

// pipelineStaleReason is the card reason the web app sees for a pipeline file that changed after
// the edit was saved. The database stores the reason concept_stale for it, because a check
// constraint on the column lists the reasons and a new one would need a migration.
const pipelineStaleReason = "pipeline_stale"

// publicCardReason turns the stored reason concept_stale into pipelineStaleReason when the card
// is the one of a pipeline file. A card says so by its option that replaces the newer file. A
// work item has no card at hand: a stale concept always has docs/concept.md among its planned
// paths, so a stale card of an item without it is the one of a pipeline file.
func publicCardReason(reason string, plannedPaths []string, options []store.CardOption) string {
	if reason != string(core.CardConceptStale) {
		return reason
	}
	for _, o := range options {
		if o.Key == core.OptionReplacePipeline {
			return pipelineStaleReason
		}
	}
	if options == nil && !slices.Contains(plannedPaths, store.ConceptPath) {
		return pipelineStaleReason
	}
	return reason
}

func toCard(c store.CardInfo) api.Card {
	options := make([]api.CardOption, 0, len(c.Options))
	for _, o := range c.Options {
		options = append(options, api.CardOption{Key: o.Key, Label: o.Label})
	}
	return api.Card{ID: c.ID, WorkItemID: c.WorkItemID, WorkItemTitle: c.WorkItemTitle,
		RepositoryName: c.RepositoryName, Reason: publicCardReason(c.Reason, nil, append([]store.CardOption{}, c.Options...)), Question: c.Question, Msg: c.Msg, Options: options,
		Recommend: c.Recommend, Answer: c.Answer,
		OpenedAt: c.OpenedAt, AnsweredAt: c.AnsweredAt, WithdrawnAt: c.WithdrawnAt}
}

func (s *Server) toDevice(d store.DeviceInfo, samples limitSamples, now time.Time) api.Device {
	out := api.Device{ID: d.ID, Name: d.Name, Slots: d.Slots, Busy: d.Busy, Online: d.Online,
		Revoked: d.Revoked, RevokedAt: d.RevokedAt, LastSeenAt: d.LastSeenAt, CreatedAt: d.CreatedAt}
	_ = json.Unmarshal(d.Inventory, &out.Inventory)
	out.Keys = []api.DeviceKey{}
	for _, k := range deviceKeys(out.Inventory) {
		out.Keys = append(out.Keys, api.DeviceKey{Key: k, Fingerprint: sshkey.Fingerprint(k), Profiles: []string{}})
	}
	out.Protocol = s.protocolOf(out.Inventory)
	out.RateLimits = deviceLimits(d, samples, now)
	return out
}

// openOrAll reads the query parameter state. The default is open.
func openOrAll(w http.ResponseWriter, r *http.Request) (all, ok bool) {
	switch r.URL.Query().Get("state") {
	case "", "open":
		return false, true
	case "all":
		return true, true
	}
	writeError(w, http.StatusBadRequest, "state must be open or all")
	return false, false
}

// ---- owner and settings -------------------------------------------------------------

func (s *wsCtx) me(w http.ResponseWriter, r *http.Request) {
	u, ok := auth.UserFrom(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "not logged in")
		return
	}
	complete, err := s.store.SetupComplete(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, api.Me{Subject: u.Subject, Name: u.Name, Kind: u.Kind, AccountState: s.state, SetupComplete: complete})
}

func (s *wsCtx) getSettings(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.Pauses(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeSettings(w, r, p.Global)
}

// writeSettings answers with the settings.
func (s *wsCtx) writeSettings(w http.ResponseWriter, r *http.Request, pause bool) {
	tag, err := s.store.OwnerLocale(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	learnings, err := s.store.ProposeLearnings(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	planReads, err := s.store.PlanReadsEarlierWork(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := api.Settings{GlobalPause: pause, OwnerLocale: tag, OwnerLocaleSet: tag != "", ProposeLearnings: learnings, PlanReadsEarlierWork: planReads}
	if tag == "" {
		out.OwnerLocale = s.cfg.DefaultLocale
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *wsCtx) putSettings(w http.ResponseWriter, r *http.Request) {
	var req api.Settings
	if !decode(w, r, &req) {
		return
	}
	if err := s.store.SetGlobalPause(r.Context(), req.GlobalPause); err != nil {
		s.fail(w, r, err)
		return
	}
	// The language has its own route. What the request says about it is ignored.
	s.writeSettings(w, r, req.GlobalPause)
}

// ownerLocale is the language of the texts sessions write to the owner: the stored choice,
// else the default locale of the configuration.
func (s *wsCtx) ownerLocale(ctx context.Context) (string, error) {
	tag, err := s.store.OwnerLocale(ctx)
	if err != nil {
		return "", err
	}
	if tag == "" {
		return s.cfg.DefaultLocale, nil
	}
	return tag, nil
}

// putOwnerLocale stores the language of the texts sessions write to the owner. The web app
// sends it when the owner switches the locale. The server does not know which locales the
// web app has, so it checks only the form of the tag.
func (s *wsCtx) putOwnerLocale(w http.ResponseWriter, r *http.Request) {
	var req api.OwnerLocale
	if !decode(w, r, &req) {
		return
	}
	if err := ValidLocale(req.OwnerLocale); err != nil {
		writeError(w, http.StatusBadRequest, "owner_locale: "+err.Error())
		return
	}
	if req.OnlyIfUnset {
		if _, err := s.store.SetOwnerLocaleIfUnset(r.Context(), req.OwnerLocale); err != nil {
			s.fail(w, r, err)
			return
		}
		stored, err := s.store.OwnerLocale(r.Context())
		if err != nil {
			s.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, api.OwnerLocale{OwnerLocale: stored})
		return
	}
	if err := s.store.SetOwnerLocale(r.Context(), req.OwnerLocale); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, api.OwnerLocale{OwnerLocale: req.OwnerLocale})
}

func (s *wsCtx) stepSettingsResponse(w http.ResponseWriter, r *http.Request) {
	all, err := s.store.StepSettings(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := api.StepSettings{Steps: []api.StepSetting{}}
	for _, step := range core.SessionSteps {
		out.Steps = append(out.Steps, api.StepSetting{Step: string(step), Model: all[step].Model, Effort: all[step].Effort})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *wsCtx) getStepSettings(w http.ResponseWriter, r *http.Request) {
	s.stepSettingsResponse(w, r)
}

func (s *wsCtx) putStepSettings(w http.ResponseWriter, r *http.Request) {
	var req api.StepSettings
	if !decode(w, r, &req) {
		return
	}
	in := map[core.StepType]core.StepSetting{}
	for _, e := range req.Steps {
		step := core.StepType(e.Step)
		if !slices.Contains(core.SessionSteps, step) {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("step %q runs no session, use plan, implement, rework, review or learnings", e.Step))
			return
		}
		if _, dup := in[step]; dup {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("step %q is listed twice", e.Step))
			return
		}
		set := core.StepSetting{Model: e.Model, Effort: e.Effort}
		if err := set.Validate(); err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("step %s: %v", e.Step, err))
			return
		}
		in[step] = set
	}
	if err := s.store.SetStepSettings(r.Context(), in); err != nil {
		s.fail(w, r, err)
		return
	}
	s.stepSettingsResponse(w, r)
}

// ---- repositories -------------------------------------------------------------------

func (s *wsCtx) listRepositories(w http.ResponseWriter, r *http.Request) {
	repos, err := s.store.ListRepositories(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	used, err := s.store.RepositoryProfiles(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	views, err := s.webhookViews(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	know, err := s.knowledgeViews(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, mapSlice(repos, func(repo store.Repository) api.Repository {
		return toRepository(repo, used[repo.ID], views.of(repo.ID), know.of(repo.ID))
	}))
}

func (s *wsCtx) writeRepository(w http.ResponseWriter, r *http.Request, id string) {
	s.writeRepositoryWith(w, r, id, "")
}

// writeRepositoryWith answers the repository. A state other than "" replaces the state of its
// webhook in the answer, for the states that are no row: needs_scope.
func (s *wsCtx) writeRepositoryWith(w http.ResponseWriter, r *http.Request, id, hookState string) {
	repo, err := s.store.GetRepository(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p, err := s.store.RepositoryProfile(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	views, err := s.webhookViews(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	hook := views.of(repo.ID)
	if hookState != "" {
		hook.State = hookState
	}
	know, err := s.knowledgeViews(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toRepository(repo, p, hook, know.of(repo.ID)))
}

func (s *wsCtx) createRepository(w http.ResponseWriter, r *http.Request) {
	if !s.requireSetup(w, r) {
		return
	}
	var req api.NewRepository
	if !decode(w, r, &req) {
		return
	}
	if !validRepositoryName(req.Name) {
		writeError(w, http.StatusBadRequest, "name must be owner/repo")
		return
	}
	if req.DefaultBranch != "" && !validBranch(req.DefaultBranch) {
		writeError(w, http.StatusBadRequest, "default_branch is not a valid branch name")
		return
	}
	if req.ProfileID != "" {
		// The profile is checked before the repository exists, so a bad id leaves nothing behind.
		if _, err := s.store.GetProfile(r.Context(), req.ProfileID); errors.Is(err, store.ErrNotFound) {
			writeErrorMsg(w, http.StatusBadRequest, "profile_id names no profile", core.NewMsg("err.profileUnknown"))
			return
		} else if err != nil {
			s.fail(w, r, err)
			return
		}
	}
	id, err := s.store.CreateRepository(r.Context(), req.Name)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if req.ProfileID != "" {
		if err := s.store.SetRepositoryProfile(r.Context(), id, req.ProfileID); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if req.DefaultBranch != "" {
		if err := s.store.SetRepositoryDefaultBranch(r.Context(), id, req.DefaultBranch); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	// The files of the repository are read in the background. A failure shows in the list.
	if repo, err := s.store.GetRepository(r.Context(), id); err == nil {
		s.startRepoRefresh(context.WithoutCancel(r.Context()), repo, false)
	}
	if req.Webhook {
		// The repository exists whatever becomes of the hook. The answer carries the state.
		s.createWebhook(w, r, id)
		return
	}
	s.writeRepository(w, r, id)
}

func (s *wsCtx) patchRepository(w http.ResponseWriter, r *http.Request) {
	var req api.RepositoryPatch
	if !decode(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	if req.DefaultBranch != nil {
		if !validBranch(*req.DefaultBranch) {
			writeError(w, http.StatusBadRequest, "default_branch is not a valid branch name")
			return
		}
		if err := s.store.SetRepositoryDefaultBranch(r.Context(), id, *req.DefaultBranch); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if req.Paused != nil {
		if err := s.store.SetRepositoryPause(r.Context(), id, *req.Paused); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if req.ProfileID != nil {
		err := s.store.SetRepositoryProfile(r.Context(), id, *req.ProfileID)
		if errors.Is(err, store.ErrNotFound) {
			if _, gerr := s.store.GetRepository(r.Context(), id); gerr == nil {
				writeErrorMsg(w, http.StatusBadRequest, "profile_id names no profile", core.NewMsg("err.profileUnknown"))
				return
			}
		}
		if err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if req.Policy != nil && !s.patchPolicy(w, r, id, *req.Policy) {
		return
	}
	s.writeRepository(w, r, id)
}

// patchPolicy applies the changed settings to the stored policy of a repository. It answers
// the error and returns false when the result is not valid or not allowed.
func (s *wsCtx) patchPolicy(w http.ResponseWriter, r *http.Request, id string, in api.RepositoryPolicyPatch) bool {
	ctx := r.Context()
	repo, err := s.store.GetRepository(ctx, id)
	if err != nil {
		s.fail(w, r, err)
		return false
	}
	p := repo.Policy
	set := func(dst *bool, v *bool) {
		if v != nil {
			*dst = *v
		}
	}
	set(&p.WriteAgentFiles, in.WriteAgentFiles)
	set(&p.ChangeInstructionFiles, in.ChangeInstructionFiles)
	set(&p.WriteSkills, in.WriteSkills)
	set(&p.WriteDecisions, in.WriteDecisions)
	set(&p.WriteConcept, in.WriteConcept)
	set(&p.UseRepositoryKnowledge, in.UseRepositoryKnowledge)
	set(&p.ArgusMerges, in.ArgusMerges)
	if in.PullRequestMode != nil {
		p.PullRequestMode = core.PullRequestMode(*in.PullRequestMode)
	}
	if in.BranchDone != nil {
		p.BranchDone = core.BranchDone(*in.BranchDone)
	}
	if in.Fork != nil {
		p.Fork = strings.TrimSpace(*in.Fork)
	}
	switch {
	case p.PullRequestMode != core.PullRequestReady && p.PullRequestMode != core.PullRequestDraft && p.PullRequestMode != core.PullRequestNone,
		p.BranchDone != core.BranchDoneOwner && p.BranchDone != core.BranchDoneUpstream:
		writeErrorMsg(w, http.StatusBadRequest, "pull_request_mode must be ready, draft or none and branch_done owner or upstream",
			core.NewMsg("err.policyInvalid"))
		return false
	}
	if p.Fork != repo.Policy.Fork && p.Fork != "" {
		if !s.validFork(w, r, repo.Name, p.Fork) {
			return false
		}
	} else if !core.ValidFork(p.Fork) {
		writeErrorMsg(w, http.StatusBadRequest, "fork must be owner/name", core.NewMsg("err.forkInvalid"))
		return false
	}
	switch err := s.store.SetRepositoryPolicy(ctx, id, p); {
	case errors.Is(err, store.ErrRepositoryBusy):
		writeErrorMsg(w, http.StatusConflict, "the fork, the pull request mode, the end of a branch and the merge switch cannot change while a work item holds a branch or a pull request", core.NewMsg("err.policyBusy"))
		return false
	case err != nil:
		s.fail(w, r, err)
		return false
	}
	return true
}

// validFork checks that fork exists, the token reaches it, it is a fork of repo and the token
// may push to it. It answers the error and returns false otherwise.
func (s *wsCtx) validFork(w http.ResponseWriter, r *http.Request, repo, fork string) bool {
	if !core.ValidFork(fork) || strings.EqualFold(fork, repo) {
		writeErrorMsg(w, http.StatusBadRequest, "fork must be owner/name and differ from the repository", core.NewMsg("err.forkInvalid"))
		return false
	}
	// The compare endpoint and the head of a pull request name a branch of a fork as
	// "owner:branch". That form cannot tell two repositories of one owner apart, so a fork that
	// has the owner of the repository is refused. docs.github.com/en/rest/commits/commits shows
	// no form that names the repository.
	if forkOwner, _, _ := strings.Cut(fork, "/"); strings.EqualFold(forkOwner, strings.SplitN(repo, "/", 2)[0]) {
		writeErrorMsg(w, http.StatusBadRequest, "a fork of the same owner cannot be named in a pull request head", core.NewMsg("err.forkSameOwner"))
		return false
	}
	info, err := s.gh.Repo(r.Context(), fork)
	switch {
	case errors.Is(err, github.ErrNotFound):
		writeErrorMsg(w, http.StatusBadRequest, "the fork does not exist or the token cannot see it", core.NewMsg("err.forkNotFound"))
		return false
	case err != nil:
		s.logger().Warn("read the fork", "fork", fork, "error", err)
		writeError(w, http.StatusBadGateway, "GitHub could not be asked about the fork")
		return false
	case !info.Fork:
		writeErrorMsg(w, http.StatusBadRequest, "the repository is not a fork", core.NewMsg("err.forkNotAFork"))
		return false
	case !strings.EqualFold(info.Parent, repo):
		writeErrorMsg(w, http.StatusBadRequest, "the repository is a fork of another repository", core.NewMsg("err.forkWrongParent", "parent", info.Parent))
		return false
	case !info.CanPush:
		writeErrorMsg(w, http.StatusBadRequest, "the token cannot push to the fork", core.NewMsg("err.forkNoPush"))
		return false
	}
	return true
}

// removeRepository hides a repository in Argus. Its webhook is removed at GitHub, best effort.
// Nothing else changes at GitHub.
func (s *wsCtx) removeRepository(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	// The hook is read first: the removal deletes the row. The hook at GitHub goes only after
	// the removal succeeded, so a repository that stays keeps its hook.
	hook, hookErr := s.store.GetWebhook(r.Context(), id)
	repo, repoErr := s.store.GetRepository(r.Context(), id)
	err := s.store.RemoveRepository(r.Context(), id)
	if err == nil && hookErr == nil && repoErr == nil {
		s.dropGitHubHook(r.Context(), repo.Name, hook)
	}
	if errors.Is(err, store.ErrRepositoryBusy) {
		writeError(w, http.StatusConflict,
			"the repository has work items that are not finished, finish or cancel them first")
		return
	}
	if errors.Is(err, store.ErrRepositoryIsConfig) {
		writeErrorMsg(w, http.StatusConflict,
			"the repository is your configuration repository, name another one or remove the setting in your profile first",
			core.NewMsg("err.configRepoInUse"))
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- work items ---------------------------------------------------------------------

func (s *wsCtx) listWorkItems(w http.ResponseWriter, r *http.Request) {
	all, ok := openOrAll(w, r)
	if !ok {
		return
	}
	items, err := s.store.ListWorkItemInfosForOwner(r.Context(), all)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := mapSlice(items, toWorkItem)
	if err := s.withWaits(r.Context(), out); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *wsCtx) writeWorkItem(w http.ResponseWriter, r *http.Request, id string) {
	s.writeWorkItemStatus(w, r, id, http.StatusOK)
}

func (s *wsCtx) writeWorkItemStatus(w http.ResponseWriter, r *http.Request, id string, status int) {
	item, err := s.store.GetWorkItemInfo(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := []api.WorkItem{toWorkItem(item)}
	if err := s.withWaits(r.Context(), out); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, status, out[0])
}

// limitsFrom fills every zero field with its default.
func limitsFrom(l api.Limits) (core.Limits, error) {
	d := core.DefaultLimits()
	for _, f := range []struct {
		in  int
		out *int
	}{
		{l.MaxChangedLines, &d.MaxChangedLines}, {l.MaxContextTokens, &d.MaxContextTokens},
		{l.MaxReworkRounds, &d.MaxReworkRounds}, {l.MaxAttempts, &d.MaxAttempts}, {l.MaxCIReruns, &d.MaxCIReruns},
		{l.MaxPlanRounds, &d.MaxPlanRounds},
	} {
		if f.in < 0 {
			return d, errors.New("limits must not be negative")
		}
		if f.in > 0 {
			*f.out = f.in
		}
	}
	return d, nil
}

// cleanPaths trims the paths and drops empty ones.
func cleanPaths(in []string) []string {
	out := []string{}
	for _, p := range in {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (s *wsCtx) createWorkItem(w http.ResponseWriter, r *http.Request) {
	if !s.requireSetup(w, r) {
		return
	}
	var req api.NewWorkItem
	if !decode(w, r, &req) {
		return
	}
	req.Title = strings.TrimSpace(req.Title)
	priority := int(core.PriorityNormal)
	if req.Priority != nil {
		priority = *req.Priority
	}
	limits, err := limitsFrom(req.Limits)
	switch {
	case req.Title == "":
		writeError(w, http.StatusBadRequest, "title must not be empty")
		return
	case priority < int(core.PriorityLow) || priority > int(core.PriorityHigh):
		writeError(w, http.StatusBadRequest, "priority must be 0, 1 or 2")
		return
	case err != nil:
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	target, err := s.store.GetRepository(r.Context(), req.RepositoryID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusBadRequest, "repository_id names no repository")
			return
		}
		s.fail(w, r, err)
		return
	}
	// The references of the plan belong to an idea. A ready slice has no plan step.
	var planRefs []api.SliceReference
	if req.ReadySlice && len(req.PlanReferences) > 0 {
		writeErrorMsg(w, http.StatusBadRequest, errPlanReferencesNoPlan, core.NewMsg("err.planReferencesNoPlan"))
		return
	}
	if len(req.PlanReferences) > 0 {
		repos, err := s.store.ListRepositories(r.Context())
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if planRefs, err = checkPlanReferences(req.PlanReferences, repos, target.Name); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	// A finished plan implements at once. An idea goes through the plan step first, and the
	// paths of the owner are ignored: the plan names them.
	next, paths, generated := core.StepPlan, []string{}, []string{}
	var naming store.Naming
	if req.ReadySlice {
		next, paths, generated = core.StepImplement, cleanPaths(req.PlannedPaths), cleanPaths(req.GeneratedPaths)
		if err := api.CheckAnyPath("the work item", paths); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		// Without a plan the owner names the change: the type, and the slug of the branch,
		// which the title gives when the owner leaves it out.
		if !commitrules.ValidType(req.CommitType) {
			writeError(w, http.StatusBadRequest, "commit_type must be one of "+commitrules.TypeList())
			return
		}
		slug := strings.TrimSpace(req.Branch)
		if slug == "" {
			slug = commitrules.Slugify(req.Title)
		}
		if !commitrules.ValidSlug(slug) {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("branch must be %d to %d characters of a-z, 0-9 and \"-\" without a leading, trailing or doubled \"-\", the title gives %q",
				commitrules.MinSlug, commitrules.MaxSlug, slug))
			return
		}
		naming = store.Naming{CommitType: req.CommitType, BranchSlug: slug}
	}
	item, err := s.store.CreatePlannedWorkItemWith(r.Context(), core.WorkItem{
		RepositoryID: req.RepositoryID, Title: req.Title, Priority: core.Priority(priority),
		Phase: core.PhaseReady, Next: next, PlannedPaths: paths, Limits: limits,
	}, req.Body, generated, naming, planRefs)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toWorkItem(item))
}

func (s *wsCtx) getWorkItem(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	item, err := s.store.GetWorkItemInfo(ctx, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	runs, err := s.store.ListRuns(ctx, item.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	cards, err := s.store.ListCardsOf(ctx, item.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	audit, err := s.store.ListAudit(ctx, item.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	detail := api.WorkItemDetail{
		WorkItem: toWorkItem(item), Body: item.Body, Summary: item.Summary, PlannedPaths: cleanPaths(item.PlannedPaths),
		GeneratedPaths: cleanPaths(item.GeneratedPaths), Skills: cleanPaths(item.Skills), References: nonNilReferences(item.References), Feedback: item.Feedback, Limits: toLimits(item.Limits),
		Runs: mapSlice(runs, toRun), Cards: mapSlice(cards, toCard),
		Audit: mapSlice(audit, func(a store.AuditEntry) api.AuditEntry {
			return api.AuditEntry{At: a.At, Event: a.Event, SHA: a.SHA, Reason: a.Reason, Msg: a.Msg}
		}),
		Children: []api.WorkItem{}, DependsOn: []api.WorkItemRef{}, EarlierWork: []api.EarlierWork{},
		PlanReferences: []api.PlanReference{},
	}
	if err := s.planDetail(ctx, item, &detail); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.pipelineDetail(ctx, item.ID, &detail); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.refinementDetail(ctx, item.ID, &detail); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.learningDetail(ctx, item, &detail); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.intakeDetail(ctx, item.ID, &detail); err != nil {
		s.fail(w, r, err)
		return
	}
	one := []api.WorkItem{detail.WorkItem}
	if err := s.withWaits(ctx, one); err != nil {
		s.fail(w, r, err)
		return
	}
	detail.WorkItem = one[0]
	if err := s.withCardKeys(r, detail.Cards); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

// planDetail adds the plan, the slices and the dependencies to the detail of a work item.
func (s *wsCtx) planDetail(ctx context.Context, item store.WorkItemInfo, d *api.WorkItemDetail) error {
	row, err := s.store.LatestPlan(ctx, item.ID)
	switch {
	case err == nil:
		info := &api.PlanInfo{Round: row.Round, State: row.State, Summary: row.Summary, BaseSHA: row.BaseSHA,
			Edited: row.Edited, Comment: row.Comment, CreatedAt: row.CreatedAt, DecidedAt: row.DecidedAt,
			Plan: normalisePlan(row.Plan), ConceptState: row.ConceptState, ADRStates: row.ADRStates, SkillStates: row.SkillStates,
			Checks: planChecks(item.WorkItem, row, d.Runs), SentBackBy: row.SentBackBy}
		policy, err := s.store.RepositoryPolicy(ctx, item.RepositoryID)
		if err != nil {
			return err
		}
		info.RecordsInConfig = !policy.WriteDecisions
		if err := s.planPipelines(ctx, info, row.State == "proposed"); err != nil {
			return err
		}
		if row.ConceptState == api.ConceptProposed {
			blob, err := s.store.ConceptBlob(ctx, item.RepositoryID)
			if err != nil {
				return err
			}
			info.ConceptStale = blob != row.ConceptBaseBlob
		}
		d.Plan = info
	case !errors.Is(err, store.ErrNotFound):
		return err
	}
	// Only an idea that has or awaits a plan shows what its plan sees.
	if item.ParentID == "" && (d.Plan != nil || item.Next == core.StepPlan) {
		list, err := s.earlierWork(ctx, item)
		if err != nil {
			return err
		}
		d.EarlierWork = toEarlierWork(list)
	}
	// What the owner named stays visible. The picks from earlier work show while the plan is
	// still to come or waits for the owner, which is when they matter.
	if item.ParentID == "" {
		repos, err := s.store.ListRepositories(ctx)
		if err != nil {
			return err
		}
		d.PlanReferences = ownerPlanReferences(item.PlanReferences, repos, item.RepositoryName)
		if len(d.PlanReferences) == 0 && (item.Next == core.StepPlan || (d.Plan != nil && d.Plan.State == "proposed")) {
			if d.PlanReferences, err = s.planReferences(ctx, item, item.RepositoryName, repos); err != nil {
				return err
			}
		}
		d.PlanReferencesEditable = item.Next == core.StepPlan && len(d.Runs) == 0
	}
	children, err := s.store.ListChildren(ctx, item.ID)
	if err != nil {
		return err
	}
	d.Children = mapSlice(children, toWorkItem)
	deps, err := s.store.ListDependencies(ctx, item.ID)
	if err != nil {
		return err
	}
	d.DependsOn = mapSlice(deps, toRef)
	if item.ParentID != "" {
		parent, err := s.store.GetWorkItemRef(ctx, item.ParentID)
		if err != nil {
			return err
		}
		ref := toRef(parent)
		d.Parent = &ref
	}
	return nil
}

func toRef(r store.WorkItemRef) api.WorkItemRef {
	return api.WorkItemRef{ID: r.ID, Title: r.Title, Phase: string(r.Phase)}
}

func (s *wsCtx) pauseWorkItem(w http.ResponseWriter, r *http.Request) {
	var req api.PauseRequest
	if !decode(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	if err := s.store.SetWorkItemPause(r.Context(), id, req.Paused); err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeWorkItem(w, r, id)
}

func (s *wsCtx) cancelWorkItem(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := r.PathValue("id")
	item, err := s.store.GetWorkItem(ctx, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if item.Phase == core.PhaseDone || item.Phase == core.PhaseCancelled {
		writeErrorMsg(w, http.StatusConflict, "work item is already "+string(item.Phase), core.NewMsg("err.already."+string(item.Phase)))
		return
	}
	if err := s.cancel(ctx, id); err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeWorkItem(w, r, id)
}

// cancel cancels an open work item and what goes down with it. Every cancelled item gets
// its cleanup: the loop closes its pull request and deletes its branch once its run ended.
func (s *wsCtx) cancel(ctx context.Context, id string) error {
	// The open slices of a parent go with it, and so does everything that waits for a
	// cancelled slice: such an item could never start.
	also, err := s.cascadeCancel(ctx, id)
	if err != nil {
		return err
	}
	if _, err := s.apply(ctx, id, scheduler.Event{Kind: scheduler.EventCancelled}); err != nil {
		return err
	}
	// The next heartbeat of a running session tells the runner to stop.
	if err := s.store.RequestCancel(ctx, id); err != nil {
		return err
	}
	if err := s.store.RequestCleanup(ctx, id); err != nil {
		return err
	}
	for _, other := range also {
		e := scheduler.Event{Kind: scheduler.EventCancelled, Reason: "cancelled with " + id,
			Msg: core.NewMsg("reason.cancelledWith", "id", id)}
		if _, err := s.apply(ctx, other, e); err != nil {
			// It may have finished meanwhile. The owner's cancel of the main item stands.
			s.logger().Warn("cancel of a related work item skipped", "work_item", other, "error", err)
			continue
		}
		if err := s.store.RequestCancel(ctx, other); err != nil {
			return err
		}
		if err := s.store.RequestCleanup(ctx, other); err != nil {
			return err
		}
	}
	return nil
}

// deleteWorkItem deletes a done or cancelled work item with its slices. With cancel=1 an
// open item is cancelled first. The delete then waits for the cleanup: the answer is 202 and
// the loop deletes the item once its runs ended and its pull request and branch are cleaned
// up. A deleted item answers 404 afterwards.
func (s *wsCtx) deleteWorkItem(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := r.PathValue("id")
	cancel := r.URL.Query().Get("cancel") == "1"
	item, err := s.store.GetWorkItemInfo(ctx, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	final := item.Phase == core.PhaseDone || item.Phase == core.PhaseCancelled
	if !final && !cancel {
		writeErrorMsg(w, http.StatusConflict, "cancel the work item first", core.NewMsg("err.cancelFirst"))
		return
	}
	if item.ParentID != "" {
		parent, err := s.store.GetWorkItemRef(ctx, item.ParentID)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if parent.Phase != core.PhaseDone && parent.Phase != core.PhaseCancelled {
			writeErrorMsg(w, http.StatusConflict, "the work item is a slice of an open work item, cancel or delete that one",
				core.NewMsg("err.parentOpen"))
			return
		}
	}
	if !final {
		if err := s.cancel(ctx, id); err != nil {
			s.fail(w, r, err)
			return
		}
	} else if item.CleanupPending && !cancel {
		writeErrorMsg(w, http.StatusConflict, "the cleanup of the work item is not finished, try again in a moment",
			core.NewMsg("err.cleanupPending"))
		return
	}
	force := r.URL.Query().Get("force") == "1"
	var failed *store.CleanupFailedError
	switch err := s.store.DeleteWorkItem(ctx, id, force); {
	case err == nil:
		if force {
			s.logger().Warn("work item deleted with a failed cleanup", "work_item", id)
		}
		w.WriteHeader(http.StatusNoContent)
	case errors.As(err, &failed):
		writeError(w, http.StatusConflict, leftoverText(failed.Leftovers))
	case errors.Is(err, store.ErrDeleteBusy):
		if err := s.store.RequestDelete(ctx, id); err != nil {
			s.fail(w, r, err)
			return
		}
		s.writeWorkItemStatus(w, r, id, http.StatusAccepted)
	case errors.Is(err, store.ErrHasDependants):
		writeErrorMsg(w, http.StatusConflict, "open work items wait for this one, cancel them first", core.NewMsg("err.hasDependants"))
	case errors.Is(err, store.ErrParentOpen), errors.Is(err, store.ErrNotFinal):
		writeErrorMsg(w, http.StatusConflict, "the work item or one of its slices is still open", core.NewMsg("err.notFinal"))
	default:
		s.fail(w, r, err)
	}
}

// leftoverText names what a failed cleanup may have left at GitHub.
func leftoverText(left []store.Leftover) string {
	var parts []string
	for _, l := range left {
		var what []string
		if l.PRNumber > 0 {
			what = append(what, fmt.Sprintf("pull request #%d", l.PRNumber))
		}
		if l.Branch != "" {
			what = append(what, "branch "+l.Branch)
		}
		if len(what) > 0 {
			parts = append(parts, strings.Join(what, " and "))
		}
	}
	text := "the cleanup at GitHub failed"
	if len(parts) > 0 {
		text += ", " + strings.Join(parts, "; ") + " may still exist"
	}
	return text + ". Close or delete it by hand, retry the cleanup, or delete anyway with force=1"
}

// retryCleanup puts a failed cleanup back to pending. The loop tries again at once.
func (s *wsCtx) retryCleanup(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	switch err := s.store.RetryCleanup(r.Context(), id); {
	case err == nil:
		s.writeWorkItem(w, r, id)
	case errors.Is(err, store.ErrCleanupNotFailed):
		writeError(w, http.StatusConflict, "the cleanup of the work item did not fail")
	default:
		s.fail(w, r, err)
	}
}

// ---- cards and decisions ------------------------------------------------------------

func (s *wsCtx) listCards(w http.ResponseWriter, r *http.Request) {
	all, ok := openOrAll(w, r)
	if !ok {
		return
	}
	cards, err := s.store.ListCards(r.Context(), all)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := mapSlice(cards, toCard)
	if err := s.withCardKeys(r, out); err != nil {
		s.fail(w, r, err)
		return
	}
	// The open learning proposals of finished work items stand in the inbox too, oldest first.
	proposals, err := s.learningCards(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if len(proposals) > 0 {
		out = append(out, proposals...)
		sort.SliceStable(out, func(i, j int) bool { return out[i].OpenedAt.Before(out[j].OpenedAt) })
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *wsCtx) answerCard(w http.ResponseWriter, r *http.Request) {
	var req api.Answer
	if !decode(w, r, &req) {
		return
	}
	ctx := r.Context()
	id := r.PathValue("id")
	if strings.TrimSpace(req.Answer) == "" {
		writeError(w, http.StatusBadRequest, "answer must not be empty")
		return
	}
	card, err := s.store.GetCard(ctx, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	before, err := s.store.GetWorkItem(ctx, card.WorkItemID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if card.Reason == string(core.CardPlanGate) {
		writeErrorMsg(w, http.StatusConflict, "answer a plan gate with approve or reject", core.NewMsg("err.answerPlanGate"))
		return
	}
	// The only way on from a stale concept is to drop the change. The drop comes first and is
	// safe to repeat, so a failed answer can be sent again.
	if card.Reason == string(core.CardConceptStale) && card.AnsweredAt == nil && card.WithdrawnAt == nil {
		if strings.TrimSpace(req.Answer) == core.CancelLabel {
			// The cancel option works through this route too. The cancel withdraws the card.
			if err := s.cancel(ctx, card.WorkItemID); err != nil {
				s.fail(w, r, err)
				return
			}
			if card, err = s.store.GetCard(ctx, id); err != nil {
				s.fail(w, r, err)
				return
			}
			writeJSON(w, http.StatusOK, toCard(card))
			return
		}
		if cardOffers(card, core.OptionReplacePipeline) {
			if strings.TrimSpace(req.Answer) != core.ReplacePipelineLabel {
				writeError(w, http.StatusBadRequest, "answer with the option that replaces the newer file, or cancel the work item")
				return
			}
			if !s.rebasePipelineFiles(w, r, card) {
				return
			}
		} else {
			if strings.TrimSpace(req.Answer) != core.DropConceptLabel {
				writeError(w, http.StatusBadRequest, "answer with the option that drops the concept change, or cancel the work item")
				return
			}
			if _, err := s.store.DropConceptFiles(ctx, card.WorkItemID); err != nil {
				s.fail(w, r, err)
				return
			}
		}
	}
	// The option to sign the commits again starts a job. The card must have offered it.
	resign := card.Reason == string(core.CardSignature) && strings.TrimSpace(req.Answer) == core.ResignLabel
	if resign && !s.allowResign(w, r, card) {
		return
	}
	d, err := s.store.AnswerCard(ctx, id, req.Answer)
	switch {
	case errors.Is(err, store.ErrAlreadyAnswered), errors.Is(err, store.ErrCardWithdrawn),
		errors.Is(err, store.ErrNotWaitingOwner):
		writeErrorMsg(w, http.StatusConflict, "card is no longer open", core.NewMsg("err.cardClosed"))
		return
	case err != nil:
		s.fail(w, r, err)
		return
	}
	s.after(ctx, before, scheduler.Event{Kind: scheduler.EventOwnerAnswered, Reason: req.Answer}, d)
	if resign {
		s.auditResign(ctx, r, card.WorkItemID, before.HeadSHA)
	}
	if card, err = s.store.GetCard(ctx, id); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toCard(card))
}

// ---- devices ------------------------------------------------------------------------

func (s *wsCtx) listDevices(w http.ResponseWriter, r *http.Request) {
	devices, err := s.store.ListDeviceInfos(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	samples, err := s.loadSamples(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	now := s.now().UTC()
	out := mapSlice(devices, func(d store.DeviceInfo) api.Device { return s.toDevice(d, samples, now) })
	if err := s.withDeviceProfiles(r.Context(), out); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *wsCtx) writeDevice(w http.ResponseWriter, r *http.Request, id string) {
	d, err := s.store.GetDeviceInfo(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	samples, err := s.loadSamples(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := []api.Device{s.toDevice(d, samples, s.now().UTC())}
	if err := s.withDeviceProfiles(r.Context(), out); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out[0])
}

func (s *wsCtx) patchDevice(w http.ResponseWriter, r *http.Request) {
	var req api.DevicePatch
	if !decode(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	if req.Slots != nil && (*req.Slots < 1 || *req.Slots > maxSlots) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("slots must be between 1 and %d", maxSlots))
		return
	}
	if req.Name != nil {
		name, ok := deviceName(*req.Name)
		if !ok {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("name must have 1 to %d characters and no control characters", maxDeviceName))
			return
		}
		req.Name = &name
	}
	// Both fields change together or not at all. A taken name answers 409.
	if err := s.store.UpdateDevice(r.Context(), id, req.Name, req.Slots); err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeDevice(w, r, id)
}

// maxDeviceName is the longest name the owner can give a device, in characters.
const maxDeviceName = 64

// deviceName trims a new device name and reports whether it is valid.
func deviceName(name string) (string, bool) {
	name = strings.TrimSpace(name)
	if n := utf8.RuneCountInString(name); n < 1 || n > maxDeviceName || !utf8.ValidString(name) {
		return "", false
	}
	// Control characters, and the bidi controls, which can make a name read as another
	// one. Other format characters stay: joiners belong to emoji and to several scripts.
	if strings.ContainsFunc(name, func(r rune) bool { return unicode.IsControl(r) || bidiControl(r) }) {
		return "", false
	}
	return name, true
}

// bidiControl reports whether r changes the direction text is shown in: the marks, the
// embeddings and overrides, and the isolates.
func bidiControl(r rune) bool {
	return r == 0x061C || r == 0x200E || r == 0x200F || (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069)
}

// Limits of a stored inventory. A device reports it with every poll, and nothing it sends
// may grow the row beyond about a hundred kilobytes.
const (
	maxChecks          = 32
	maxInventoryField  = 128
	maxInventoryDetail = 512
	// maxSigningKey is the longest public signing key in bytes. An ed25519 key has about
	// 100, an RSA key of 4096 bits about 750.
	maxSigningKey = 1024
)

// boundInventory cuts what a device reported to the limits above.
func boundInventory(in api.Inventory) api.Inventory {
	out := in
	out.OS = truncate(in.OS, maxInventoryField)
	out.Arch = truncate(in.Arch, maxInventoryField)
	out.CPUCores = max(in.CPUCores, 0)
	out.Protocol = max(in.Protocol, 0)
	out.RunnerVersion = truncate(in.RunnerVersion, maxInventoryField)
	out.ClaudeVersion = truncate(in.ClaudeVersion, maxInventoryField)
	out.GitVersion = truncate(in.GitVersion, maxInventoryField)
	out.MiseVersion = truncate(in.MiseVersion, maxInventoryField)
	out.Checks = nil
	for _, c := range in.Checks[:min(len(in.Checks), maxChecks)] {
		c.ID = truncate(c.ID, maxInventoryField)
		c.Version = truncate(c.Version, maxInventoryField)
		c.Detail = truncate(c.Detail, maxInventoryDetail)
		out.Checks = append(out.Checks, c)
	}
	// A key that is cut is no key. One that is too long or not one line is dropped.
	out.SigningKey = strings.TrimSpace(in.SigningKey)
	if len(out.SigningKey) > maxSigningKey || strings.ContainsFunc(out.SigningKey, unicode.IsControl) {
		out.SigningKey = ""
	}
	// The same for every key of the list: each is cut to the key without comment, a bad one is
	// dropped, and the list has at most MaxSigningKeys different keys.
	out.SigningKeys = nil
	for _, k := range in.SigningKeys {
		n, ok := sshkey.Normalize(k)
		if !ok || slices.Contains(out.SigningKeys, n) {
			continue
		}
		if len(out.SigningKeys) == api.MaxSigningKeys {
			break
		}
		out.SigningKeys = append(out.SigningKeys, n)
	}
	return out
}

func (s *wsCtx) revokeDevice(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.store.RevokeDevice(r.Context(), id); err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeDevice(w, r, id)
}

// removeDevice hides a revoked device. A device that is not revoked answers 409.
func (s *wsCtx) removeDevice(w http.ResponseWriter, r *http.Request) {
	err := s.store.RemoveDevice(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrDeviceActive) {
		writeError(w, http.StatusConflict, "revoke the device before you remove it")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// hashToken is what the server stores of an enrolment token.
func hashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

func (s *wsCtx) createEnrolmentToken(w http.ResponseWriter, r *http.Request) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		s.fail(w, r, err)
		return
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	expires := s.now().Add(enrolmentTokenLife).UTC()
	if err := s.store.CreateEnrolmentToken(r.Context(), hashToken(token), expires); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, api.EnrolmentToken{Token: token, ExpiresAt: expires,
		// The token goes through the environment, so it never shows in the process list.
		Command: "ARGUS_ENROL_TOKEN=" + token + " argus-runner enrol --server " + s.cfg.PublicURL})
}

// ---- usage --------------------------------------------------------------------------

func (s *wsCtx) usage(w http.ResponseWriter, r *http.Request) {
	days := 14
	if v := r.URL.Query().Get("days"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 90 {
			writeError(w, http.StatusBadRequest, "days must be between 1 and 90")
			return
		}
		days = n
	}
	today := s.now().UTC().Truncate(24 * time.Hour)
	since := today.AddDate(0, 0, -(days - 1))
	rows, err := s.store.UsageSince(r.Context(), since)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	recent, err := s.store.RecentRuns(r.Context(), 50)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	report := usageReport(rows, since, days)
	report.RecentRuns = mapSlice(recent, toRun)
	writeJSON(w, http.StatusOK, report)
}

// buckets sums usage per key and keeps the order the keys first appeared in.
type buckets struct {
	index map[string]int
	list  []api.UsageBucket
}

func (b *buckets) add(key, label string, runs int, u store.Usage) {
	i, ok := b.index[key]
	if !ok {
		if b.index == nil {
			b.index = map[string]int{}
		}
		i = len(b.list)
		b.index[key] = i
		b.list = append(b.list, api.UsageBucket{Key: key, Label: label})
	}
	x := &b.list[i]
	x.Runs += runs
	x.Usage.InputTokens += u.InputTokens
	x.Usage.OutputTokens += u.OutputTokens
	x.Usage.CacheReadTokens += u.CacheReadTokens
	x.Usage.CacheCreationTokens += u.CacheCreationTokens
	x.Usage.EstimatedCostUSD += u.EstimatedCostUSD
	x.Usage.WallSeconds += u.WallSeconds
	if runs > 0 {
		x.Usage.CostKind = store.CombineCostKinds(x.Usage.CostKind, u.CostKind)
	}
}

// settled gives a bucket without runs the kind reported, because its zero is exact.
func (b *buckets) settled() []api.UsageBucket {
	for i := range b.list {
		if b.list[i].Usage.CostKind == "" {
			b.list[i].Usage.CostKind = api.CostReported
		}
	}
	return b.list
}

// byCost returns the buckets with the most expensive first.
func (b *buckets) byCost() []api.UsageBucket {
	out := append([]api.UsageBucket{}, b.settled()...)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Usage.EstimatedCostUSD != out[j].Usage.EstimatedCostUSD {
			return out[i].Usage.EstimatedCostUSD > out[j].Usage.EstimatedCostUSD
		}
		return out[i].Key < out[j].Key
	})
	return out
}

// usageReport groups the runs. Days holds every day from since on, also the empty ones.
func usageReport(rows []store.UsageRow, since time.Time, days int) api.UsageReport {
	const day = "2006-01-02"
	var perDay, perRepo, perStep, perModel, perItem, perPipelineStep buckets
	deleted := map[string]bool{}
	pipelineOf := map[string][2]string{}
	for i := range days {
		perDay.add(since.AddDate(0, 0, i).Format(day), "", 0, store.Usage{})
	}
	for _, r := range rows {
		perDay.add(r.StartedAt.Format(day), "", 1, r.Usage)
		perRepo.add(r.RepositoryName, r.RepositoryName, 1, r.Usage)
		perStep.add(r.Step, r.Step, 1, r.Usage)
		// A run without a step id counts under its step type.
		if r.StepID == "" {
			perPipelineStep.add("type:"+r.Step, r.Step, 1, r.Usage)
		} else {
			key := "id:" + r.Pipeline + "/" + r.StepID
			perPipelineStep.add(key, r.StepID, 1, r.Usage)
			pipelineOf[key] = [2]string{r.Pipeline, r.StepID}
		}
		perModel.add(r.Model, r.Model, 1, r.Usage)
		perItem.add(r.WorkItemID, r.WorkItemTitle, 1, r.Usage)
		deleted[r.WorkItemID] = r.WorkItemDeleted
	}
	items := perItem.byCost()
	for i := range items {
		items[i].Deleted = deleted[items[i].Key]
	}
	if len(items) > 20 {
		items = items[:20]
	}
	pipelineSteps := perPipelineStep.byCost()
	for i := range pipelineSteps {
		if p, ok := pipelineOf[pipelineSteps[i].Key]; ok {
			pipelineSteps[i].Pipeline, pipelineSteps[i].StepID = p[0], p[1]
		}
	}
	return api.UsageReport{Days: perDay.settled(), ByRepository: perRepo.byCost(), ByStep: perStep.byCost(),
		ByPipelineStep: pipelineSteps, ByModel: perModel.byCost(), ByWorkItem: items, RecentRuns: []api.Run{}}
}

// ---- web push -----------------------------------------------------------------------

func (s *Server) pushKey(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, api.PushKey{PublicKey: s.cfg.PushPublicKey})
}

func (s *wsCtx) subscribePush(w http.ResponseWriter, r *http.Request) {
	var req api.PushSubscription
	if !decode(w, r, &req) {
		return
	}
	if webpush.CheckEndpoint(req.Endpoint) != nil || req.Keys.P256dh == "" || req.Keys.Auth == "" {
		writeError(w, http.StatusBadRequest, "subscription needs a public https endpoint and both keys")
		return
	}
	if err := s.store.SavePushSubscription(r.Context(), store.PushSubscription{
		Endpoint: req.Endpoint, P256dh: req.Keys.P256dh, Auth: req.Keys.Auth}); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *wsCtx) unsubscribePush(w http.ResponseWriter, r *http.Request) {
	var req api.PushSubscription
	if !decode(w, r, &req) {
		return
	}
	if err := s.store.DeletePushSubscription(r.Context(), req.Endpoint); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
