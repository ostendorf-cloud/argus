//go:build unix

package runner

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
)

// fakeTools puts fake binaries on an otherwise empty PATH. A value is the body of a shell
// script. It returns the directory.
func fakeTools(t *testing.T, tools map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range tools {
		writeScript(t, filepath.Join(dir, name), "#!/bin/sh\n"+body+"\n")
	}
	t.Setenv("PATH", dir)
	return dir
}

func fakeClaudeCLI(status string, exit string) string {
	return `case "$1" in
  --version) echo "2.1.332 (Claude Code)" ;;
  auth) set > "$0.env"; echo '` + status + `'; exit ` + exit + ` ;;
  *) exit 64 ;;
esac`
}

func checksByID(t *testing.T, checks []api.Check) map[string]api.Check {
	t.Helper()
	want := []string{"git", "claude", "claude_login", "knowledge", "sandbox", "signing", "mise", "container_runtime"}
	byID := map[string]api.Check{}
	for i, c := range checks {
		if i >= len(want) || c.ID != want[i] {
			t.Fatalf("checks = %+v, want the order %v", checks, want)
		}
		byID[c.ID] = c
	}
	if len(checks) != len(want) {
		t.Fatalf("checks = %+v", checks)
	}
	return byID
}

func TestDoctorHealthyLinuxDevice(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "device-secret")
	// The key is made with the real ssh-keygen, before the PATH holds only fakes.
	state := t.TempDir()
	pub, err := EnsureSigningKey(context.Background(), state)
	if err != nil {
		t.Fatal(err)
	}
	dir := fakeTools(t, map[string]string{
		"git":        `echo "git version 2.47.1"`,
		"claude":     fakeClaudeCLI(`{"loggedIn": true, "authMethod": "claude.ai"}`, "0"),
		"bwrap":      "exit 0",
		"socat":      "exit 0",
		"ssh-keygen": "exit 0",
		"mise":       `echo "2026.1.0 linux-x64"`,
		"podman":     `echo "podman version 5.0.0"`,
	})
	checks := doctor(context.Background(), "linux", "", state)
	byID := checksByID(t, checks)
	if byID["signing"].Version != "ssh-ed25519 (generated)" {
		t.Fatalf("signing = %+v", byID["signing"])
	}
	for id, c := range byID {
		if !c.OK || c.Detail != "" {
			t.Errorf("%s = %+v, want ok without a detail", id, c)
		}
		if required := id != "mise" && id != "container_runtime"; c.Required != required {
			t.Errorf("%s required = %v", id, c.Required)
		}
	}
	if byID["git"].Version != "2.47.1" || byID["claude"].Version != "2.1.332 (Claude Code)" || byID["container_runtime"].Version != "podman version 5.0.0" {
		t.Fatalf("versions = %+v", checks)
	}
	if len(RequiredFailures(checks)) != 0 {
		t.Fatal("required failures on a healthy device")
	}
	// The login is checked as a session would see it: without the credentials of the device.
	env, err := os.ReadFile(filepath.Join(dir, "claude.env"))
	if err != nil || strings.Contains(string(env), "ANTHROPIC_API_KEY") {
		t.Fatalf("environment of the login check: %v\n%s", err, env)
	}

	inv := CollectInventory(context.Background(), "test", "", state)
	if inv.GitVersion != "2.47.1" || inv.ClaudeVersion != "2.1.332 (Claude Code)" || inv.MiseVersion != "2026.1.0 linux-x64" || len(inv.Checks) != 8 {
		t.Fatalf("inventory = %+v", inv)
	}
	if inv.SigningKey != pub || !strings.HasPrefix(pub, "ssh-ed25519 AAAA") {
		t.Fatalf("signing key in the inventory = %q, key = %q", inv.SigningKey, pub)
	}
}

func TestDoctorSigning(t *testing.T) {
	state := t.TempDir()
	// ssh-keygen is there, the key is not.
	if c := signingCheck(state); c.OK || !strings.Contains(c.Detail, "argus-runner signing-key") {
		t.Fatalf("without a key = %+v", c)
	}
	if _, err := EnsureSigningKey(context.Background(), state); err != nil {
		t.Fatal(err)
	}
	if c := signingCheck(state); !c.OK || c.Detail != "" || !c.Required {
		t.Fatalf("with a key = %+v", c)
	}
	fakeTools(t, nil)
	if c := signingCheck(state); c.OK || !strings.Contains(c.Detail, "OpenSSH") {
		t.Fatalf("without ssh-keygen = %+v", c)
	}
	if _, err := EnsureSigningKey(context.Background(), t.TempDir()); err == nil || !strings.Contains(err.Error(), "ssh-keygen is missing") {
		t.Fatalf("key without ssh-keygen: %v", err)
	}
}

