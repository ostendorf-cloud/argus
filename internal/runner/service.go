package runner

import (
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
)

const (
	// ServiceLabel names the launchd agent. ServiceUnit names the systemd user unit.
	ServiceLabel = "io.argus.runner"
	ServiceUnit  = "argus-runner.service"
	logFile      = "runner.log"
)

// ServiceSpec is what the service definition of a device holds.
type ServiceSpec struct {
	// Binary is the absolute path of argus-runner.
	Binary string
	// StateDir is passed as ARGUS_HOME, so the service uses the enrolment it was installed for.
	StateDir string
	// Path is the PATH of the service. A service does not get the PATH of a login shell.
	Path string
}

// ServicePath builds the PATH of the service: the directories of the tools the runner
// needs, as found now, and the system directories.
func ServicePath(lookPath func(string) (string, error)) string {
	var dirs []string
	add := func(dir string) {
		for _, d := range dirs {
			if d == dir {
				return
			}
		}
		dirs = append(dirs, dir)
	}
	for _, tool := range []string{"git", "claude", "mise", "docker", "podman"} {
		if p, err := lookPath(tool); err == nil {
			if abs, err := filepath.Abs(p); err == nil {
				add(filepath.Dir(abs))
			}
		}
	}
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
		<string>` + esc(s.Path) + `</string>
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
func SystemdUnit(s ServiceSpec) string {
	// systemd expands % specifiers and reads backslash escapes inside double quotes.
	quote := func(v string) string {
		v = strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`).Replace(v)
		return `"` + v + `"`
	}
	return `[Unit]
Description=Argus runner

[Service]
ExecStart=` + quote(s.Binary) + ` run
Environment=` + quote("ARGUS_HOME="+s.StateDir) + `
Environment=` + quote("PATH="+s.Path) + `
Restart=on-failure
RestartSec=30

[Install]
WantedBy=default.target
`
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
	Run    func(name string, args ...string) (string, error)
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
	return Service{
		GOOS:   runtime.GOOS,
		Home:   home,
		UID:    os.Getuid(),
		Spec:   ServiceSpec{Binary: bin, StateDir: stateDir, Path: ServicePath(exec.LookPath)},
		Stdout: stdout,
		Run: func(name string, args ...string) (string, error) {
			out, err := exec.Command(name, args...).CombinedOutput()
			return strings.TrimSpace(string(out)), err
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

// Install writes the service definition and starts the service.
func (s Service) Install() error {
	path, err := s.File()
	if err != nil {
		return err
	}
	if _, _, err := LoadState(s.Spec.StateDir); err != nil {
		return fmt.Errorf("enrol the device first, with `argus-runner enrol`: %w", err)
	}
	text := SystemdUnit(s.Spec)
	if s.GOOS == "darwin" {
		text = LaunchdPlist(s.Spec)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		return err
	}
	s.say("Wrote %s", path)
	if s.GOOS == "darwin" {
		start := []string{"bootstrap", s.target(), path}
		if s.NoStart {
			s.say("Not started. Start it with: launchctl %s", strings.Join(start, " "))
			return nil
		}
		// An older definition may be loaded. Its removal fails when none is, which is fine.
		_, _ = s.Run("launchctl", "bootout", s.target()+"/"+ServiceLabel)
		if out, err := s.Run("launchctl", start...); err != nil {
			return fmt.Errorf("launchctl bootstrap: %w: %s", err, out)
		}
		s.say("The runner is started and starts again at every login. It logs to %s", filepath.Join(s.Spec.StateDir, logFile))
		return nil
	}
	if s.NoStart {
		s.say("Not started. Start it with: systemctl --user daemon-reload && systemctl --user enable --now %s", ServiceUnit)
		return nil
	}
	for _, args := range [][]string{{"--user", "daemon-reload"}, {"--user", "enable", "--now", ServiceUnit}} {
		if out, err := s.Run("systemctl", args...); err != nil {
			return fmt.Errorf("systemctl %s: %w: %s", strings.Join(args, " "), err, out)
		}
	}
	s.say("The runner is started and starts again at every login. Its log: journalctl --user -u %s", ServiceUnit)
	s.say("To keep it running without a login session, run once: loginctl enable-linger \"$USER\"")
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
