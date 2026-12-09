// Command argus-runner connects a device to the Argus server. Invoked under the name
// `argus`, or as `argus-runner agent`, it is the agent CLI of a session.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/logging"
	"github.com/ostendorf-cloud/argus/internal/runner"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

// tokenEnv carries the enrolment token when it should not show in the process list.
const tokenEnv = "ARGUS_ENROL_TOKEN"

func main() {
	os.Exit(run(os.Args, os.Stdout, os.Stderr))
}

// run executes one call of the binary and returns the exit code. The name the binary is
// called by picks the command tree: `argus` is the agent CLI of a session, anything else
// is the runner.
func run(args []string, stdout, stderr io.Writer) int {
	name := strings.TrimSuffix(filepath.Base(args[0]), ".exe")
	agent := name == "argus"
	prefix, failCode := "argus-runner", 1
	root := newRunnerRoot()
	if agent {
		prefix = "argus"
		root = newAgentRoot()
	}
	root.SetArgs(args[1:])
	root.SetOut(stdout)
	root.SetErr(stderr)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cmd, err := root.ExecuteContextC(ctx)
	if err == nil {
		return 0
	}
	// The agent CLI prints its own errors and says the exit code it wants.
	var code exitCode
	if errors.As(err, &code) {
		return int(code)
	}
	var ue usageError
	wrong := errors.As(err, &ue) || strings.HasPrefix(err.Error(), "unknown command")
	_, _ = fmt.Fprintln(stderr, prefix+":", err)
	if wrong {
		_, _ = fmt.Fprintf(stderr, "Run '%s --help' for usage.\n", cmd.CommandPath())
		if !agent {
			failCode = 2
		}
	}
	return failCode
}

// exitCode ends the call with a code and prints nothing more.
type exitCode int

func (e exitCode) Error() string { return fmt.Sprintf("exit status %d", int(e)) }

// usageError is a wrong call: an unknown flag or an argument that does not belong.
type usageError struct{ err error }

func (e usageError) Error() string { return e.err.Error() }
func (e usageError) Unwrap() error { return e.err }

func enrol(ctx context.Context, o runner.EnrolOptions, stdout io.Writer) error {
	// The environment keeps the token out of the process list.
	if o.Token == "" {
		o.Token = os.Getenv(tokenEnv)
	}
	dir, err := runner.StateDir()
	if err != nil {
		return err
	}
	// An enrolment that exists is the first thing to say, with the command to replace it.
	if !o.Force {
		if err := runner.CheckNotEnrolled(dir, o.Server); err != nil {
			return err
		}
	}
	if o.Server == "" || o.Token == "" {
		return errors.New("enrol needs --server and a token, as --token or in $" + tokenEnv + ". The web app shows both under Devices")
	}
	o.Dir, o.Version = dir, version
	cfg, err := runner.Enrol(ctx, o)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "Enrolled as device %s with %d slots. State is in %s.\n", cfg.DeviceID, cfg.Slots, dir)
	_, _ = fmt.Fprintln(stdout, "Start the runner now with `argus-runner run`, or at every login with `argus-runner service install`.")
	// The key was created by the enrolment. Without ssh-keygen there is none, and doctor
	// says so.
	if pub, err := runner.SigningKey(dir); err == nil {
		printSigningKey(stdout, pub)
	}
	if runner.LoginMissing(ctx, "", dir) {
		_, _ = fmt.Fprintln(stdout, "\n"+runner.LoginHint)
	}
	return nil
}

// login signs in to Claude Code for the configuration directory of the sessions.
func login(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	dir, err := runner.StateDir()
	if err != nil {
		return err
	}
	// The install script asks this before it signs in.
	if len(args) == 1 && args[0] == "--check" {
		if runner.LoginMissing(ctx, "", dir) {
			return errors.New("the sessions have no login yet, run `argus-runner login`")
		}
		return nil
	}
	return runner.Login(ctx, runner.LoginOptions{Dir: dir, Args: args, Stdin: os.Stdin, Stdout: stdout, Stderr: stderr})
}