func TestEnsureSigningKey(t *testing.T) {
	// No agent and no home directory take part: the key is a file in the state directory.
	t.Setenv("SSH_AUTH_SOCK", "")
	t.Setenv("HOME", t.TempDir())
	state := filepath.Join(t.TempDir(), "state")
	if _, err := SigningKey(state); err == nil {
		t.Fatal("a key in an empty directory")
	}
	pub, err := EnsureSigningKey(context.Background(), state)
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(state, signingKeyFile))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("private key: %v, %v", fi, err)
	}
	private, _ := os.ReadFile(filepath.Join(state, signingKeyFile))
	if !strings.Contains(string(private), "OPENSSH PRIVATE KEY") || strings.Contains(pub, "PRIVATE") {
		t.Fatal("the key files are not an OpenSSH pair")
	}
	// A second call keeps the key: it is registered at GitHub.
	if again, err := EnsureSigningKey(context.Background(), state); err != nil || again != pub {
		t.Fatalf("second call = %q, %v", again, err)
	}
	// A lost public half comes back from the private key.
	if err := os.Remove(filepath.Join(state, signingKeyFile+".pub")); err != nil {
		t.Fatal(err)
	}
	restored, err := EnsureSigningKey(context.Background(), state)
	if err != nil || strings.Fields(restored)[1] != strings.Fields(pub)[1] {
		t.Fatalf("restored = %q, %v, want the key of %q", restored, err, pub)
	}
	if left, _ := os.ReadDir(os.Getenv("HOME")); len(left) != 0 {
		t.Fatalf("the home directory was written to: %v", left)
	}
}

func TestDoctorEmptyDevice(t *testing.T) {
	fakeTools(t, nil)
	checks := doctor(context.Background(), "linux", "", t.TempDir())
	for id, c := range checksByID(t, checks) {
		// An empty configuration directory holds nothing foreign.
		if id == "knowledge" {
			continue
		}
		if c.OK || c.Version != "" {
			t.Errorf("%s = %+v, want a failure", id, c)
		}
		// Every failure says in one sentence what to do.
		if c.Detail == "" || !strings.HasSuffix(c.Detail, ".") && !strings.HasSuffix(c.Detail, "sh") {
			t.Errorf("%s has the detail %q", id, c.Detail)
		}
	}
	failed := RequiredFailures(checks)
	if len(failed) != 5 || failed[0].ID != "git" || failed[3].ID != "sandbox" || failed[4].ID != "signing" {
		t.Fatalf("required failures = %+v", failed)
	}
}

func TestDoctorLogin(t *testing.T) {
	tests := []struct {
		name, status, exit string
		ok                 bool
		detail             string
	}{
		{"logged in", `{"loggedIn":true}`, "0", true, ""},
		{"logged out", `{"loggedIn":false,"authMethod":"none"}`, "1", false, "`argus-runner login`"},
		{"no such command", `error: unknown command`, "1", true, "could not be checked"},
		{"other json", `{"authMethod":"claude.ai"}`, "0", true, "could not be checked"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fakeTools(t, map[string]string{"claude": fakeClaudeCLI(tt.status, tt.exit)})
			c := checksByID(t, doctor(context.Background(), "darwin", "", t.TempDir()))["claude_login"]
			if c.OK != tt.ok || !strings.Contains(c.Detail, tt.detail) || (tt.detail == "") != (c.Detail == "") {
				t.Fatalf("check = %+v", c)
			}
		})
	}
}

func TestDoctorSandbox(t *testing.T) {
	fakeTools(t, map[string]string{"bwrap": "exit 0"})
	if c := sandboxCheck("linux"); c.OK || !strings.Contains(c.Detail, "bubblewrap socat") {
		t.Fatalf("linux without socat = %+v", c)
	}
	if c := sandboxCheck("darwin"); !c.OK || c.Detail != "" {
		t.Fatalf("darwin = %+v", c)
	}
	if c := sandboxCheck("windows"); c.OK || c.Detail == "" {
		t.Fatalf("windows = %+v", c)
	}
}

