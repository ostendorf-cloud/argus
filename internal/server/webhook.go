package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/github"
	"github.com/ostendorf-cloud/argus/internal/store"
)

const (
	// maxHookBody is the largest delivery the receiver reads. A bigger one answers 413.
	maxHookBody = 5 << 20
	// hookSilence is how long a hook may deliver nothing while pull requests wait. After that
	// the app says "no deliveries" and the loop polls at the normal pace again.
	hookSilence = 24 * time.Hour
	// deliveryKeep is how long the id of a delivery is remembered. GitHub redelivers on request,
	// within days at most.
	deliveryKeep = 72 * time.Hour
	// DefaultHookedPoll is how often a waiting pull request is polled when its repository has a
	// working hook and no event poked it.
	DefaultHookedPoll = 10 * time.Minute
	// hookScope is the OAuth scope the second authorization adds. write:repo_hook is enough to
	// create a hook, so a token that has it needs no new authorization.
	hookScope = "admin:repo_hook"
	// hookPath is the path of the receiver, followed by the key of the hook.
	hookPath = "/webhooks/github/"
	// hookTimeout bounds the calls to GitHub of one request to create or remove a hook.
	hookTimeout = 30 * time.Second
)

// webhookEnabled reports whether the installation can have webhooks: ARGUS_WEBHOOK_URL is set.
func (s *Server) webhookEnabled() bool { return s.cfg.WebhookURL != "" }

// hookedPoll is the pause between two polls of a waiting item whose repository has a working hook.
func (s *Server) hookedPoll() time.Duration {
	if s.cfg.HookedPoll > 0 {
		return s.cfg.HookedPoll
	}
	return DefaultHookedPoll
}

// ---- the receiver -------------------------------------------------------------------

// validSignature checks the header X-Hub-Signature-256 ("sha256=" and the hex HMAC SHA-256 of
// the raw body) in constant time. A missing or malformed header is invalid.
func validSignature(secret, body []byte, header string) bool {
	hexSum, ok := strings.CutPrefix(header, "sha256=")
	if !ok {
		return false
	}
	got, err := hex.DecodeString(hexSum)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write(body)
	return hmac.Equal(got, mac.Sum(nil))
}

