//go:build !unix

package session

import "os/exec"

// Windows is untested. Without process groups only the child itself stops.
func setProcessGroup(cmd *exec.Cmd) {}

func signalGroup(cmd *exec.Cmd, force bool) {
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
