package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/github"
	"github.com/ostendorf-cloud/argus/internal/secretbox"
	"github.com/ostendorf-cloud/argus/internal/store"
)

// member is a second logged in user with an own workspace and a session cookie.
type member struct {
	e    *env
	user store.User
	c    *http.Client
	st   *store.Store
}

// newMember makes a user at the database and gives it a session, as the login does.
func (e *env) newMember(subject string) *member {
	e.t.Helper()
	ctx := context.Background()
	u, err := e.db.LoginUser(ctx, store.Identity{Kind: store.UserOIDC, Issuer: "https://issuer.example", Subject: subject, DisplayName: "User " + subject}, time.Now())
	if err != nil {
		e.t.Fatal(err)
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		e.t.Fatal(err)
	}
	id := base64.RawURLEncoding.EncodeToString(raw)
	sum := sha256.Sum256([]byte(id))
	if err := e.db.CreateSession(ctx, u.ID, sum[:], time.Now().Add(time.Hour)); err != nil {
		e.t.Fatal(err)
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		e.t.Fatal(err)
	}
	base, err := url.Parse(e.url)
	if err != nil {
		e.t.Fatal(err)
	}
	jar.SetCookies(base, []*http.Cookie{{Name: "argus_session", Value: id, Path: "/"}})
	return &member{e: e, user: u, c: &http.Client{Jar: jar}, st: e.db.Workspace(u.WorkspaceID)}
}

func (m *member) api(method, path string, body, out any) int {
	m.e.t.Helper()
	return m.e.call(m.c, method, path, body, out, func(r *http.Request, _ []byte) { r.Header.Set("X-Argus-CSRF", "1") })
}

func (m *member) must(want int, method, path string, body, out any) {
	m.e.t.Helper()
	if got := m.api(method, path, body, out); got != want {
		m.e.t.Fatalf("%s %s = %d, want %d", method, path, got, want)
	}
}

// setup completes the profile and the token of the member.
func (m *member) setup(name, email, token string) {
	m.e.t.Helper()
	m.must(http.StatusOK, http.MethodPut, "/api/v1/profile", api.ProfileUpdate{GitName: name, GitEmail: email}, nil)
	m.must(http.StatusOK, http.MethodPut, "/api/v1/profile/token", api.TokenUpload{Token: token}, nil)
}

func TestProfileStoresNameAndEmailWithTheRulesOfACommit(t *testing.T) {
	e := newEnv(t)
	m := e.newMember("new")
	var p api.Profile
	m.must(http.StatusOK, http.MethodGet, "/api/v1/profile", nil, &p)
	if p.GitName != "" || p.GitEmail != "" || p.Token != nil {
		t.Fatalf("a new profile = %+v", p)
	}
	m.must(http.StatusOK, http.MethodPut, "/api/v1/profile", api.ProfileUpdate{GitName: "  Ada Lovelace ", GitEmail: "ada@example.com"}, &p)
	if p.GitName != "Ada Lovelace" || p.GitEmail != "ada@example.com" {
		t.Fatalf("profile = %+v", p)
	}
	for name, bad := range map[string]api.ProfileUpdate{
		"no name":       {GitEmail: "ada@example.com"},
		"no email":      {GitName: "Ada"},
		"bad email":     {GitName: "Ada", GitEmail: "example.com"},
		"line break":    {GitName: "Ada\nSigned-off-by: X <x@y.z>", GitEmail: "ada@example.com"},
		"angle bracket": {GitName: "Ada <a@b.c>", GitEmail: "ada@example.com"},
	} {
		if status := m.api(http.MethodPut, "/api/v1/profile", bad, nil); status != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", name, status)
		}
	}
	m.must(http.StatusOK, http.MethodGet, "/api/v1/profile", nil, &p)
	if p.GitName != "Ada Lovelace" {
		t.Fatalf("a refused update changed the profile: %+v", p)
	}
}

