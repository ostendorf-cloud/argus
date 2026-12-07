package runner

import (
	"context"
	"crypto/ed25519"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
)

const (
	defaultPollWait   = 10 * time.Second
	maxPollBackoff    = 60 * time.Second
	inventoryInterval = 10 * time.Minute
	finishAttempts    = 5
)

// sessionSettings is passed to every session with --settings. The sandbox decides about
// shell commands, and a push stays denied: only the runner holds a credential.
const sessionSettings = `{"permissions":{"deny":["Bash(git push *)"]},"sandbox":{"enabled":true,"failIfUnavailable":true,"autoAllowBashIfSandboxed":true,"allowUnsandboxedCommands":false}}`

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

	mu          sync.Mutex
	locks       map[string]*sync.Mutex
	inventory   api.Inventory
	inventoryAt time.Time

	// Tests shorten these.
	retryBase time.Duration
	killGrace time.Duration
}

// New checks the options and returns a Runner.
func New(o Options) (*Runner, error) {
	if o.Dir == "" || o.Config.ServerURL == "" || o.Config.DeviceID == "" || len(o.Key) != ed25519.PrivateKeySize {
		return nil, errors.New("runner: state directory, server, device id and key are required")
	}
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
	return &Runner{
		opts:      o,
		client:    newClient(o.Config.ServerURL, o.Config.DeviceID, o.Key),
		log:       o.Logger,
		binDir:    filepath.Join(o.Dir, "bin"),
		locks:     map[string]*sync.Mutex{},
		retryBase: 2 * time.Second,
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
		switch {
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
		r.inventory = CollectInventory(ctx, r.opts.Version, r.opts.ClaudePath)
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
