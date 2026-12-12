// Package server is the Argus server: the owner API, the runner protocol, the reconcile
// loop that drives work items through CI, pre-checks and merge, and the briefs. It serves
// no web app: that is its own image behind the same origin.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/ghoauth"
	"github.com/ostendorf-cloud/argus/internal/github"
	"github.com/ostendorf-cloud/argus/internal/store"
	"github.com/ostendorf-cloud/argus/internal/webpush"
)

// DefaultLocale is the locale of the web app when the configuration names none.
const DefaultLocale = "en-US"

// maxBody is the largest request body the server reads.
const maxBody = 1 << 20

// GitHub is what the server needs from GitHub. *github.Client implements it.
// repo is always "owner/repo".
type GitHub interface {
	RepoToken(ctx context.Context, repo string, write bool) (github.Token, error)
	FindPR(ctx context.Context, repo, branch string) (github.PR, bool, error)
	// FindForkPR finds the open pull request of repo whose head is branch of the fork.
	FindForkPR(ctx context.Context, repo, fork, branch string) (github.PR, bool, error)
	CreateDraftPR(ctx context.Context, repo, head, base, title, body string) (github.PR, error)
	// CompareDiff, CompareCommits and CompareStatus read a branch against a base without a
	// pull request. A comparison across a fork names both sides as "owner:branch".
	CompareDiff(ctx context.Context, repo, base, head string) (string, error)
	CompareCommits(ctx context.Context, repo, base, head string) ([]github.Commit, error)
	CompareStatus(ctx context.Context, repo, base, head string) (string, error)
	// HasMergedPR reports whether repo has a merged pull request from branch of headRepo.
	HasMergedPR(ctx context.Context, repo, headRepo, branch string) (bool, error)
	GetPR(ctx context.Context, repo string, number int) (github.PR, error)
	Diff(ctx context.Context, repo string, number int) (string, error)
	CI(ctx context.Context, repo, sha string) (github.CIResult, error)
	RerunFailed(ctx context.Context, repo, sha string) error
	MarkReady(ctx context.Context, repo string, number int) error
	Commits(ctx context.Context, repo string, number int) ([]github.Commit, error)
	Merge(ctx context.Context, repo string, number int, sha, title, message string) error
	ListRepositories(ctx context.Context) (github.RepoList, error)
	ClosePR(ctx context.Context, repo string, number int) error
	CommentPR(ctx context.Context, repo string, number int, body string) error
	DeleteBranch(ctx context.Context, repo, branch string) error
	BranchExists(ctx context.Context, repo, branch string) (bool, error)
	// Repo, Tags, BranchHead and Tarball read the configuration repository.
	Repo(ctx context.Context, repo string) (github.RepoInfo, error)
	Tags(ctx context.Context, repo, etag string) (github.TagList, error)
	BranchHead(ctx context.Context, repo, branch string) (string, error)
	Tarball(ctx context.Context, repo, sha string, limit int64) (io.ReadCloser, error)
	// Tree and Blob read the files of a target repository for its knowledge index.
	Tree(ctx context.Context, repo, ref, etag string) (github.TreeResult, error)
	Blob(ctx context.Context, repo, sha string, limit int64) ([]byte, error)
	CreateHook(ctx context.Context, repo, hookURL, secret string) (int64, error)
	DeleteHook(ctx context.Context, repo string, hookID int64) error
	// ListIssues and GetIssue read the issues the intake of GitHub issues takes. Both only read.
	ListIssues(ctx context.Context, repo, label string, since time.Time, page, perPage int) ([]github.Issue, error)
	GetIssue(ctx context.Context, repo string, number int) (github.Issue, error)
}

// Pusher sends one web push message. It returns webpush.ErrGone for a dead subscription.
type Pusher interface {
	Send(ctx context.Context, sub webpush.Subscription, payload []byte) error
}

// Auth is the owner login. *auth.Auth implements it.
type Auth interface {
	Register(mux *http.ServeMux)
	Require(next http.Handler) http.Handler
}

