//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

// hideConsole is for Windows.
func hideConsole(cmd *exec.Cmd) {}

// detach starts the child in its own session, so it outlives the hook and the tool's process group.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
