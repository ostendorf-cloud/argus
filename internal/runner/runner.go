package runner

import (
	"context"
	"crypto/ed25519"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/knowledge"
)

const (
	defaultPollWait = 10 * time.Second
	// minJobPollWait is the least pause after a poll that handed out a job.
	// It is short on purpose: the next poll waits for a free slot anyway, and a session of a few
	// seconds must not leave the gate behind it unpolled for a whole second.
	minJobPollWait = 100 * time.Millisecond
	// longPollPause is the pause after a long poll that found no job. The server did the waiting.
	longPollPause = 250 * time.Millisecond
	// minHeldPoll is how long a poll must have lasted before a timeout or a dropped connection
	// counts as the end of a long poll. A poll that fails at once is a failure and backs off.
	minHeldPoll       = 5 * time.Second
	maxPollBackoff    = 60 * time.Second
	inventoryInterval = 10 * time.Minute
	// protocolRefusedWait is how long the runner waits after the server refused its protocol.
	protocolRefusedWait = 5 * time.Minute
	finishAttempts      = 5
)

// sessionSettings is passed to every session with --settings. It is the merge of the
// entries of the runner with the settings of the bundle, inside the floor (floor.go). l is
// the bundle of the job, nil for the empty set, and workDir is the work tree of the session.
// cacheDir is the build cache of the repository, which the session may write. Empty means
// none. A violation of the floor is an error and the session does not start.
func (r *Runner) sessionSettings(l *loadedBundle, workDir, cacheDir string) (string, error) {
	return r.sessionSettingsWith(l, workDir, cacheDir, nil)
}

// sessionSettingsWith is sessionSettings for a job with reference checkouts. refDirs are the
// directories of the checkouts. The session may read exactly these and write none (F11).
func (r *Runner) sessionSettingsWith(l *loadedBundle, workDir, cacheDir string, refDirs []string) (string, error) {
	return r.sessionSettingsFor(l, workDir, cacheDir, refDirs, "")
}

// sessionSettingsFor is sessionSettingsWith for a job with a skills directory of its own.
// skillsDir is that directory. The session may read it and write nothing below the skills
// root (F12). Empty means the run has no skills.
func (r *Runner) sessionSettingsFor(l *loadedBundle, workDir, cacheDir string, refDirs []string, skillsDir string) (string, error) {
	home, err := floorHome()
	if err != nil {
		return "", err
	}
	var repo knowledge.ToolSettings
	paths := floorPaths{Home: home, StateDir: r.opts.Dir, WorkDir: workDir, ConfigDirs: r.configDirs()}
	if l != nil {
		if repo, err = parseBundleSettings(l.b.Settings); err != nil {
			return "", err
		}
		paths.HooksDir = l.hooksDir()
		paths.HookFiles = map[string]bool{}
		for _, h := range l.b.Hooks {
			paths.HookFiles[h.Path] = true
		}
	}
	base := r.baseSettings(home)
	r.restrictState(&base, workDir)
	// The one write path outside the work tree. It comes from the runner, never from the
	// bundle, and it names the directory of this repository only (F10). The sandbox may match
	// the resolved path, so both forms are named. The narrower allowRead beats the denyRead of
	// the cache root, so the caches of other repositories stay unreadable.
	if cacheDir != "" {
		base.AllowWrite = resolved(cacheDir)
		base.AllowRead = append(base.AllowRead, resolved(cacheDir)...)
	}
	// The reference checkouts: the sandbox and the file tools may read exactly these
	// directories. The reference root stays unreadable for the sandbox and unwritable for
	// everything (baseSettings), and a Read rule of the file tools names each directory.
	for _, dir := range refDirs {
		for _, p := range resolved(dir) {
			base.AllowRead = append(base.AllowRead, p)
			base.Allow = append(base.Allow, "Read(/"+filepath.ToSlash(p)+"/**)")
		}
	}
	// The skills of this run, and only these. The root of all runs stays unreadable.
	if skillsDir != "" {
		for _, p := range resolved(skillsDir) {
			base.AllowRead = append(base.AllowRead, p)
			base.Allow = append(base.Allow, "Read(/"+filepath.ToSlash(p)+"/**)")
		}
	}
	return mergeSettings(base, repo, paths)
}

// configDirs is the configuration directory as given and, when it differs, with its symbolic
// links resolved. A rule names both: a sandbox rule may match the resolved path.
func (r *Runner) configDirs() []string {
	dirs := []string{r.configDir}
	if resolved, err := filepath.EvalSymlinks(r.configDir); err == nil && resolved != r.configDir {
		dirs = append(dirs, resolved)
	}
	return dirs
}

