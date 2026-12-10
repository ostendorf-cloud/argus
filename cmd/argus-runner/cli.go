package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ostendorf-cloud/argus/internal/runner"
)

// Command groups of the root help.
const (
	groupSetup = "setup"
	groupRun   = "run"
	groupOther = "other"
)

// environmentHelp is the overview of the environment variables, for `help environment`
// and the root help.
const environmentHelp = `The runner reads these environment variables.

  ARGUS_HOME                    State directory. Default is "argus" in the
                                configuration directory of the user.
  ARGUS_CLAUDE_CONFIG_DIR       Absolute path of the Claude Code configuration
                                directory of the sessions. Default is "claude" in
                                the state directory. Used by login, doctor, run
                                and service install.
  ARGUS_ENROL_TOKEN             Enrolment token for enrol. Keeps the token out of
                                the process list.
  ARGUS_SIGNING_KEY_FILE        Absolute path of an unencrypted private key to sign
                                commits with. Used by signing-key, run, doctor and
                                service install.
  ARGUS_SIGNING_AGENT_SOCKET    Absolute path of an SSH agent socket to sign commits
                                through. Same commands as above.
  ARGUS_SIGNING_KEY             Public key to pick when the agent holds several.
                                Needs ARGUS_SIGNING_AGENT_SOCKET.
  ARGUS_CACHE_LIMIT             Size limit of all build caches of the sessions, for
                                example 20GiB. 0 or none turns it off. Default is
                                20GiB. Used by run and service install.
  ARGUS_LOG_FORMAT              Log format of run: json or text. Default is text on a
                                terminal and json otherwise, for example in a
                                service. An invalid value stops the start.
  ARGUS_LOG_LEVEL               Log level of run: debug, info, warn or error.
                                Default is info. service install passes both
                                variables to the service when they are set.

Sessions get ARGUS_OUT and ARGUS_MAX_CHANGED_LINES from the runner. They are for
the command argus inside a session, not for you.`

// noArgs rejects positional arguments.
func noArgs(cmd *cobra.Command, args []string) error {
	if len(args) > 0 {
		return usageError{fmt.Errorf("unexpected argument %q", args[0])}
	}
	return nil
}

// newRunnerRoot builds the command tree of argus-runner.
func newRunnerRoot() *cobra.Command {
	root := &cobra.Command{
		Use:   "argus-runner",
		Short: "Connect this device to Argus and run sessions",
		Long: `argus-runner connects this device to an Argus server. It polls the server for
work and runs the sessions of coding agents in sandboxes on this machine.

Set the device up once: enrol it, sign in to Claude Code, register the signing key.
Then start the runner with run, or let service install start it at every login.

The state directory is $ARGUS_HOME, or "argus" in the configuration directory of the user.
Run "argus-runner help environment" for all environment variables.

Shell completion: "argus-runner completion --help" shows how to set it up for your shell.`,
		Example: `  argus-runner enrol --server https://argus.example --name laptop
  argus-runner login
  argus-runner doctor
  argus-runner service install`,
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
		// An unknown command is an error with a suggestion, from the default check of cobra.
		RunE: func(cmd *cobra.Command, args []string) error { return showHelpAndFail(cmd, 2) },
	}
	root.SetVersionTemplate("{{.Version}}\n")
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return usageError{err} })
	root.AddGroup(
		&cobra.Group{ID: groupSetup, Title: "Set up:"},
		&cobra.Group{ID: groupRun, Title: "Run:"},
		&cobra.Group{ID: groupOther, Title: "Other:"},
	)
	root.SetHelpCommandGroupID(groupOther)
	root.SetCompletionCommandGroupID(groupOther)
	root.AddCommand(
		enrolCommand(),
		loginCommand(),
		serviceCommand(),
		signingKeyCommand(),
		runCommand(),
		doctorCommand(),
		cacheCommand(),
		versionCommand(),
		agentCommand(),
		environmentTopic(),
	)
	return root
}

