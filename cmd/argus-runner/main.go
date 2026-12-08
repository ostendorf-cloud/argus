// Command argus-runner connects a device to the Argus server. Invoked under the name
// `argus`, or as `argus-runner agent`, it is the agent CLI of a session.
package main

import (
	"context"
	"errors"
	"flag"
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
	"github.com/ostendorf-cloud/argus/internal/runner"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

// tokenEnv carries the enrolment token when it should not show in the process list.
const tokenEnv = "ARGUS_ENROL_TOKEN"

const usage = `usage:
  argus-runner enrol --server <url> [--token <token>] [--name <device name>] [--slots <n>] [--force]
      Registers this device. Without --token the token is read from $ARGUS_ENROL_TOKEN.
  argus-runner run [--skip-checks]
      Polls the server and runs sessions. Refuses to start when a required check fails.
  argus-runner login [--check | claude auth login flags]
      Signs in to Claude Code for the sessions. They use a configuration directory of their
      own, not ~/.claude, and it needs its own login. Needs a terminal. --check only
      tests and fails when the login is missing.
  argus-runner doctor
      Checks what the device needs: git, claude and its login, the sandbox, mise, containers.
  argus-runner service install|uninstall|status [--no-start]
      Runs the runner at every login: a launchd agent on macOS, a systemd user unit on Linux.
  argus-runner signing-key
      Prints the public key the runner signs commits with, and creates the key when missing.
      Register it at GitHub as a signing key. With $ARGUS_SIGNING_KEY_FILE (a private
      key file) or $ARGUS_SIGNING_AGENT_SOCKET (an SSH agent, with $ARGUS_SIGNING_KEY to pick
      its key) set, it prints that public key instead and creates nothing.
  argus-runner version
  argus-runner agent ask|report ...
      The agent CLI of a session, also reachable as ` + "`argus`" + `.

The state directory is $ARGUS_HOME, or "argus" in the configuration directory of the user.
The sessions use "claude" in the state directory as their Claude Code configuration
directory, or $ARGUS_CLAUDE_CONFIG_DIR (an absolute path) when set.`

func main() {
	os.Exit(run(os.Args, os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	name := strings.TrimSuffix(filepath.Base(args[0]), ".exe")
	args = args[1:]
	if name == "argus" {
		return runner.AgentCLI(args, stdout, stderr)
	}
	if len(args) == 0 {
		_, _ = fmt.Fprintln(stderr, usage)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var err error
	switch args[0] {
	case "agent":
		return runner.AgentCLI(args[1:], stdout, stderr)
	case "enrol":
		err = enrol(ctx, args[1:], stdout)
	case "run":
		err = serve(ctx, args[1:], stderr)
	case "login":
		err = login(ctx, args[1:], stdout, stderr)
	case "doctor":
		err = doctor(ctx, stdout)
	case "service":
		err = service(args[1:], stdout)
	case "signing-key":
		err = signingKey(ctx, stdout)
	case "version":
		_, _ = fmt.Fprintln(stdout, version)
	default:
		_, _ = fmt.Fprintf(stderr, "unknown command %q\n%s\n", args[0], usage)
		return 2
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "argus-runner:", err)
		return 1
	}
	return 0
}

func enrol(ctx context.Context, args []string, stdout io.Writer) error {
	var o runner.EnrolOptions
	fs := flag.NewFlagSet("enrol", flag.ContinueOnError)
	fs.StringVar(&o.Server, "server", "", "URL of the Argus server")
	fs.StringVar(&o.Token, "token", "", "one time enrolment token, default is $"+tokenEnv)
	fs.StringVar(&o.Name, "name", "", "device name, default is the hostname")
	fs.IntVar(&o.Slots, "slots", 0, "parallel sessions, default is half the CPU cores")
	fs.BoolVar(&o.Force, "force", false, "replace an existing enrolment")
	if err := fs.Parse(args); err != nil {
		return err
	}
	// The environment keeps the token out of the process list.
	if o.Token == "" {
		o.Token = os.Getenv(tokenEnv)
	}
	if o.Server == "" || o.Token == "" {
		return errors.New("enrol needs --server and a token, as --token or in $" + tokenEnv + ". The web app shows both under Devices")
	}
	dir, err := runner.StateDir()
	if err != nil {
		return err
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
	printSigningKey(stdout, pub)
	return nil
}

func printSigningKey(w io.Writer, pub string) {
	_, _ = fmt.Fprintf(w, "\nThe runner signs its commits with this key:\n\n%s\n\n%s\n", pub, runner.SigningKeyHint)
}

func serve(ctx context.Context, args []string, stderr io.Writer) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	skipChecks := fs.Bool("skip-checks", false, "start although a required check of `doctor` fails")
	if err := fs.Parse(args); err != nil {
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
	if !*skipChecks {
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
		Logger:  slog.New(slog.NewTextHandler(stderr, nil)),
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
	_, _ = fmt.Fprintf(stdout, "argus-runner %s on %s/%s, %d CPU cores\n\n", inv.RunnerVersion, inv.OS, inv.Arch, inv.CPUCores)
	printChecks(stdout, inv.Checks)
	if failed := runner.RequiredFailures(inv.Checks); len(failed) > 0 {
		return fmt.Errorf("%d required check(s) failed", len(failed))
	}
	_, _ = fmt.Fprintln(stdout, "\nThis device can run sessions.")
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
func service(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("service", flag.ContinueOnError)
	noStart := fs.Bool("no-start", false, "write or remove the service file without telling the service manager")
	if len(args) == 0 {
		return errors.New("service needs install, uninstall or status")
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	dir, err := runner.StateDir()
	if err != nil {
		return err
	}
	s, err := runner.NewService(dir, stdout)
	if err != nil {
		return err
	}
	s.NoStart = *noStart
	switch args[0] {
	case "install":
		return s.Install()
	case "uninstall":
		return s.Uninstall()
	case "status":
		return s.Status()
	}
	return fmt.Errorf("unknown service command %q, want install, uninstall or status", args[0])
}
