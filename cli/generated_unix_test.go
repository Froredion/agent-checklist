//go:build !windows

package main

import "testing"

func TestParsePSPathWithSpaces(t *testing.T) {
	files := map[string]bool{"/Users/a/Library/Application Support/Claude/claude-code/2.1/claude": true}
	m := parsePS(
		"  1     0 /sbin/launchd\n"+
			"200   1 /Users/a/Library/Application Support/Claude/claude-code/2.1/claude --output-format stream-json\n"+
			"300 200 /bin/zsh -c claude -p hi\n"+
			"400 300 claude -p hi\n",
		func(p string) bool { return files[p] })
	if n := m[200].name(); n != "claude" {
		t.Fatalf("desktop's Claude Code is %q", n)
	}
	if n := m[300].name(); n != "zsh" {
		t.Fatalf("shell is %q", n)
	}
	if !startedByAgent(400, m) {
		t.Fatal("claude -p under the desktop app's session not seen as started by it")
	}
}
