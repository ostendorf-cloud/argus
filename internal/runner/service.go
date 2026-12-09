package runner

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/logging"
)

const (
	// ServiceLabel names the launchd agent. ServiceUnit names the systemd user unit.
	ServiceLabel = "io.argus.runner"
	ServiceUnit  = "argus-runner.service"
	logFile      = "runner.log"
	// launchd removes a service in the background. A bootstrap right after a bootout can
	// fail until it is done.
	bootstrapAttempts = 5
)

// ServiceSpec is what the service definition of a device holds.
type ServiceSpec struct {
	// Binary is the absolute path of argus-runner.
	Binary string
	// StateDir is passed as ARGUS_HOME, so the service uses the enrolment it was installed for.
	StateDir string
	// Path is the PATH of the service. A service does not get the PATH of a login shell.
	Path string
	// SigningKeyFile, AgentSocket and SigningKey are passed as ARGUS_SIGNING_KEY_FILE,
	// ARGUS_SIGNING_AGENT_SOCKET and ARGUS_SIGNING_KEY when the owner sets them. All empty
	// means the runner creates its own key. The paths must stay stable: the service keeps the
	// values it was installed with.
	SigningKeyFile, AgentSocket, SigningKey string
	// ClaudeConfigDir is passed as ARGUS_CLAUDE_CONFIG_DIR when the owner sets it. Empty means
	// the sessions use "claude" in the state directory.
	ClaudeConfigDir string
	// LogFormat and LogLevel are passed as ARGUS_LOG_FORMAT and ARGUS_LOG_LEVEL when the owner
	// sets them. Empty leaves the defaults: JSON for a service, level info.
	LogFormat, LogLevel string
	// CacheLimit is passed as ARGUS_CACHE_LIMIT when the owner sets it. Empty leaves the
	// default size limit of the build caches.
	CacheLimit string
}

// signingVars lists the optional settings that are set, in a fixed order: the signing
// settings, then the configuration directory.
func (s ServiceSpec) signingVars() [][2]string {
	var vars [][2]string
	for _, v := range [][2]string{{SigningKeyFileEnv, s.SigningKeyFile}, {AgentSocketEnv, s.AgentSocket}, {SigningKeyEnv, s.SigningKey}, {ClaudeConfigDirEnv, s.ClaudeConfigDir},
		{logging.FormatEnv, s.LogFormat}, {logging.LevelEnv, s.LogLevel}, {CacheLimitEnv, s.CacheLimit}} {
		if v[1] != "" {
			vars = append(vars, v)
		}
	}
	return vars
}

// ServicePath builds the PATH of the service. It holds the directory of the runner, the
// directories of the tools found now, and the places the installers of mise and Claude
// Code use: ~/.local/bin and the shims directory of mise, ~/.local/share/mise/shims. Those
// are named even when nothing is there yet, so a tool installed later is found.
func ServicePath(lookPath func(string) (string, error), binary, home string) string {
	var dirs []string
	add := func(dir string) {
		for _, d := range dirs {
			if d == dir {
				return
			}
		}
		dirs = append(dirs, dir)
	}
	add(filepath.Dir(binary))
	for _, tool := range []string{"git", "claude", "mise", "docker", "podman"} {
		if p, err := lookPath(tool); err == nil {
			if abs, err := filepath.Abs(p); err == nil {
				add(filepath.Dir(abs))
			}
		}
	}
	add(filepath.Join(home, ".local", "bin"))
	add(filepath.Join(home, ".local", "share", "mise", "shims"))
	for _, dir := range []string{"/usr/local/bin", "/usr/bin", "/bin", "/usr/sbin", "/sbin"} {
		add(dir)
	}
	return strings.Join(dirs, string(os.PathListSeparator))
}

