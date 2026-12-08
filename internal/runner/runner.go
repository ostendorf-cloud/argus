package runner

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
)

const (
	defaultPollWait   = 10 * time.Second
	maxPollBackoff    = 60 * time.Second
	inventoryInterval = 10 * time.Minute
	// protocolRefusedWait is how long the runner waits after the server refused its protocol.
	protocolRefusedWait = 5 * time.Minute
	finishAttempts      = 5
)

// sessionSettings is passed to every session with --settings. The sandbox decides about
// shell commands, and a push stays denied: only the runner holds a credential. The caches
// and the enrolment are denied twice, because sandbox paths bind shell commands and Read
// rules bind the file tools. A Read rule takes `//` for an absolute path. The credential
// file of the configuration directory is denied for reading and writing.
func (r *Runner) sessionSettings() string {
	type filesystem struct {
		DenyRead []string `json:"denyRead"`
	}
	type sandbox struct {
		Enabled                  bool       `json:"enabled"`
		FailIfUnavailable        bool       `json:"failIfUnavailable"`
		AutoAllowBashIfSandboxed bool       `json:"autoAllowBashIfSandboxed"`
		AllowUnsandboxedCommands bool       `json:"allowUnsandboxedCommands"`
		Filesystem               filesystem `json:"filesystem"`
	}
	type permissions struct {
		Deny []string `json:"deny"`
	}
	// A session needs its clone and `argus`, nothing else of the state directory.
	repos := filepath.Join(r.opts.Dir, "repos")
	key := filepath.Join(r.opts.Dir, keyFile)
	config := filepath.Join(r.opts.Dir, configFile)
	signing := filepath.Join(r.opts.Dir, signingKeyFile)
	rule := func(path string) string { return "Read(/" + filepath.ToSlash(path) + ")" }
	deny := []string{"Bash(git push *)", rule(repos + "/**"), rule(key), rule(config), rule(signing)}
	denyRead := []string{repos, key, config, signing}
	// A provided signing key file lies anywhere. It is denied by its own path and by the target
	// of a symlink, because a sandbox rule may match the resolved path.
	// The socket of a signing agent is denied the same way. A read rule is no proof that the
	// sandbox blocks connect() to a socket: the session also lacks the variable.
	for _, provided := range []string{ProvidedSigningKeyFile(), ProvidedAgentSocket()} {
		if provided == "" {
			continue
		}
		paths := []string{provided}
		if resolved, err := filepath.EvalSymlinks(provided); err == nil && resolved != provided {
			paths = append(paths, resolved)
		}
		for _, p := range paths {
			deny = append(deny, rule(p))
			denyRead = append(denyRead, p)
		}
	}
	// The login of the sessions lies in their configuration directory. The CLI reads it
	// itself, and these rules bind the tools of the session only. A rule names the directory
	// both as given and with its symlinks resolved. On macOS the login is in the keychain
	// and no rule here covers that.
	configDirs := []string{r.configDir}
	if resolved, err := filepath.EvalSymlinks(r.configDir); err == nil && resolved != r.configDir {
		configDirs = append(configDirs, resolved)
	}
	for _, dir := range configDirs {
		creds := filepath.Join(dir, credentialsFile)
		deny = append(deny, rule(creds), "Edit(/"+filepath.ToSlash(creds)+")")
		denyRead = append(denyRead, creds)
		// What a session wrote here would load in the next one: settings carry hooks.
		for _, name := range []string{"settings.json", "settings.local.json", "CLAUDE.md"} {
			deny = append(deny, "Edit(/"+filepath.ToSlash(filepath.Join(dir, name))+")")
		}
	}
	b, err := json.Marshal(struct {
		Permissions permissions `json:"permissions"`
		Sandbox     sandbox     `json:"sandbox"`
	}{
		permissions{Deny: deny},
		sandbox{Enabled: true, FailIfUnavailable: true, AutoAllowBashIfSandboxed: true,
			Filesystem: filesystem{DenyRead: denyRead}},
	})
	if err != nil {
		panic(err) // strings and booleans always marshal
	}
	return string(b)
}