// showHelpAndFail prints the help to standard error and ends the call with a code. It is
// the answer to a call without a command.
func showHelpAndFail(cmd *cobra.Command, code int) error {
	cmd.SetOut(cmd.ErrOrStderr())
	_ = cmd.Help()
	return exitCode(code)
}

func environmentTopic() *cobra.Command {
	return &cobra.Command{
		Use:   "environment",
		Short: "Environment variables of the runner",
		Long:  environmentHelp,
	}
}

func enrolCommand() *cobra.Command {
	var o runner.EnrolOptions
	cmd := &cobra.Command{
		Use:     "enrol --server <url>",
		GroupID: groupSetup,
		Short:   "Register this device at an Argus server",
		Long: `Registers this device at the server and stores its key and configuration in the
state directory. The web app shows the server URL and a one time token under Devices.

Pass the token as --token or in $ARGUS_ENROL_TOKEN. Prefer the environment variable,
because an argument shows in the process list. Enrolling again needs --force.

Enrolment also creates the signing key of the device and prints it, so register it at GitHub.`,
		Example: `  ARGUS_ENROL_TOKEN=<token> argus-runner enrol --server https://argus.example
  argus-runner enrol --server https://argus.example --token <token> --name laptop --slots 2
  argus-runner enrol --server https://argus.example --force`,
		Args: noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return enrol(cmd.Context(), o, cmd.OutOrStdout())
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.Server, "server", "", "URL of the Argus server (required)")
	f.StringVar(&o.Token, "token", "", "one time enrolment token, default is $"+tokenEnv)
	f.StringVar(&o.Name, "name", "", "device name, default is the hostname")
	f.IntVar(&o.Slots, "slots", 0, "parallel sessions, default is half the CPU cores")
	f.BoolVar(&o.Force, "force", false, "replace an existing enrolment")
	return cmd
}

func loginCommand() *cobra.Command {
	return &cobra.Command{
		Use:     "login [--check | <claude auth login flags>]",
		GroupID: groupSetup,
		Short:   "Sign in to Claude Code for the sessions",
		Long: `Signs in to Claude Code for the sessions. They use a configuration directory of
their own, "claude" in the state directory or $ARGUS_CLAUDE_CONFIG_DIR, and it needs its own
login. The command runs "claude auth login" for that directory and needs a terminal.

Flags are not parsed by argus-runner. They go to "claude auth login" unchanged, for
example --console, --sso or --email. Only a lone --check is read here: it tests the login,
prints nothing and exits with 1 when it is missing. A lone --help shows this text.`,
		Example: `  argus-runner login
  argus-runner login --console
  argus-runner login --sso --email me@example.com
  argus-runner login --check`,
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
				return cmd.Help()
			}
			return login(cmd.Context(), args, cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}
}

func serviceCommand() *cobra.Command {
	var noStart bool
	cmd := &cobra.Command{
		Use:     "service",
		GroupID: groupSetup,
		Short:   "Start the runner at every login",
		Long: `Manages the autostart service of the user. It runs "argus-runner run" at every
login: a launchd agent on macOS, a systemd user unit on Linux.

Use install to write and start the service, uninstall to stop and remove it, and status to
show it. The service keeps the values of ARGUS_HOME, ARGUS_CLAUDE_CONFIG_DIR and the signing
variables that are set when you install it.`,
		Example: `  argus-runner service install
  argus-runner service status
  argus-runner service uninstall`,
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return errors.New("service needs install, uninstall or status")
			}
			return fmt.Errorf("unknown service command %q, want install, uninstall or status", args[0])
		},
	}
	cmd.PersistentFlags().BoolVar(&noStart, "no-start", false, "write or remove the service file without telling the service manager")
	sub := func(use, short, long, example string) *cobra.Command {
		action := strings.Fields(use)[0]
		return &cobra.Command{
			Use:     use,
			Short:   short,
			Long:    long,
			Example: example,
			Args:    noArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				return service(action, noStart, cmd.OutOrStdout())
			},
		}
	}
	cmd.AddCommand(
		sub("install", "Write the service file and start the service",
			`Writes the service file for the current user and starts the service. The service runs
"argus-runner run" from the path of this binary, with the state directory it is installed with.
Run it with the environment variables set that the service needs, for example ARGUS_HOME.`,
			`  argus-runner service install
  argus-runner service install --no-start`),
		sub("uninstall", "Stop the service and remove the service file",
			`Stops the service and removes its file. The state directory and the enrolment stay.`,
			`  argus-runner service uninstall`),
		sub("status", "Show the state of the service",
			`Shows whether the service file exists and what the service manager says about it.`,
			`  argus-runner service status`),
	)
	return cmd
}

