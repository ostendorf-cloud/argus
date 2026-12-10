package server

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/github"
	"github.com/ostendorf-cloud/argus/internal/store"
)

const hookBase = "https://hooks.example"

// hookEnv is an environment with webhooks switched on.
func hookEnv(t *testing.T) *env {
	t.Helper()
	return newEnvWith(t, func(c *Config) { c.WebhookURL = hookBase + "/" })
}

// hookSig is the header X-Hub-Signature-256 of a body.
func hookSig(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

var deliveryCounter int

// deliver posts one delivery like GitHub does and returns the status.
func (e *env) deliver(path, event, delivery string, body []byte, signature string) int {
	e.t.Helper()
	req, err := http.NewRequest(http.MethodPost, e.url+path, bytes.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if event != "" {
		req.Header.Set("X-GitHub-Event", event)
	}
	if delivery != "" {
		req.Header.Set("X-GitHub-Delivery", delivery)
	}
	if signature != "" {
		req.Header.Set("X-Hub-Signature-256", signature)
	}
	resp, err := e.anon.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}

// signed delivers a signed event with a new delivery id and requires 204.
func (e *env) signed(path, secret, event string, payload any) {
	e.t.Helper()
	e.signedAs(path, secret, event, fmt.Sprintf("guid-%d", nextDelivery()), payload, http.StatusNoContent)
}

func nextDelivery() int {
	deliveryCounter++
	return deliveryCounter
}

func (e *env) signedAs(path, secret, event, delivery string, payload any, want int) {
	e.t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		e.t.Fatal(err)
	}
	if got := e.deliver(path, event, delivery, body, hookSig(secret, body)); got != want {
		e.t.Fatalf("delivery %s %s = %d, want %d", event, delivery, got, want)
	}
}

// lastHook returns the path and the secret of the last hook the fake GitHub made.
func (e *env) lastHook() (path, secret string) {
	e.t.Helper()
	e.gh.mu.Lock()
	defer e.gh.mu.Unlock()
	if len(e.gh.hooks) == 0 {
		e.t.Fatal("GitHub made no hook")
	}
	h := e.gh.hooks[len(e.gh.hooks)-1]
	return strings.TrimPrefix(h.url, hookBase), h.secret
}

// createHook asks for the hook of a repository and returns the answer.
func (e *env) createHook(repoID string) api.Repository {
	e.t.Helper()
	var r api.Repository
	e.must(http.StatusOK, http.MethodPost, "/api/v1/repositories/"+repoID+"/webhook", nil, &r)
	return r
}

// verifiedHook creates the hook of the repository and lets GitHub ping it.
func (e *env) verifiedHook(repoID string) (path, secret string) {
	e.t.Helper()
	e.createHook(repoID)
	path, secret = e.lastHook()
	e.signed(path, secret, "ping", map[string]any{"zen": "Keep it logically awesome.", "hook_id": 1})
	if got := e.hookState(repoID); got.State != api.WebhookVerified {
		e.t.Fatalf("hook after the ping = %+v", got)
	}
	return path, secret
}

func (e *env) hookState(repoID string) api.Webhook {
	e.t.Helper()
	var repos []api.Repository
	e.must(http.StatusOK, http.MethodGet, "/api/v1/repositories", nil, &repos)
	for _, r := range repos {
		if r.ID == repoID {
			return r.Webhook
		}
	}
	e.t.Fatalf("repository %s is not listed", repoID)
	return api.Webhook{}
}

func (e *env) prReads() int {
	e.gh.mu.Lock()
	defer e.gh.mu.Unlock()
	return e.gh.getPRCalls
}

func TestWebhooksAreOffUnlessConfigured(t *testing.T) {
	e := newEnv(t)
	var cfg api.PublicConfig
	if status := e.call(e.anon, http.MethodGet, "/api/v1/config", nil, &cfg, nil); status != http.StatusOK || cfg.Webhooks {
		t.Fatalf("config = %d, %+v", status, cfg)
	}
	repo := e.repo()
	if repo.Webhook.State != api.WebhookOff {
		t.Fatalf("hook state = %+v", repo.Webhook)
	}
	if status := e.api(http.MethodPost, "/api/v1/repositories/"+repo.ID+"/webhook", nil, nil); status != http.StatusConflict {
		t.Fatalf("create without ARGUS_WEBHOOK_URL = %d", status)
	}
	// The receiver does not exist, whatever the key.
	body := []byte(`{}`)
	if status := e.deliver("/webhooks/github/anything", "ping", "d1", body, hookSig("x", body)); status != http.StatusNotFound {
		t.Fatalf("receiver without ARGUS_WEBHOOK_URL = %d", status)
	}
	if len(e.gh.hooks) != 0 {
		t.Fatalf("the fake made hooks: %+v", e.gh.hooks)
	}
}

func TestACreatedHookCarriesTheURLAndASecretNobodyReadsAgain(t *testing.T) {
	e := hookEnv(t)
	var cfg api.PublicConfig
	e.call(e.anon, http.MethodGet, "/api/v1/config", nil, &cfg, nil)
	if !cfg.Webhooks {
		t.Fatalf("config = %+v", cfg)
	}
	repo := e.repo()
	got := e.createHook(repo.ID)
	if got.Webhook.State != api.WebhookPending || got.Webhook.TokenKind != "classic" {
		t.Fatalf("hook = %+v", got.Webhook)
	}
	e.gh.mu.Lock()
	hook := e.gh.hooks[0]
	e.gh.mu.Unlock()
	if hook.repo != "acme/app" || !strings.HasPrefix(hook.url, hookBase+"/webhooks/github/") || len(hook.secret) != 64 {
		t.Fatalf("hook = %+v", hook)
	}
	// The listing holds neither the key of the URL nor the secret.
	var raw []byte
	resp, err := e.owner.Get(e.url + "/api/v1/repositories")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	key := strings.TrimPrefix(hook.url, hookBase+"/webhooks/github/")
	if bytes.Contains(raw, []byte(key)) || bytes.Contains(raw, []byte(hook.secret)) {
		t.Fatalf("the listing leaks the key or the secret: %s", raw)
	}
	// The database holds the secret sealed.
	var sealed []byte
	if err := e.pool.QueryRow(context.Background(), `SELECT sealed_secret FROM repository_webhook WHERE repository_id = $1`, repo.ID).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte(hook.secret)) {
		t.Fatal("the secret is in the database in plain text")
	}
}

