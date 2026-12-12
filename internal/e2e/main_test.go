//go:build unix

// Package e2e drives the real server and the real runner together. The server runs on a loopback
// port against PostgreSQL, the runner runs in this process against a state directory of its own,
// git remotes are bare repositories in a temporary directory, and only GitHub and the agent CLI
// are fakes. The suite needs ARGUS_TEST_DATABASE_URL, like the tests of the server.
package e2e

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/runner"
)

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
	os.Exit(m.Run())
}