// baseSettings are the entries of the runner. The sandbox decides about shell commands, and
// a push stays denied: only the runner holds a credential. The caches and the enrolment are
// denied twice, because sandbox paths bind shell commands and Read rules bind the file
// tools. A Read rule takes `//` for an absolute path. The credential file of the
// configuration directory is denied for reading and writing. What the runner installs in the
// configuration directory and its hooks are denied for writing: skills, rules, the
// CLAUDE.md, the marker and the knowledge cache.
func (r *Runner) baseSettings(home string) runnerSettings {
	// A session needs its clone and `argus`, nothing else of the state directory.
	repos := filepath.Join(r.opts.Dir, "repos")
	key := filepath.Join(r.opts.Dir, keyFile)
	config := filepath.Join(r.opts.Dir, configFile)
	signing := filepath.Join(r.opts.Dir, signingKeyFile)
	rule := func(path string) string { return "Read(/" + filepath.ToSlash(path) + ")" }
	edit := func(path string) string { return "Edit(/" + filepath.ToSlash(path) + ")" }
	deny := []string{"Bash(git push *)", rule(repos + "/**"), rule(key), rule(config), rule(signing)}
	denyRead := []string{repos, key, config, signing}
	var denyWrite []string
	// The build caches of all repositories are unreadable, and the cache of the repository of
	// the run is allowed again in sessionSettings. Nothing in the cache root is writable.
	// The file tools get the same by deny rules. A deny rule wins over the allow entries, so
	// the Read and Edit tools cannot reach the cache of the own repository either. Shell
	// commands can, and that is where the build tools run.
	for _, p := range resolved(BuildCacheRoot(r.opts.Dir)) {
		denyRead = append(denyRead, p)
		deny = append(deny, rule(p+"/**"), edit(p+"/**"))
	}
	// The reference checkouts of all jobs are unreadable, and sessionSettingsWith allows the
	// directories of this job again. Nothing below the root is writable, for the sandbox and
	// for the file tools (F11).
	for _, p := range resolved(ReferenceRoot(r.opts.Dir)) {
		denyRead = append(denyRead, p)
		denyWrite = append(denyWrite, p)
		deny = append(deny, edit(p+"/**"), "Write(/"+filepath.ToSlash(p)+"/**)")
	}
	// The credential paths of the device are out of reach for the file tools and the sandbox.
	for _, rel := range credentialPaths {
		for _, p := range resolved(filepath.Join(home, rel)) {
			deny = append(deny, rule(p), rule(p+"/**"))
			denyRead = append(denyRead, p)
			denyWrite = append(denyWrite, p)
		}
	}
	// The knowledge cache. Hook files run outside the sandbox, so no session may change them.
	// The cache holds the skills and rules of every repository, so no session may read it
	// either: the skills of the run lie in a directory of their own (F12). The hooks run
	// from there, and the CLI is no tool of the session, so the read rule does not touch them.
	for _, p := range resolved(r.knowledgeRoot()) {
		deny = append(deny, edit(p+"/**"), rule(p+"/**"))
		denyRead = append(denyRead, p)
		denyWrite = append(denyWrite, p)
	}
	// The skills directories of all runs are unreadable and unwritable, and sessionSettingsFor
	// allows the directory of this run for reading again (F12).
	for _, p := range resolved(RunSkillsRoot(r.opts.Dir)) {
		denyRead = append(denyRead, p)
		denyWrite = append(denyWrite, p)
		deny = append(deny, edit(p+"/**"), "Write(/"+filepath.ToSlash(p)+"/**)")
	}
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
	for _, dir := range r.configDirs() {
		creds := filepath.Join(dir, credentialsFile)
		deny = append(deny, rule(creds), edit(creds))
		denyRead = append(denyRead, creds)
		// What a session wrote here would load in the next one: settings carry hooks, and
		// skills and the CLAUDE.md are instructions.
		// .claude.json holds the MCP servers of the user, which start outside the sandbox.
		// The CLI writes it and projects/ itself, and its own writes are not bound by these
		// rules, so denying it for the tools costs nothing.
		for _, name := range []string{"settings.json", "settings.local.json", "CLAUDE.md", markerFile, ".claude.json"} {
			path := filepath.Join(dir, name)
			deny = append(deny, edit(path))
			denyWrite = append(denyWrite, path)
		}
		// The transcripts of all sessions on the device lie here, and they hold the code and
		// the instructions of every repository a session of this device worked on. The CLI
		// reads and writes them itself, so the tools of a session lose nothing.
		for _, name := range []string{"projects", "sessions"} {
			path := filepath.Join(dir, name)
			deny = append(deny, rule(path), rule(path+"/**"))
			denyRead = append(denyRead, path)
		}
		for _, name := range []string{"skills", "rules", "agents", "commands", "plugins"} {
			path := filepath.Join(dir, name)
			deny = append(deny, edit(path+"/**"))
			denyWrite = append(denyWrite, path)
		}
	}
	return runnerSettings{Deny: deny, DenyRead: denyRead, DenyWrite: denyWrite}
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
	// Dir is the state directory. It holds repos/, work/, bin/ and cache/.
	Dir string
	// CacheLimit is the total size of the build caches above which the least recently used
	// ones are removed at the start of a job. Zero means DefaultCacheLimit, negative means
	// no limit.
	CacheLimit int64
	Config     Config
	Key        ed25519.PrivateKey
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
	// sizes remembers the size of idle build caches, so the size limit does not walk them all
	// at each job start.
	sizes sizeMemo

	mu          sync.Mutex
	locks       map[string]*sync.Mutex
	inventory   api.Inventory
	inventoryAt time.Time

	// gate lets the sessions that run at the same time use one installed version of the
	// knowledge. kmu guards pins, the bundle hashes that jobs are about to use.
	gate knowledgeGate
	kmu  sync.Mutex
	pins map[string]int
	// installStop lets a test stop an install between two steps. Only tests set it.
	installStop func(stage string) error

	// Tests shorten these.
	retryBase time.Duration
	killGrace time.Duration
	// protocolWait is the pause after the server refused the protocol of the runner.
	protocolWait time.Duration
	// revokedWait is the pause after the server answered that the device is revoked.
	revokedWait time.Duration
	// passEnv names more variables a session inherits. Only tests set it.
	passEnv []string
	// referenceLimit replaces the size limit of a reference checkout when above zero. Only
	// tests set it.
	referenceLimit int64
}

