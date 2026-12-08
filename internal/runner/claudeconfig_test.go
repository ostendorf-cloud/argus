//go:build unix

package runner

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeLoginCLI is a claude whose login state is the file logged-in in its configuration
// directory. It records the environment and the arguments of a login.
const fakeLoginCLI = `case "$1" in
  --version) echo "2.1.332 (Claude Code)" ;;
  auth)
    case "$2" in
      status)
        printf '%s\n' "CLAUDE_CONFIG_DIR=$CLAUDE_CONFIG_DIR" > "$0.status-env"
        if [ -f "$CLAUDE_CONFIG_DIR/logged-in" ]; then echo '{"loggedIn":true}'; exit 0; fi
        echo '{"loggedIn":false}'; exit 1 ;;
      login)
        printf '%s\n' "CLAUDE_CONFIG_DIR=$CLAUDE_CONFIG_DIR" "ANTHROPIC_API_KEY=$ANTHROPIC_API_KEY" \
          "CLAUDE_CODE_OAUTH_TOKEN=$CLAUDE_CODE_OAUTH_TOKEN" "DISPLAY=$DISPLAY" > "$0.login-env"
        printf '%s\n' "$@" > "$0.login-args"
        : > "$CLAUDE_CONFIG_DIR/logged-in" ;;
    esac ;;
  *) exit 64 ;;
esac`

// asTerminal makes Login see a terminal for the length of the test.
func asTerminal(t *testing.T) {
	t.Helper()
	old := isTerminal
	isTerminal = func(*os.File) bool { return true }
	t.Cleanup(func() { isTerminal = old })
}

func TestClaudeConfigDir(t *testing.T) {
	t.Setenv(ClaudeConfigDirEnv, "")
	state := t.TempDir()
	dir, err := ClaudeConfigDir(state)
	if err != nil || dir != filepath.Join(state, "claude") {
		t.Fatalf("default = %q, %v", dir, err)
	}
	t.Setenv(ClaudeConfigDirEnv, "  /srv/shared-claude  ")
	if dir, err = ClaudeConfigDir(state); err != nil || dir != "/srv/shared-claude" {
		t.Fatalf("override = %q, %v", dir, err)
	}
	t.Setenv(ClaudeConfigDirEnv, "relative/claude")
	if _, err = ClaudeConfigDir(state); err == nil || !strings.Contains(err.Error(), ClaudeConfigDirEnv) {
		t.Fatalf("relative override: %v", err)
	}
}

func TestClaudeConfigDirRejectsPatternCharacters(t *testing.T) {
	t.Setenv(ClaudeConfigDirEnv, "")
	// A state directory with such a character gives a default path with it.
	for _, c := range strings.Split(patternChars, "") {
		state := filepath.Join(t.TempDir(), "st"+c+"te")
		if _, err := ClaudeConfigDir(state); err == nil || !strings.Contains(err.Error(), "must not contain any of") {
			t.Errorf("default path with %q: %v", c, err)
		}
		t.Setenv(ClaudeConfigDirEnv, filepath.Join(t.TempDir(), "cl"+c+"ude"))
		if _, err := ClaudeConfigDir(t.TempDir()); err == nil || !strings.Contains(err.Error(), "must not contain any of") {
			t.Errorf("override with %q: %v", c, err)
		}
		t.Setenv(ClaudeConfigDirEnv, "")
	}
	// A symlink whose target holds one is refused as well.
	target := filepath.Join(t.TempDir(), "t[x]")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv(ClaudeConfigDirEnv, link)
	if _, err := ClaudeConfigDir(t.TempDir()); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("symlink to a pattern path: %v", err)
	}
}

func TestEnsureClaudeConfigDir(t *testing.T) {
	t.Setenv(ClaudeConfigDirEnv, "")
	state := filepath.Join(t.TempDir(), "state")
	dir, err := EnsureClaudeConfigDir(state)
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("created directory: %v, %v", fi, err)
	}
	// A directory that exists with a wider mode is tightened.
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureClaudeConfigDir(state); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
		t.Fatalf("mode after the second call = %v", fi.Mode().Perm())
	}
	// A directory the owner provides is created, and its mode stays as the owner made it.
	provided := filepath.Join(t.TempDir(), "shared")
	if err := os.Mkdir(provided, 0o750); err != nil {
		t.Fatal(err)
	}
	t.Setenv(ClaudeConfigDirEnv, provided)
	if got, err := EnsureClaudeConfigDir(state); err != nil || got != provided {
		t.Fatalf("provided = %q, %v", got, err)
	}
	if fi, _ := os.Stat(provided); fi.Mode().Perm() != 0o750 {
		t.Fatalf("mode of the provided directory = %v", fi.Mode().Perm())
	}
}

