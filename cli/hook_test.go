package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const transcript = `{"type":"user","message":{"content":"<command-name>/clear</command-name>"},"timestamp":"2026-11-03T10:00:00.000Z"}
{"type":"user","message":{"content":"Fix the   login\nredirect loop"},"timestamp":"2026-11-03T10:00:01.000Z"}
{"type":"assistant","message":{"content":[{"type":"text","text":"ok"}]},"timestamp":"2026-11-03T10:00:05.000Z"}
{"type":"user","message":{"content":[{"type":"text","text":"now run the tests"}]},"timestamp":"2026-11-03T10:01:00.500Z"}
{"type":"user","message":{"content":[{"type":"tool_result","content":"PASS"}]},"timestamp":"2026-11-03T10:02:00.000Z"}
`

func writeTranscript(t *testing.T, extra string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(p, []byte(transcript+extra), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLastPromptTimeSkipsToolResults(t *testing.T) {
	got, ok := lastPromptTime(writeTranscript(t, ""))
	want := time.Date(2026, 11, 3, 10, 1, 0, 500e6, time.UTC)
	if !ok || !got.Equal(want) {
		t.Fatalf("got %v %v, want %v", got, ok, want)
	}
}

func TestSessionLabel(t *testing.T) {
	if got := sessionLabel(writeTranscript(t, "")); got != "Fix the login redirect loop" {
		t.Errorf("first prompt: got %q", got)
	}
	ai := `{"type":"ai-title","aiTitle":"Login redirect fix"}` + "\n"
	if got := sessionLabel(writeTranscript(t, ai)); got != "Login redirect fix" {
		t.Errorf("ai title: got %q", got)
	}
	custom := `{"type":"custom-title","customTitle":"My name"}` + "\n"
	if got := sessionLabel(writeTranscript(t, custom+ai)); got != "My name" {
		t.Errorf("custom title wins: got %q", got)
	}
	long := `{"type":"custom-title","customTitle":"` + strings.Repeat("é", 80) + `"}` + "\n"
	if got := sessionLabel(writeTranscript(t, long)); len([]rune(got)) != 60 {
		t.Errorf("not cut to 60 characters: %d", len([]rune(got)))
	}
}

func TestClaudeEvent(t *testing.T) {
	path := writeTranscript(t, "")
	// Quoted as JSON, so a Windows path's backslashes are escaped the way Claude Code sends them.
	in := []byte(`{"session_id":"abc-1","transcript_path":` + string(marshal(path)) + `,"cwd":"/work/orchestra-engine"}`)
	cfg := Config{MinDurationS: 30}
	start := time.Date(2026, 11, 3, 10, 1, 0, 500e6, time.UTC)

	if ev := claudeEvent(cfg, "finished", in, start.Add(10*time.Second)); ev != nil {
		t.Errorf("a 10s turn should be skipped, got %+v", ev)
	}
	ev := claudeEvent(cfg, "finished", in, start.Add(742*time.Second))
	if ev == nil || ev.Type != "finished" || ev.SessionID != "abc-1" || ev.Project != "orchestra-engine" ||
		*ev.DurationS != 742 || ev.TurnID != "2026-11-03T10:01:00.5Z" || ev.SessionLabel != "Fix the login redirect loop" {
		t.Errorf("finished: got %+v", ev)
	}

	in = []byte(`{"session_id":"abc-1","cwd":"/w/p","message":"Claude needs your permission to use Bash"}`)
	ev = claudeEvent(cfg, "needs_input", in, start)
	if ev == nil || ev.Summary != "Claude needs your permission to use Bash" || !strings.HasPrefix(ev.TurnID, "needs:") {
		t.Errorf("needs_input: got %+v", ev)
	}

	// The Notification for a prompt PermissionRequest already sent is dropped.
	in = []byte(`{"session_id":"abc-1","message":"Claude needs your permission","notification_type":"permission_prompt"}`)
	if ev := claudeEvent(cfg, "needs_input", in, start); ev != nil {
		t.Errorf("permission_prompt Notification: got %+v", ev)
	}
	// So is the idle one a minute after a finished turn.
	in = []byte(`{"session_id":"abc-1","message":"Claude is waiting for your input","notification_type":"idle_prompt"}`)
	if ev := claudeEvent(cfg, "needs_input", in, start); ev != nil {
		t.Errorf("idle_prompt Notification: got %+v", ev)
	}

	// PermissionRequest is keyed by the turn and the question, as agentping watch keys it.
	ask := writeTranscript(t, `{"type":"assistant","timestamp":"2026-11-03T10:02:05.000Z","message":{"stop_reason":"tool_use","content":[{"type":"tool_use","id":"toolu_9","name":"AskUserQuestion","input":{"questions":[{"question":"Red or blue?"}]}}]}}`+"\n")
	in = []byte(`{"session_id":"abc-1","transcript_path":` + string(marshal(ask)) + `,"hook_event_name":"PermissionRequest","tool_name":"AskUserQuestion","tool_input":{"questions":[{"question":"Red or blue?"}]}}`)
	ev = claudeEvent(cfg, "needs_input", in, start)
	if ev == nil || ev.Summary != "Red or blue?" || !strings.HasPrefix(ev.TurnID, "needs:2026-11-03T10:01:00.5Z:") {
		t.Errorf("PermissionRequest: got %+v", ev)
	}

	if ev := claudeEvent(cfg, "finished", []byte(`{"session_id":"x","stop_hook_active":true}`), start); ev != nil {
		t.Errorf("stop_hook_active should be skipped")
	}
}

func TestCodexEvent(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir()) // no session logs: every thread counts
	ev := codexEvent([]byte(`{"type":"agent-turn-complete","thread-id":"t1","turn-id":"7","cwd":"/w/api",
		"input-messages":["add a  health route"]}`))
	if ev == nil || ev.Tool != "codex" || ev.SessionID != "t1" || ev.TurnID != "7" || ev.Project != "api" ||
		ev.SessionLabel != "add a health route" {
		t.Errorf("got %+v", ev)
	}
	if codexEvent([]byte(`{"type":"approval-requested"}`)) != nil {
		t.Errorf("only agent-turn-complete is an alert")
	}
}

// The Codex desktop app's app server gives hooks only its own CODEX_ variables: no bundle id, no TERM_PROGRAM.
func TestCodexDesktopApp(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Setenv("__CFBundleIdentifier", "")
	t.Setenv("TERM_PROGRAM", "")
	t.Setenv("CLAUDE_CODE_ENTRYPOINT", "")
	t.Setenv("CODEX_INTERNAL_ORIGINATOR_OVERRIDE", "Codex")
	ev := codexEvent([]byte(`{"type":"agent-turn-complete","thread-id":"01a1-bb","turn-id":"7"}`))
	if ev == nil || ev.App != "Codex app" || ev.LocalLink != "codex://threads/01a1-bb" || ev.Link != "" {
		t.Errorf("got %+v", ev)
	}
	if p := currentPlace(); p.bundle != "com.openai.codex" {
		t.Errorf("place: %+v", p)
	}
	ev = codexNeedsInput([]byte(`{"session_id":"01a1-bb","turn_id":"u7","tool_name":"Bash","tool_input":{}}`), time.Unix(1, 0))
	if ev == nil || ev.App != "Codex app" || ev.LocalLink != "codex://threads/01a1-bb" {
		t.Errorf("needs_input: %+v", ev)
	}
	// Codex in a terminal started from the app keeps the terminal.
	t.Setenv("TERM_PROGRAM", "iTerm.app")
	ev = codexEvent([]byte(`{"type":"agent-turn-complete","thread-id":"01a1-bb","turn-id":"8"}`))
	if ev == nil || ev.App != "iTerm" || ev.LocalLink != "" {
		t.Errorf("terminal: %+v", ev)
	}
	if p := currentPlace(); p.bundle == "com.openai.codex" {
		t.Errorf("terminal place: %+v", p)
	}
}

func TestResolveOnlyWithMarker(t *testing.T) {
	t.Setenv("AGENTPING_HOME", t.TempDir())
	claudeResolve([]byte(`{"session_id": "s/1"}`))
	if spoolCount() != 0 {
		t.Fatal("resolved a session agentping never alerted for")
	}
	markPending("s/1")
	claudeResolve([]byte(`{"session_id": "s/1"}`))
	if _, err := os.Stat(markerPath("s/1")); !os.IsNotExist(err) {
		t.Error("marker not removed")
	}
	if spoolCount() != 1 {
		t.Error("resolve not queued")
	}
}

// `claude -p` and a panel's sessions end as their turn ends. That must not clear the alert just sent, and the session's
// next prompt must still clear it; a person leaving does.
func TestSessionEndOfAHeadlessRunKeepsTheAlert(t *testing.T) {
	t.Setenv("AGENTPING_HOME", t.TempDir())
	markPending("s1")
	claudeResolve([]byte(`{"session_id":"s1","hook_event_name":"SessionEnd","reason":"other"}`))
	if spoolCount() != 0 {
		t.Fatal("a headless run resolved its own alert")
	}
	claudeResolve([]byte(`{"session_id":"s1","hook_event_name":"UserPromptSubmit"}`))
	if spoolCount() != 1 {
		t.Fatal("the next prompt didn't clear the alert")
	}
	markPending("s2")
	claudeResolve([]byte(`{"session_id":"s2","hook_event_name":"SessionEnd","reason":"prompt_input_exit"}`))
	if spoolCount() != 2 {
		t.Fatal("/exit didn't resolve")
	}
}

func TestProjectNameAtARoot(t *testing.T) {
	for _, cwd := range []string{string(filepath.Separator), filepath.VolumeName(os.TempDir()) + string(filepath.Separator)} {
		if got := projectName(cwd); got != "" {
			t.Errorf("%q: project %q", cwd, got)
		}
	}
}

func TestClaudeSessionLink(t *testing.T) {
	for _, k := range []string{"CLAUDE_CODE_BRIDGE_SESSION_ID", "CLAUDE_CODE_REMOTE_SESSION_ID", "CLAUDE_CODE_HOST_SESSION_ID"} {
		t.Setenv(k, "")
	}
	if got := claudeSessionLink(); got != "" {
		t.Errorf("terminal session: got %q", got)
	}
	t.Setenv("CLAUDE_CODE_HOST_SESSION_ID", "local_8739189b-b344-45ce-97c9-c6f2221380ff")
	t.Setenv("CLAUDE_CODE_ENTRYPOINT", "claude-vscode")
	if got := claudeSessionLink(); got != "" {
		t.Errorf("VS Code started from a desktop-app session: got %q", got)
	}
	t.Setenv("CLAUDE_CODE_ENTRYPOINT", "claude-desktop")
	if got := claudeSessionLink(); got != "claude://code/continue?session=local_8739189b-b344-45ce-97c9-c6f2221380ff" {
		t.Errorf("desktop app: got %q", got)
	}
	t.Setenv("CLAUDE_CODE_BRIDGE_SESSION_ID", "cse_01AbC")
	if got := claudeSessionLink(); got != "https://claude.ai/code/session_01AbC" {
		t.Errorf("Remote Control wins, as session_: got %q", got)
	}
	t.Setenv("CLAUDE_CODE_BRIDGE_SESSION_ID", "session_x/../y")
	t.Setenv("CLAUDE_CODE_HOST_SESSION_ID", "local_x?y")
	if got := claudeSessionLink(); got != "" {
		t.Errorf("odd ids are skipped: got %q", got)
	}
}

// The desktop app's Remote Control switch sets no environment variable; the id is only in Claude Code's session file.
func TestRemoteControlFromSessionFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	t.Setenv(sessionLinkEnv, "")
	if err := os.MkdirAll(filepath.Join(dir, "sessions"), 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(pid, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "sessions", pid+".json"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const local = "claude://code/continue?session=local_14ef4495-d1ce-4552-bcc6-398ba0edc4a0"
	link := func(cfg Config, session string) *Event {
		ev := &Event{Tool: "claude", SessionID: session, Link: local}
		withSessionLink(cfg, ev)
		return ev
	}

	write("1", `{"sessionId":"abc","entrypoint":"claude-desktop","updatedAt":5,
		"hostSessionId":"local_14ef4495-d1ce-4552-bcc6-398ba0edc4a0","bridgeSessionId":"session_01On"}`)
	write("2", `{"sessionId":"other","updatedAt":9,"bridgeSessionId":"session_01Other"}`)
	write("3", `not json`)

	ev := link(Config{SessionLink: "https://template.example/x"}, "abc")
	if ev.Link != "https://claude.ai/code/session_01On" {
		t.Errorf("sent link: got %q", ev.Link)
	}
	if ev.LocalLink != local {
		t.Errorf("this computer keeps the app's link: got %q", ev.LocalLink)
	}
	if got := newDesktopAlert(ev).Link; got != local {
		t.Errorf("notification: got %q", got)
	}
	b, _ := json.Marshal(ev)
	if strings.Contains(string(b), "local_") {
		t.Errorf("local link must not be sent: %s", b)
	}
	withSessionLink(Config{}, ev) // every send goes through it again
	if ev.Link != "https://claude.ai/code/session_01On" || ev.LocalLink != local {
		t.Errorf("second pass: %q %q", ev.Link, ev.LocalLink)
	}

	if ev := link(Config{}, "none"); ev.Link != local || ev.LocalLink != "" {
		t.Errorf("no file for the session: %q %q", ev.Link, ev.LocalLink)
	}

	// Switched off: Claude Code clears the id, so the alert goes back to the app's link.
	write("1", `{"sessionId":"abc","entrypoint":"claude-desktop","updatedAt":6,"bridgeSessionId":null}`)
	if ev := link(Config{}, "abc"); ev.Link != local {
		t.Errorf("Remote Control off: got %q", ev.Link)
	}

	// A crashed run's file can't beat the running session's.
	write("4", `{"sessionId":"abc","updatedAt":4,"bridgeSessionId":"session_01Old"}`)
	if ev := link(Config{}, "abc"); ev.Link != local {
		t.Errorf("older file won: got %q", ev.Link)
	}

	write("1", `{"sessionId":"abc","updatedAt":7,"bridgeSessionId":"session_x/../y"}`)
	if ev := link(Config{}, "abc"); ev.Link != local {
		t.Errorf("odd id: got %q", ev.Link)
	}

	write("5", `{"sessionId":"abc","updatedAt":8,"bridgeSessionId":"session_01Term"}`)
	watched := &Event{Tool: "claude", SessionID: "abc"} // agentping watch has no link of its own
	withSessionLink(Config{}, watched)
	if watched.Link != "https://claude.ai/code/session_01Term" || watched.LocalLink != "" {
		t.Errorf("terminal session seen by the watcher: %q %q", watched.Link, watched.LocalLink)
	}
	codex := &Event{Tool: "codex", SessionID: "abc"}
	withSessionLink(Config{}, codex)
	if codex.Link != "" {
		t.Errorf("Claude's file is only for Claude: got %q", codex.Link)
	}
}

func TestCodexHookRunsChainedProgram(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script")
	}
	dir := t.TempDir()
	t.Setenv("AGENTPING_HOME", dir)
	t.Setenv("AGENTPING_NO_KEYRING", "1") // not signed in: the chained program still runs
	out := filepath.Join(dir, "args")
	script := filepath.Join(dir, "other.sh")
	os.WriteFile(script, []byte("#!/bin/sh\nprintf '%s|' \"$@\" > "+out+"\n"), 0o755)

	runHook([]string{"codex", "--chain", script, "turn-ended", `{"type":"agent-turn-complete"}`})
	for i := 0; i < 50; i++ {
		if b, err := os.ReadFile(out); err == nil && len(b) > 0 {
			if string(b) != `turn-ended|{"type":"agent-turn-complete"}|` {
				t.Errorf("chained program got %q", b)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Error("the chained program didn't run")
}

func TestNeedsSummary(t *testing.T) {
	cases := []struct{ tool, input, want string }{
		{"AskUserQuestion", `{"questions":[{"question":"Which  approach?"},{"question":"Second"}]}`, "Which approach?"},
		{"ExitPlanMode", `{"plan":"..."}`, "Plan ready for your review"},
		{"Bash", `{"command":"npm test","description":"Run the tests"}`, "Allow Bash: Run the tests"},
		{"Bash", `{"command":"touch x","description":"Allow the exact command to create x?"}`, "Allow the exact command to create x?"},
		{"Edit", `{"file_path":"/src/a.go"}`, "Allow Edit: /src/a.go"},
		{"mcp__x__y", `{}`, "Allow mcp__x__y"},
	}
	for _, c := range cases {
		if got := needsSummary(c.tool, json.RawMessage(c.input)); got != c.want {
			t.Errorf("%s %s: got %q, want %q", c.tool, c.input, got, c.want)
		}
	}
}

func TestCodexNeedsInput(t *testing.T) {
	ev := codexNeedsInput([]byte(`{"session_id":"t1","turn_id":"u7","cwd":"/w/api","hook_event_name":"PermissionRequest",
		"tool_name":"Bash","tool_input":{"command":"touch x","description":"Allow the exact command to create x?"}}`), time.Unix(100, 0))
	if ev == nil || ev.Tool != "codex" || ev.Type != "needs_input" || ev.SessionID != "t1" || ev.TurnID != "needs:u7:100" ||
		ev.Project != "api" || ev.Summary != "Allow the exact command to create x?" {
		t.Errorf("got %+v", ev)
	}
}

// Notify fires for a subagent's turn and an SDK run's like any other. `codex exec` alerts, like `claude -p`.
func TestCodexNotifySkipsThreadsNobodyWaitsOn(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	day := filepath.Join(home, "sessions", "2026", "11", "06")
	os.MkdirAll(day, 0o755)
	for id, meta := range map[string]string{
		"t-cli":      `"source":"cli","originator":"codex_cli_rs"`,
		"t-exec":     `"source":"exec","originator":"codex_exec"`,
		"t-subagent": `"source":{"subagent":"review"},"originator":"codex_cli_rs"`,
		"t-sdk":      `"source":"cli","originator":"codex_sdk_ts"`,
	} {
		line := `{"type":"session_meta","payload":{"id":"` + id + `",` + meta + `,"cwd":"/w"}}` + "\n"
		os.WriteFile(filepath.Join(day, "rollout-2026-11-06T10-00-00-"+id+".jsonl"), []byte(line), 0o600)
	}
	for id, alerts := range map[string]bool{"t-cli": true, "t-exec": true, "t-subagent": false, "t-sdk": false} {
		ev := codexEvent([]byte(`{"type":"agent-turn-complete","thread-id":"` + id + `","turn-id":"1"}`))
		if (ev != nil) != alerts {
			t.Errorf("%s: alert %v, want %v", id, ev != nil, alerts)
		}
	}
	if codexEvent([]byte(`{"type":"agent-turn-complete","thread-id":"t-cli","turn-id":"external-import-turn-1"}`)) != nil {
		t.Error("alerted for a turn imported from Claude Code")
	}
}

// A BOM at the top or NULs a crash left before a line mustn't lose that line.
func TestLogLinesSurviveBOMAndNULs(t *testing.T) {
	prompt := `{"type":"user","message":{"content":"go"},"timestamp":"2026-11-03T10:00:00.000Z"}` + "\n"
	for name, text := range map[string]string{"bom": "\xef\xbb\xbf" + prompt, "nul": "\x00\x00\x00" + prompt} {
		p := filepath.Join(t.TempDir(), "s.jsonl")
		os.WriteFile(p, []byte(text), 0o600)
		if _, ok := lastPromptTime(p); !ok {
			t.Errorf("%s: the prompt was lost", name)
		}
	}
}

func TestCodexEventSkipsUnsavedThreads(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CODEX_HOME", dir)
	day := filepath.Join(dir, "sessions", "2026", "11", "04")
	os.MkdirAll(day, 0o755)
	os.WriteFile(filepath.Join(day, "rollout-2026-11-04T14-08-31-t-saved.jsonl"), []byte("{}\n"), 0o644)
	if codexEvent([]byte(`{"type":"agent-turn-complete","thread-id":"t-saved","turn-id":"1"}`)) == nil {
		t.Error("a saved thread was skipped")
	}
	// Codex titling the session: a thread it never saves.
	if ev := codexEvent([]byte(`{"type":"agent-turn-complete","thread-id":"t-title","turn-id":"2","input-messages":["Generate a concise, single-line task title"]}`)); ev != nil {
		t.Errorf("alerted for an unsaved side thread: %+v", ev)
	}
}

func TestSessionLinkTemplate(t *testing.T) {
	t.Setenv("AGENTPING_HOME", t.TempDir())
	ev := &Event{Tool: "codex", SessionID: "019a-b", Project: "my app/x", Link: "claude://code/continue?session=local_a"}
	withSessionLink(Config{}, ev)
	if ev.Link != "claude://code/continue?session=local_a" {
		t.Errorf("no template keeps Claude's link: got %q", ev.Link)
	}
	withSessionLink(Config{SessionLink: "myviewer://s/{session_id}?p={project}&t={tool}"}, ev)
	if ev.Link != "myviewer://s/019a-b?p=my%20app%2Fx&t=codex" {
		t.Errorf("template: got %q", ev.Link)
	}
	cmd := &Event{Tool: "cmd"}
	withSessionLink(Config{SessionLink: "https://v.example/{session_id}"}, cmd)
	if cmd.Link != "" {
		t.Errorf("no session, no link: got %q", cmd.Link)
	}
	for tmpl, ok := range map[string]bool{
		"https://v.example/s/{session_id}":     true,
		"http://localhost:3000/{session_id}":   true,
		"myviewer://{session_id}":              true,
		"https://v.example/s":                  true, // a fixed address, for setups with no address per session
		"javascript://%0a{session_id}":         false,
		"JavaScript://%0a{session_id}":         false,
		"https://v.example/\"><b>{session_id}": false,
		"v.example/{session_id}":               false,
	} {
		if err := checkSessionLinkTemplate(tmpl); (err == nil) != ok {
			t.Errorf("%q: got %v", tmpl, err)
		}
	}
}

func TestSessionLinkOrder(t *testing.T) {
	const live, desktop = "https://claude.ai/code/session_01AbC", "claude://code/continue?session=local_a"
	cfg := Config{SessionLink: "https://all.example/{session_id}",
		SessionLinks: map[string]string{"codex": "https://codex.example/{session_id}"}}
	for _, c := range []struct {
		name, env, tool, session, start, want string
		cfg                                   Config
	}{
		{"nothing set keeps the hook's", "", "claude", "s1", live, live, Config{}},
		{"computer template", "", "claude", "s1", "", "https://all.example/s1", cfg},
		{"tool template beats the computer's", "", "codex", "s1", "", "https://codex.example/s1", cfg},
		{"another tool's template doesn't apply", "", "claude", "s1", "", "", Config{SessionLinks: cfg.SessionLinks}},
		{"Remote Control beats templates", "", "claude", "s1", live, live, cfg},
		{"a template beats the desktop app's", "", "claude", "s1", desktop, "https://all.example/s1", cfg},
		{"passed link beats Remote Control", "https://mine.example/{session_id}", "claude", "s1", live,
			"https://mine.example/s1", cfg},
		{"passed link for a tool with no hook link", "myapp://open", "codex", "s1", "", "myapp://open", cfg},
		{"bad passed link is ignored", "javascript://x", "codex", "s1", "", "https://codex.example/s1", cfg},
		{"passed {session_id} with no session", "https://mine.example/{session_id}", "cmd", "", "", "", Config{}},
		{"fixed template needs no session", "", "cmd", "", "", "https://fixed.example/s",
			Config{SessionLink: "https://fixed.example/s"}},
		{"session template needs a session", "", "cmd", "", "", "", cfg},
		{"fixed link for one tool", "", "cmd", "", "", "ssh://me@box",
			Config{SessionLinks: map[string]string{"cmd": "ssh://me@box"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv(sessionLinkEnv, c.env)
			ev := &Event{Tool: c.tool, SessionID: c.session, Link: c.start}
			withSessionLink(c.cfg, ev)
			if ev.Link != c.want {
				t.Errorf("got %q, want %q", ev.Link, c.want)
			}
		})
	}
}

func TestConfigSessionLinkCommand(t *testing.T) {
	t.Setenv("AGENTPING_HOME", t.TempDir())
	if err := saveConfig(Config{URL: defaultURL}); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) error { return configCommand(args) }
	for _, args := range [][]string{
		{"set", "session-link", "--tool", "aider", "https://v.example/{session_id}"},
		{"set", "session-link", "--tool", "codex"},
		{"set", "session-link"},
		{"set", "session-link", "javascript://x"},
		{"unset", "session-link", "extra"},
	} {
		if err := run(args...); err == nil {
			t.Errorf("%v: expected an error", args)
		}
	}
	if err := run("set", "session-link", "--tool", "codex", "https://c.example/{session_id}"); err != nil {
		t.Fatal(err)
	}
	if err := run("set", "session-link", "https://fixed.example/s"); err != nil {
		t.Fatal(err)
	}
	if cfg := loadConfig(); cfg.SessionLinks["codex"] != "https://c.example/{session_id}" ||
		cfg.SessionLink != "https://fixed.example/s" {
		t.Errorf("saved %+v", cfg)
	}
	if err := run("unset", "session-link", "--tool", "codex"); err != nil {
		t.Fatal(err)
	}
	if cfg := loadConfig(); len(cfg.SessionLinks) != 0 || cfg.SessionLink != "https://fixed.example/s" {
		t.Errorf("unset the tool's: %+v", cfg)
	}
	if err := run("unset", "session-link"); err != nil {
		t.Fatal(err)
	}
	if cfg := loadConfig(); cfg.SessionLink != "" {
		t.Errorf("unset: %+v", cfg)
	}
}

func TestEnqueueFillsSessionLink(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("AGENTPING_HOME", dir)
	if err := saveConfig(Config{URL: defaultURL, SessionLink: "https://v.example/{tool}/{session_id}"}); err != nil {
		t.Fatal(err)
	}
	if err := enqueue("/v1/events", Event{Tool: "claude", Type: "finished", SessionID: "s1"}); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "spool", "*.json"))
	if len(files) != 1 {
		t.Fatalf("spooled %d files", len(files))
	}
	b, _ := os.ReadFile(files[0])
	if !strings.Contains(string(b), `"link":"https://v.example/claude/s1"`) {
		t.Errorf("spooled %s", b)
	}
}

// A session that cd'd into a subfolder is still its project's: the checklist filed such sessions under "mobile" or "src".
func TestProjectIsWhereTheSessionStarted(t *testing.T) {
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	t0 := time.Now().Add(-5 * time.Minute)
	moved := `{"type":"user","timestamp":"` + ts(t0.Add(2*time.Minute)) + `","cwd":"/src/shop/apps/mobile","message":{"content":"Now the app"}}` + "\n" +
		`{"type":"assistant","timestamp":"` + ts(t0.Add(3*time.Minute)) + `","cwd":"/src/shop/apps/mobile","message":{"stop_reason":"end_turn","content":[{"type":"text","text":"Done"}]}}` + "\n"
	path := filepath.Join(t.TempDir(), "s.jsonl")
	// Bookkeeping lines with no cwd come first in real transcripts.
	os.WriteFile(path, []byte(`{"type":"session-owner"}`+"\n"+claudeLines(t0)+moved), 0o600)

	if got := sessionStartDir(path); got != "/src/shop" {
		t.Errorf("start dir %q", got)
	}
	in := []byte(`{"session_id":"abc-1","transcript_path":` + string(marshal(path)) + `,"cwd":"/src/shop/apps/mobile"}`)
	if ev := claudeEvent(Config{}, "finished", in, time.Now()); ev == nil || ev.Project != "shop" {
		t.Errorf("hook: got %+v", ev)
	}
	if s := parseClaudeTranscript(path); s.project != "shop" {
		t.Errorf("watcher: project %q", s.project)
	}

	// No readable transcript: Claude Code's CLAUDE_PROJECT_DIR, then the hook's cwd.
	in = []byte(`{"session_id":"abc-1","transcript_path":"/nowhere/s.jsonl","cwd":"/src/shop/apps/mobile","message":"Claude needs you"}`)
	if ev := claudeEvent(Config{}, "needs_input", in, time.Now()); ev == nil || ev.Project != "mobile" {
		t.Errorf("no transcript: got %+v", ev)
	}
	t.Setenv("CLAUDE_PROJECT_DIR", "/src/shop")
	if ev := claudeEvent(Config{}, "needs_input", in, time.Now()); ev == nil || ev.Project != "shop" {
		t.Errorf("CLAUDE_PROJECT_DIR: got %+v", ev)
	}
}
