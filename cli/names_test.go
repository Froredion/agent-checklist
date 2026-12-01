package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writeClaudeLog makes a Claude Code session log in the test's CLAUDE_CONFIG_DIR.
func writeClaudeLog(t *testing.T, id string, lines ...string) string {
	t.Helper()
	dir := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "projects", "-work-kita")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, id+".jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

const firstPrompt = `{"type":"user","message":{"content":"/Users/me/.config/google-play/service-account.json <<< use this"}}`

func TestChecklistNamesTheSession(t *testing.T) {
	f, cfg := newFakeChecklistServer(t)
	noCodex(t)
	path := writeClaudeLog(t, "s1", firstPrompt)
	fakeClaude(t, `printf '{"structured_output":{"item":"skip","title":"","description":"","session_name":" Play  key setup. "}}'`)
	saveChecklistJob(&testJob)
	runChecklistJobs(cfg, "tok")

	if len(f.names) != 1 || f.names[0]["name"] != "Play key setup" || f.names[0]["session_id"] != "s1" {
		t.Fatalf("the name, tidied, goes to the server even for a skipped session: %v", f.names)
	}
	if got := sessionLabel(path); got != "Play key setup" {
		t.Errorf("written into Claude Code's log as its title, got %q", got)
	}
	ev := Event{Tool: "claude", SessionID: "s1", SessionLabel: "old"}
	withSessionName(cfg, &ev)
	if ev.SessionLabel != "Play key setup" {
		t.Errorf("later alerts carry the name, got %q", ev.SessionLabel)
	}

	// The same name again writes nothing more and tells the server nothing.
	applySessionName(cfg, "tok", "claude", "s1", "Play key setup", 1)
	b, _ := os.ReadFile(path)
	if strings.Count(string(b), "custom-title") != 1 || len(f.names) != 1 {
		t.Errorf("an unchanged name isn't written again: %s %v", b, f.names)
	}

	// The person renames it with /rename: their name wins, on alerts too, and is never written over.
	f2, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f2.WriteString(`{"type":"custom-title","customTitle":"My own name","sessionId":"s1"}` + "\n")
	f2.Close()
	ev = Event{Tool: "claude", SessionID: "s1", SessionLabel: "My own name"}
	withSessionName(cfg, &ev)
	if ev.SessionLabel != "My own name" {
		t.Errorf("the person's title stays on alerts, got %q", ev.SessionLabel)
	}
	applySessionName(cfg, "tok", "claude", "s1", "Something else", 4)
	if got := sessionLabel(path); got != "My own name" {
		t.Errorf("the person's title isn't replaced, got %q", got)
	}
}

func TestRenameSessionsOffKeepsTheToolsTitle(t *testing.T) {
	f, cfg := newFakeChecklistServer(t)
	cfg.NoRenameSessions = true
	path := writeClaudeLog(t, "s2", firstPrompt)
	applySessionName(cfg, "tok", "claude", "s2", "Play key setup", 1)
	if b, _ := os.ReadFile(path); strings.Contains(string(b), "custom-title") {
		t.Errorf("nothing is written into the log: %s", b)
	}
	ev := Event{Tool: "claude", SessionID: "s2"}
	withSessionName(cfg, &ev)
	if ev.SessionLabel != "Play key setup" || len(f.names) != 1 {
		t.Errorf("but alerts still carry the name: %q %v", ev.SessionLabel, f.names)
	}
	cfg.NoSessionNames = true
	ev = Event{Tool: "claude", SessionID: "s2", SessionLabel: "tool's"}
	withSessionName(cfg, &ev)
	if ev.SessionLabel != "tool's" {
		t.Errorf("session-names off leaves alerts alone, got %q", ev.SessionLabel)
	}
}