// signingKey creates the signing key of the device when it is missing and prints the
// public key with where to register it.
func signingKey(ctx context.Context, stdout io.Writer) error {
	dir, err := runner.StateDir()
	if err != nil {
		return err
	}
	pub, err := runner.EnsureSigningKey(ctx, dir)
	if err != nil {
		return err
	}
	// An agent can hold several keys, and the device offers all of them.
	if keys, err := runner.SigningKeys(dir); err == nil && len(keys) > 1 {
		_, _ = fmt.Fprintf(stdout, "\nThe runner offers these %d signing keys. A job signs with the key of its profile, or with the first one:\n\n", len(keys))
		for _, k := range keys {
			_, _ = fmt.Fprintln(stdout, k.Pub)
		}
		_, _ = fmt.Fprintf(stdout, "\n%s\n", runner.SigningKeyHint)
		return nil
	}
	printSigningKey(stdout, pub)
	return nil
}

func printSigningKey(w io.Writer, pub string) {
	_, _ = fmt.Fprintf(w, "\nThe runner signs its commits with this key:\n\n%s\n\n%s\n", pub, runner.SigningKeyHint)
}

// runnerLogger builds the logger of the runner from ARGUS_LOG_FORMAT and ARGUS_LOG_LEVEL.
// Without a format it writes text to a terminal and JSON anywhere else, so a service log
// can be read by a machine.
func runnerLogger(stderr io.Writer) (*slog.Logger, error) {
	format := logging.JSON
	if f, ok := stderr.(*os.File); ok {
		format = logging.RunnerDefault(f)
	}
	return logging.New(stderr, os.Getenv, format)
}

func serve(ctx context.Context, skipChecks bool, cacheLimit string, stderr io.Writer) error {
	log, err := runnerLogger(stderr)
	if err != nil {
		return err
	}
	if cacheLimit == "" {
		cacheLimit = os.Getenv(runner.CacheLimitEnv)
	}
	limit, err := runner.ParseCacheLimit(cacheLimit)
	if err != nil {
		return err
	}
	dir, err := runner.StateDir()
	if err != nil {
		return err
	}
	cfg, key, err := runner.LoadState(dir)
	if err != nil {
		return fmt.Errorf("%w. Enrol it first with `argus-runner enrol`", err)
	}
	// A device enrolled before the runner signed commits gets its key here. A failure shows
	// in the signing check.
	if _, err := runner.EnsureSigningKey(ctx, dir); err != nil {
		_, _ = fmt.Fprintln(stderr, "argus-runner: no signing key:", err)
	}
	if !skipChecks {
		checks := runner.Doctor(ctx, "", dir)
		if failed := runner.RequiredFailures(checks); len(failed) > 0 {
			printChecks(stderr, checks)
			for _, c := range failed {
				if c.ID == "claude_login" {
					_, _ = fmt.Fprintln(stderr, "\n"+runner.LoginHint)
				}
			}
			return errors.New("a required check failed, so sessions would fail too. Fix it, or start with --skip-checks")
		}
	} else if runner.LoginMissing(ctx, "", dir) {
		_, _ = fmt.Fprintln(stderr, runner.LoginHint)
	}
	r, err := runner.New(runner.Options{
		Dir:     dir,
		Config:  cfg,
		Key:     key,
		Version: version,
		Logger:  log,

		CacheLimit: limit,
	})
	if err != nil {
		return err
	}
	return r.Run(ctx)
}