func TestStoringATokenChecksItAtGitHubAndNeverReturnsIt(t *testing.T) {
	e := newEnv(t)
	m := e.newMember("tok")
	secret := "ghp_fake_secret_value_1234567890"
	e.inspectInfo = github.TokenInfo{Login: "ada", ID: 7, Kind: github.TokenClassic, Scopes: []string{"repo", "read:org"}, Repositories: 12, Truncated: true}

	var raw []byte
	var p api.Profile
	m.must(http.StatusOK, http.MethodPut, "/api/v1/profile/token", api.TokenUpload{Token: " " + secret + "\n"}, &p)
	if p.Token == nil || p.Token.Kind != "classic" || p.Token.Login != "ada" || p.Token.Repositories != 12 ||
		!p.Token.RepositoriesTruncated || len(p.Token.Scopes) != 2 || p.Token.VerifiedAt.IsZero() {
		t.Fatalf("token info = %+v", p.Token)
	}
	if got := e.inspected[len(e.inspected)-1]; got != secret {
		t.Fatalf("GitHub was asked about %q", got)
	}
	// No answer of the API holds the token.
	for _, path := range []string{"/api/v1/profile", "/api/v1/me"} {
		req, err := http.NewRequest(http.MethodGet, e.url+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := m.c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		buf := new(bytes.Buffer)
		_, _ = buf.ReadFrom(resp.Body)
		_ = resp.Body.Close()
		raw = buf.Bytes()
		if bytes.Contains(raw, []byte(secret)) || bytes.Contains(raw, []byte("fake_secret")) {
			t.Fatalf("%s holds the token: %s", path, raw)
		}
	}
	// The vault holds it, sealed.
	if got, err := m.st.Token(context.Background()); err != nil || got != secret {
		t.Fatalf("vault token = %q, %v", got, err)
	}
	var sealed []byte
	if err := e.pool.QueryRow(context.Background(), `SELECT sealed FROM user_token WHERE user_id = $1`, m.user.ID).Scan(&sealed); err != nil || bytes.Contains(sealed, []byte(secret)) {
		t.Fatalf("the token is stored in clear: %v", err)
	}

	// A fine-grained token has no scopes.
	e.inspectInfo = github.TokenInfo{Login: "ada", ID: 7, Kind: github.TokenFineGrained, Repositories: 1}
	m.must(http.StatusOK, http.MethodPut, "/api/v1/profile/token", api.TokenUpload{Token: "github_pat_fake_value"}, &p)
	if p.Token.Kind != "fine_grained" || len(p.Token.Scopes) != 0 || p.Token.Scopes == nil {
		t.Fatalf("fine-grained token info = %+v", p.Token)
	}
}

func TestATokenThatGitHubRejectsIsNotStored(t *testing.T) {
	e := newEnv(t)
	m := e.newMember("rej")
	m.setup("Ada", "ada@example.com", "ghp_fake_first")

	e.inspectErr = fmt.Errorf("github: GET /user: status 401: %w", github.ErrUnauthorized)
	req := func() int {
		return m.api(http.MethodPut, "/api/v1/profile/token", api.TokenUpload{Token: "ghp_fake_second"}, nil)
	}
	if status := req(); status != http.StatusUnprocessableEntity {
		t.Fatalf("rejected token: status %d", status)
	}
	if got, err := m.st.Token(context.Background()); err != nil || got != "ghp_fake_first" {
		t.Fatalf("the old token is %q, %v: a rejected token replaced it", got, err)
	}

	// GitHub that fails is no verdict about the token. Nothing is stored either.
	e.inspectErr = errors.New("connection reset")
	if status := req(); status != http.StatusBadGateway {
		t.Fatalf("GitHub down: status %d", status)
	}
	if got, _ := m.st.Token(context.Background()); got != "ghp_fake_first" {
		t.Fatalf("the old token is %q", got)
	}

	// A text that is no token never reaches GitHub.
	e.inspectErr = nil
	n := len(e.inspected)
	for name, bad := range map[string]string{"empty": "  ", "inner space": "ghp_a b", "newline": "ghp_a\nb", "umlaut": "ghp_ä", "long": strings.Repeat("a", 300)} {
		if status := m.api(http.MethodPut, "/api/v1/profile/token", api.TokenUpload{Token: bad}, nil); status != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", name, status)
		}
	}
	if len(e.inspected) != n {
		t.Error("a malformed token was sent to GitHub")
	}
}