func TestTheSignatureDecidesBeforeAnythingIsParsed(t *testing.T) {
	e := hookEnv(t)
	repo := e.repo()
	e.createHook(repo.ID)
	path, secret := e.lastHook()
	body := []byte(`{"zen":"x"}`)

	cases := []struct {
		name string
		sig  string
		want int
	}{
		{"good", hookSig(secret, body), http.StatusNoContent},
		{"bad", hookSig("another-secret", body), http.StatusUnauthorized},
		{"missing", "", http.StatusUnauthorized},
		{"no prefix", strings.TrimPrefix(hookSig(secret, body), "sha256="), http.StatusUnauthorized},
		{"not hex", "sha256=zz", http.StatusUnauthorized},
		{"other body", hookSig(secret, []byte(`{"zen":"y"}`)), http.StatusUnauthorized},
	}
	for _, c := range cases {
		if got := e.deliver(path, "ping", fmt.Sprintf("sig-%s", c.name), body, c.sig); got != c.want {
			t.Errorf("%s: status %d, want %d", c.name, got, c.want)
		}
	}
	// A body that is no JSON passes with a good signature and does nothing.
	junk := []byte(`not json`)
	if got := e.deliver(path, "push", "junk", junk, hookSig(secret, junk)); got != http.StatusNoContent {
		t.Errorf("signed junk: status %d", got)
	}
	// An unknown hook answers 404.
	if got := e.deliver("/webhooks/github/unknown", "ping", "d-unknown", body, hookSig(secret, body)); got != http.StatusNotFound {
		t.Errorf("unknown key: status %d", got)
	}
	// A GET is no delivery.
	resp, err := e.anon.Get(e.url + path)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("GET of the receiver: status %d", resp.StatusCode)
	}
	// No delivery without an id.
	if got := e.deliver(path, "ping", "", body, hookSig(secret, body)); got != http.StatusBadRequest {
		t.Errorf("no delivery id: status %d", got)
	}
}

