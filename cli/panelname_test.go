package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fakePanel makes a throwaway home holding a panel database with the real table's columns that matter.
func fakePanel(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("no sqlite3 here")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := os.MkdirAll(filepath.Join(home, ".cloudcli"), 0o700); err != nil {
		t.Fatal(err)
	}
	sql := `create table sessions (session_id text primary key, provider text, provider_session_id text, custom_name text, updated_at text);
insert into sessions values
 ('app-id', 'claude', 'native-id', 'enterprise plan', '2026-11-07'),
 ('disk-id', 'claude', 'disk-id', 'From disk', '2026-11-07'),
 ('new-id', 'claude', 'new-id', 'Untitled Claude Session', '2026-11-07'),
 ('none-id', 'claude', 'none-id', NULL, '2026-11-07'),
 ('codex-id', 'codex', 'codex-id', 'A codex one', '2026-11-07'),
 ('quote-id', 'claude', 'quote-id', 'it''s   a
 long name', '2026-11-07');`
	cmd := exec.Command("sqlite3", filepath.Join(home, ".cloudcli", "auth.db"), sql)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sqlite3: %v: %s", err, out)
	}
}

func TestPanelSessionName(t *testing.T) {
	fakePanel(t)
	for _, c := range []struct{ tool, id, want string }{
		{"claude", "native-id", "enterprise plan"}, // alerts carry the tool's id, not the panel's
		{"claude", "app-id", "enterprise plan"},
		{"claude", "disk-id", "From disk"},
		{"codex", "codex-id", "A codex one"},
		{"claude", "quote-id", "it's a long name"},
		{"claude", "new-id", ""},
		{"claude", "none-id", ""},
		{"claude", "nobody", ""},
		{"codex", "disk-id", ""}, // another tool's session
		{"cmd", "disk-id", ""},
		{"claude", "x' or '1'='1", ""},
		{"claude", "", ""},
	} {
		if got := panelSessionName(c.tool, c.id); got != c.want {
			t.Errorf("%s %q: got %q, want %q", c.tool, c.id, got, c.want)
		}
	}
}

func TestPanelNameWinsOnlyWhenThereIsOne(t *testing.T) {
	fakePanel(t)
	ev := &Event{Tool: "claude", SessionID: "native-id", SessionLabel: "Claude's auto title"}
	withPanelName(Config{}, ev)
	if ev.SessionLabel != "enterprise plan" {
		t.Errorf("got %q", ev.SessionLabel)
	}
	ev = &Event{Tool: "claude", SessionID: "nobody", SessionLabel: "Claude's auto title"}
	withPanelName(Config{}, ev)
	if ev.SessionLabel != "Claude's auto title" {
		t.Errorf("no panel name: got %q", ev.SessionLabel)
	}
	ev = &Event{Tool: "claude", SessionID: "native-id"}
	cleanedEv := cleaned(ev).(*Event)
	if cleanedEv.SessionLabel != "enterprise plan" {
		t.Errorf("through cleaned: got %q", cleanedEv.SessionLabel)
	}
	ev = &Event{Tool: "claude", SessionID: "native-id"}
	withPanelName(Config{HideSessionLabel: true}, ev)
	if ev.SessionLabel != "" {
		t.Errorf("details off: got %q", ev.SessionLabel)
	}
}

func TestNoPanelNoName(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if got := panelSessionName("claude", "native-id"); got != "" {
		t.Errorf("got %q", got)
	}
}

func TestBrokenPanelDatabaseIsIgnored(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("no sqlite3 here")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	os.MkdirAll(filepath.Join(home, ".cloudcli"), 0o700)
	os.WriteFile(filepath.Join(home, ".cloudcli", "auth.db"), []byte("not a database"), 0o600)
	if got := panelSessionName("claude", "native-id"); got != "" {
		t.Errorf("got %q", got)
	}
}