// receiveWebhook takes a delivery of GitHub. It checks the signature over the raw body before it
// parses anything, remembers the delivery id, and marks the waiting items the event may concern
// as due. It calls GitHub never. The payload is a hint: what the loop does next reads GitHub.
func (s *Server) receiveWebhook(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	route, err := s.db.WebhookByKey(ctx, r.PathValue("key"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if err != nil {
		s.log.Error("webhook: find the hook", "error", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if r.ContentLength > maxHookBody {
		writeError(w, http.StatusRequestEntityTooLarge, "request body is too large")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxHookBody))
	if err != nil {
		bodyError(w, err)
		return
	}
	if !validSignature(route.Secret, body, r.Header.Get("X-Hub-Signature-256")) {
		writeError(w, http.StatusUnauthorized, "bad signature")
		return
	}
	delivery := r.Header.Get("X-GitHub-Delivery")
	if delivery == "" || len(delivery) > 100 {
		writeError(w, http.StatusBadRequest, "X-GitHub-Delivery is missing")
		return
	}
	st := s.db.Workspace(route.WorkspaceID)
	now := s.now()
	fresh, err := st.RecordWebhookDelivery(ctx, delivery, now)
	if err != nil {
		s.log.Error("webhook: record the delivery", "workspace", route.WorkspaceID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if !fresh {
		// A redelivery. It was handled once.
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err := st.TouchWebhook(ctx, route.RepositoryID, now); err != nil {
		s.log.Error("webhook: note the delivery", "workspace", route.WorkspaceID, "error", err)
	}
	hint, known := parseHint(r.Header.Get("X-GitHub-Event"), body)
	if known {
		items, err := st.ListWorkItemInfos(ctx, false)
		if err != nil {
			s.log.Error("webhook: list the work items", "workspace", route.WorkspaceID, "error", err)
		}
		mem := s.memoryOf(route.WorkspaceID)
		for _, item := range items {
			if item.RepositoryID == route.RepositoryID && item.Phase == core.PhaseWaitingCI && hint.matches(item) {
				mem.poke(item.ID)
			}
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// hint is what an event says about the commits, pull requests and branches it concerns.
type hint struct {
	shas     []string
	prs      []int
	branches []string
}

// matches reports whether the event may concern the item.
func (h hint) matches(item store.WorkItemInfo) bool {
	for _, sha := range h.shas {
		if item.HeadSHA != "" && strings.EqualFold(sha, item.HeadSHA) {
			return true
		}
	}
	if item.PRNumber != 0 && slices.Contains(h.prs, item.PRNumber) {
		return true
	}
	return item.Branch != "" && slices.Contains(h.branches, item.Branch)
}

// hookPayload is the part of an event the receiver reads. Every field is optional.
type hookPayload struct {
	Number      int                     `json:"number"`
	After       string                  `json:"after"`
	Ref         string                  `json:"ref"`
	SHA         string                  `json:"sha"`
	Branches    []struct{ Name string } `json:"branches"`
	PullRequest *struct {
		Number int `json:"number"`
		Head   struct {
			SHA string `json:"sha"`
			Ref string `json:"ref"`
		} `json:"head"`
	} `json:"pull_request"`
	CheckRun   *checkPart `json:"check_run"`
	CheckSuite *checkPart `json:"check_suite"`
}

// checkPart is a check run or a check suite.
type checkPart struct {
	HeadSHA      string `json:"head_sha"`
	HeadBranch   string `json:"head_branch"`
	PullRequests []struct {
		Number int `json:"number"`
	} `json:"pull_requests"`
	CheckSuite *checkPart `json:"check_suite"`
}

// parseHint reads the hint of an event. known is false for an event Argus does not use, which
// includes ping, and for a body that is no JSON.
func parseHint(event string, body []byte) (h hint, known bool) {
	switch event {
	case "check_run", "check_suite", "status", "pull_request", "push":
	default:
		return hint{}, false
	}
	var p hookPayload
	if json.Unmarshal(body, &p) != nil {
		return hint{}, false
	}
	add := func(c *checkPart) {
		if c == nil {
			return
		}
		h.shas = append(h.shas, c.HeadSHA)
		h.branches = append(h.branches, c.HeadBranch)
		for _, pr := range c.PullRequests {
			h.prs = append(h.prs, pr.Number)
		}
	}
	switch event {
	case "check_run":
		add(p.CheckRun)
		if p.CheckRun != nil {
			add(p.CheckRun.CheckSuite)
		}
	case "check_suite":
		add(p.CheckSuite)
	case "status":
		h.shas = append(h.shas, p.SHA)
		for _, b := range p.Branches {
			h.branches = append(h.branches, b.Name)
		}
	case "pull_request":
		h.prs = append(h.prs, p.Number)
		if p.PullRequest != nil {
			h.prs = append(h.prs, p.PullRequest.Number)
			h.shas = append(h.shas, p.PullRequest.Head.SHA)
			h.branches = append(h.branches, p.PullRequest.Head.Ref)
		}
	case "push":
		h.shas = append(h.shas, p.After)
		h.branches = append(h.branches, strings.TrimPrefix(p.Ref, "refs/heads/"))
	}
	return h, true
}

// poke marks an item as due: the next pass of the loop observes it whatever its pace.
func (m *wsMemory) poke(itemID string) {
	m.pokeMu.Lock()
	defer m.pokeMu.Unlock()
	m.pokes[itemID] = true
}

// takePoke returns whether the item was poked since the last call and clears the mark.
func (m *wsMemory) takePoke(itemID string) bool {
	m.pokeMu.Lock()
	defer m.pokeMu.Unlock()
	poked := m.pokes[itemID]
	delete(m.pokes, itemID)
	return poked
}

// prunePokes drops the marks of the items that no longer wait for CI.
func (m *wsMemory) prunePokes(waiting map[string]bool) {
	m.pokeMu.Lock()
	defer m.pokeMu.Unlock()
	for id := range m.pokes {
		if !waiting[id] {
			delete(m.pokes, id)
		}
	}
}

// purgeDeliveries deletes the ids of old deliveries.
func (s *Server) purgeDeliveries(ctx context.Context, now time.Time) {
	n, err := s.db.PurgeWebhookDeliveries(ctx, now.Add(-deliveryKeep))
	if err != nil {
		s.log.Error("tick: purge webhook deliveries", "error", err)
		return
	}
	if n > 0 {
		s.log.Info("old webhook delivery ids deleted", "count", n)
	}
}

// ---- the pace of the loop -----------------------------------------------------------

// liveHooks returns the repositories whose hook works: the hook exists at GitHub, a signed
// delivery arrived and the last one is not older than hookSilence. A waiting item of such a
// repository is polled only every hookedPoll, unless an event pokes it.
func (s *wsCtx) liveHooks(ctx context.Context) map[string]bool {
	live := map[string]bool{}
	if !s.webhookEnabled() {
		return live
	}
	hooks, err := s.store.ListWebhooks(ctx)
	if err != nil {
		s.log.Error("tick: list webhooks", "workspace", s.id, "error", err)
		return live
	}
	now := s.now()
	for _, h := range hooks {
		if h.GitHubHookID != nil && h.State == store.WebhookVerified && now.Sub(lastSign(h)) < hookSilence {
			live[h.RepositoryID] = true
		}
	}
	return live
}

// lastSign is the time of the last sign of life of a hook.
func lastSign(h store.Webhook) time.Time {
	switch {
	case h.LastDeliveryAt != nil:
		return *h.LastDeliveryAt
	case h.VerifiedAt != nil:
		return *h.VerifiedAt
	}
	return h.CreatedAt
}

// pollSkipped reports whether the pass leaves a waiting item alone. It does so only for a repository
// with a working hook, an item no event poked, an item whose last observation is younger than
// hookedPoll, and an item that has no second look pending: a first green result and a failing
// call both want the next pass.
func (s *wsCtx) pollSkipped(item store.WorkItemInfo, live bool) bool {
	if s.takePoke(item.ID) || !live {
		return false
	}
	if s.greenSeen[item.ID] != "" {
		return false
	}
	if _, failing := s.failingSince[item.ID]; failing {
		return false
	}
	last, ok := s.lastObserved[item.ID]
	return ok && s.now().Sub(last) < s.hookedPoll()
}

// ---- the owner routes ---------------------------------------------------------------

// hookViews holds what the answer about the webhook of a repository is made of.
type hookViews struct {
	byRepo  map[string]store.Webhook
	waiting map[string]bool
	kind    string
	now     time.Time
}

// webhookViews reads the webhooks, the repositories with waiting items and the kind of the token.
func (s *wsCtx) webhookViews(ctx context.Context) (hookViews, error) {
	v := hookViews{byRepo: map[string]store.Webhook{}, waiting: map[string]bool{}, now: s.now()}
	hooks, err := s.store.ListWebhooks(ctx)
	if err != nil {
		return v, err
	}
	for _, h := range hooks {
		v.byRepo[h.RepositoryID] = h
	}
	if len(hooks) > 0 {
		items, err := s.store.ListWorkItemInfos(ctx, false)
		if err != nil {
			return v, err
		}
		for _, i := range items {
			if i.Phase == core.PhaseWaitingCI {
				v.waiting[i.RepositoryID] = true
			}
		}
	}
	rec, err := s.store.TokenRecord(ctx)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return v, err
	}
	v.kind = rec.Kind
	return v, nil
}

// of returns the state of the webhook of one repository.
func (v hookViews) of(repositoryID string) api.Webhook {
	h, ok := v.byRepo[repositoryID]
	if !ok {
		return api.Webhook{State: api.WebhookOff, TokenKind: v.kind}
	}
	out := api.Webhook{State: h.State, ReasonCode: h.ReasonCode, Reason: h.Reason, TokenKind: v.kind,
		VerifiedAt: h.VerifiedAt, LastDeliveryAt: h.LastDeliveryAt}
	if h.State != store.WebhookFailed && h.GitHubHookID != nil && v.waiting[repositoryID] && v.now.Sub(lastSign(h)) > hookSilence {
		out.State = api.WebhookNoDeliveries
	}
	return out
}

// hasHookScope reports whether a token record carries a scope that lets the token create hooks.
func hasHookScope(scopes []string) bool {
	return slices.Contains(scopes, hookScope) || slices.Contains(scopes, "write:repo_hook")
}

// postWebhook creates the webhook of a repository.
func (s *wsCtx) postWebhook(w http.ResponseWriter, r *http.Request) {
	if !s.requireSetup(w, r) {
		return
	}
	s.createWebhook(w, r, r.PathValue("id"))
}

// createWebhook makes the hook at GitHub and answers with the repository. A GitHub login whose
// token lacks the scope gets the state needs_scope and nothing is changed: the web app sends the
// user through the second authorization and asks again. A refusal of GitHub is stored as the
// state failed, and the answer is still 200: the repository and its state are the result.
func (s *wsCtx) createWebhook(w http.ResponseWriter, r *http.Request, id string) {
	ctx := r.Context()
	if !s.webhookEnabled() {
		writeErrorMsg(w, http.StatusConflict, "webhooks are off: the server has no ARGUS_WEBHOOK_URL", core.NewMsg("err.webhookOff"))
		return
	}
	repo, err := s.store.GetRepository(ctx, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	rec, err := s.store.TokenRecord(ctx)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.fail(w, r, err)
		return
	}
	if rec.Kind == store.TokenOAuth && !hasHookScope(rec.Scopes) {
		s.writeRepositoryWith(w, r, id, api.WebhookNeedsScope)
		return
	}
	old, oldErr := s.store.GetWebhook(ctx, id)
	hook, secret, err := s.store.CreateWebhook(ctx, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	callCtx, cancel := context.WithTimeout(ctx, hookTimeout)
	defer cancel()
	if oldErr == nil {
		// The hook is made again: the old one at GitHub would deliver to a key that is gone.
		s.dropGitHubHook(callCtx, repo.Name, old)
	}
	hookID, err := s.gh.CreateHook(callCtx, repo.Name, s.cfg.WebhookURL+hookPath+hook.Key, secret)
	switch {
	case err == nil:
		err = s.store.SetWebhookCreated(ctx, id, hookID)
	case errors.Is(err, github.ErrHookPermission):
		err = s.store.SetWebhookFailed(ctx, id, store.WebhookReasonPermission, clip(err.Error(), 300))
	default:
		s.log.Warn("create a webhook failed", "workspace", s.id, "repository", repo.Name, "error", err)
		err = s.store.SetWebhookFailed(ctx, id, store.WebhookReasonError, clip(err.Error(), 300))
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeRepository(w, r, id)
}

// clip shortens text to n bytes.
func clip(text string, n int) string {
	if len(text) <= n {
		return text
	}
	return text[:n] + "..."
}

// dropGitHubHook removes a hook at GitHub and only logs a failure: the caller goes on.
func (s *wsCtx) dropGitHubHook(ctx context.Context, repoName string, h store.Webhook) {
	if h.GitHubHookID == nil {
		return
	}
	if err := s.gh.DeleteHook(ctx, repoName, *h.GitHubHookID); err != nil {
		s.log.Warn("the webhook of a repository could not be removed at GitHub, remove it by hand",
			"workspace", s.id, "repository", repoName, "hook", *h.GitHubHookID, "error", err)
	}
}

// deleteWebhook removes the hook at GitHub and its row. A hook GitHub refuses to remove stays, so
// the user can fix the token and try again. force=1 drops the row anyway.
func (s *wsCtx) deleteWebhook(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := r.PathValue("id")
	repo, err := s.store.GetRepository(ctx, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	hook, err := s.store.GetWebhook(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		s.writeRepository(w, r, id)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if hook.GitHubHookID != nil {
		callCtx, cancel := context.WithTimeout(ctx, hookTimeout)
		defer cancel()
		err := s.gh.DeleteHook(callCtx, repo.Name, *hook.GitHubHookID)
		if err != nil && r.URL.Query().Get("force") != "1" {
			s.log.Warn("remove a webhook failed", "workspace", s.id, "repository", repo.Name, "error", err)
			status := http.StatusBadGateway
			if errors.Is(err, github.ErrHookPermission) {
				status = http.StatusConflict
			}
			writeErrorMsg(w, status, "GitHub did not remove the webhook: "+clip(err.Error(), 300),
				core.NewMsg("err.webhookRemoveFailed"))
			return
		}
	}
	if err := s.store.DeleteWebhook(ctx, id); err != nil && !errors.Is(err, store.ErrNotFound) {
		s.fail(w, r, err)
		return
	}
	s.writeRepository(w, r, id)
}