func TestDesktopAppTitles(t *testing.T) {
	_, cfg := newFakeChecklistServer(t)
	store := t.TempDir()
	t.Setenv("AGENTPING_CLAUDE_DESKTOP_DIR", store)
	record := func(id, source string) {
		dir := filepath.Join(store, "org", "acct")
		_ = os.MkdirAll(dir, 0o700)
		b, _ := json.Marshal(map[string]string{"sessionId": "local_" + id, "cliSessionId": id, "title": "x",
			"titleSource": source})
		_ = os.WriteFile(filepath.Join(dir, "local_"+id+".json"), b, 0o600)
	}
	desktopLog := func(id string) string {
		return writeClaudeLog(t, id, `{"type":"user","entrypoint":"claude-desktop","message":{"content":"hi there"}}`,
			`{"type":"custom-title","customTitle":"Merge status check","sessionId":"`+id+`"}`)
	}

	auto := desktopLog("d1")
	record("d1", "auto")
	applySessionName(cfg, "tok", "claude", "d1", "Release the desktop app", 1)
	if got := sessionLabel(auto); got != "Release the desktop app" {
		t.Errorf("the app's own title is replaced, got %q", got)
	}

	typed := desktopLog("d2")
	record("d2", "user")
	applySessionName(cfg, "tok", "claude", "d2", "Release the desktop app", 1)
	if got := sessionLabel(typed); got != "Merge status check" {
		t.Errorf("a title typed in the app is kept, got %q", got)
	}
	ev := Event{Tool: "claude", SessionID: "d2", SessionLabel: "Merge status check"}
	withSessionName(cfg, &ev)
	if ev.SessionLabel != "Merge status check" {
		t.Errorf("and stays on alerts, got %q", ev.SessionLabel)
	}

	// The app gives the session a new automatic title after ours: the next naming puts ours back.
	f, _ := os.OpenFile(auto, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"type":"custom-title","customTitle":"Desktop release","sessionId":"d1"}` + "\n")
	f.Close()
	applySessionName(cfg, "tok", "claude", "d1", "Release the desktop app", 2)
	if got := sessionLabel(auto); got != "Release the desktop app" {
		t.Errorf("the name is written again, got %q", got)
	}
}

func TestCodexThreadNames(t *testing.T) {
	_, cfg := newFakeChecklistServer(t)
	index := codexIndexPath()
	_ = os.MkdirAll(filepath.Dir(index), 0o700)
	_ = os.WriteFile(index, []byte(`{"id":"c1","thread_name":"Plan travel","updated_at":"x"}`+"\n"+
		`{"id":"c2","thread_name":"Guardian review","updated_at":"x"}`+"\n"+
		`{"id":"c2","thread_name":"My rename","updated_at":"x"}`+"\n"), 0o600)
	if n, latest := codexThreadNames("c2"); n != 2 || latest != "My rename" {
		t.Errorf("got %d %q", n, latest)
	}
	if namedByPerson("codex", "c1", nameRecord{}) {
		t.Error("a thread Codex named once is Codex's name")
	}
	if !namedByPerson("codex", "c2", nameRecord{Wrote: "Ours"}) {
		t.Error("a later rename that isn't ours is the person's")
	}
	if namedByPerson("codex", "c2", nameRecord{Wrote: "My rename"}) {
		t.Error("our own rename is ours")
	}
	// Codex alerts take Codex's name for the thread, not the first prompt.
	arg, _ := json.Marshal(map[string]any{"type": "agent-turn-complete", "thread-id": "c1", "turn-id": "t1",
		"cwd": "/w/kita", "input-messages": []string{"plan my travel to the DFA office pls"}})
	if ev := codexEvent(arg); ev == nil || ev.SessionLabel != "Plan travel" {
		t.Errorf("got %+v", ev)
	}
	_ = cfg
}

func TestNameJobsQueueWhenTheSessionGrows(t *testing.T) {
	_, cfg := newFakeChecklistServer(t)
	prompt := `{"type":"user","message":{"content":"do the next thing"}}`
	writeClaudeLog(t, "g1", prompt, prompt)
	queued := func() bool {
		entries, _ := os.ReadDir(namesDir())
		for _, e := range entries {
			_ = os.Remove(filepath.Join(namesDir(), e.Name()))
		}
		return len(entries) > 0
	}
	maybeQueueName(cfg, "claude", "g1")
	if !queued() {
		t.Fatal("a session with no name is queued")
	}
	saveName("claude", "g1", func(r *nameRecord) { r.Name, r.Prompts, r.At = "Next thing", 2, time.Now().Unix() })
	maybeQueueName(cfg, "claude", "g1")
	if queued() {
		t.Error("not again right after naming")
	}
	saveName("claude", "g1", func(r *nameRecord) { r.At = time.Now().Add(-time.Hour).Unix() })
	maybeQueueName(cfg, "claude", "g1")
	if queued() {
		t.Error("not when the session hasn't grown")
	}
	writeClaudeLog(t, "g1", prompt, prompt, prompt, prompt, prompt)
	maybeQueueName(cfg, "claude", "g1")
	if !queued() {
		t.Error("again once it has more than doubled")
	}
	maybeQueueName(cfg, "cmd", "x")
	if queued() {
		t.Error("only Claude Code and Codex sessions are named")
	}
}

func TestNameJobAsksForANameAlone(t *testing.T) {
	f, cfg := newFakeChecklistServer(t)
	noCodex(t)
	writeClaudeLog(t, "j1", firstPrompt)
	dir, argsFile := fakeClaude(t, `cat > "$(dirname "$0")/stdin"
printf '{"structured_output":{"session_name":"Play key setup"}}'`)
	maybeQueueName(cfg, "claude", "j1")
	runNameJobs(cfg, "tok")
	if len(f.names) != 1 || f.names[0]["name"] != "Play key setup" {
		t.Fatalf("named: %v", f.names)
	}
	args, _ := os.ReadFile(argsFile)
	stdin, _ := os.ReadFile(filepath.Join(dir, "stdin"))
	if !strings.Contains(string(args), `"session_name"`) || !strings.Contains(string(stdin), "service-account.json") ||
		!strings.Contains(string(stdin), "current_name") {
		t.Errorf("asked with the name schema, the conversation and the current name: %s / %s", args, stdin)
	}
}

func TestAppendClaudeTitleStartsItsOwnLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	_ = os.WriteFile(path, []byte(`{"type":"user"}`), 0o600)
	if err := appendClaudeTitle(path, "s", "A name"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if string(b) != `{"type":"user"}`+"\n"+`{"customTitle":"A name","sessionId":"s","type":"custom-title"}`+"\n" {
		t.Errorf("got %s", b)
	}
}
