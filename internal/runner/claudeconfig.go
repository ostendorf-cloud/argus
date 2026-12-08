package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	// ClaudeConfigDirEnv names the configuration directory the owner provides instead of
	// <state dir>/claude. The path must be absolute.
	ClaudeConfigDirEnv = "ARGUS_CLAUDE_CONFIG_DIR"

	claudeConfigDirName = "claude"
	// credentialsFile is where the CLI keeps its login in a configuration directory. On
	// Linux that is the only place. On macOS the login lies in the keychain, and the file is
	// the fallback when the keychain rejects the write (authentication page of the Claude
	// Code documentation).
	credentialsFile = ".credentials.json"
)

// ProvidedClaudeConfigDir is the directory the owner names in ARGUS_CLAUDE_CONFIG_DIR.
// Empty means the runner uses its own.
func ProvidedClaudeConfigDir() string { return strings.TrimSpace(os.Getenv(ClaudeConfigDirEnv)) }

// ClaudeConfigDir is the configuration directory of the sessions: the one the owner
// provides, else "claude" in the state directory. Sessions never use ~/.claude.
func ClaudeConfigDir(stateDir string) (string, error) {
	var dir string
	if provided := ProvidedClaudeConfigDir(); provided != "" {
		if !filepath.IsAbs(provided) {
			return "", fmt.Errorf("%s=%s must be an absolute path", ClaudeConfigDirEnv, provided)
		}
		dir = filepath.Clean(provided)
	} else {
		abs, err := filepath.Abs(stateDir)
		if err != nil {
			return "", err
		}
		dir = filepath.Join(abs, claudeConfigDirName)
	}
	// The path goes into Read and Edit deny rules, where these characters act as patterns.
	if strings.ContainsAny(dir, patternChars) {
		return "", fmt.Errorf("the configuration directory %s must not contain any of %s. Set %s to another path", dir, patternChars, ClaudeConfigDirEnv)
	}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil && strings.ContainsAny(resolved, patternChars) {
		return "", fmt.Errorf("the target of the symlink, %s, must not contain any of %s", resolved, patternChars)
	}
	return dir, nil
}

// EnsureClaudeConfigDir creates the configuration directory with mode 0700. The mode of a
// directory the owner provided is not touched: it may be shared on purpose.
func EnsureClaudeConfigDir(stateDir string) (string, error) {
	dir, err := ClaudeConfigDir(stateDir)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if ProvidedClaudeConfigDir() == "" {
		// MkdirAll keeps the mode of an existing directory.
		if err := os.Chmod(dir, 0o700); err != nil {
			return "", err
		}
	}
	return dir, nil
}

// withConfigDir returns env with CLAUDE_CONFIG_DIR set to dir and no other value of it.
func withConfigDir(env []string, dir string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if name, _, _ := strings.Cut(kv, "="); name != "CLAUDE_CONFIG_DIR" {
			out = append(out, kv)
		}
	}
	return append(out, "CLAUDE_CONFIG_DIR="+dir)
}

// LoginHint is the one line that names the fix for a missing login.
const LoginHint = "Sessions need a login of their own. Run `argus-runner login` once."

// LoginMissing reports whether the CLI is installed and sure that the configuration
// directory holds no login. A CLI that cannot answer does not count as missing.
func LoginMissing(ctx context.Context, claudePath, stateDir string) bool {
	if claudePath == "" {
		claudePath = "claude"
	}
	if _, err := exec.LookPath(claudePath); err != nil {
		return false
	}
	c := loginCheck(ctx, claudePath, true, stateDir)
	return !c.OK
}

// LoginOptions are the inputs of Login.
type LoginOptions struct {
	// Dir is the state directory.
	Dir string
	// ClaudePath is the claude binary. Empty means `claude` from PATH.
	ClaudePath string
	// Args are passed on to `claude auth login`, for example --console or --sso.
	Args           []string
	Stdin          *os.File
	Stdout, Stderr io.Writer
}

// isTerminal reports whether f is a terminal. Without a package outside the standard
// library the test is: a character device that is not /dev/null. Tests replace it.
var isTerminal = func(f *os.File) bool {
	if f == nil {
		return false
	}
	fi, err := f.Stat()
	if err != nil || fi.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	if null, err := os.Stat(os.DevNull); err == nil && os.SameFile(fi, null) {
		return false
	}
	return true
}

// loginEnv is the environment of the login: the one of the runner, so a browser and its
// display are found, without the credentials a login must not pick up, and with the
// configuration directory of the sessions.
func loginEnv(dir string) []string {
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "ANTHROPIC_") || name == "CLAUDE_CODE_OAUTH_TOKEN" {
			continue
		}
		env = append(env, kv)
	}
	return withConfigDir(env, dir)
}

// Login runs the interactive login of the CLI for the configuration directory of the
// sessions. It needs a terminal: the login asks for a browser step and may ask for a code.
func Login(ctx context.Context, o LoginOptions) error {
	if !isTerminal(o.Stdin) {
		return errors.New("login needs a terminal: the sign in is interactive. Run `argus-runner login` in a terminal of the device, for example over ssh with -t")
	}
	dir, err := EnsureClaudeConfigDir(o.Dir)
	if err != nil {
		return err
	}
	claudePath := o.ClaudePath
	if claudePath == "" {
		claudePath = "claude"
	}
	cmd := exec.CommandContext(ctx, claudePath, append([]string{"auth", "login"}, o.Args...)...)
	cmd.Env = loginEnv(dir)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = o.Stdin, o.Stdout, o.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("claude auth login: %w", err)
	}
	if c := loginCheck(ctx, claudePath, true, o.Dir); !c.OK {
		return fmt.Errorf("the login finished, but the configuration directory %s still has none", dir)
	}
	_, _ = fmt.Fprintf(o.Stdout, "Signed in. Sessions use the configuration directory %s.\n", dir)
	return nil
}
