// Command argus-runner connects a device to the Argus server. Invoked under the name
// `argus`, or as `argus-runner agent`, it is the agent CLI of a session.
package main

import (
	"context"
	"encoding/json"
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

	"github.com/ostendorf-cloud/argus/internal/runner"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

const usage = `usage:
  argus-runner enrol --server <url> --token <token> [--name <device name>] [--slots <n>] [--force]
  argus-runner run
  argus-runner doctor
  argus-runner version
  argus-runner agent ask|report ...`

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
		err = serve(ctx, stderr)
	case "doctor":
		err = doctor(ctx, stdout)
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
	fs.StringVar(&o.Token, "token", "", "one time enrolment token")
	fs.StringVar(&o.Name, "name", "", "device name, default is the hostname")
	fs.IntVar(&o.Slots, "slots", 0, "parallel sessions, default is half the CPU cores")
	fs.BoolVar(&o.Force, "force", false, "replace an existing enrolment")
	if err := fs.Parse(args); err != nil {
		return err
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
	_, _ = fmt.Fprintln(stdout, "No service is installed. Start the runner with:")
	_, _ = fmt.Fprintln(stdout, "  argus-runner run")
	return nil
}

func serve(ctx context.Context, stderr io.Writer) error {
	dir, err := runner.StateDir()
	if err != nil {
		return err
	}
	cfg, key, err := runner.LoadState(dir)
	if err != nil {
		return err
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

// doctor prints the inventory and fails when a tool every session needs is missing.
func doctor(ctx context.Context, stdout io.Writer) error {
	inv := runner.CollectInventory(ctx, version, "")
	b, err := json.MarshalIndent(inv, "", "  ")
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintln(stdout, string(b))
	var missing []string
	for _, tool := range []struct{ name, version string }{
		{"git", inv.GitVersion}, {"claude", inv.ClaudeVersion}, {"mise", inv.MiseVersion},
	} {
		state := "found"
		if tool.version == "" {
			state = "missing"
			if tool.name != "mise" {
				missing = append(missing, tool.name)
			}
		}
		_, _ = fmt.Fprintf(stdout, "%-7s %s\n", tool.name, state)
	}
	if len(missing) > 0 {
		return errors.New("missing: " + strings.Join(missing, ", "))
	}
	return nil
}