// sessionEnvNames and sessionEnvPrefixes list what a session inherits from the runner.
// Everything else stays out: agent sockets, tokens and cloud credentials of the device.
// claude finds its login in its configuration directory, which is the directory of Argus
// and set by sessionEnv, never the one of the runner's own environment.
// ANTHROPIC_* and CLAUDE_CODE_OAUTH_TOKEN are credentials and are not passed on.
var (
	sessionEnvNames    = []string{"HOME", "PATH", "USER", "LOGNAME", "SHELL", "LANG", "TERM", "TMPDIR"}
	sessionEnvPrefixes = []string{"LC_", "XDG_", "MISE_"}
)

// sessionBaseEnv is the environment a session starts from.
func (r *Runner) sessionBaseEnv() []string { return sessionEnv(r.configDir, r.passEnv) }

// sessionEnv filters the environment of the runner down to what a session may see and sets
// CLAUDE_CONFIG_DIR to configDir. extra names more variables to keep.
func sessionEnv(configDir string, extra []string) []string {
	env := []string{}
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		keep := slices.Contains(sessionEnvNames, name) || slices.Contains(extra, name)
		for _, prefix := range sessionEnvPrefixes {
			// mise takes tokens for GitHub and other hosts from its own variables.
			keep = keep || strings.HasPrefix(name, prefix) && !strings.Contains(name, "TOKEN")
		}
		if keep {
			env = append(env, kv)
		}
	}
	return withConfigDir(env, configDir)
}

// Options configure a Runner.
type Options struct {
	// Dir is the state directory. It holds repos/, work/ and bin/.
	Dir    string
	Config Config
	Key    ed25519.PrivateKey
	// Version is reported in the inventory.
	Version string
	// ClaudePath and GitPath are the binaries. Empty means `claude` and `git` from PATH.
	ClaudePath string
	GitPath    string
	// SelfPath is the binary the session reaches as `argus`. Empty means this executable.
	SelfPath string
	// CloneBase replaces Job.CloneURL by <CloneBase>/<owner>/<repo>.git. Only tests set it.
	CloneBase string
	Logger    *slog.Logger
}

// Runner polls the server and runs jobs.
type Runner struct {
	opts   Options
	client *client
	log    *slog.Logger
	binDir string
	// configDir is CLAUDE_CONFIG_DIR of every session.
	configDir string

	mu          sync.Mutex
	locks       map[string]*sync.Mutex
	inventory   api.Inventory
	inventoryAt time.Time

	// Tests shorten these.
	retryBase time.Duration
	killGrace time.Duration
	// protocolWait is the pause after the server refused the protocol of the runner.
	protocolWait time.Duration
	// revokedWait is the pause after the server answered that the device is revoked.
	revokedWait time.Duration
	// passEnv names more variables a session inherits. Only tests set it.
	passEnv []string
}

