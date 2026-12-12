//go:build unix

// Package e2e drives the real server and the real runner together. The server runs on a loopback
// port against PostgreSQL, the runner runs in this process against a state directory of its own,
// git remotes are bare repositories in a temporary directory, and only GitHub and the agent CLI
// are fakes. The suite needs ARGUS_TEST_DATABASE_URL, like the tests of the server.
//
// The scenarios run side by side, at most four at a time (ARGUS_E2E_PARALLEL changes that). A
// scenario takes 5 to 40 seconds alone, a hang ends in the watchdog of newStack after testBudget,
// and the whole package takes about two minutes with the race detector.
package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/runner"
)

// poolConns is the size of the connection pool of the server of one scenario, set through the
// database URL (pool_max_conns). The store would open 12 otherwise.
//
// The most connections the suite holds: parallelScenarios times poolConns (4 times 6 is 24 by
// default), plus one short connection of the scenario that sets up or drops its schema at the
// same time, so at most 28 and under the 100 of a default PostgreSQL.
const poolConns = 6

// scenarios limits the scenarios that hold a stack at the same time.
var scenarios = make(chan struct{}, parallelScenarios())

func parallelScenarios() int {
	if n, err := strconv.Atoi(os.Getenv("ARGUS_E2E_PARALLEL")); err == nil && n > 0 {
		return n
	}
	return 4
}

// helper is the program that plays the agent CLI and the command of a session. With the race
// detector the test binary needs about a second to start, and every session starts it several
// times, so TestMain builds a copy of the test binary without the detector once.
var helper string

// helperBinary is the file the links `claude` and `argus` point to.
func helperBinary() string {
	if helper != "" {
		return helper
	}
	self, err := os.Executable()
	if err != nil {
		panic(err)
	}
	return self
}

// buildHelper compiles the package again without the race detector. It returns "" when that is
// not possible, and the suite then uses the test binary itself.
func buildHelper(dir string) string {
	out := filepath.Join(dir, "e2e-helper")
	cmd := exec.Command("go", "test", "-c", "-o", out, ".")
	cmd.Env = append(os.Environ(), "GOFLAGS=-mod=readonly")
	if raw, err := cmd.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "e2e: the build of the helper without the race detector failed, the sessions use the slow race binary: %v\n%s\n", err, raw)
		return ""
	}
	return out
}

// checkGitVersion fails when git is older than 2.38. The fake merge of the suite applies the
// change of a branch to the current base with `git merge-tree --write-tree`, which that version
// introduced.
func checkGitVersion() error {
	out, err := exec.Command("git", "version").Output()
	if err != nil {
		return fmt.Errorf("git is needed and `git version` failed: %w", err)
	}
	var major, minor int
	if _, err := fmt.Sscanf(strings.TrimSpace(string(out)), "git version %d.%d", &major, &minor); err != nil {
		return fmt.Errorf("cannot read the git version from %q", strings.TrimSpace(string(out)))
	}
	if major < 2 || (major == 2 && minor < 38) {
		return fmt.Errorf("git 2.38 or newer is needed for `git merge-tree --write-tree` in the fake merge, found %d.%d", major, minor)
	}
	return nil
}

// fakeDirOf is the directory of the fake agent CLI of a scenario. The link `claude` lies in the
// root of the scenario, next to the directory fake.
func fakeDirOf() string {
	return filepath.Join(filepath.Dir(os.Args[0]), "fake")
}

// TestMain lets the test binary play two programs. A symbolic link named claude is the agent CLI
// a session starts, and the link named argus, which the runner puts on the PATH of a session, is
// the command of the session for reports and questions.
func TestMain(m *testing.M) {
	switch filepath.Base(os.Args[0]) {
	case "argus":
		os.Exit(runner.AgentCLI(os.Args[1:], os.Stdout, os.Stderr))
	case "claude":
		os.Exit(fakeClaude(os.Args[1:]))
	}
	// Every git call of the suite, the runner and the fake sessions ignores the configuration of
	// the machine, and no agent of the user takes part in signing. The values are the same for
	// every scenario, so they are set once for the process.
	for k, v := range map[string]string{
		"GIT_CONFIG_GLOBAL": os.DevNull, "GIT_CONFIG_NOSYSTEM": "1", "SSH_AUTH_SOCK": "", "ARGUS_OUT": "",
		"GIT_AUTHOR_NAME": "Test Author", "GIT_AUTHOR_EMAIL": "author@example.com",
		"GIT_COMMITTER_NAME": "Test Committer", "GIT_COMMITTER_EMAIL": "committer@example.com",
		runner.SigningKeyFileEnv: "", runner.AgentSocketEnv: "", runner.SigningKeyEnv: "", runner.ClaudeConfigDirEnv: "",
	} {
		_ = os.Setenv(k, v)
	}
	if os.Getenv(envURL) != "" {
		if err := checkGitVersion(); err != nil {
			fmt.Fprintln(os.Stderr, "e2e:", err)
			os.Exit(1)
		}
	}
	code := 1
	func() {
		if raceEnabled && os.Getenv(envURL) != "" {
			dir, err := os.MkdirTemp("", "e2e-helper")
			if err == nil {
				defer func() { _ = os.RemoveAll(dir) }()
				helper = buildHelper(dir)
			}
		}
		code = m.Run()
	}()
	os.Exit(code)
}
