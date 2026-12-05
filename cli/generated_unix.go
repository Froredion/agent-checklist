//go:build !windows

package main

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// processTable lists every process from ps: pid, parent, command line.
func processTable() map[int]procInfo {
	out, err := exec.Command("ps", "-A", "-o", "pid=,ppid=,args=").Output()
	if err != nil {
		return nil
	}
	return parsePS(string(out), isFile)
}

func isFile(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

// parsePS reads ps's "pid ppid args" lines. The executable is the first word of args, unless its path has spaces in it
// (Claude's desktop app runs Claude Code from ~/Library/Application Support): then the longest leading part that is a
// file. Only for a path, so a plain "claude -p" costs no stat.
func parsePS(out string, exists func(string) bool) map[int]procInfo {
	m := map[int]procInfo{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 3 {
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		ppid, err2 := strconv.Atoi(f[1])
		if err1 != nil || err2 != nil {
			continue
		}
		words := f[2:]
		m[pid] = procInfo{ppid: ppid, args: strings.Join(words, " "), exe: func() string {
			if strings.HasPrefix(words[0], "/") && !exists(words[0]) {
				for i := len(words); i > 1; i-- {
					if p := strings.Join(words[:i], " "); exists(p) {
						return p
					}
				}
			}
			return words[0]
		}}
	}
	return m
}