func TestABodyOverFiveMebibytesAnswers413(t *testing.T) {
	e := hookEnv(t)
	repo := e.repo()
	e.createHook(repo.ID)
	path, secret := e.lastHook()
	big := bytes.Repeat([]byte("a"), maxHookBody+1)
	if got := e.deliver(path, "push", "big-1", big, hookSig(secret, big)); got != http.StatusRequestEntityTooLarge {
		t.Fatalf("body of 5 MiB and one byte: status %d", got)
	}
	// A body just under the limit is read and judged by its signature. The 1 MB cap of the
	// owner API does not apply to the receiver.
	almost := bytes.Repeat([]byte("a"), maxHookBody-1)
	if got := e.deliver(path, "push", "big-2", almost, hookSig(secret, almost)); got != http.StatusNoContent {
		t.Fatalf("body just under the limit: status %d", got)
	}
	// The owner API keeps its cap.
	huge := bytes.Repeat([]byte("a"), maxBody+10)
	if got := e.deliver("/api/v1/repositories", "", "x", huge, ""); got == http.StatusNoContent || got == http.StatusOK {
		t.Fatalf("a large body to the API: status %d", got)
	}
}

func TestAPingVerifiesTheHookAndARedeliveryDoesNothing(t *testing.T) {
	e := hookEnv(t)
	repo := e.repo()
	e.createHook(repo.ID)
	path, secret := e.lastHook()
	if got := e.hookState(repo.ID); got.State != api.WebhookPending || got.VerifiedAt != nil {
		t.Fatalf("before the ping: %+v", got)
	}
	body := []byte(`{"zen":"x","hook_id":7}`)
	sig := hookSig(secret, body)
	if got := e.deliver(path, "ping", "ping-1", body, sig); got != http.StatusNoContent {
		t.Fatalf("ping = %d", got)
	}
	got := e.hookState(repo.ID)
	if got.State != api.WebhookVerified || got.VerifiedAt == nil || got.LastDeliveryAt == nil {
		t.Fatalf("after the ping: %+v", got)
	}
	first := *got.LastDeliveryAt
	e.clock.Add(time.Minute)
	// The same delivery id again: answered, and nothing is touched.
	if got := e.deliver(path, "ping", "ping-1", body, sig); got != http.StatusNoContent {
		t.Fatalf("redelivery = %d", got)
	}
	if again := e.hookState(repo.ID); !again.LastDeliveryAt.Equal(first) {
		t.Fatalf("a redelivery touched the hook: %v -> %v", first, again.LastDeliveryAt)
	}
	// A new id counts.
	if got := e.deliver(path, "ping", "ping-2", body, sig); got != http.StatusNoContent {
		t.Fatalf("second ping = %d", got)
	}
	if again := e.hookState(repo.ID); !again.LastDeliveryAt.After(first) {
		t.Fatalf("a new delivery did not touch the hook: %v -> %v", first, again.LastDeliveryAt)
	}
	// An event Argus does not use answers 204 too.
	e.signed(path, secret, "star", map[string]any{"action": "created"})
}

// waitingItem drives an item to waiting_ci with CI pending and a verified hook on its repository.
func waitingItem(t *testing.T) (e *env, item api.WorkItem, job api.Job, path, secret string) {
	t.Helper()
	e = hookEnv(t)
	dev := e.enrol("mac")
	item, job = e.toWaitingCI(dev, "Hooked")
	e.gh.setCI(sha1, github.CIResult{State: github.CIPending})
	e.tick()
	path, secret = e.verifiedHook(e.repo().ID)
	return e, item, job, path, secret
}