func signingKeyCommand() *cobra.Command {
	return &cobra.Command{
		Use:     "signing-key",
		GroupID: groupSetup,
		Short:   "Print the public key the runner signs commits with",
		Long: `Prints the public key the runner signs commits with and creates the key when it is
missing. Register it at GitHub as a signing key: Settings, SSH and GPG keys, New SSH key,
key type signing. Creating the key needs ssh-keygen.

With $ARGUS_SIGNING_KEY_FILE (a private key file) or $ARGUS_SIGNING_AGENT_SOCKET (an SSH
agent, with $ARGUS_SIGNING_KEY to pick its key) set, it prints that public key instead and
creates nothing.`,
		Example: `  argus-runner signing-key
  ARGUS_SIGNING_KEY_FILE=$HOME/.ssh/argus_signing argus-runner signing-key`,
		Args: noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return signingKey(cmd.Context(), cmd.OutOrStdout())
		},
	}
}

func runCommand() *cobra.Command {
	var skipChecks bool
	var cacheLimit string
	cmd := &cobra.Command{
		Use:     "run",
		GroupID: groupRun,
		Short:   "Poll the server and run sessions",
		Long: `Polls the server and runs sessions on this device until SIGINT or SIGTERM. It
creates the signing key when a device enrolled earlier has none.

It runs the checks of doctor first and refuses to start when a required one fails.
--skip-checks starts anyway. The device must be enrolled first.

Sessions get a build cache per repository in the state directory. When all caches
together exceed --cache-limit at the start of a job, the least recently used caches that
no session uses are removed.`,
		Example: `  argus-runner run
  argus-runner run --skip-checks
  argus-runner run --cache-limit 50GiB`,
		Args: noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return serve(cmd.Context(), skipChecks, cacheLimit, cmd.ErrOrStderr())
		},
	}
	cmd.Flags().BoolVar(&skipChecks, "skip-checks", false, "start although a required check of `doctor` fails")
	cmd.Flags().StringVar(&cacheLimit, "cache-limit", "", "size limit of all build caches, for example 20GiB, 0 or none for no limit, default is $"+runner.CacheLimitEnv+" or 20GiB")
	return cmd
}

func cacheCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "cache",
		GroupID: groupRun,
		Short:   "Show or clear the build caches of the sessions",
		Long: `Manages the build caches of the sessions. Each repository has one cache in the "cache"
directory of the state directory. It holds the caches of Go, npm, pnpm, pip and cargo. The
caches in your home directory are never used or changed by a session.

Use list to see the caches and clear to remove them. A cache that a running session uses
is never removed.`,
		Example: `  argus-runner cache list
  argus-runner cache clear acme/widget
  argus-runner cache clear --all`,
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return showHelpAndFail(cmd, 2)
			}
			return usageError{fmt.Errorf("unknown command %q for %q", args[0], cmd.CommandPath())}
		},
	}
	var all bool
	clearCmd := &cobra.Command{
		Use:   "clear (<owner>/<name> | --all)",
		Short: "Remove the build cache of one repository or of all",
		Long: `Removes the build cache of one repository, or of all with --all. A cache that a running
session uses is kept and the command fails: stop the session or try again later. The next
session of the repository starts with a cold cache.`,
		Example: `  argus-runner cache clear acme/widget
  argus-runner cache clear --all`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			switch {
			case all && len(args) == 1, !all && len(args) == 0:
				return usageError{errors.New("give one repository or --all")}
			case all:
				return cacheClear("", cmd.OutOrStdout())
			}
			return cacheClear(args[0], cmd.OutOrStdout())
		},
	}
	clearCmd.Flags().BoolVar(&all, "all", false, "remove the caches of all repositories")
	cmd.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "Show the build caches, their size and whether a session uses them",
		Long: `Lists the build cache of every repository with its size, the time a session last used it
and whether a running session uses it now. The last line is the total, which the size limit
of run is compared with.`,
		Example: `  argus-runner cache list`,
		Args:    noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return cacheList(cmd.OutOrStdout())
		},
	}, clearCmd)
	return cmd
}