func TestGitVersionOK(t *testing.T) {
	for line, want := range map[string]bool{
		"2.45.1":                    true,
		"2.45.0":                    false,
		"2.56.1":                    true,
		"2.46":                      true,
		"3.0.0":                     true,
		"1.9.5":                     false,
		"2.39.5 (Apple Git-154)":    true,
		"2.39.3 (Apple Git-146)":    false,
		"2.44.0":                    false,
		"2.44.1":                    true,
		"2.43.4":                    true,
		"2.38.9":                    false,
		"2.47.1.windows.1":          true,
		"something without numbers": false,
	} {
		if got := gitVersionOK(line); got != want {
			t.Errorf("gitVersionOK(%q) = %v, want %v", line, got, want)
		}
	}
	fakeTools(t, map[string]string{"git": `echo "git version 2.39.3 (Apple Git-146)"`})
	if c := checksByID(t, doctor(context.Background(), "darwin", "", t.TempDir()))["git"]; c.OK || !strings.Contains(c.Detail, "2.45.1") || !strings.Contains(c.Detail, "--skip-checks") || c.Version == "" {
		t.Fatalf("old git = %+v", c)
	}
}

func TestServiceDefinitions(t *testing.T) {
	spec := ServiceSpec{Binary: `/opt/my tools/argus-runner`, StateDir: `/home/a&b/.config/argus`, Path: "/opt/x/bin:/usr/bin"}

	plist := LaunchdPlist(spec)
	for _, want := range []string{
		"<string>io.argus.runner</string>",
		"<string>/opt/my tools/argus-runner</string>\n\t\t<string>run</string>",
		"<key>ARGUS_HOME</key>\n\t\t<string>/home/a&amp;b/.config/argus</string>",
		"<key>PATH</key>\n\t\t<string>/opt/x/bin:/usr/bin</string>",
		"<key>KeepAlive</key>\n\t<true/>",
		"<key>RunAtLoad</key>\n\t<true/>",
		"<key>StandardErrorPath</key>\n\t<string>/home/a&amp;b/.config/argus/runner.log</string>",
	} {
		if !strings.Contains(plist, want) {
			t.Errorf("plist lacks %q:\n%s", want, plist)
		}
	}

	// A percent sign is a specifier everywhere, a dollar sign a variable in ExecStart only.
	spec = ServiceSpec{Binary: `/opt/my $tools/50%/argus-runner`, StateDir: `/home/50%/$argus`, Path: "/opt/x $y/bin:/usr/bin"}
	unit, err := SystemdUnit(spec)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`ExecStart="/opt/my $$tools/50%%/argus-runner" run` + "\n",
		`Environment="ARGUS_HOME=/home/50%%/$argus"` + "\n",
		`Environment="PATH=/opt/x $y/bin:/usr/bin"` + "\n",
		"Restart=on-failure\n",
		"WantedBy=default.target\n",
	} {
		if !strings.Contains(unit, want) {
			t.Errorf("unit lacks %q:\n%s", want, unit)
		}
	}

	// What could start a new line or end the quotes is refused.
	good := ServiceSpec{Binary: "/usr/bin/argus-runner", StateDir: "/home/u/.config/argus", Path: "/usr/bin"}
	for name, mutate := range map[string]func(*ServiceSpec){
		"newline in the binary":  func(s *ServiceSpec) { s.Binary = "/usr/bin/argus-runner\nExecStartPre=/bin/evil" },
		"newline in the state":   func(s *ServiceSpec) { s.StateDir = "/home/u\n[Service]" },
		"newline in the path":    func(s *ServiceSpec) { s.Path = "/usr/bin:/x\nExecStartPre=/bin/evil" },
		"tab in the path":        func(s *ServiceSpec) { s.Path = "/usr/bin:/a\tb" },
		"quote in the state":     func(s *ServiceSpec) { s.StateDir = `/home/"u"` },
		"backslash in the state": func(s *ServiceSpec) { s.StateDir = `/home/u\x` },
	} {
		spec := good
		mutate(&spec)
		if unit, err := SystemdUnit(spec); err == nil || unit != "" || !strings.Contains(err.Error(), "systemd unit") {
			t.Errorf("%s: unit %q, error %v", name, unit, err)
		}
	}
}