func TestAnEventPokesTheItemAndOnePassObservesIt(t *testing.T) {
	e, item, job, path, secret := waitingItem(t)
	e.state(item.ID, "waiting_ci", "precheck")

	// The hook works, so the item is polled slowly: the pass right after the last one leaves it.
	before := e.prReads()
	e.tick()
	if got := e.prReads(); got != before {
		t.Fatalf("a hooked item was polled again at once: %d reads, want %d", got, before)
	}

	// The event only marks it. The handler calls GitHub never.
	e.signed(path, secret, "check_suite", map[string]any{"action": "completed",
		"check_suite": map[string]any{"head_sha": sha1, "head_branch": job.Branch, "pull_requests": []any{}}})
	if got := e.prReads(); got != before {
		t.Fatalf("the receiver called GitHub: %d reads, want %d", got, before)
	}
	e.tick()
	if got := e.prReads(); got != before+1 {
		t.Fatalf("a poke led to %d observations, want exactly one", got-before)
	}
	// The mark is used up.
	e.tick()
	if got := e.prReads(); got != before+1 {
		t.Fatalf("the item was observed again without an event: %d", got-before)
	}

	// Every event kind finds the item by commit, branch or pull request.
	d := e.detail(item.ID)
	events := []struct {
		event   string
		payload map[string]any
	}{
		{"check_run", map[string]any{"check_run": map[string]any{"head_sha": sha1}}},
		{"status", map[string]any{"sha": sha1, "branches": []any{map[string]any{"name": "other"}}}},
		{"pull_request", map[string]any{"number": d.PRNumber, "pull_request": map[string]any{"number": d.PRNumber}}},
		{"push", map[string]any{"ref": "refs/heads/" + job.Branch, "after": "ffffffffffffffffffffffffffffffffffffffff"}},
	}
	for i, ev := range events {
		e.signed(path, secret, ev.event, ev.payload)
		e.tick()
		if got := e.prReads(); got != before+2+i {
			t.Fatalf("%s: %d observations in total, want %d", ev.event, got-before, 2+i)
		}
	}

	// An event about something else pokes nothing.
	e.signed(path, secret, "push", map[string]any{"ref": "refs/heads/unrelated", "after": "3333333333333333333333333333333333333333"})
	e.tick()
	if got := e.prReads(); got != before+1+len(events) {
		t.Fatalf("a push to another branch poked the item: %d", got-before)
	}
	e.signed(path, secret, "check_run", map[string]any{"check_run": map[string]any{"head_sha": "2222222222222222222222222222222222222222"}})
	e.tick()
	if got := e.prReads(); got != before+1+len(events) {
		t.Fatalf("an event about another commit poked the item: %d", got-before)
	}
}

func TestAReplayedDeliveryPokesOnlyOnce(t *testing.T) {
	e, _, job, path, secret := waitingItem(t)
	before := e.prReads()
	payload := map[string]any{"ref": "refs/heads/" + job.Branch, "after": sha1}
	e.signedAs(path, secret, "push", "replayed", payload, http.StatusNoContent)
	e.tick()
	if got := e.prReads(); got != before+1 {
		t.Fatalf("first delivery: %d observations", got-before)
	}
	e.signedAs(path, secret, "push", "replayed", payload, http.StatusNoContent)
	e.tick()
	if got := e.prReads(); got != before+1 {
		t.Fatalf("the redelivery poked again: %d observations", got-before)
	}
}

func TestTheIntervalFollowsTheHook(t *testing.T) {
	e, item, _, path, secret := waitingItem(t)
	e.state(item.ID, "waiting_ci", "precheck")
	before := e.prReads()

	// Inside the slow interval nothing is observed.
	e.clock.Add(5 * time.Minute)
	e.tick()
	if got := e.prReads(); got != before {
		t.Fatalf("polled inside the interval: %d", got-before)
	}
	// After ten minutes the poll is due, once.
	e.clock.Add(6 * time.Minute)
	e.tick()
	e.tick()
	if got := e.prReads(); got != before+1 {
		t.Fatalf("polled %d times after the interval, want 1", got-before)
	}

	// A day without a delivery while the item waits: the app says so, the pace is normal again.
	e.clock.Add(25 * time.Hour)
	if got := e.hookState(e.repo().ID); got.State != api.WebhookNoDeliveries {
		t.Fatalf("state after a silent day = %+v", got)
	}
	mark := e.prReads()
	e.ticks(3)
	if got := e.prReads(); got != mark+3 {
		t.Fatalf("a silent hook was polled %d times in 3 passes", got-mark)
	}
	// A delivery brings it back.
	e.signed(path, secret, "ping", map[string]any{"zen": "x"})
	if got := e.hookState(e.repo().ID); got.State != api.WebhookVerified {
		t.Fatalf("state after a delivery = %+v", got)
	}
}

func TestARepositoryWithoutAHookIsPolledEveryPass(t *testing.T) {
	e := hookEnv(t)
	dev := e.enrol("mac")
	item, _ := e.toWaitingCI(dev, "Plain")
	e.gh.setCI(sha1, github.CIResult{State: github.CIPending})
	e.state(item.ID, "waiting_ci", "precheck")
	before := e.prReads()
	e.ticks(3)
	if got := e.prReads(); got != before+3 {
		t.Fatalf("polled %d times in 3 passes, want 3", got-before)
	}
	// A hook that GitHub refused leaves the pace alone.
	e.gh.hookErr = fmt.Errorf("%w: nope", github.ErrHookPermission)
	e.createHook(e.repo().ID)
	before = e.prReads()
	e.ticks(2)
	if got := e.prReads(); got != before+2 {
		t.Fatalf("a failed hook slowed the poll: %d reads in 2 passes", got-before)
	}
	// A hook that never delivered is no reason to slow down either.
	e.gh.hookErr = nil
	e.createHook(e.repo().ID)
	before = e.prReads()
	e.ticks(2)
	if got := e.prReads(); got != before+2 {
		t.Fatalf("a pending hook slowed the poll: %d reads in 2 passes", got-before)
	}
}