// New checks the options and returns a Runner.
func New(o Options) (*Runner, error) {
	if o.Dir == "" || o.Config.ServerURL == "" || o.Config.DeviceID == "" || len(o.Key) != ed25519.PrivateKeySize {
		return nil, errors.New("runner: state directory, server, device id and key are required")
	}
	// Git and the session settings need absolute paths.
	dir, err := filepath.Abs(o.Dir)
	if err != nil {
		return nil, err
	}
	o.Dir = dir
	if o.Config.Slots < 1 {
		o.Config.Slots = 1
	}
	if o.GitPath == "" {
		o.GitPath = "git"
	}
	if o.SelfPath == "" {
		self, err := os.Executable()
		if err != nil {
			return nil, err
		}
		o.SelfPath = self
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	configDir, err := ClaudeConfigDir(o.Dir)
	if err != nil {
		return nil, err
	}
	return &Runner{
		opts:      o,
		client:    newClient(o.Config.ServerURL, o.Config.DeviceID, o.Key),
		log:       o.Logger,
		binDir:    filepath.Join(o.Dir, "bin"),
		configDir: configDir,
		locks:     map[string]*sync.Mutex{},
		retryBase: 2 * time.Second,

		protocolWait: protocolRefusedWait,
		revokedWait:  protocolRefusedWait,
	}, nil
}

// setup prepares the state directory: no stale worktrees, and `argus` for the sessions.
func (r *Runner) setup(ctx context.Context) error {
	if err := r.cleanStart(ctx); err != nil {
		return err
	}
	if err := os.MkdirAll(r.binDir, 0o755); err != nil {
		return err
	}
	if _, err := EnsureClaudeConfigDir(r.opts.Dir); err != nil {
		return err
	}
	link := filepath.Join(r.binDir, "argus")
	if err := os.Remove(link); err != nil && !os.IsNotExist(err) {
		return err
	}
	return os.Symlink(r.opts.SelfPath, link)
}

// Run polls for jobs until ctx ends. It then stops the running sessions, reports them as
// cancelled and returns.
func (r *Runner) Run(ctx context.Context) error {
	if err := r.setup(ctx); err != nil {
		return err
	}
	r.log.Info("runner started", "server", r.client.base, "device", r.opts.Config.DeviceID, "slots", r.opts.Config.Slots)

	slots := make(chan struct{}, r.opts.Config.Slots)
	var jobs sync.WaitGroup
	backoff := defaultPollWait
	for {
		// Poll only while a slot is free.
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			break
		}
		var resp api.PollResponse
		err := r.client.post(ctx, "/runner/v1/poll", api.PollRequest{Inventory: r.currentInventory(ctx)}, &resp)
		wait := time.Duration(resp.WaitSeconds) * time.Second
		switch ref, refused := protocolRefusal(err); {
		case refused:
			// Polling faster changes nothing. The person must update one side first.
			<-slots
			if ctx.Err() == nil {
				r.log.Error(protocolAdvice(ref), "retry_in", r.protocolWait.String())
			}
			wait = r.protocolWait
		case isRevoked(err):
			// Polling faster changes nothing. The person must enrol the device again.
			<-slots
			if ctx.Err() == nil {
				r.log.Error(revokedAdvice(r.client.base), "retry_in", r.revokedWait.String())
			}
			wait = r.revokedWait
		case err != nil:
			<-slots
			if ctx.Err() == nil {
				r.log.Warn("poll failed", "error", err, "retry_in", backoff.String())
			}
			wait = backoff
			backoff = min(2*backoff, maxPollBackoff)
		case resp.Job == nil:
			<-slots
			backoff = defaultPollWait
		default:
			backoff = defaultPollWait
			job := *resp.Job
			jobs.Go(func() {
				defer func() { <-slots }()
				r.runJob(ctx, job)
			})
		}
		if wait <= 0 {
			wait = defaultPollWait
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
		}
	}
	r.log.Info("runner stops, waiting for running jobs")
	jobs.Wait()
	return nil
}

// currentInventory collects the inventory at the first call and then every ten minutes.
func (r *Runner) currentInventory(ctx context.Context) api.Inventory {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.inventoryAt.IsZero() || time.Since(r.inventoryAt) >= inventoryInterval {
		r.inventory = CollectInventory(ctx, r.opts.Version, r.opts.ClaudePath, r.opts.Dir)
		r.inventoryAt = time.Now()
	}
	return r.inventory
}

// finish reports the end of a run. It does not depend on the context of the runner, so a
// run cancelled by a shutdown is still reported.
func (r *Runner) finish(runID string, fin api.FinishRequest, log *slog.Logger) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	delay := r.retryBase
	for attempt := 1; ; attempt++ {
		err := r.client.post(ctx, "/runner/v1/runs/"+runID+"/finish", fin, nil)
		switch {
		case err == nil:
			log.Info("run finished", "outcome", fin.Outcome, "error", fin.Error, "head", fin.HeadSHA)
			return
		case isStatus(err, 409):
			log.Info("run is gone on the server, dropped", "outcome", fin.Outcome)
			return
		case attempt >= finishAttempts || ctx.Err() != nil:
			log.Error("finish was not delivered, the lease will expire", "outcome", fin.Outcome, "error", err)
			return
		}
		log.Warn("finish failed, retrying", "attempt", attempt, "error", err)
		select {
		case <-time.After(delay):
		case <-ctx.Done():
		}
		delay *= 2
	}
}
