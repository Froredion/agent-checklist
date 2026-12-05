package main

import (
	"testing"
)

func procs(rows ...any) map[int]procInfo {
	m := map[int]procInfo{}
	for i := 0; i < len(rows); i += 4 {
		exe, args := rows[i+2].(string), rows[i+3].(string)
		m[rows[i].(int)] = procInfo{ppid: rows[i+1].(int), exe: func() string { return exe }, args: args}
	}
	return m
}

func TestStartedByAgent(t *testing.T) {
	cases := []struct {
		name  string
		procs map[int]procInfo
		hook  int // the hook's parent
		want  bool
	}{
		{"a terminal session", procs(
			100, 1, "/sbin/launchd", "",
			200, 100, "/Applications/iTerm.app/Contents/MacOS/iTerm2", "",
			300, 200, "-zsh", "-zsh",
			400, 300, "claude", "claude",
		), 400, false},
		// What a session fanning work out looks like (seen on this Mac 2026-12-06): claude → zsh → timeout → claude -p.
		{"claude -p from a session's Bash tool", procs(
			100, 1, "/opt/homebrew/bin/node", "/opt/homebrew/bin/node server.js",
			200, 100, "claude", "claude",
			300, 200, "/bin/zsh", "/bin/zsh -c timeout 120 claude -p hi",
			310, 300, "timeout", "timeout 120 claude -p hi",
			400, 310, "claude", "claude -p hi",
		), 400, true},
		{"the hook run through sh -c", procs(
			200, 1, "claude", "claude",
			300, 200, "/bin/zsh", "/bin/zsh -c x",
			400, 300, "claude", "claude -p hi",
			500, 400, "/bin/sh", "/bin/sh -c agentping hook claude finished",
		), 500, true},
		{"codex exec from a Claude session", procs(
			200, 1, "claude", "claude",
			300, 200, "/bin/bash", "/bin/bash -c codex exec x",
			400, 300, "/usr/local/bin/codex", "/usr/local/bin/codex exec x",
		), 400, true},
		{"npm's node wrapper above native codex is one session", procs(
			100, 1, "-zsh", "-zsh",
			200, 100, "node", "node /usr/local/lib/node_modules/@openai/codex/bin/codex.js",
			300, 200, "/usr/local/lib/node_modules/@openai/codex/vendor/codex", "codex",
		), 300, false},
		{"npm's claude started by another session", procs(
			100, 1, "codex", "codex",
			150, 100, "/bin/zsh", "/bin/zsh -c claude -p x",
			200, 150, "node", "node /usr/lib/node_modules/@anthropic-ai/claude-code/cli.js -p x",
		), 200, true},
		{"Claude's desktop app is not Claude Code", procs(
			100, 1, "/Applications/Claude.app/Contents/MacOS/Claude", "",
			200, 100, "/Users/a/Library/Application Support/Claude/claude-code/2.1/claude", "",
		), 200, false},
		{"agentping's own remote session", procs(
			100, 1, "/Users/a/.local/bin/agentping", "agentping watch",
			200, 100, "claude", "claude --remote-control",
		), 200, false},
		{"a parent that's gone", procs(
			400, 399, "claude", "claude -p hi",
		), 400, false},
	}
	for _, c := range cases {
		if got := startedByAgent(c.hook, c.procs); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestStartedMarker(t *testing.T) {
	t.Setenv("AGENTPING_HOME", t.TempDir())
	if startedByAnotherSession("abc") {
		t.Fatal("marked before marking")
	}
	markStarted("abc")
	if !startedByAnotherSession("abc") || startedByAnotherSession("abd") || startedByAnotherSession("") {
		t.Fatal("marker wrong")
	}
}
