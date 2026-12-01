package main

import (
	"os"
	"strings"
	"testing"
)

// TestNameARealSession names one real session with this computer's real Claude Code or Codex and writes the name into
// it, sending nothing (no token). Only by hand: AGENTPING_REAL_NAME=claude/<session id> go test -run TestNameARealSession
func TestNameARealSession(t *testing.T) {
	target := os.Getenv("AGENTPING_REAL_NAME")
	tool, id, ok := strings.Cut(target, "/")
	if !ok {
		t.Skip("set AGENTPING_REAL_NAME=claude/<id> or codex/<id>")
	}
	t.Setenv("AGENTPING_HOME", t.TempDir())
	nameSession(Config{}, "", tool, id)
	b, _ := os.ReadFile(configDir() + "/names.log")
	t.Logf("names.log: %s", b)
	t.Logf("title now: %q", toolTitle(tool, id))
}

// TestRenameARealCodexThread renames a real Codex thread through its app server. Only by hand:
// AGENTPING_REAL_CODEX_RENAME=<thread id>=<name> go test -run TestRenameARealCodexThread
func TestRenameARealCodexThread(t *testing.T) {
	id, name, ok := strings.Cut(os.Getenv("AGENTPING_REAL_CODEX_RENAME"), "=")
	if !ok {
		t.Skip("set AGENTPING_REAL_CODEX_RENAME=<thread id>=<name>")
	}
	if err := setCodexThreadName(id, name); err != nil {
		t.Fatal(err)
	}
	if _, latest := codexThreadNames(id); latest != name {
		t.Errorf("Codex's index says %q", latest)
	}
}