// Config holds the settings of the server.
type Config struct {
	// PublicURL is the external root of the server, without a trailing slash.
	PublicURL string
	// Tick is the pause between two passes of the reconcile loop.
	Tick time.Duration
	// Lease is how long a run lives without a heartbeat.
	Lease time.Duration
	// MaxWallTime is the wall time limit of one session.
	MaxWallTime time.Duration
	// CIGrace is how long a commit may have no check at all before CI counts as unavailable.
	CIGrace time.Duration
	// PushPublicKey is the VAPID public key, base64url without padding.
	PushPublicKey string
	// DefaultLocale is the locale the web app falls back to. It must pass ValidLocale.
	// Empty means "en-US".
	DefaultLocale string
	// Version is the release of this server, shown beside the protocol. Empty means unknown.
	Version string
	// WebhookURL is the base URL GitHub can reach, without a trailing slash. Empty turns the
	// webhooks off: the receiver does not exist and the web app hides the option. It is not the
	// public URL, which may be reachable from the browsers of the users only.
	WebhookURL string
	// HookedPoll is how often a waiting item of a repository with a working webhook is polled
	// when no event pokes it. Zero means DefaultHookedPoll.
	HookedPoll time.Duration
	// HSTS sends Strict-Transport-Security on every answer. Without it the header goes only on a
	// request that came over TLS, which a server behind an ingress never sees.
	HSTS bool
}

// Deps are the collaborators of the server.
type Deps struct {
	// DB is the database. The server binds a store to a workspace for every request and
	// every pass of the loop, and holds none itself.
	DB *store.DB
	// NewGitHub makes the GitHub client of one token. The server reads the token of a workspace
	// from the vault and asks NewGitHub for the client, so every call to GitHub runs in the
	// name of the user of the workspace. Nil means github.New with the default HTTP client.
	NewGitHub func(token string) (GitHub, error)
	// InspectToken asks GitHub what a token is before it is stored: GET /user, the scopes and
	// the reachable repositories. Nil means a client made like NewGitHub does.
	InspectToken func(ctx context.Context, token string) (github.TokenInfo, error)
	// GitHubFor overrides the GitHub client of a workspace. Tests use it. Nil means the client
	// of the token in the vault. It returns ErrNoGitHubToken for a workspace without a token.
	GitHubFor func(ctx context.Context, workspaceID string) (GitHub, error)
	// Freshen refreshes the OAuth token of the workspace when it is about to expire, see
	// ghoauth.Tokens.Fresh. It runs before the GitHub client of a workspace is made. A
	// temporary error is logged and the old token is used. Nil means no token expires.
	Freshen func(ctx context.Context, workspaceID string) error
	// CheckAllowlist checks the allowlist for the users whose check is due, see
	// ghoauth.Tokens.CheckDue. The loop calls it on every pass. Nil means no allowlist.
	CheckAllowlist func(ctx context.Context) error
	// AccountEmails lists the verified email addresses of the GitHub account of a token. Nil
	// means Sign in with GitHub is not configured.
	AccountEmails func(ctx context.Context, token string) ([]ghoauth.Email, error)
	// AccountSigningKeys lists the signing keys of the GitHub account of a token, and
	// AddSigningKey registers one. Nil means Sign in with GitHub is not configured.
	AccountSigningKeys func(ctx context.Context, token string) ([]ghoauth.SigningKey, error)
	AddSigningKey      func(ctx context.Context, token, title, key string) error
	Push               Pusher
	Auth               Auth
	// Now is the clock. Nil means time.Now.
	Now func() time.Time
	// Log nil means slog.Default.
	Log *slog.Logger
	// Metrics collects the counters. Nil means a new set. The caller passes one to count the
	// calls to GitHub, which happen in its HTTP client.
	Metrics *Metrics
}

// Server holds the HTTP handlers and the reconcile loop. It keeps no store: the work of one
// workspace goes through a wsCtx, see workspace.go.
type Server struct {
	cfg         Config
	db          *store.DB
	githubFor   func(ctx context.Context, workspaceID string) (GitHub, error)
	inspect     func(ctx context.Context, token string) (github.TokenInfo, error)
	freshen     func(ctx context.Context, workspaceID string) error
	checkList   func(ctx context.Context) error
	emails      func(ctx context.Context, token string) ([]ghoauth.Email, error)
	signingKeys func(ctx context.Context, token string) ([]ghoauth.SigningKey, error)
	addKey      func(ctx context.Context, token, title, key string) error
	push        Pusher
	auth        Auth
	now         func() time.Time
	log         *slog.Logger
	metrics     *Metrics
	// replays remembers the signatures of the runner requests the server accepted.
	replays replayGuard
	// hookRate counts the deliveries per hook key.
	hookRate hookLimiter
	// intakeRate counts the requests per api source, with the limit of the hook keys.
	intakeRate hookLimiter
	// intakeFails counts the failed key checks per remote address, with its own small limit.
	intakeFails hookLimiter
	// background tracks the web push deliveries, which outlive their request.
	background sync.WaitGroup

	// lastPurge is the time of the last deletion of expired login sessions.
	purgeMu   sync.Mutex
	lastPurge time.Time

	// memories holds what the server keeps in memory for each workspace.
	memoriesMu sync.Mutex
	memories   map[string]*wsMemory

	// runCtx is the context of Run while it runs, and wakers tracks the goroutines that serve
	// the wakes of the workspaces, see handoff.go.
	runMu    sync.Mutex
	runCtx   context.Context
	wakeStop chan struct{}
	wakers   sync.WaitGroup
	// wokenPasses counts the passes a wake started.
	wokenPasses atomic.Int64
	// pollStop closes when the loop stops: every long poll ends then and none waits any more.
	// pollsEnded says it is closed. Both belong to runMu.
	pollStop   chan struct{}
	pollsEnded bool
	// waitingPolls counts the long polls that wait now, over all workspaces.
	waitingPolls atomic.Int64
}

