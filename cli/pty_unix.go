//go:build !windows

package main

import (
	"os"
	"os/exec"

	"github.com/creack/pty"
)

type unixPTY struct {
	*os.File
	cmd *exec.Cmd
}

// startPTY runs name in a new pseudo terminal, in its own session, with dir and env.
func startPTY(name string, args []string, dir string, env []string) (ptyProcess, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir, cmd.Env = dir, env
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 50, Cols: 200})
	if err != nil {
		return nil, err
	}
	return &unixPTY{File: f, cmd: cmd}, nil
}

func (p *unixPTY) Pid() int    { return p.cmd.Process.Pid }
func (p *unixPTY) Wait() error { return p.cmd.Wait() }
func (p *unixPTY) Kill() error { return p.cmd.Process.Kill() }