// LaunchdPlist is the LaunchAgent of the runner for macOS.
func LaunchdPlist(s ServiceSpec) string {
	esc := func(v string) string {
		var b strings.Builder
		_ = xml.EscapeText(&b, []byte(v)) // a strings.Builder never fails
		return b.String()
	}
	log := esc(filepath.Join(s.StateDir, logFile))
	signing := ""
	for _, v := range s.signingVars() {
		signing += "\n\t\t<key>" + v[0] + "</key>\n\t\t<string>" + esc(v[1]) + "</string>"
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>` + ServiceLabel + `</string>
	<key>ProgramArguments</key>
	<array>
		<string>` + esc(s.Binary) + `</string>
		<string>run</string>
	</array>
	<key>EnvironmentVariables</key>
	<dict>
		<key>ARGUS_HOME</key>
		<string>` + esc(s.StateDir) + `</string>
		<key>PATH</key>
		<string>` + esc(s.Path) + `</string>` + signing + `
	</dict>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<true/>
	<key>ThrottleInterval</key>
	<integer>30</integer>
	<key>ProcessType</key>
	<string>Background</string>
	<key>StandardOutPath</key>
	<string>` + log + `</string>
	<key>StandardErrorPath</key>
	<string>` + log + `</string>
</dict>
</plist>
`
}

// SystemdUnit is the user unit of the runner for Linux.
//
// The values are written in double quotes. systemd expands specifiers in ExecStart and
// Environment, so a percent sign is doubled. It expands variables in ExecStart only, so a
// dollar sign is doubled there and left alone in Environment, where it "has no special
// meaning" (systemd.exec). A value with a control character, a double quote or a backslash
// is refused: a unit file is line based, and the escape rules for those are not worth a
// path nobody has.
func SystemdUnit(s ServiceSpec) (string, error) {
	checked := map[string]string{"the path of argus-runner": s.Binary, "ARGUS_HOME": s.StateDir, "PATH": s.Path}
	for _, v := range s.signingVars() {
		checked[v[0]] = v[1]
	}
	for name, value := range checked {
		if i := strings.IndexFunc(value, func(r rune) bool { return unicode.IsControl(r) || r == '"' || r == '\\' }); i >= 0 {
			return "", fmt.Errorf("%s holds the character %q, which a systemd unit cannot carry safely: %q", name, value[i], value)
		}
	}
	percent := func(v string) string { return strings.ReplaceAll(v, "%", "%%") }
	signing := ""
	for _, v := range s.signingVars() {
		signing += "Environment=\"" + v[0] + "=" + percent(v[1]) + "\"\n"
	}
	return `[Unit]
Description=Argus runner

[Service]
ExecStart="` + strings.ReplaceAll(percent(s.Binary), "$", "$$") + `" run
Environment="ARGUS_HOME=` + percent(s.StateDir) + `"
Environment="PATH=` + percent(s.Path) + `"
` + signing + `Restart=on-failure
RestartSec=30

[Install]
WantedBy=default.target
`, nil
}

// Service installs the runner as an autostart service of the user. Nothing needs root.
type Service struct {
	// GOOS is "darwin" or "linux". Home is the home directory of the user.
	GOOS string
	Home string
	UID  int
	Spec ServiceSpec
	// NoStart writes or removes the definition without telling the service manager.
	NoStart bool
	// Run executes a command of the service manager and returns its output.
	Run func(name string, args ...string) (string, error)
	// Check runs the doctor checks as the service will see the device: with its PATH.
	Check func(path string) []api.Check
	// Sleep waits between two attempts to load the service.
	Sleep  func(time.Duration)
	Stdout io.Writer
}

// NewService describes the service for this user and this executable.
func NewService(stateDir string, stdout io.Writer) (Service, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Service{}, err
	}
	bin, err := os.Executable()
	if err != nil {
		return Service{}, err
	}
	if resolved, err := filepath.EvalSymlinks(bin); err == nil {
		bin = resolved
	}
	stateDir, err = filepath.Abs(stateDir)
	if err != nil {
		return Service{}, err
	}
	// A bad value would make the service fail at every start.
	if _, err := logging.New(io.Discard, os.Getenv, logging.JSON); err != nil {
		return Service{}, err
	}
	// A bad value would make the service fail at every start.
	cacheLimit := strings.TrimSpace(os.Getenv(CacheLimitEnv))
	if _, err := ParseCacheLimit(cacheLimit); err != nil {
		return Service{}, err
	}
	spec := ServiceSpec{CacheLimit: cacheLimit, LogFormat: strings.TrimSpace(os.Getenv(logging.FormatEnv)), LogLevel: strings.TrimSpace(os.Getenv(logging.LevelEnv)), Binary: bin, StateDir: stateDir, Path: ServicePath(exec.LookPath, bin, home), SigningKeyFile: ProvidedSigningKeyFile(),
		AgentSocket: ProvidedAgentSocket(), SigningKey: ProvidedAgentKey(), ClaudeConfigDir: ProvidedClaudeConfigDir()}
	return Service{
		GOOS:   runtime.GOOS,
		Home:   home,
		UID:    os.Getuid(),
		Spec:   spec,
		Stdout: stdout,
		Sleep:  time.Sleep,
		Run: func(name string, args ...string) (string, error) {
			out, err := exec.Command(name, args...).CombinedOutput()
			return strings.TrimSpace(string(out)), err
		},
		Check: func(path string) []api.Check {
			// The checks look tools up through the environment of this process.
			old := os.Getenv("PATH")
			defer func() { _ = os.Setenv("PATH", old) }()
			if err := os.Setenv("PATH", path); err != nil {
				return nil
			}
			return Doctor(context.Background(), "", stateDir)
		},
	}, nil
}

// File is where the service definition lives.
func (s Service) File() (string, error) {
	switch s.GOOS {
	case "darwin":
		return filepath.Join(s.Home, "Library", "LaunchAgents", ServiceLabel+".plist"), nil
	case "linux":
		return filepath.Join(s.Home, ".config", "systemd", "user", ServiceUnit), nil
	}
	return "", fmt.Errorf("no service support on %s: start `argus-runner run` with the service manager of the system", s.GOOS)
}

func (s Service) target() string { return "gui/" + strconv.Itoa(s.UID) }

func (s Service) say(format string, args ...any) {
	_, _ = fmt.Fprintf(s.Stdout, format+"\n", args...)
}

// Install writes the service definition and starts the service. It starts nothing when a
// required check fails under the PATH of the service: the runner would refuse to run, and
// the service manager would restart it forever.
func (s Service) Install() error {
	path, err := s.File()
	if err != nil {
		return err
	}
	if _, _, err := LoadState(s.Spec.StateDir); err != nil {
		return fmt.Errorf("enrol the device first, with `argus-runner enrol`: %w", err)
	}
	text := LaunchdPlist(s.Spec)
	if s.GOOS == "linux" {
		if text, err = SystemdUnit(s.Spec); err != nil {
			return err
		}
	}
	// The check comes before the file: launchd loads every definition in its directory at
	// the next login, so a file left behind would start the restart loop after all.
	if !s.NoStart {
		if failed := RequiredFailures(s.Check(s.Spec.Path)); len(failed) > 0 {
			s.say("The service is NOT installed. With the PATH of the service, %s, the runner would refuse to run:", s.Spec.Path)
			for _, c := range failed {
				s.say("  %s: %s", c.ID, c.Detail)
			}
			return errors.New("a required check fails for the service. Fix it, see `argus-runner doctor`, then run `argus-runner service install` again")
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		return err
	}
	s.say("Wrote %s", path)

	start := "launchctl bootstrap " + s.target() + " " + path
	if s.GOOS == "linux" {
		start = "systemctl --user daemon-reload && systemctl --user enable " + ServiceUnit + " && systemctl --user restart " + ServiceUnit
	}
	if s.NoStart {
		s.say("Not started. Start it with: %s", start)
		return nil
	}

	if s.GOOS == "darwin" {
		// An older definition may be loaded. Its removal fails when none is, which is fine.
		_, _ = s.Run("launchctl", "bootout", s.target()+"/"+ServiceLabel)
		for attempt := 1; ; attempt++ {
			out, err := s.Run("launchctl", "bootstrap", s.target(), path)
			if err == nil {
				break
			}
			if attempt == bootstrapAttempts {
				return fmt.Errorf("launchctl bootstrap: %w: %s", err, out)
			}
			s.Sleep(time.Second)
		}
		s.say("The runner is started and starts again at every login. It logs to %s", filepath.Join(s.Spec.StateDir, logFile))
	} else {
		// restart also starts a unit that is not running, and loads a changed definition.
		for _, args := range [][]string{{"--user", "daemon-reload"}, {"--user", "enable", ServiceUnit}, {"--user", "restart", ServiceUnit}} {
			if out, err := s.Run("systemctl", args...); err != nil {
				return fmt.Errorf("systemctl %s: %w: %s", strings.Join(args, " "), err, out)
			}
		}
		s.say("The runner is started and starts again at every login. Its log: journalctl --user -u %s", ServiceUnit)
		s.say("To keep it running without a login session, run once: loginctl enable-linger \"$USER\"")
	}
	s.say("If a runner was already running as a service, it was restarted: its sessions ended and their steps return to the queue.")
	return nil
}

// Uninstall stops the service and removes its definition. The enrolment stays.
func (s Service) Uninstall() error {
	path, err := s.File()
	if err != nil {
		return err
	}
	if !s.NoStart {
		// Both fail when the service is not loaded, which is the wanted state.
		if s.GOOS == "darwin" {
			_, _ = s.Run("launchctl", "bootout", s.target()+"/"+ServiceLabel)
		} else {
			_, _ = s.Run("systemctl", "--user", "disable", "--now", ServiceUnit)
		}
	}
	err = os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		s.say("No service is installed: %s does not exist", path)
		return nil
	}
	if err != nil {
		return err
	}
	if s.GOOS == "linux" && !s.NoStart {
		_, _ = s.Run("systemctl", "--user", "daemon-reload")
	}
	s.say("Removed %s", path)
	if !s.NoStart {
		s.say("A runner that ran as a service was stopped: its sessions ended and their steps return to the queue.")
	}
	return nil
}

// Status prints whether the service is installed and what the service manager says.
func (s Service) Status() error {
	path, err := s.File()
	if err != nil {
		return err
	}
	if _, err := os.Stat(path); err != nil {
		s.say("Not installed: %s does not exist. Install it with: argus-runner service install", path)
		return nil
	}
	s.say("Installed: %s", path)
	var out string
	if s.GOOS == "darwin" {
		out, err = s.Run("launchctl", "print", s.target()+"/"+ServiceLabel)
	} else {
		out, err = s.Run("systemctl", "--user", "status", "--no-pager", ServiceUnit)
	}
	if err != nil && out == "" {
		s.say("The service manager does not know the service: %v", err)
		return nil
	}
	s.say("%s", out)
	return nil
}