// panelSQL runs SQL against the fake panel's database.
func panelSQL(t *testing.T, sql string) string {
	t.Helper()
	out, err := exec.Command("sqlite3", filepath.Join(os.Getenv("HOME"), ".cloudcli", "auth.db"), sql).CombinedOutput()
	if err != nil {
		t.Fatalf("sqlite3: %v: %s", err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestNameGoesIntoAPanelChat(t *testing.T) {
	_, cfg := newFakeChecklistServer(t)
	noCodex(t)
	fakePanel(t)
	// A chat started in the panel: named after the first four words of its first message, which the panel keeps.
	panelSQL(t, `insert into sessions values ('panel-row', 'claude', 'chat1', 'agent ping would be', '2026-11-24');`)
	path := writeClaudeLog(t, "chat1", `{"type":"user","message":{"content":"agent ping would be really really useful"}}`)

	applySessionName(cfg, "tok", "claude", "chat1", "Agent Ping session renaming", 2)
	if got := panelSQL(t, `select custom_name from sessions where session_id = 'panel-row'`); got != "Agent Ping session renaming" {
		t.Errorf("the panel's automatic name is replaced, got %q", got)
	}
	if got := sessionLabel(path); got != "Agent Ping session renaming" {
		t.Errorf("Claude Code's title is written too, got %q", got)
	}
	ev := Event{Tool: "claude", SessionID: "chat1"}
	withPanelName(cfg, &ev)
	withSessionName(cfg, &ev)
	if ev.SessionLabel != "Agent Ping session renaming" {
		t.Errorf("alerts carry it, got %q", ev.SessionLabel)
	}

	// A later name replaces the one agentping wrote.
	applySessionName(cfg, "tok", "claude", "chat1", "Renaming sessions in the panel", 8)
	if got := panelSQL(t, `select custom_name from sessions where session_id = 'panel-row'`); got != "Renaming sessions in the panel" {
		t.Errorf("agentping's own name is replaced by a newer one, got %q", got)
	}

	// The person renames the chat in the panel: theirs stays, there and on alerts.
	panelSQL(t, `update sessions set custom_name = 'My panel name' where session_id = 'panel-row'`)
	applySessionName(cfg, "tok", "claude", "chat1", "Yet another name", 16)
	if got := panelSQL(t, `select custom_name from sessions where session_id = 'panel-row'`); got != "My panel name" {
		t.Errorf("the person's panel name isn't replaced, got %q", got)
	}
	if got := sessionLabel(path); got != "Renaming sessions in the panel" {
		t.Errorf("nor is Claude Code's title changed behind it, got %q", got)
	}
	ev = Event{Tool: "claude", SessionID: "chat1"}
	withPanelName(cfg, &ev)
	withSessionName(cfg, &ev)
	if ev.SessionLabel != "My panel name" {
		t.Errorf("alerts carry the person's panel name, got %q", ev.SessionLabel)
	}
}

func TestPanelChatCatchesUpOnTheNextAlert(t *testing.T) {
	_, cfg := newFakeChecklistServer(t)
	noCodex(t)
	fakePanel(t)
	writeClaudeLog(t, "chat2", `{"type":"user","message":{"content":"fix the   login bug please"}}`)
	// Named before the panel had a row for it (or before agentping wrote to panels).
	applySessionName(cfg, "tok", "claude", "chat2", "Login bug fix", 1)
	panelSQL(t, `insert into sessions values ('row2', 'claude', 'chat2', 'fix the login bug', '2026-11-24');`)

	ev := Event{Tool: "claude", SessionID: "chat2"}
	withPanelName(cfg, &ev)
	withSessionName(cfg, &ev)
	if ev.SessionLabel != "Login bug fix" {
		t.Errorf("got %q", ev.SessionLabel)
	}
	if got := panelSQL(t, `select custom_name from sessions where session_id = 'row2'`); got != "Login bug fix" {
		t.Errorf("the alert puts the name in the panel, got %q", got)
	}

	// rename-sessions off leaves the panel alone.
	cfg.NoRenameSessions = true
	panelSQL(t, `update sessions set custom_name = 'fix the login bug' where session_id = 'row2'`)
	ev = Event{Tool: "claude", SessionID: "chat2"}
	withSessionName(cfg, &ev)
	if got := panelSQL(t, `select custom_name from sessions where session_id = 'row2'`); got != "fix the login bug" {
		t.Errorf("rename-sessions off: got %q", got)
	}
}

func TestSessionsThePanelFoundOnDiskAreLeftToIt(t *testing.T) {
	fakePanel(t)
	// session_id = provider_session_id: the panel follows the tool's title itself.
	if _, ok := findPanelChat("claude", "disk-id"); ok {
		t.Error("a session found on disk isn't a panel chat")
	}
	if c, ok := findPanelChat("claude", "native-id"); !ok || c.RowID != "app-id" || c.Name != "enterprise plan" {
		t.Errorf("got %+v %v", c, ok)
	}
	if _, ok := findPanelChat("claude", "x' or '1'='1"); ok {
		t.Error("odd ids aren't queried")
	}
}

func TestPanelNameChangedMeanwhileIsNotOverwritten(t *testing.T) {
	fakePanel(t)
	c, _ := findPanelChat("claude", "native-id")
	panelSQL(t, `update sessions set custom_name = 'renamed just now' where session_id = 'app-id'`)
	if err := setPanelChatName(c, "AI name"); err == nil {
		t.Error("expected a refusal")
	}
	if got := panelSQL(t, `select custom_name from sessions where session_id = 'app-id'`); got != "renamed just now" {
		t.Errorf("got %q", got)
	}
	c, _ = findPanelChat("claude", "native-id")
	if err := setPanelChatName(c, "it's quoted"); err != nil {
		t.Fatal(err)
	}
	if got := panelSQL(t, `select custom_name from sessions where session_id = 'app-id'`); got != "it's quoted" {
		t.Errorf("got %q", got)
	}
}