func TestSessionEnvSetsTheConfigDir(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "/home/someone/.claude")
	env := sessionEnv("/argus/claude", nil)
	var found []string
	for _, kv := range env {
		if strings.HasPrefix(kv, "CLAUDE_CONFIG_DIR=") {
			found = append(found, kv)
		}
	}
	if len(found) != 1 || found[0] != "CLAUDE_CONFIG_DIR=/argus/claude" {
		t.Fatalf("CLAUDE_CONFIG_DIR in the session environment = %q", found)
	}
}

func TestDoctorLoginUsesTheConfigDir(t *testing.T) {
	t.Setenv(ClaudeConfigDirEnv, "")
	// The login of the user does not count.
	t.Setenv("CLAUDE_CONFIG_DIR", "/home/someone/.claude")
	state := t.TempDir()
	dir := fakeTools(t, map[string]string{"claude": fakeLoginCLI})
	checks := checksByID(t, doctor(context.Background(), "darwin", "", state))
	c := checks["claude_login"]
	if c.OK || !c.Required || !strings.Contains(c.Detail, "`argus-runner login`") {
		t.Fatalf("without a login = %+v", c)
	}
	if len(RequiredFailures(doctor(context.Background(), "darwin", "", state))) == 0 {
		t.Fatal("a missing login is not a required failure")
	}
	env, err := os.ReadFile(filepath.Join(dir, "claude.status-env"))
	if err != nil || !strings.Contains(string(env), "CLAUDE_CONFIG_DIR="+filepath.Join(state, "claude")+"\n") || strings.Contains(string(env), "/home/someone") {
		t.Fatalf("environment of the login check: %v\n%s", err, env)
	}
	if fi, err := os.Stat(filepath.Join(state, "claude")); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("the check made no 0700 directory: %v, %v", fi, err)
	}
	if !LoginMissing(context.Background(), "", state) {
		t.Fatal("LoginMissing = false without a login")
	}

	if err := os.WriteFile(filepath.Join(state, "claude", "logged-in"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if c := checksByID(t, doctor(context.Background(), "darwin", "", state))["claude_login"]; !c.OK || c.Detail != "" {
		t.Fatalf("with a login = %+v", c)
	}
	if LoginMissing(context.Background(), "", state) {
		t.Fatal("LoginMissing = true with a login")
	}

	// The override names another directory, and a relative one fails the check.
	other := t.TempDir()
	t.Setenv(ClaudeConfigDirEnv, other)
	if c := checksByID(t, doctor(context.Background(), "darwin", "", state))["claude_login"]; c.OK {
		t.Fatalf("the login of the state directory counted for %s: %+v", other, c)
	}
	t.Setenv(ClaudeConfigDirEnv, "relative")
	if c := checksByID(t, doctor(context.Background(), "darwin", "", state))["claude_login"]; c.OK || !strings.Contains(c.Detail, "absolute") {
		t.Fatalf("relative override = %+v", c)
	}
}

func TestLoginNeedsATerminal(t *testing.T) {
	t.Setenv(ClaudeConfigDirEnv, "")
	state := t.TempDir()
	dir := fakeTools(t, map[string]string{"claude": fakeLoginCLI})
	// A pipe is no terminal.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close(); _ = w.Close() }()
	err = Login(context.Background(), LoginOptions{Dir: state, Stdin: r, Stdout: io.Discard, Stderr: io.Discard})
	if err == nil || !strings.Contains(err.Error(), "needs a terminal") {
		t.Fatalf("login without a terminal: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "claude.login-env")); err == nil {
		t.Fatal("claude ran without a terminal")
	}
	// Neither is /dev/null, nor a missing file.
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = null.Close() }()
	if isTerminal(null) || isTerminal(nil) {
		t.Fatal("/dev/null or nil counts as a terminal")
	}
}

func TestLoginRunsTheCLIWithTheConfigDir(t *testing.T) {
	t.Setenv(ClaudeConfigDirEnv, "")
	t.Setenv("CLAUDE_CONFIG_DIR", "/home/someone/.claude")
	t.Setenv("ANTHROPIC_API_KEY", "device-secret")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "device-secret")
	t.Setenv("DISPLAY", "seven") // a browser of the user is found through variables like this
	asTerminal(t)
	state := filepath.Join(t.TempDir(), "state")
	dir := fakeTools(t, map[string]string{"claude": fakeLoginCLI})
	var out strings.Builder
	err := Login(context.Background(), LoginOptions{Dir: state, Args: []string{"--console"}, Stdin: os.Stdin, Stdout: &out, Stderr: io.Discard})
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	want := filepath.Join(state, "claude")
	env, err := os.ReadFile(filepath.Join(dir, "claude.login-env"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(env), "\nCLAUDE_CONFIG_DIR="+want+"\n") && !strings.HasPrefix(string(env), "CLAUDE_CONFIG_DIR="+want+"\n") {
		t.Fatalf("login environment lacks the configuration directory:\n%s", env)
	}
	if strings.Contains(string(env), "device-secret") || strings.Contains(string(env), "/home/someone") || !strings.Contains(string(env), "DISPLAY=seven") {
		t.Fatalf("login environment:\n%s", env)
	}
	if args, _ := os.ReadFile(filepath.Join(dir, "claude.login-args")); string(args) != "auth\nlogin\n--console\n" {
		t.Fatalf("login arguments = %q", args)
	}
	if fi, err := os.Stat(want); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("configuration directory: %v, %v", fi, err)
	}
	if !strings.Contains(out.String(), want) {
		t.Fatalf("output = %q", out.String())
	}
}