func TestAnEventOfAnotherRepositoryOrWorkspaceTouchesNothing(t *testing.T) {
	e, item, job, _, _ := waitingItem(t)
	ctx := context.Background()
	before := e.prReads()

	// Another repository of the same workspace, with a working hook, gets an event that names
	// the commit, the branch and the pull request of the item.
	other, err := e.store.CreateRepository(ctx, "acme/other")
	if err != nil {
		t.Fatal(err)
	}
	e.verifiedHook(other)
	otherPath, otherSecret := e.lastHook()
	d := e.detail(item.ID)
	e.signed(otherPath, otherSecret, "push", map[string]any{"ref": "refs/heads/" + job.Branch, "after": sha1})
	e.signed(otherPath, otherSecret, "pull_request", map[string]any{"number": d.PRNumber})
	e.tick()
	if got := e.prReads(); got != before {
		t.Fatalf("an event of another repository poked the item: %d", got-before)
	}

	// Another workspace, with its own repository and hook.
	user, err := e.db.LoginUser(ctx, store.Identity{Kind: store.UserOIDC, Issuer: "https://idp.example", Subject: "second", DisplayName: "Second"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if user.WorkspaceID == e.store.WorkspaceID() {
		t.Fatal("the second user shares the workspace")
	}
	st := e.db.Workspace(user.WorkspaceID)
	repo2, err := st.CreateRepository(ctx, "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	hook2, secret2, err := st.CreateWebhook(ctx, repo2)
	if err != nil {
		t.Fatal(err)
	}
	path2 := "/webhooks/github/" + hook2.Key
	e.signed(path2, secret2, "push", map[string]any{"ref": "refs/heads/" + job.Branch, "after": sha1})
	e.signed(path2, secret2, "pull_request", map[string]any{"number": d.PRNumber})
	e.tick()
	if got := e.prReads(); got != before {
		t.Fatalf("an event of another workspace poked the item: %d", got-before)
	}
	// The hook of the other workspace is verified by its own delivery only.
	if got, _ := st.GetWebhook(ctx, repo2); got.State != store.WebhookVerified {
		t.Fatalf("hook of the other workspace = %+v", got)
	}
	if got := e.hookState(e.repo().ID); got.State != api.WebhookVerified {
		t.Fatalf("own hook = %+v", got)
	}
}

func TestCreatingAHookNamesTheMissingPermissionOfAToken(t *testing.T) {
	e := hookEnv(t)
	repo := e.repo()
	ctx := context.Background()
	denied := fmt.Errorf("%w: Resource not accessible by personal access token", github.ErrHookPermission)

	for _, kind := range []string{"classic", "fine_grained"} {
		if err := e.store.SaveToken(ctx, "ghp_fake_"+kind, store.TokenRecord{Kind: kind, GitHubLogin: "octocat", GitHubID: 1, Scopes: []string{"repo"}}); err != nil {
			t.Fatal(err)
		}
		e.gh.hookErr = denied
		got := e.createHook(repo.ID)
		if got.Webhook.State != api.WebhookFailed || got.Webhook.ReasonCode != "permission" || got.Webhook.TokenKind != kind ||
			!strings.Contains(got.Webhook.Reason, "Resource not accessible") {
			t.Fatalf("%s: hook = %+v", kind, got.Webhook)
		}
	}
	// Another failure is a failure with its text, not a missing permission.
	e.gh.hookErr = errors.New("github: POST /hooks: status 422: Validation Failed")
	got := e.createHook(repo.ID)
	if got.Webhook.State != api.WebhookFailed || got.Webhook.ReasonCode != "error" || !strings.Contains(got.Webhook.Reason, "Validation Failed") {
		t.Fatalf("hook = %+v", got.Webhook)
	}
	// Once the permission is there, the same click works.
	e.gh.hookErr = nil
	if got := e.createHook(repo.ID); got.Webhook.State != api.WebhookPending || got.Webhook.Reason != "" {
		t.Fatalf("hook after the fix = %+v", got.Webhook)
	}
}

func TestALoginWithoutTheScopeNeedsTheSecondAuthorizationFirst(t *testing.T) {
	e := hookEnv(t)
	repo := e.repo()
	ctx := context.Background()
	oauth := store.TokenRecord{Kind: store.TokenOAuth, GitHubLogin: "octocat", GitHubID: 1,
		Scopes: []string{"repo", "user:email", "write:ssh_signing_key"}}
	if err := e.store.SaveToken(ctx, "gho_fake", oauth); err != nil {
		t.Fatal(err)
	}
	got := e.createHook(repo.ID)
	if got.Webhook.State != api.WebhookNeedsScope || got.Webhook.TokenKind != "oauth" {
		t.Fatalf("hook = %+v", got.Webhook)
	}
	if len(e.gh.hooks) != 0 {
		t.Fatal("GitHub was called although the scope is missing")
	}
	if _, err := e.store.GetWebhook(ctx, repo.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a row exists for a hook that was never asked for: %v", err)
	}
	// Adding the repository with the flag ends in the same state.
	var added api.Repository
	e.must(http.StatusOK, http.MethodPost, "/api/v1/repositories", api.NewRepository{Name: "acme/second", Webhook: true}, &added)
	if added.Webhook.State != api.WebhookNeedsScope {
		t.Fatalf("added = %+v", added.Webhook)
	}

	// The second authorization stored a token with the scope. The page asks again.
	oauth.Scopes = append(oauth.Scopes, "admin:repo_hook")
	if err := e.store.SaveToken(ctx, "gho_fake_2", oauth); err != nil {
		t.Fatal(err)
	}
	got = e.createHook(repo.ID)
	if got.Webhook.State != api.WebhookPending || len(e.gh.hooks) != 1 {
		t.Fatalf("hook = %+v, GitHub made %d hooks", got.Webhook, len(e.gh.hooks))
	}
}

func TestAddingARepositoryCanCreateTheHook(t *testing.T) {
	e := hookEnv(t)
	var added api.Repository
	e.must(http.StatusOK, http.MethodPost, "/api/v1/repositories", api.NewRepository{Name: "acme/hooked", Webhook: true}, &added)
	if added.Webhook.State != api.WebhookPending || len(e.gh.hooks) != 1 || e.gh.hooks[0].repo != "acme/hooked" {
		t.Fatalf("added = %+v, hooks = %+v", added.Webhook, e.gh.hooks)
	}
	// A failing hook does not fail the repository.
	e.gh.hookErr = fmt.Errorf("%w: no", github.ErrHookPermission)
	e.must(http.StatusOK, http.MethodPost, "/api/v1/repositories", api.NewRepository{Name: "acme/denied", Webhook: true}, &added)
	if added.Name != "acme/denied" || added.Webhook.State != api.WebhookFailed {
		t.Fatalf("added = %+v", added)
	}
	// Without the flag, no hook.
	e.gh.hookErr = nil
	n := len(e.gh.hooks)
	e.must(http.StatusOK, http.MethodPost, "/api/v1/repositories", api.NewRepository{Name: "acme/plain"}, &added)
	if added.Webhook.State != api.WebhookOff || len(e.gh.hooks) != n {
		t.Fatalf("added = %+v", added.Webhook)
	}
}

func TestCreatingAgainReplacesTheOldHook(t *testing.T) {
	e := hookEnv(t)
	repo := e.repo()
	e.createHook(repo.ID)
	oldPath, oldSecret := e.lastHook()
	e.createHook(repo.ID)
	newPath, _ := e.lastHook()
	if newPath == oldPath || len(e.gh.hooks) != 2 || len(e.gh.deletedHooks) != 1 || e.gh.deletedHooks[0] != e.gh.hooks[0].id {
		t.Fatalf("paths %s %s, hooks %+v, deleted %v", oldPath, newPath, e.gh.hooks, e.gh.deletedHooks)
	}
	body := []byte(`{}`)
	if got := e.deliver(oldPath, "ping", "old-1", body, hookSig(oldSecret, body)); got != http.StatusNotFound {
		t.Fatalf("the old URL still works: %d", got)
	}
}

func TestAReadErrorOfTheOldHookFailsTheCall(t *testing.T) {
	e := hookEnv(t)
	repo := e.repo()
	ctx := context.Background()
	e.verifiedHook(repo.ID)
	// A column the read cannot scan makes GetWebhook fail with an error that is not "not found".
	if _, err := e.pool.Exec(ctx, `ALTER TABLE repository_webhook ALTER COLUMN created_at TYPE text USING created_at::text`); err != nil {
		t.Fatal(err)
	}
	if status := e.api(http.MethodPost, "/api/v1/repositories/"+repo.ID+"/webhook", nil, nil); status != http.StatusInternalServerError {
		t.Fatalf("create again with an unreadable old hook = %d", status)
	}
	if len(e.gh.hooks) != 1 || len(e.gh.deletedHooks) != 0 {
		t.Fatalf("GitHub was called: hooks %+v, deleted %v", e.gh.hooks, e.gh.deletedHooks)
	}
}

func TestAFailedRemovalOfTheOldHookKeepsTheOldHook(t *testing.T) {
	e := hookEnv(t)
	repo := e.repo()
	ctx := context.Background()
	oldPath, oldSecret := e.verifiedHook(repo.ID)
	before, err := e.store.GetWebhook(ctx, repo.ID)
	if err != nil || before.GitHubHookID == nil {
		t.Fatalf("hook = %+v, %v", before, err)
	}

	e.gh.deleteHookErr = errors.New("github: DELETE /hooks: status 502")
	if status := e.api(http.MethodPost, "/api/v1/repositories/"+repo.ID+"/webhook", nil, nil); status != http.StatusBadGateway {
		t.Fatalf("create again with a failing removal = %d", status)
	}
	after, err := e.store.GetWebhook(ctx, repo.ID)
	if err != nil || after.GitHubHookID == nil || *after.GitHubHookID != *before.GitHubHookID || after.Key != before.Key {
		t.Fatalf("the hook changed although GitHub kept the old one: %+v, %v", after, err)
	}
	if len(e.gh.hooks) != 1 {
		t.Fatalf("GitHub made a second hook: %+v", e.gh.hooks)
	}
	body := []byte(`{}`)
	if got := e.deliver(oldPath, "ping", "still-old", body, hookSig(oldSecret, body)); got != http.StatusNoContent {
		t.Fatalf("the old hook stopped working: %d", got)
	}

	// Once GitHub removes it, the hook is made again.
	e.gh.deleteHookErr = nil
	e.createHook(repo.ID)
	if len(e.gh.hooks) != 2 || len(e.gh.deletedHooks) != 1 {
		t.Fatalf("hooks %+v, deleted %v", e.gh.hooks, e.gh.deletedHooks)
	}
}

func TestTheKeyOfAHookNeverReachesTheLogOrTheStoredReason(t *testing.T) {
	e := hookEnv(t)
	repo := e.repo()
	leak := hookBase + hookPath + "SECRETKEY123_abc-xyz"
	e.gh.hookErr = fmt.Errorf("github: POST /hooks: status 422: Hook already exists on %s", leak)
	got := e.createHook(repo.ID)
	if got.Webhook.State != api.WebhookFailed || !strings.Contains(got.Webhook.Reason, "Hook already exists") {
		t.Fatalf("hook = %+v", got.Webhook)
	}
	if strings.Contains(got.Webhook.Reason, "SECRETKEY123") || strings.Contains(e.logs.String(), "SECRETKEY123") {
		t.Fatalf("the key is in the reason %q or the log %q", got.Webhook.Reason, e.logs.String())
	}

	// The same holds for a removal that fails.
	e.gh.hookErr = nil
	e.verifiedHook(repo.ID)
	e.gh.deleteHookErr = fmt.Errorf("github: DELETE: status 500: %s", leak)
	var out map[string]any
	if status := e.api(http.MethodDelete, "/api/v1/repositories/"+repo.ID+"/webhook", nil, &out); status != http.StatusBadGateway {
		t.Fatalf("removal = %d", status)
	}
	if text := fmt.Sprint(out); strings.Contains(text, "SECRETKEY123") || strings.Contains(e.logs.String(), "SECRETKEY123") {
		t.Fatalf("the key is in the answer %q or the log %q", text, e.logs.String())
	}
}

func TestOneHookKeyIsLimitedPerMinute(t *testing.T) {
	e := hookEnv(t)
	repo := e.repo()
	path, secret := e.verifiedHook(repo.ID)
	body := []byte(`{}`)
	// The verified hook used a few requests already. A wrong signature costs the same.
	var limited int
	for range hookRatePerMinute + 5 {
		if e.deliver(path, "ping", "flood", body, "sha256=00") == http.StatusTooManyRequests {
			limited++
		}
	}
	if limited < 5 {
		t.Fatalf("only %d requests were limited", limited)
	}
	if got := e.deliver(path, "ping", "flood-valid", body, hookSig(secret, body)); got != http.StatusTooManyRequests {
		t.Fatalf("a valid delivery over the limit = %d", got)
	}
	// An unknown key is not counted: it answers 404 and holds no state.
	if got := e.deliver("/webhooks/github/unknown", "ping", "x", body, "sha256=00"); got != http.StatusNotFound {
		t.Fatalf("unknown key = %d", got)
	}
	// The next minute starts a new window.
	e.clock.Add(61 * time.Second)
	if got := e.deliver(path, "ping", "flood-valid-2", body, hookSig(secret, body)); got != http.StatusNoContent {
		t.Fatalf("a delivery in the next window = %d", got)
	}
}

func TestRemovingTheHook(t *testing.T) {
	e := hookEnv(t)
	repo := e.repo()
	path, secret := e.verifiedHook(repo.ID)
	var got api.Repository
	e.must(http.StatusOK, http.MethodDelete, "/api/v1/repositories/"+repo.ID+"/webhook", nil, &got)
	if got.Webhook.State != api.WebhookOff || len(e.gh.deletedHooks) != 1 {
		t.Fatalf("hook = %+v, deleted %v", got.Webhook, e.gh.deletedHooks)
	}
	body := []byte(`{}`)
	if status := e.deliver(path, "ping", "after-removal", body, hookSig(secret, body)); status != http.StatusNotFound {
		t.Fatalf("delivery after the removal = %d", status)
	}
	// Removing what is not there is fine.
	e.must(http.StatusOK, http.MethodDelete, "/api/v1/repositories/"+repo.ID+"/webhook", nil, &got)

	// GitHub refuses: the hook stays, so the owner can fix the token. force drops the row.
	e.verifiedHook(repo.ID)
	e.gh.deleteHookErr = fmt.Errorf("%w: admin rights needed", github.ErrHookPermission)
	if status := e.api(http.MethodDelete, "/api/v1/repositories/"+repo.ID+"/webhook", nil, nil); status != http.StatusConflict {
		t.Fatalf("refused removal = %d", status)
	}
	if got := e.hookState(repo.ID); got.State != api.WebhookVerified {
		t.Fatalf("the hook after a refused removal = %+v", got)
	}
	e.must(http.StatusOK, http.MethodDelete, "/api/v1/repositories/"+repo.ID+"/webhook?force=1", nil, &got)
	if got.Webhook.State != api.WebhookOff {
		t.Fatalf("forced removal = %+v", got.Webhook)
	}
}

func TestRemovingTheRepositoryRemovesItsHookBestEffort(t *testing.T) {
	e := hookEnv(t)
	repo := e.repo()
	e.verifiedHook(repo.ID)
	e.must(http.StatusNoContent, http.MethodDelete, "/api/v1/repositories/"+repo.ID, nil, nil)
	if len(e.gh.deletedHooks) != 1 {
		t.Fatalf("deleted hooks = %v", e.gh.deletedHooks)
	}
	if !e.gh.deleteHookDeadline {
		t.Error("the call to GitHub that removes the hook has no timeout of its own")
	}
	if _, err := e.store.GetWebhook(context.Background(), repo.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the row of the hook: %v", err)
	}

	// GitHub fails: the repository goes anyway, the failure is in the log.
	repo2 := e.repo()
	e.verifiedHook(repo2.ID)
	e.gh.deleteHookErr = errors.New("boom")
	e.must(http.StatusNoContent, http.MethodDelete, "/api/v1/repositories/"+repo2.ID, nil, nil)
	var repos []api.Repository
	e.must(http.StatusOK, http.MethodGet, "/api/v1/repositories", nil, &repos)
	if len(repos) != 0 {
		t.Fatalf("repositories = %+v", repos)
	}

	// A repository that cannot go keeps its hook at GitHub.
	e.gh.deleteHookErr = nil
	dev := e.enrol("mac")
	_ = dev
	item := e.newItem("busy")
	_ = item
	busy := e.repo()
	e.verifiedHook(busy.ID)
	n := len(e.gh.deletedHooks)
	if status := e.api(http.MethodDelete, "/api/v1/repositories/"+busy.ID, nil, nil); status != http.StatusConflict {
		t.Fatalf("remove with an open item = %d", status)
	}
	if len(e.gh.deletedHooks) != n {
		t.Fatal("the hook was removed although the repository stays")
	}
}
