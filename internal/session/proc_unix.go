//go:build unix

package session

import (
	"os/exec"
	"syscall"
)

// setProcessGroup puts the child in its own group, so one signal reaches its helpers too.
func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// signalGroup sends SIGTERM, or SIGKILL when force is set, to the whole group.
func signalGroup(cmd *exec.Cmd, force bool) {
	if cmd.Process == nil {
		return
	}
	sig := syscall.SIGTERM
	if force {
		sig = syscall.SIGKILL
	}
	// A negative pid addresses the group. Errors mean the group is already gone.
	_ = syscall.Kill(-cmd.Process.Pid, sig)
}