func doctorCommand() *cobra.Command {
	return &cobra.Command{
		Use:     "doctor",
		GroupID: groupRun,
		Short:   "Check what this device needs to run sessions",
		Long: `Checks what the device needs: git, claude and its login, the sandbox, the signing
key, mise and a container runtime. It prints a table with the columns CHECK, RESULT, FOUND
and WHAT TO DO, and exits with 1 when a required check fails.`,
		Example: `  argus-runner doctor`,
		Args:    noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return doctor(cmd.Context(), cmd.OutOrStdout())
		},
	}
}

func versionCommand() *cobra.Command {
	return &cobra.Command{
		Use:     "version",
		GroupID: groupOther,
		Short:   "Print the version of this binary",
		Long: `Prints the version of this binary. A build without a release version prints "dev".
The flag --version on the root command prints the same.`,
		Example: `  argus-runner version
  argus-runner --version`,
		Args: noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			_, err := fmt.Fprintln(cmd.OutOrStdout(), version)
			return err
		},
	}
}

// agentCommand is `argus-runner agent`, the agent CLI of a session under its long name.
func agentCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "agent",
		GroupID: groupOther,
		Short:   "Run the agent commands of a session (ask, report)",
		Long: `The agent CLI of a session. The runner puts the same commands on the PATH of a
session as "argus", so a session calls "argus ask" and "argus report". They write files
into the directory named by $ARGUS_OUT and fail outside a session.`,
		Example: `  argus-runner agent ask "Which database should the app use?"
  argus-runner agent report --summary "Added the endpoint" --verdict approve`,
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return showHelpAndFail(cmd, 2)
			}
			return usageError{fmt.Errorf("unknown command %q for %q", args[0], cmd.CommandPath())}
		},
	}
	cmd.AddCommand(askCommand(), reportCommand())
	return cmd
}

// agentUsageTemplate is the default usage template of cobra without the help command in
// the list of commands.
const agentUsageTemplate = `Usage:{{if .Runnable}}
  {{.UseLine}}{{end}}{{if .HasAvailableSubCommands}}
  {{.CommandPath}} [command]{{end}}{{if gt (len .Aliases) 0}}

Aliases:
  {{.NameAndAliases}}{{end}}{{if .HasExample}}

Examples:
{{.Example}}{{end}}{{if .HasAvailableSubCommands}}

Commands:{{range .Commands}}{{if .IsAvailableCommand}}
  {{rpad .Name .NamePadding }} {{.Short}}{{end}}{{end}}{{end}}{{if .HasAvailableLocalFlags}}

Flags:
{{.LocalFlags.FlagUsages | trimTrailingWhitespaces}}{{end}}{{if .HasAvailableSubCommands}}

Use "{{.CommandPath}} [command] --help" for more information about a command.{{end}}
`