// doctor prints what the device has and fails when a required check fails.
func doctor(ctx context.Context, stdout io.Writer) error {
	dir, err := runner.StateDir()
	if err != nil {
		return err
	}
	inv := runner.CollectInventory(ctx, version, "", dir)
	if c, enrolled := runner.ServerProtocolCheck(ctx, dir); enrolled {
		inv.Checks = append(inv.Checks, c)
	}
	_, _ = fmt.Fprintf(stdout, "argus-runner %s on %s/%s, %d CPU cores\n\n", inv.RunnerVersion, inv.OS, inv.Arch, inv.CPUCores)
	printChecks(stdout, inv.Checks)
	// The build caches are no check: they need no action and are not part of the inventory.
	if root, n, size, err := runner.BuildCacheSummary(dir); err != nil {
		_, _ = fmt.Fprintf(stdout, "\nBuild caches: %s cannot be read: %v\n", root, err)
	} else {
		_, _ = fmt.Fprintf(stdout, "\nBuild caches: %s, %d repositories, %s\n", root, n, runner.FormatSize(size))
	}
	if failed := runner.RequiredFailures(inv.Checks); len(failed) > 0 {
		return fmt.Errorf("%d required check(s) failed", len(failed))
	}
	_, _ = fmt.Fprintln(stdout, "\nThis device can run sessions.")
	return nil
}

// cacheList prints the build caches of the state directory.
func cacheList(stdout io.Writer) error {
	dir, err := runner.StateDir()
	if err != nil {
		return err
	}
	caches, err := runner.ListBuildCaches(dir)
	if err != nil {
		return err
	}
	if len(caches) == 0 {
		_, err := fmt.Fprintf(stdout, "No build caches in %s.\n", runner.BuildCacheRoot(dir))
		return err
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "REPOSITORY\tSIZE\tLAST USED\tSTATE")
	var total int64
	for _, c := range caches {
		state := "idle"
		if c.InUse {
			state = "in use"
		}
		total += c.Size
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", c.Repository, runner.FormatSize(c.Size), c.LastUsed.Local().Format("2006-01-02 15:04"), state)
	}
	_, _ = fmt.Fprintf(tw, "total\t%s\t\t\n", runner.FormatSize(total))
	return tw.Flush()
}

// cacheClear removes the build cache of one repository or of all. A cache that a running
// session uses is kept, and the call then fails.
func cacheClear(repository string, stdout io.Writer) error {
	dir, err := runner.StateDir()
	if err != nil {
		return err
	}
	res, err := runner.ClearBuildCaches(dir, repository)
	for _, c := range res.Cleared {
		_, _ = fmt.Fprintf(stdout, "cleared %s, %s\n", c.Repository, runner.FormatSize(c.Size))
	}
	if err != nil {
		return err
	}
	for _, c := range res.Busy {
		_, _ = fmt.Fprintf(stdout, "kept %s, %s: a running session uses it\n", c.Repository, runner.FormatSize(c.Size))
	}
	if len(res.Busy) > 0 {
		return fmt.Errorf("%d cache(s) in use by a running session were kept: stop the session or try again later", len(res.Busy))
	}
	if len(res.Cleared) == 0 {
		_, _ = fmt.Fprintln(stdout, "nothing to clear")
	}
	return nil
}

// printChecks writes the checks as a table.
func printChecks(w io.Writer, checks []api.Check) {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "CHECK\tRESULT\tFOUND\tWHAT TO DO")
	for _, c := range checks {
		result := "ok"
		switch {
		case c.OK && c.Detail != "":
			result = "unknown"
		case !c.OK && c.Required:
			result = "FAILED"
		case !c.OK:
			result = "missing, optional"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", c.ID, result, c.Version, c.Detail)
	}
	_ = tw.Flush()
}

// service installs, removes or shows the autostart service of the user.
func service(action string, noStart bool, stdout io.Writer) error {
	dir, err := runner.StateDir()
	if err != nil {
		return err
	}
	s, err := runner.NewService(dir, stdout)
	if err != nil {
		return err
	}
	s.NoStart = noStart
	switch action {
	case "install":
		return s.Install()
	case "uninstall":
		return s.Uninstall()
	case "status":
		return s.Status()
	}
	return fmt.Errorf("unknown service command %q, want install, uninstall or status", action)
}