// wsMemory is what the server keeps in memory for one workspace. A restart that empties it
// costs one more pass of the loop and one more call to GitHub. The locks are per workspace,
// as the devices, the work items and the GitHub client of two workspaces never meet.
type wsMemory struct {
	// handoff holds the wake of the loop, the reservations of an assignment and the poll hint.
	handoff
	// assignMu serialises the assignment of work items to the devices of the workspace.
	assignMu sync.Mutex
	// afterAssign runs between the decision of the scheduler and the read of the profile. Tests
	// use it to change the profile in that window. Nil in production.
	afterAssign func()
	// reachable caches the list of the repositories GitHub offers for a short time.
	reachable reachableCache
	// learningTries counts the failed starts of a learnings step by work item, see
	// assignLearning. The assignment lock guards it. A restart of the server clears it.
	learningTries map[string]learningTry
	// configSyncStart is the start of the check of the configuration repository that runs now,
	// in Unix nanoseconds of the wall clock, and 0 while none runs. It is a flag and no lock:
	// nothing waits on it, a second check simply does not start. A check that runs longer than
	// configSyncStuck is given up, see beginConfigSync.
	configSyncStart atomic.Int64
	// repoSweeping is set while the background pass over the repositories that are due runs.
	// repoBusy holds the repositories whose index is being read now. Both are flags: nothing
	// waits on them, and nothing holds repoMu while GitHub is called.
	repoSweeping atomic.Bool
	// intakePolling is set while the poll of the GitHub issues of the workspace runs.
	intakePolling atomic.Bool
	repoMu        sync.Mutex
	repoBusy      map[string]bool
	// upstreamAt maps a work item that waits for its branch to land upstream to the time of its
	// last check. A check runs in the background, so the map has its own lock.
	upstreamMu sync.Mutex
	upstreamAt map[string]time.Time
	// The rest is the memory of the reconcile loop. Only the pass of the workspace touches it.
	// greenSeen maps a work item to the head commit CI was green for in the pass before.
	greenSeen map[string]string
	// failingSince maps a work item to the time its GitHub calls started to fail.
	failingSince map[string]time.Time
	// lastObserved maps a waiting work item to the time its last pass began.
	lastObserved map[string]time.Time
	// pokes holds the work items a webhook event marked as due. The receiver writes it and the
	// loop reads it, so it has its own lock.
	pokeMu sync.Mutex
	pokes  map[string]bool
	// conceptCursor is where the next pass over the pending concept reads starts in the list.
	// A read that times out never stamps its repository, so the order of the store alone could
	// keep one repository first for good. Device polls call the read at the same time, so
	// conceptMu guards the cursor.
	conceptMu     sync.Mutex
	conceptCursor int
	// pipelineBlobs holds what the last read of the default branch found for each pending
	// pipeline file, by repository and path. The assignment compares against it and calls no
	// GitHub. pipelineCursor is the cursor of the passes over the files. pipelineMu guards both.
	pipelineMu     sync.Mutex
	pipelineBlobs  map[string]pipelineBlobRead
	pipelineCursor int
	// pipelineHeld maps a work item whose pipeline file has no read to the time it was first held
	// back. The same lock guards it.
	pipelineHeld map[string]time.Time
	// releases counts the releases of a step in a row by work item and step, see countRelease.
	releaseMu sync.Mutex
	releases  map[string]releaseNote
}

// releaseNote is the count of the releases of one step and the time of the last one.
type releaseNote struct {
	n  int
	at time.Time
}

// pipelineBlobRead is the blob of a pipeline file at the head of the default branch, empty when
// the file does not exist there, and when it was read.
type pipelineBlobRead struct {
	blob string
	at   time.Time
}

