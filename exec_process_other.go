//go:build !unix

package gocamel

import "os/exec"

// setExecProcessGroup does nothing: process groups are specific to Unix.
func setExecProcessGroup(*exec.Cmd) {}

// killExecProcessGroup kills the command itself.
func killExecProcessGroup(cmd *exec.Cmd) error {
	return cmd.Process.Kill()
}