func TestLoginFailsWhenNoLoginResults(t *testing.T) {
	t.Setenv(ClaudeConfigDirEnv, "")
	asTerminal(t)
	// A claude whose login exits 0 and leaves nothing.
	fakeTools(t, map[string]string{"claude": `case "$2" in status) echo '{"loggedIn":false}'; exit 1 ;; esac`})
	err := Login(context.Background(), LoginOptions{Dir: t.TempDir(), Stdin: os.Stdin, Stdout: io.Discard, Stderr: io.Discard})
	if err == nil || !strings.Contains(err.Error(), "still has none") {
		t.Fatalf("login: %v", err)
	}
}

func TestServiceDefinitionsCarryTheConfigDirOnlyWhenSet(t *testing.T) {
	spec := ServiceSpec{Binary: "/usr/bin/argus-runner", StateDir: "/home/u/.config/argus", Path: "/usr/bin"}
	plist := LaunchdPlist(spec)
	unit, err := SystemdUnit(spec)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plist, ClaudeConfigDirEnv) || strings.Contains(unit, ClaudeConfigDirEnv) {
		t.Fatalf("an unset directory is in the definitions:\n%s\n%s", plist, unit)
	}
	spec.ClaudeConfigDir = "/srv/50%/claude&"
	plist = LaunchdPlist(spec)
	unit, err = SystemdUnit(spec)
	if err != nil {
		t.Fatal(err)
	}
	if want := "<key>" + ClaudeConfigDirEnv + "</key>\n\t\t<string>/srv/50%/claude&amp;</string>"; !strings.Contains(plist, want) {
		t.Fatalf("plist lacks %q:\n%s", want, plist)
	}
	if want := "Environment=\"" + ClaudeConfigDirEnv + "=/srv/50%%/claude&\"\n"; !strings.Contains(unit, want) {
		t.Fatalf("unit lacks %q:\n%s", want, unit)
	}
	spec.ClaudeConfigDir = `/srv/"claude"`
	if _, err := SystemdUnit(spec); err == nil || !strings.Contains(err.Error(), ClaudeConfigDirEnv) {
		t.Fatalf("a quote in the directory: %v", err)
	}
}

func TestNewServiceTakesTheConfigDirFromTheEnvironment(t *testing.T) {
	t.Setenv(ClaudeConfigDirEnv, "/srv/claude")
	s, err := NewService(t.TempDir(), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if s.Spec.ClaudeConfigDir != "/srv/claude" {
		t.Fatalf("spec = %+v", s.Spec)
	}
	t.Setenv(ClaudeConfigDirEnv, "")
	if s, err = NewService(t.TempDir(), io.Discard); err != nil || s.Spec.ClaudeConfigDir != "" {
		t.Fatalf("spec = %+v, %v", s.Spec, err)
	}
}