func TestServicePath(t *testing.T) {
	lookup := func(found map[string]string) func(string) (string, error) {
		return func(name string) (string, error) {
			if p, ok := found[name]; ok {
				return p, nil
			}
			return "", errors.New("not found")
		}
	}
	got := ServicePath(lookup(map[string]string{"git": "/opt/homebrew/bin/git", "claude": "/home/u/.local/bin/claude", "mise": "/opt/homebrew/bin/mise"}),
		"/home/u/tools/argus-runner", "/home/u")
	if want := "/home/u/tools:/opt/homebrew/bin:/home/u/.local/bin:/home/u/.local/share/mise/shims:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"; got != want {
		t.Fatalf("path = %q, want %q", got, want)
	}
	// A fresh machine: the installers put mise and claude into ~/.local/bin, which is not on
	// the PATH of the shell that installs the service. The service still finds them.
	got = ServicePath(lookup(map[string]string{"git": "/usr/bin/git"}), "/home/u/.local/bin/argus-runner", "/home/u")
	if want := "/home/u/.local/bin:/usr/bin:/home/u/.local/share/mise/shims:/usr/local/bin:/bin:/usr/sbin:/sbin"; got != want {
		t.Fatalf("path on a fresh machine = %q, want %q", got, want)
	}
}

// A service whose PATH lacks a required tool is not started: the runner would refuse to
// run and the service manager would restart it forever.
func TestServiceInstallChecksTheServicePath(t *testing.T) {
	for _, goos := range []string{"darwin", "linux"} {
		t.Run(goos, func(t *testing.T) {
			var calls []string
			s := newTestService(t, goos, &calls)
			var checkedWith string
			s.Check = func(path string) []api.Check {
				checkedWith = path
				return []api.Check{
					{ID: "git", Required: true, OK: true},
					{ID: "claude", Required: true, Detail: "Install Claude Code."},
					{ID: "mise", Detail: "Install mise."},
				}
			}
			err := s.Install()
			out := s.Stdout.(*strings.Builder).String()
			if err == nil || !strings.Contains(err.Error(), "argus-runner service install") {
				t.Fatalf("install: %v", err)
			}
			if checkedWith != s.Spec.Path || len(calls) != 0 {
				t.Fatalf("checked with %q, service manager calls %q", checkedWith, calls)
			}
			if !strings.Contains(out, "NOT installed") || !strings.Contains(out, "claude: Install Claude Code.") || strings.Contains(out, "is started") || strings.Contains(out, "mise:") {
				t.Fatalf("output:\n%s", out)
			}
			// No definition is left behind: launchd would load it at the next login.
			file, _ := s.File()
			if _, err := os.Stat(file); !os.IsNotExist(err) {
				t.Fatalf("the definition exists after a refused install: %v", err)
			}
		})
	}
}

func TestServiceBootstrapRetries(t *testing.T) {
	var calls []string
	s := newTestService(t, "darwin", &calls)
	failures, pauses := 3, 0
	s.Sleep = func(time.Duration) { pauses++ }
	s.Run = func(name string, args ...string) (string, error) {
		calls = append(calls, args[0])
		if args[0] == "bootstrap" && failures > 0 {
			failures--
			return "Bootstrap failed: 5: Input/output error", errors.New("exit status 5")
		}
		return "", nil
	}
	if err := s.Install(); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(calls, " "); got != "bootout bootstrap bootstrap bootstrap bootstrap" || pauses != 3 {
		t.Fatalf("calls = %q, pauses = %d", got, pauses)
	}

	// It gives up with the answer of launchctl.
	failures, calls = 100, nil
	err := s.Install()
	if err == nil || !strings.Contains(err.Error(), "Input/output error") || len(calls) != 1+bootstrapAttempts {
		t.Fatalf("install: %v, calls %q", err, calls)
	}
	if out := s.Stdout.(*strings.Builder).String(); strings.Count(out, "is started") != 1 {
		t.Fatalf("a failed start was reported as started:\n%s", out)
	}
}