// newAgentRoot builds the command tree of `argus`. It has two commands and nothing else.
func newAgentRoot() *cobra.Command {
	root := &cobra.Command{
		Use:   "argus",
		Short: "Talk to the owner of this session",
		Long: `The commands of an Argus session. Use ask to put a question to the owner and
report to hand in the result of your step. Both write files that the runner reads
when the session ends.`,
		Example: `  argus ask "Which database should the app use?"
  argus report --summary "Added the endpoint" --verdict approve`,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SetOut(cmd.ErrOrStderr())
			_ = cmd.Help()
			return exitCode(1)
		},
	}
	root.CompletionOptions.DisableDefaultCmd = true
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return usageError{err} })
	// The help command works but stays out of the list: a session sees two commands.
	root.SetUsageTemplate(agentUsageTemplate)
	root.SetHelpCommand(&cobra.Command{
		Use:    "help [command]",
		Hidden: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			target, _, err := root.Find(args)
			if err != nil || target == nil {
				return usageError{fmt.Errorf("unknown help topic %q", strings.Join(args, " "))}
			}
			return target.Help()
		},
	})
	root.AddCommand(askCommand(), reportCommand())
	return root
}

func askCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "ask <question> [--option <label>]... [--recommend <n>]",
		Short: "Store a question for the owner",
		Long: `Stores a question for the owner and prints "Question stored. Stop now. The owner will
answer." Stop your work after it. The run ends as asked and a card opens in the inbox.

All words after ask are the question. When there are distinct ways forward, give each as
--option "<label>" and keep them out of the question text. The owner gets one button per
option and can still write another answer. Give 2 to 6 options of 1 to 200 characters each,
on one line. --recommend <n> marks the option with the number n (counted from 1) as your
recommendation.

Only --option and --recommend are read as flags, anywhere in the call. "--" ends them.
Every other word, also one that starts with a dash, belongs to the question.`,
		Example: `  argus ask "Which database should the app use?"
  argus ask "Which database should the app use?" --option "PostgreSQL" --option "SQLite" --recommend 1`,
		// A question may start with a dash. The agent CLI reads its two flags itself.
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
				return cmd.Help()
			}
			return agentCall(cmd, append([]string{"ask"}, args...))
		},
	}
}

func reportCommand() *cobra.Command {
	var summary, verdict, plan, learnings string
	var findings []string
	cmd := &cobra.Command{
		Use:   "report --summary <text>",
		Short: "Store the result of your step",
		Long: `Stores the structured result of a step. The runner reads it when the session ends.
A review step must give a verdict. A plan step must give a plan file. The command checks the
plan file and refuses it with a reason when a rule is broken. Fix the file and run the
command again.`,
		Example: `  argus report --summary "Added the endpoint and its tests"
  argus report --summary "Looks good" --verdict approve
  argus report --summary "Two problems" --verdict rework --finding "Missing test" --finding "Wrong status code"
  argus report --summary "Plan ready" --plan plan.json
  argus report --summary "Something reusable" --learnings learnings.json`,
		RunE: func(cmd *cobra.Command, args []string) error {
			call := []string{"report"}
			f := cmd.Flags()
			if f.Changed("summary") {
				call = append(call, "--summary", summary)
			}
			if f.Changed("verdict") {
				call = append(call, "--verdict", verdict)
			}
			for _, v := range findings {
				call = append(call, "--finding", v)
			}
			if f.Changed("plan") {
				call = append(call, "--plan", plan)
			}
			if f.Changed("learnings") {
				call = append(call, "--learnings", learnings)
			}
			return agentCall(cmd, append(call, args...))
		},
	}
	f := cmd.Flags()
	f.StringVar(&summary, "summary", "", "what was done (required)")
	f.StringVar(&verdict, "verdict", "", "approve or rework, required for a review step")
	f.StringArrayVar(&findings, "finding", nil, "one finding, repeat the flag for more")
	f.StringVar(&plan, "plan", "", "JSON file with the plan, required for a plan step")
	f.StringVar(&learnings, "learnings", "", "JSON file with the proposals of a learnings step, left out when there are none")
	return cmd
}

// agentCall runs one agent command. The agent CLI of the runner package checks the input,
// writes the files and prints its own errors.
func agentCall(cmd *cobra.Command, args []string) error {
	if code := runner.AgentCLI(args, cmd.OutOrStdout(), cmd.ErrOrStderr()); code != 0 {
		return exitCode(code)
	}
	return nil
}