func TestTheSetupGateBlocksRepositoriesAndWorkItemsOnly(t *testing.T) {
	e := newEnv(t)
	m := e.newMember("gate")
	var me api.Me
	m.must(http.StatusOK, http.MethodGet, "/api/v1/me", nil, &me)
	if me.SetupComplete || me.AccountState != "active" || me.Kind != "oidc" {
		t.Fatalf("me = %+v", me)
	}
	blocked := func(step string) {
		t.Helper()
		for path, body := range map[string]any{
			"/api/v1/repositories": api.NewRepository{Name: "acme/app"},
			"/api/v1/work-items":   api.NewWorkItem{Title: "A thing", RepositoryID: "x"},
		} {
			resp, err := m.c.Do(mustRequest(t, e.url+path, body))
			if err != nil {
				t.Fatal(err)
			}
			buf := new(bytes.Buffer)
			_, _ = buf.ReadFrom(resp.Body)
			_ = resp.Body.Close()
			// The refusal carries a message key for the web app.
			if resp.StatusCode != http.StatusConflict || !bytes.Contains(buf.Bytes(), []byte(`"err.setupIncomplete"`)) {
				t.Fatalf("%s: %s = %d %s, want 409 with the key err.setupIncomplete", step, path, resp.StatusCode, buf)
			}
		}
	}
	blocked("nothing")
	m.must(http.StatusOK, http.MethodPut, "/api/v1/profile", api.ProfileUpdate{GitName: "Ada", GitEmail: "ada@example.com"}, nil)
	blocked("identity only")
	m.must(http.StatusOK, http.MethodPut, "/api/v1/profile/token", api.TokenUpload{Token: "ghp_fake"}, nil)
	m.must(http.StatusOK, http.MethodGet, "/api/v1/me", nil, &me)
	if !me.SetupComplete {
		t.Fatalf("me after the setup = %+v", me)
	}
	var repo api.Repository
	m.must(http.StatusOK, http.MethodPost, "/api/v1/repositories", api.NewRepository{Name: "acme/app"}, &repo)
	m.must(http.StatusOK, http.MethodPost, "/api/v1/work-items", api.NewWorkItem{Title: "A thing", RepositoryID: repo.ID}, nil)

	// Removing the token closes the gate again.
	m.must(http.StatusOK, http.MethodDelete, "/api/v1/profile/token", nil, nil)
	if status := m.api(http.MethodPost, "/api/v1/repositories", api.NewRepository{Name: "acme/other"}, nil); status != http.StatusConflict {
		t.Fatalf("after the token was removed: %d", status)
	}
}

func mustRequest(t *testing.T, target string, body any) *http.Request {
	t.Helper()
	raw := new(bytes.Buffer)
	if err := json.NewEncoder(raw).Encode(body); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, target, raw)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Argus-CSRF", "1")
	return req
}

func TestDevicesEnrolBeforeTheSetup(t *testing.T) {
	e := newEnv(t)
	m := e.newMember("dev")
	var token api.EnrolmentToken
	m.must(http.StatusOK, http.MethodPost, "/api/v1/enrolment-tokens", nil, &token)
	if token.Token == "" {
		t.Fatal("no enrolment token")
	}
	var devices []api.Device
	m.must(http.StatusOK, http.MethodGet, "/api/v1/devices", nil, &devices)
}