// nextConceptReads picks the repositories of this pass and moves the cursor on.
func (m *wsMemory) nextConceptReads(ids []string, n int) []string {
	m.conceptMu.Lock()
	defer m.conceptMu.Unlock()
	var pick []string
	pick, m.conceptCursor = rotatePick(ids, m.conceptCursor, n)
	return pick
}

// rotatePick returns up to n of ids, starting at the cursor and wrapping around, and the cursor
// for the next pass. Every id comes up once in len(ids)/n passes whatever the reads did.
func rotatePick[T any](ids []T, cursor, n int) ([]T, int) {
	if len(ids) == 0 || n <= 0 {
		return nil, 0
	}
	start := cursor % len(ids)
	if start < 0 {
		start = 0
	}
	if n > len(ids) {
		n = len(ids)
	}
	out := make([]T, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, ids[(start+i)%len(ids)])
	}
	return out, (start + n) % len(ids)
}

// memoryOf returns the memory of a workspace and makes it on first use.
func (s *Server) memoryOf(workspaceID string) *wsMemory {
	s.memoriesMu.Lock()
	defer s.memoriesMu.Unlock()
	m, ok := s.memories[workspaceID]
	if !ok {
		m = &wsMemory{handoff: newHandoff(), repoBusy: map[string]bool{}, upstreamAt: map[string]time.Time{}, greenSeen: map[string]string{}, failingSince: map[string]time.Time{},
			lastObserved: map[string]time.Time{}, pokes: map[string]bool{}}
		s.memories[workspaceID] = m
	}
	return m
}

// Wait blocks until every background delivery has ended. Call it after the HTTP server
// and the loop have stopped.
func (s *Server) Wait() { s.background.Wait() }

// New returns a server. It starts nothing: serve Handler and call Run.
func New(cfg Config, d Deps) *Server {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	cfg.PublicURL = strings.TrimRight(cfg.PublicURL, "/")
	cfg.WebhookURL = strings.TrimRight(cfg.WebhookURL, "/")
	if cfg.DefaultLocale == "" {
		cfg.DefaultLocale = DefaultLocale
	}
	if d.NewGitHub == nil {
		d.NewGitHub = func(token string) (GitHub, error) {
			c, err := github.New(github.Config{Token: token}, nil)
			if err != nil {
				return nil, err
			}
			return c, nil
		}
	}
	if d.InspectToken == nil {
		d.InspectToken = func(ctx context.Context, token string) (github.TokenInfo, error) {
			c, err := github.New(github.Config{Token: token}, nil)
			if err != nil {
				return github.TokenInfo{}, err
			}
			return c.Inspect(ctx)
		}
	}
	if d.GitHubFor == nil {
		db, newGitHub := d.DB, d.NewGitHub
		d.GitHubFor = func(ctx context.Context, workspaceID string) (GitHub, error) {
			token, err := db.Workspace(workspaceID).Token(ctx)
			if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrOpen) {
				// No token, or one no key opens. Either way the user stores a token.
				return nil, ErrNoGitHubToken
			}
			if err != nil {
				return nil, err
			}
			return newGitHub(token)
		}
	}
	if d.Metrics == nil {
		d.Metrics = NewMetrics(cfg.Version)
	}
	d.Metrics.db = d.DB
	d.Metrics.window = store.DefaultOnlineWindow
	if d.DB != nil && d.DB.OnlineWindow > 0 {
		d.Metrics.window = d.DB.OnlineWindow
	}
	return &Server{cfg: cfg, db: d.DB, githubFor: d.GitHubFor, inspect: d.InspectToken,
		freshen: d.Freshen, checkList: d.CheckAllowlist, emails: d.AccountEmails,
		signingKeys: d.AccountSigningKeys, addKey: d.AddSigningKey, push: d.Push,
		auth: d.Auth, now: d.Now, log: d.Log, metrics: d.Metrics, memories: map[string]*wsMemory{},
		pollStop: make(chan struct{}), intakeFails: hookLimiter{perMinute: intakeFailsPerMinute}}
}

