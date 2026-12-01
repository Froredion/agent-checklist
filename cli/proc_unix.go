//go:build !windows

package main

import (
	"os"
	"os/exec"
	"syscall"
)

func isTerminal(f *os.File) bool {
	st, err := f.Stat()
	if err != nil || st.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	// /dev/null is a character device too, and a script that redirects to it can't answer anything.
	null, err := os.Stat(os.DevNull)
	return err != nil || !os.SameFile(st, null)
}

// These are for Windows.
func prepareBatch(*exec.Cmd, []string)  {}
func windowsPowerShell() string         { return "powershell" }
func windowsWatchCommand(string) string { return "" }
func windowsRunValueWorks() bool        { return false }
func refreshRunValue(string)            {}

// chainedCommand starts the notify program agentping replaced in Codex's config.
func chainedCommand(argv []string, payload string) *exec.Cmd {
	cmd := exec.Command(argv[0], append(argv[1:len(argv):len(argv)], payload)...)
	detach(cmd)
	return cmd
}

// tieToThisProcess is for Windows.
func tieToThisProcess(*exec.Cmd) func() { return func() {} }

// processAlive says a process with this id exists. EPERM means it does, run by someone else.
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}