func TestTwoUsersNeverSeeEachOthersData(t *testing.T) {
	e := newEnv(t)
	a := e.newMember("a")
	b := e.newMember("b")
	a.setup("Ada Alpha", "ada@example.com", "ghp_fake_alpha")
	b.setup("Bob Beta", "bob@example.com", "ghp_fake_beta")

	var repoA api.Repository
	a.must(http.StatusOK, http.MethodPost, "/api/v1/repositories", api.NewRepository{Name: "acme/alpha"}, &repoA)
	var itemA api.WorkItem
	a.must(http.StatusOK, http.MethodPost, "/api/v1/work-items", api.NewWorkItem{Title: "Alpha work", RepositoryID: repoA.ID}, &itemA)
	var tokenA api.EnrolmentToken
	a.must(http.StatusOK, http.MethodPost, "/api/v1/enrolment-tokens", nil, &tokenA)

	// What B reads is empty or not found. What B changes does not touch A.
	var repos []api.Repository
	b.must(http.StatusOK, http.MethodGet, "/api/v1/repositories", nil, &repos)
	var items []api.WorkItem
	b.must(http.StatusOK, http.MethodGet, "/api/v1/work-items?state=all", nil, &items)
	var cards []api.Card
	b.must(http.StatusOK, http.MethodGet, "/api/v1/cards?state=all", nil, &cards)
	if len(repos) != 0 || len(items) != 0 || len(cards) != 0 {
		t.Fatalf("B sees %d repositories, %d work items, %d cards of A", len(repos), len(items), len(cards))
	}
	b.must(http.StatusNotFound, http.MethodGet, "/api/v1/work-items/"+itemA.ID, nil, nil)
	b.must(http.StatusNotFound, http.MethodPost, "/api/v1/work-items/"+itemA.ID+"/cancel", nil, nil)
	b.must(http.StatusNotFound, http.MethodGet, "/api/v1/repositories/"+repoA.ID+"/concept", nil, nil)
	b.must(http.StatusNotFound, http.MethodDelete, "/api/v1/repositories/"+repoA.ID, nil, nil)
	if status := b.api(http.MethodPost, "/api/v1/work-items", api.NewWorkItem{Title: "Crossed", RepositoryID: repoA.ID}, nil); status < 400 {
		t.Fatalf("B created a work item in the repository of A: %d", status)
	}

	// The profiles and the tokens are separate.
	var pa, pb api.Profile
	a.must(http.StatusOK, http.MethodGet, "/api/v1/profile", nil, &pa)
	b.must(http.StatusOK, http.MethodGet, "/api/v1/profile", nil, &pb)
	if pa.GitName != "Ada Alpha" || pb.GitName != "Bob Beta" || pa.Token == nil || pb.Token == nil {
		t.Fatalf("profiles = %+v and %+v", pa, pb)
	}
	if got, err := b.st.Token(context.Background()); err != nil || got != "ghp_fake_beta" {
		t.Fatalf("token of B = %q, %v", got, err)
	}
	// The commits of each user carry the own identity.
	wa, err := e.srv.wsOf(context.Background(), a.user.WorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	wb, err := e.srv.wsOf(context.Background(), b.user.WorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	var repoB api.Repository
	b.must(http.StatusOK, http.MethodPost, "/api/v1/repositories", api.NewRepository{Name: "acme/beta"}, &repoB)
	ida, err := wa.identityOf(context.Background(), repoA.ID)
	if err != nil {
		t.Fatal(err)
	}
	idb, err := wb.identityOf(context.Background(), repoB.ID)
	if err != nil {
		t.Fatal(err)
	}
	if ida != (api.GitIdentity{Name: "Ada Alpha", Email: "ada@example.com"}) ||
		idb != (api.GitIdentity{Name: "Bob Beta", Email: "bob@example.com"}) {
		t.Fatalf("identities = %+v and %+v", ida, idb)
	}
	// A repository of the other user is no repository of this workspace.
	if _, err := wb.identityOf(context.Background(), repoA.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("identity of a foreign repository: %v", err)
	}
	// The enrolment token of A enrols a device in A only.
	devA, devB := new([]api.Device), new([]api.Device)
	a.must(http.StatusOK, http.MethodGet, "/api/v1/devices", nil, devA)
	b.must(http.StatusOK, http.MethodGet, "/api/v1/devices", nil, devB)
	if len(*devB) != 0 {
		t.Fatalf("B sees devices of A: %+v", *devB)
	}
}

func TestARemovedUserLosesAccessAtOnce(t *testing.T) {
	e := newEnv(t)
	m := e.newMember("gone")
	m.must(http.StatusOK, http.MethodGet, "/api/v1/me", nil, nil)
	if err := e.db.RemoveUser(context.Background(), m.user.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	m.must(http.StatusUnauthorized, http.MethodGet, "/api/v1/me", nil, nil)
}

func TestARejectedTokenPutsTheWorkspaceInReauthAndAStoredOneRecovers(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	dev := e.enrol("mac")
	item := e.newItem("Needs GitHub")
	job := e.job(dev)
	e.implemented(dev, job, sha1)
	e.state(item.ID, "waiting_ci", "precheck")

	// GitHub answers 401 during the loop.
	e.gh.set(func(f *fakeGitHub) {
		f.prErr = fmt.Errorf("github: GET /pulls/1: status 401: %w", github.ErrUnauthorized)
	})
	e.tick()
	w, err := e.db.GetWorkspace(ctx, e.store.WorkspaceID())
	if err != nil || w.State != store.WorkspaceReauth {
		t.Fatalf("workspace = %+v, %v, want state reauth", w, err)
	}
	var me api.Me
	e.must(http.StatusOK, http.MethodGet, "/api/v1/me", nil, &me)
	if me.AccountState != "reauth" || !me.SetupComplete {
		t.Fatalf("me = %+v", me)
	}
	// The loop skips the workspace and no job goes out.
	run, err := e.store.CreateRun(ctx, e.newItem("Second").ID, core.StepImplement, dev.id, "", time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	e.tick()
	if got, err := e.store.GetRun(ctx, run.ID); err != nil || got.Status != store.RunRunning {
		t.Fatalf("a workspace in reauth got a pass of the loop: %+v, %v", got, err)
	}
	e.noJob(dev)

	// A token that works sets it active again. The loop runs again.
	e.gh.set(func(f *fakeGitHub) { f.prErr = nil })
	e.must(http.StatusOK, http.MethodPut, "/api/v1/profile/token", api.TokenUpload{Token: "ghp_fake_renewed"}, nil)
	e.must(http.StatusOK, http.MethodGet, "/api/v1/me", nil, &me)
	if me.AccountState != "active" {
		t.Fatalf("me after the new token = %+v", me)
	}
	e.tick()
	if got, err := e.store.GetRun(ctx, run.ID); err != nil || got.Status != store.RunLost {
		t.Fatalf("the active workspace got no pass: %+v, %v", got, err)
	}
}

func TestAnyGitHubCallThatIsRejectedMarksTheWorkspace(t *testing.T) {
	e := newEnv(t)
	e.gh.listErr = fmt.Errorf("list repositories: %w", github.ErrUnauthorized)
	e.must(http.StatusBadGateway, http.MethodGet, "/api/v1/github/repositories", nil, nil)
	w, err := e.db.GetWorkspace(context.Background(), e.store.WorkspaceID())
	if err != nil || w.State != store.WorkspaceReauth {
		t.Fatalf("workspace = %+v, %v", w, err)
	}
}

func TestRemovingTheTokenMakesTheWorkspaceWaitAndASuspendedOneStaysSuspended(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.must(http.StatusOK, http.MethodDelete, "/api/v1/profile/token", nil, nil)
	var me api.Me
	e.must(http.StatusOK, http.MethodGet, "/api/v1/me", nil, &me)
	if me.SetupComplete || me.AccountState != "reauth" {
		t.Fatalf("me = %+v", me)
	}
	// A suspended workspace is not woken by a token.
	if err := e.db.SetWorkspaceState(ctx, e.store.WorkspaceID(), store.WorkspaceSuspended, "switched off"); err != nil {
		t.Fatal(err)
	}
	e.must(http.StatusOK, http.MethodPut, "/api/v1/profile/token", api.TokenUpload{Token: "ghp_fake_again"}, nil)
	if w, _ := e.db.GetWorkspace(ctx, e.store.WorkspaceID()); w.State != store.WorkspaceSuspended {
		t.Fatalf("state = %s", w.State)
	}
}

func TestAWorkspaceWithoutATokenFailsEveryGitHubCallClearly(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	m := e.newMember("plain")
	var tokens []string
	srv := New(Config{PublicURL: "https://argus.example"}, Deps{DB: e.db, Now: e.clock.Now,
		NewGitHub: func(token string) (GitHub, error) { tokens = append(tokens, token); return e.gh, nil }})

	w, err := srv.wsOf(ctx, m.user.WorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.gh.ListRepositories(ctx); !errors.Is(err, ErrNoGitHubToken) {
		t.Fatalf("without a token: %v", err)
	}
	if _, err := w.gh.RepoToken(ctx, "acme/app", true); !errors.Is(err, ErrNoGitHubToken) {
		t.Fatalf("RepoToken without a token: %v", err)
	}
	// With a token the client of that token is used, and only that token.
	if err := m.st.SaveToken(ctx, "ghp_fake_for_client", store.TokenRecord{Kind: "classic", GitHubLogin: "x", GitHubID: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.wsOf(ctx, m.user.WorkspaceID); err != nil {
		t.Fatal(err)
	}
	if len(tokens) != 1 || tokens[0] != "ghp_fake_for_client" {
		t.Fatalf("tokens given to the client factory = %v", tokens)
	}
	// A token that no key opens counts as missing: the user stores a new one.
	other, err := secretbox.New(bytes.Repeat([]byte{9}, 32))
	if err != nil {
		t.Fatal(err)
	}
	e.db.SetVault(other)
	t.Cleanup(func() { e.db.SetVault(nil) })
	w, err = srv.wsOf(ctx, m.user.WorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.gh.ListRepositories(ctx); !errors.Is(err, ErrNoGitHubToken) {
		t.Fatalf("with a token no key opens: %v", err)
	}
}