// New checks the options and returns a Runner.
func New(o Options) (*Runner, error) {
	if o.Dir == "" || o.Config.ServerURL == "" || o.Config.DeviceID == "" || len(o.Key) != ed25519.PrivateKeySize {
		return nil, errors.New("runner: state directory, server, device id and key are required")
	}
	if err := CheckServerURL(o.Config.ServerURL); err != nil {
		return nil, err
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
	if o.CacheLimit == 0 {
		o.CacheLimit = DefaultCacheLimit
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
	dir, err := EnsureClaudeConfigDir(r.opts.Dir)
	if err != nil {
		return err
	}
	// An older runner installed the skills of the bundle here for all sessions. Once removed
	// they do not come back, because each run now gets its own directory.
	if err := removeLegacySkills(dir); err != nil {
		r.log.Warn("the skills of an older version could not be removed from the configuration directory", "error", err)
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
		// The poll asks the server to hold it while no job is due. A server that does not know
		// the request answers at once with wait_seconds, and the runner keeps its old pace.
		began := time.Now()
		err := r.client.postLong(ctx, "/runner/v1/poll", api.PollRequest{Inventory: r.currentInventory(ctx), LongPoll: true, Nonce: began.UnixNano()}, &resp)
		if err != nil && ctx.Err() == nil && time.Since(began) >= minHeldPoll && connectionEnded(err) {
			// A proxy or the network ended a poll that had waited for a while. That is an
			// empty answer, not a failure of the server.
			err, resp = nil, api.PollResponse{Waited: true}
		}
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
		switch {
		case err == nil && resp.Job != nil:
			// A job was handed out. The server asks for no pause then, and the next poll waits for
			// a free slot anyway, so poll again soon. The floor keeps a server that always answers
			// zero from making the runner spin.
			wait = max(wait, minJobPollWait)
		case err == nil && resp.Job == nil && resp.Waited:
			// The server held the poll and found nothing. Ask again after a short pause.
			wait = longPollPause
		case wait <= 0:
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

// connectionEnded reports whether err is a timeout or a connection that was cut, as a proxy
// does with a request it held too long. A refused connection or a status is no such end.
func connectionEnded(err error) bool {
	var ne net.Error
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNRESET) || errors.As(err, &ne) && ne.Timeout()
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
