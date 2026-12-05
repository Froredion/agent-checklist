package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// A session another agent started (a `claude -p` or `codex exec` that a Claude Code or Codex session runs from its shell,
// often dozens at once, one per file or sheet) isn't one a person waits on: the session that started it reports back.
// Neither the hook's input nor the environment says so: the child inherits the parent's CLAUDE_CODE_ENTRYPOINT ("cli"
// from a terminal session, "sdk-ts" from an app) and Claude Code's process file calls it "interactive". The process tree
// does: above the hook is the session's own agent process, and above that, the agent that started it. On 2026-12-05 a
// session fanning work out to `claude -p` sent 77 "finished" alerts in five minutes.

// procInfo is one process: its parent and what it runs.
type procInfo struct {
	ppid int
	exe  func() string // the executable's path or name, worked out only for the processes a walk reaches
	args string        // the command line where the system gives it (not on Windows); for agents run by node
}

// name is the executable's base name without .exe or a login shell's dash. Case matters: Claude's desktop app is
// "Claude", and its sessions run Claude Code's "claude" below it.
func (p procInfo) name() string {
	if p.exe == nil {
		return ""
	}
	n := filepath.Base(strings.ReplaceAll(p.exe(), `\`, "/"))
	return strings.TrimPrefix(strings.TrimSuffix(strings.TrimSuffix(n, ".exe"), ".EXE"), "-")
}

// agentNames are the executables of coding agents that start sessions of their own.
var agentNames = map[string]bool{"claude": true, "codex": true, "gemini": true, "opencode": true}

// agentScripts are what node runs for an agent installed from npm.
var agentScripts = []string{"@anthropic-ai/claude-code", "@openai/codex", "@google/gemini-cli", "opencode-ai"}

func (p procInfo) agent() bool {
	name := p.name()
	if agentNames[name] {
		return true
	}
	if name == "node" || name == "bun" {
		for _, s := range agentScripts {
			if strings.Contains(p.args, s) {
				return true
			}
		}
	}
	return false
}

// startedByAgent says the agent process at or above pid (the session the hook runs for) was itself started by another
// agent's process. Agent processes right above each other are one session (npm's `node codex.js` starts the native
// codex); another session's agent is above something else, the shell its tool call ran.
func startedByAgent(pid int, procs map[int]procInfo) bool {
	own, gap := false, false
	for i := 0; i < 64 && pid > 1; i++ {
		p, ok := procs[pid]
		if !ok {
			return false
		}
		switch {
		case p.agent() && gap:
			return true
		case p.agent():
			own = true
		case own:
			gap = true
		}
		pid = p.ppid
	}
	return false
}

// hookFromStartedSession is startedByAgent for the process running this hook.
func hookFromStartedSession() bool {
	return startedByAgent(os.Getppid(), processTable())
}

var unsafeID = regexp.MustCompile(`[^A-Za-z0-9_-]`)

func startedMarker(sessionID string) string {
	return filepath.Join(configDir(), "started", unsafeID.ReplaceAllString(sessionID, "_"))
}

// markStarted remembers a session another agent started, so the watcher doesn't send what the hook held back.
func markStarted(sessionID string) {
	if sessionID == "" {
		return
	}
	p := startedMarker(sessionID)
	if os.MkdirAll(filepath.Dir(p), 0o700) == nil {
		_ = os.WriteFile(p, nil, 0o600)
	}
}

func startedByAnotherSession(sessionID string) bool {
	if sessionID == "" {
		return false
	}
	_, err := os.Stat(startedMarker(sessionID))
	return err == nil
}

// pruneStartedMarkers drops markers for sessions nothing has written to in a week.
func pruneStartedMarkers(now time.Time) {
	dir := filepath.Join(configDir(), "started")
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if info, err := e.Info(); err == nil && now.Sub(info.ModTime()) > 7*24*time.Hour {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}