// Handler returns the routes of the server.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok\n"))
	})
	s.auth.Register(mux)

	owner := http.NewServeMux()
	s.ownerRoutes(owner)
	owner.HandleFunc("/", notFound)
	// The owner mux sets the pattern on a copy of the request, so it reports the route for the metrics.
	ownerRoutes := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		owner.ServeHTTP(w, r)
		reportRoute(r)
	})
	mux.Handle("/api/v1/", s.auth.Require(s.inWorkspace(ownerRoutes)))
	// The one route under /api/v1 without a session. Its pattern is more specific than the
	// prefix above, so it wins for GET.
	mux.HandleFunc("GET /api/v1/config", s.publicConfig)
	// The route of an api intake source. The key of the source authenticates it, not a session.
	mux.HandleFunc("POST /api/v1/intake/{source}/items", s.receiveIntake)
	mux.HandleFunc("/api/", notFound)

	mux.HandleFunc("GET /runner/v1/version", s.serverVersion)
	mux.HandleFunc("POST /runner/v1/enrol", s.enrol)
	mux.HandleFunc("POST /runner/v1/poll", s.signed((*wsCtx).poll))
	mux.HandleFunc("POST /runner/v1/runs/{id}/heartbeat", s.signed((*wsCtx).heartbeat))
	mux.HandleFunc("POST /runner/v1/runs/{id}/token", s.signed((*wsCtx).token))
	mux.HandleFunc("POST /runner/v1/runs/{id}/finish", s.signed((*wsCtx).finish))
	mux.HandleFunc("POST /runner/v1/knowledge", s.signed((*wsCtx).knowledgeBundle))
	mux.HandleFunc("/runner/", notFound)

	// The receiver of the webhooks exists only when the installation is set up for it. GitHub
	// sends bodies up to 25 MB, so the receiver sets its own limit and the 1 MB cap below
	// does not cover it.
	if s.webhookEnabled() {
		mux.HandleFunc("POST "+hookPath+"{key}", s.receiveWebhook)
	}
	mux.HandleFunc("/webhooks/", notFound)

	// The web app is its own image. The server answers nothing else.
	mux.HandleFunc("/", notFound)
	limited := http.MaxBytesHandler(mux, maxBody)
	return s.middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/webhooks/") {
			mux.ServeHTTP(w, r)
			return
		}
		limited.ServeHTTP(w, r)
	}))
}

// localeTag is a language and a region in canonical case, such as "en-US".
var localeTag = regexp.MustCompile(`^[a-z]{2,3}-[A-Z]{2}$`)

// ValidLocale checks the default locale of the web app: a BCP 47 tag of a language and a
// region in canonical case.
func ValidLocale(tag string) error {
	if localeTag.MatchString(tag) {
		return nil
	}
	if regexp.MustCompile(`^[A-Za-z]{2,3}$`).MatchString(tag) {
		// No region is guessed from the language: "en" could be en-US or en-GB.
		return fmt.Errorf("the locale %q names no region, write language and region, for example \"de-DE\" or \"en-US\"", tag)
	}
	return fmt.Errorf("the locale %q is not a language and a region like \"en-US\"", tag)
}

// publicConfig answers what the web app needs before anyone is logged in.
func (s *Server) publicConfig(w http.ResponseWriter, _ *http.Request) {
	// The value changes with a deployment, so the browser asks again every time.
	w.Header().Set("Cache-Control", "no-cache")
	writeJSON(w, http.StatusOK, api.PublicConfig{DefaultLocale: s.cfg.DefaultLocale, Webhooks: s.webhookEnabled()})
}

// ---- helpers ------------------------------------------------------------------------

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// writeErrorMsg answers with the English text and the same sentence as a message key. The web
// app shows the message in its language and the text when it does not know the key.
func writeErrorMsg(w http.ResponseWriter, status int, text string, m core.Msg) {
	writeJSON(w, status, map[string]any{"error": text, "msg": m})
}

func notFound(w http.ResponseWriter, _ *http.Request) {
	writeError(w, http.StatusNotFound, "not found")
}

// bodyError answers a body that could not be read or parsed.
func bodyError(w http.ResponseWriter, err error) {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		writeError(w, http.StatusRequestEntityTooLarge, "request body is too large")
		return
	}
	writeError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
}

// decode reads the JSON body into v. It answers the request and returns false on an error.
// The size of a body is limited in one place: maxBody, applied to every route in Handler.
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		bodyError(w, err)
		return false
	}
	return true
}

// fail answers a store error. Anything unexpected is logged and hidden from the client.
func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not found")
	case errors.Is(err, store.ErrExists):
		writeError(w, http.StatusConflict, "already exists")
	default:
		// The route pattern, never the path: a path can hold the key of a webhook.
		s.log.ErrorContext(r.Context(), "request failed", "method", r.Method, "route", r.Pattern, "error", err)
		writeError(w, http.StatusInternalServerError, "internal error")
	}
}

// mapSlice converts a slice. The result is never nil, so it encodes as a JSON array.
func mapSlice[T, U any](in []T, f func(T) U) []U {
	out := make([]U, 0, len(in))
	for _, v := range in {
		out = append(out, f(v))
	}
	return out
}
