//go:build unix

package gocamel

import (
	"os/exec"
	"syscall"
)

// setExecProcessGroup starts the command in its own process group, so that the
// processes it starts can be killed with it.
func setExecProcessGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

// killExecProcessGroup kills the command and its process group.
func killExecProcessGroup(cmd *exec.Cmd) error {
	return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}