// newTestService is a service in a temporary home with a recorded service manager.
func newTestService(t *testing.T, goos string, calls *[]string) Service {
	t.Helper()
	root := t.TempDir()
	state := filepath.Join(root, "state")
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := saveState(state, Config{ServerURL: "https://argus.example", DeviceID: "dev-1", Slots: 1}, key); err != nil {
		t.Fatal(err)
	}
	return Service{
		GOOS:   goos,
		Home:   filepath.Join(root, "home"),
		UID:    501,
		Spec:   ServiceSpec{Binary: "/usr/local/bin/argus-runner", StateDir: state, Path: "/usr/bin:/bin"},
		Stdout: &strings.Builder{},
		Sleep:  func(time.Duration) {},
		Check:  func(string) []api.Check { return []api.Check{{ID: "git", Required: true, OK: true}} },
		Run: func(name string, args ...string) (string, error) {
			*calls = append(*calls, name+" "+strings.Join(args, " "))
			return "manager output", nil
		},
	}
}

func TestServiceInstallUninstall(t *testing.T) {
	tests := []struct {
		goos, file    string
		install, stop []string
	}{
		{"darwin", "Library/LaunchAgents/io.argus.runner.plist",
			[]string{"launchctl bootout gui/501/io.argus.runner", "launchctl bootstrap gui/501 %FILE%"},
			[]string{"launchctl bootout gui/501/io.argus.runner"}},
		{"linux", ".config/systemd/user/argus-runner.service",
			[]string{"systemctl --user daemon-reload", "systemctl --user enable argus-runner.service", "systemctl --user restart argus-runner.service"},
			[]string{"systemctl --user disable --now argus-runner.service", "systemctl --user daemon-reload"}},
	}
	for _, tt := range tests {
		t.Run(tt.goos, func(t *testing.T) {
			var calls []string
			s := newTestService(t, tt.goos, &calls)
			file := filepath.Join(s.Home, tt.file)
			expect := func(want []string) {
				t.Helper()
				for i := range want {
					want[i] = strings.ReplaceAll(want[i], "%FILE%", file)
				}
				if strings.Join(calls, "\n") != strings.Join(want, "\n") {
					t.Fatalf("service manager calls = %q, want %q", calls, want)
				}
				calls = nil
			}

			if err := s.Install(); err != nil {
				t.Fatal(err)
			}
			text, err := os.ReadFile(file)
			if err != nil || !strings.Contains(string(text), "/usr/local/bin/argus-runner") || !strings.Contains(string(text), s.Spec.StateDir) {
				t.Fatalf("service file: %v\n%s", err, text)
			}
			expect(tt.install)
			out := s.Stdout.(*strings.Builder)
			if tt.goos == "linux" && !strings.Contains(out.String(), "loginctl enable-linger") {
				t.Fatalf("no hint about lingering:\n%s", out)
			}
			if !strings.Contains(out.String(), "its sessions ended") {
				t.Fatalf("no word about the sessions of a running runner:\n%s", out)
			}

			if err := s.Status(); err != nil || !strings.Contains(out.String(), "manager output") {
				t.Fatalf("status: %v\n%s", err, out)
			}
			calls = nil

			if err := s.Uninstall(); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(file); !os.IsNotExist(err) {
				t.Fatalf("service file still exists: %v", err)
			}
			expect(tt.stop)
			// The enrolment stays, and a second uninstall is no error.
			if _, _, err := LoadState(s.Spec.StateDir); err != nil {
				t.Fatal(err)
			}
			if err := s.Uninstall(); err != nil {
				t.Fatal(err)
			}
			out.Reset()
			if err := s.Status(); err != nil || !strings.Contains(out.String(), "Not installed") {
				t.Fatalf("status: %v\n%s", err, out)
			}
		})
	}
}

func TestServiceNoStartAndRefusals(t *testing.T) {
	var calls []string
	s := newTestService(t, "darwin", &calls)
	s.NoStart = true
	if err := s.Install(); err != nil {
		t.Fatal(err)
	}
	if err := s.Uninstall(); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 0 {
		t.Fatalf("the service manager was called: %q", calls)
	}

	// Without an enrolment there is nothing to run.
	s.Spec.StateDir = filepath.Join(t.TempDir(), "empty")
	if err := s.Install(); err == nil || !strings.Contains(err.Error(), "argus-runner enrol") {
		t.Fatalf("install without enrolment: %v", err)
	}
	s.GOOS = "plan9"
	if err := s.Install(); err == nil {
		t.Fatal("install on an unsupported system succeeded")
	}
}
