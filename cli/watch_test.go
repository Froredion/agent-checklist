package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The watcher's tests use fixture logs in a temp dir and a fake send, so nothing reads the real ~/.claude or
// ~/.codex or reaches the network.

type sent struct {
	path string
	body string
}

func testWatcher(t *testing.T, start time.Time) (*watcher, *[]sent) {
	t.Setenv("AGENTPING_HOME", t.TempDir())
	var out []sent
	w := newWatcher(start)
	w.cfg = Config{MinDurationS: 30}
	w.send = func(path string, body any) {
		b, _ := json.Marshal(body)
		out = append(out, sent{path, string(b)})
	}
	return w, &out
}

func ts(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func claudeLines(t0 time.Time, extra ...string) string {
	lines := []string{
		`{"type":"user","timestamp":"` + ts(t0) + `","cwd":"/src/shop","entrypoint":"cli","message":{"content":"Fix the cart"}}`,
		`{"type":"assistant","timestamp":"` + ts(t0.Add(10*time.Second)) + `","message":{"stop_reason":"tool_use","content":[{"type":"tool_use"}]}}`,
		`{"type":"user","timestamp":"` + ts(t0.Add(20*time.Second)) + `","message":{"content":[{"type":"tool_result","content":"ok"}]}}`,
		`{"type":"assistant","timestamp":"` + ts(t0.Add(90*time.Second)) + `","message":{"stop_reason":"end_turn","content":[{"type":"text","text":"Done"}]}}`,
		`{"type":"system","subtype":"stop_hook_summary"}`,
	}
	return strings.Join(append(lines, extra...), "\n") + "\n"
}

func writeLog(t *testing.T, path, content string, mod time.Time) watchFile {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	os.Chtimes(path, mod, mod)
	return watchFile{path: path, tool: map[bool]string{true: "codex", false: "claude"}[strings.Contains(path, "rollout-")],
		size: int64(len(content)), mod: mod}
}

func TestWatchClaudeTurn(t *testing.T) {
	start := time.Now()
	w, out := testWatcher(t, start)
	dir := t.TempDir()
	t0 := start.Add(-2 * time.Minute)
	path := filepath.Join(dir, "sess-1.jsonl")
	f := writeLog(t, path, claudeLines(t0), start.Add(-5*time.Second))

	// Ended, but the file was written 5s ago: wait for it to settle.
	w.scan(start, []watchFile{f})
	if len(*out) != 0 {
		t.Fatalf("sent before the settle time: %v", *out)
	}
	w.scan(start.Add(30*time.Second), []watchFile{f})
	if len(*out) != 1 || (*out)[0].path != "/v1/events" {
		t.Fatalf("want one alert, got %v", *out)
	}
	var ev Event
	json.Unmarshal([]byte((*out)[0].body), &ev)
	hookTurn, _ := lastPromptTime(path)
	if ev.TurnID != ts(hookTurn) || ev.SessionID != "sess-1" || ev.Project != "shop" || *ev.DurationS != 90 ||
		ev.SessionLabel != "Fix the cart" {
		t.Errorf("alert %+v; the hook's turn id is %s", ev, ts(hookTurn))
	}

	// Scanning again sends nothing new.
	w.scan(start.Add(60*time.Second), []watchFile{f})
	if len(*out) != 1 {
		t.Fatalf("sent twice: %v", *out)
	}

	// The user types again: the session's alert is resolved, once.
	t1 := start.Add(70 * time.Second)
	f = writeLog(t, path, claudeLines(t0, `{"type":"user","timestamp":"`+ts(t1)+`","message":{"content":"And the tests"}}`), t1)
	w.scan(t1.Add(time.Second), []watchFile{f})
	w.scan(t1.Add(time.Minute), []watchFile{f})
	if len(*out) != 2 || (*out)[1].path != "/v1/sessions/resolve" || !strings.Contains((*out)[1].body, `"sess-1"`) {
		t.Fatalf("want a resolve after the new prompt, got %v", *out)
	}

	// State survives a restart: a new watcher with the same state doesn't alert again.
	w.saveState()
	w2, out2 := testWatcherKeepHome(t, start.Add(10*time.Minute))
	w2.scan(start.Add(11*time.Minute), []watchFile{f})
	if len(*out2) != 0 {
		t.Errorf("a restarted watcher sent %v", *out2)
	}
}

func testWatcherKeepHome(t *testing.T, start time.Time) (*watcher, *[]sent) {
	var out []sent
	w := newWatcher(start)
	w.cfg = Config{MinDurationS: 30}
	w.send = func(path string, body any) { b, _ := json.Marshal(body); out = append(out, sent{path, string(b)}) }
	return w, &out
}

func TestWatchClaudeSkips(t *testing.T) {
	start := time.Now()
	dir := t.TempDir()
	t0 := start.Add(-time.Minute)
	cases := map[string]string{
		// Esc during the turn: the interrupt is the last prompt, and nothing ends after it.
		"interrupted": claudeLines(t0, `{"type":"user","timestamp":"`+ts(t0.Add(100*time.Second))+`","message":{"content":[{"type":"text","text":"[Request interrupted by user]"}]}}`),
		// Still working: the last assistant line asked for a tool.
		"running": strings.Replace(claudeLines(t0), `"end_turn"`, `"tool_use"`, 1),
		// An Agent SDK run.
		"sdk": strings.Replace(claudeLines(t0), `"entrypoint":"cli"`, `"entrypoint":"sdk-py"`, 1),
		// Under the 30s minimum.
		"short": strings.Replace(claudeLines(t0), ts(t0.Add(90*time.Second)), ts(t0.Add(25*time.Second)), 1),
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			w, out := testWatcher(t, start)
			f := writeLog(t, filepath.Join(dir, name+".jsonl"), content, start.Add(-time.Second))
			w.scan(start.Add(time.Minute), []watchFile{f})
			if len(*out) != 0 {
				t.Errorf("sent %v", *out)
			}
		})
	}

	// Logs already quiet when the watcher starts are history.
	w, out := testWatcher(t, start)
	f := writeLog(t, filepath.Join(dir, "old.jsonl"), claudeLines(start.Add(-time.Hour)), start.Add(-50*time.Minute))
	w.scan(start, []watchFile{f})
	if len(*out) != 0 {
		t.Errorf("alerted for an old session: %v", *out)
	}

	// An old session's log written again while the watcher runs: its turn ended days ago.
	w, out = testWatcher(t, start)
	f = writeLog(t, filepath.Join(dir, "touched.jsonl"), claudeLines(start.Add(-72*time.Hour)), start.Add(time.Minute))
	w.scan(start.Add(2*time.Minute), []watchFile{f})
	if len(*out) != 0 {
		t.Errorf("alerted for a touched old session: %v", *out)
	}
}

func codexLog(t0 time.Time, complete bool) string {
	lines := []string{
		`{"timestamp":"` + ts(t0) + `","type":"session_meta","payload":{"id":"thread-9","cwd":"/src/api","originator":"codex_cli_rs"}}`,
		`{"timestamp":"` + ts(t0) + `","type":"event_msg","payload":{"type":"task_started","turn_id":"turn-1"}}`,
		`{"timestamp":"` + ts(t0) + `","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"# AGENTS.md instructions"}]}}`,
		`{"timestamp":"` + ts(t0) + `","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Add rate limits"}]}}`,
	}
	if complete {
		lines = append(lines, `{"timestamp":"`+ts(t0.Add(45*time.Second))+`","type":"event_msg","payload":{"type":"task_complete","turn_id":"turn-1","duration_ms":45000}}`)
	}
	return strings.Join(lines, "\n") + "\n"
}

func TestWatchCodexTurn(t *testing.T) {
	start := time.Now()
	w, out := testWatcher(t, start)
	path := filepath.Join(t.TempDir(), "2026", "11", "04", "rollout-2026-11-04T10-00-00-thread-9.jsonl")
	t0 := start.Add(-time.Minute)

	f := writeLog(t, path, codexLog(t0, false), start)
	w.scan(start.Add(time.Minute), []watchFile{f})
	if len(*out) != 0 {
		t.Fatalf("alerted for a running turn: %v", *out)
	}
	f = writeLog(t, path, codexLog(t0, true), start.Add(time.Minute))
	w.scan(start.Add(2*time.Minute), []watchFile{f})
	if len(*out) != 1 {
		t.Fatalf("want one alert, got %v", *out)
	}
	var ev Event
	json.Unmarshal([]byte((*out)[0].body), &ev)
	// Same session and turn ids as Codex's notify sends, so the server dedupes the two.
	if ev.Tool != "codex" || ev.SessionID != "thread-9" || ev.TurnID != "turn-1" || *ev.DurationS != 45 ||
		ev.Project != "api" || ev.SessionLabel != "Add rate limits" {
		t.Errorf("alert %+v", ev)
	}

	next := codexLog(t0, true) + `{"timestamp":"` + ts(start.Add(3*time.Minute)) + `","type":"event_msg","payload":{"type":"task_started","turn_id":"turn-2"}}` + "\n"
	f = writeLog(t, path, next, start.Add(3*time.Minute))
	w.scan(start.Add(3*time.Minute), []watchFile{f})
	if len(*out) != 2 || (*out)[1].path != "/v1/sessions/resolve" || !strings.Contains((*out)[1].body, `"codex"`) {
		t.Fatalf("want a Codex resolve on the next turn, got %v", *out)
	}
}

// Codex's "Import from Claude Code" writes a finished rollout per old session at once; none of them is a turn just run.
func TestWatchSkipsImportedCodexTurns(t *testing.T) {
	start := time.Now()
	w, out := testWatcher(t, start)
	dir := t.TempDir()
	t0 := start.Add(-time.Minute)
	imported := strings.ReplaceAll(codexLog(t0, true), `"turn-1"`, `"external-import-turn-3"`)
	f := writeLog(t, filepath.Join(dir, "rollout-2026-11-14T16-35-27-thread-9.jsonl"), imported, start.Add(time.Minute))
	w.scan(start.Add(2*time.Minute), []watchFile{f})
	if len(*out) != 0 {
		t.Fatalf("alerted for an imported turn: %v", *out)
	}
	// Carrying on in the imported thread is a real turn.
	next := imported + `{"timestamp":"` + ts(start.Add(2*time.Minute)) + `","type":"event_msg","payload":{"type":"task_started","turn_id":"turn-2"}}` + "\n" +
		`{"timestamp":"` + ts(start.Add(3*time.Minute)) + `","type":"event_msg","payload":{"type":"task_complete","turn_id":"turn-2","duration_ms":60000}}` + "\n"
	f = writeLog(t, f.path, next, start.Add(3*time.Minute))
	w.scan(start.Add(4*time.Minute), []watchFile{f})
	if len(*out) != 1 || !strings.Contains((*out)[0].body, `"turn-2"`) {
		t.Fatalf("want one alert for the real turn, got %v", *out)
	}
}

func TestWatchFiles(t *testing.T) {
	claude, codex := t.TempDir(), t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", claude)
	t.Setenv("CODEX_HOME", codex)
	now := time.Now()
	writeLog(t, filepath.Join(claude, "projects", "p", "s.jsonl"), "{}\n", now)
	writeLog(t, filepath.Join(claude, "projects", "p", "s", "subagents", "a.jsonl"), "{}\n", now)
	writeLog(t, filepath.Join(claude, "projects", "p", "old.jsonl"), "{}\n", now.Add(-48*time.Hour))
	writeLog(t, filepath.Join(codex, "sessions", "2026", "11", "04", "rollout-x.jsonl"), "{}\n", now)
	var got []string
	for _, f := range watchFiles() {
		got = append(got, f.tool+":"+filepath.Base(f.path))
	}
	if strings.Join(got, " ") != "claude:s.jsonl codex:rollout-x.jsonl" {
		t.Errorf("watched %v", got)
	}
}

func TestWatchClaudeQuestion(t *testing.T) {
	start := time.Now()
	w, out := testWatcher(t, start)
	path := filepath.Join(t.TempDir(), "sess-q.jsonl")
	t0 := start.Add(-time.Minute)
	ask := `{"type":"assistant","timestamp":"` + ts(t0.Add(30*time.Second)) + `","entrypoint":"claude-desktop","message":{"stop_reason":"tool_use","content":[{"type":"tool_use","id":"toolu_q1","name":"AskUserQuestion","input":{"questions":[{"question":"Ship it?"}]}}]}}`
	asking := strings.Join(strings.Split(claudeLines(t0), "\n")[:3], "\n") + "\n" + ask + "\n"
	f := writeLog(t, path, asking, start)

	w.scan(start.Add(5*time.Second), []watchFile{f})
	if len(*out) != 0 {
		t.Fatalf("sent before the settle time: %v", *out)
	}
	w.scan(start.Add(30*time.Second), []watchFile{f})
	w.scan(start.Add(60*time.Second), []watchFile{f})
	if len(*out) != 1 {
		t.Fatalf("want one needs_input, got %v", *out)
	}
	var ev Event
	json.Unmarshal([]byte((*out)[0].body), &ev)
	if ev.Type != "needs_input" || ev.Summary != "Ship it?" || ev.SessionID != "sess-q" || ev.App != "Claude app" {
		t.Errorf("alert %+v", ev)
	}
	// The PermissionRequest hook keys the same question the same way, so the server keeps one of the two.
	hook := claudeEvent(Config{}, "needs_input", []byte(`{"session_id":"sess-q","transcript_path":`+string(marshal(path))+
		`,"hook_event_name":"PermissionRequest","tool_name":"AskUserQuestion","tool_input":{"questions":[{"question":"Ship it?","header":"x"}]}}`), start)
	if hook == nil || hook.TurnID != ev.TurnID {
		t.Errorf("hook turn id %+v, watcher %s", hook, ev.TurnID)
	}

	// Answered: the alert is resolved, once.
	answered := asking + `{"type":"user","timestamp":"` + ts(start.Add(70*time.Second)) + `","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_q1","content":"Yes"}]}}` + "\n"
	f = writeLog(t, path, answered, start.Add(70*time.Second))
	w.scan(start.Add(71*time.Second), []watchFile{f})
	w.scan(start.Add(2*time.Minute), []watchFile{f})
	if len(*out) != 2 || (*out)[1].path != "/v1/sessions/resolve" {
		t.Fatalf("want a resolve after the answer, got %v", *out)
	}
}

func TestWatchClaudeQuestionSkips(t *testing.T) {
	start := time.Now()
	dir := t.TempDir()
	t0 := start.Add(-time.Hour)
	toolCall := func(name string) string {
		return strings.Join(strings.Split(claudeLines(t0), "\n")[:3], "\n") + "\n" +
			`{"type":"assistant","timestamp":"` + ts(t0.Add(30*time.Second)) + `","message":{"stop_reason":"tool_use","content":[{"type":"tool_use","id":"toolu_1","name":"` + name + `","input":{}}]}}` + "\n"
	}
	// A command with no result may just be running.
	w, out := testWatcher(t, start)
	w.scan(start.Add(time.Minute), []watchFile{writeLog(t, filepath.Join(dir, "bash.jsonl"), toolCall("Bash"), start)})
	if len(*out) != 0 {
		t.Errorf("alerted for a running command: %v", *out)
	}
	// A question left unanswered before the watcher started is history.
	w, out = testWatcher(t, start)
	w.scan(start, []watchFile{writeLog(t, filepath.Join(dir, "old.jsonl"), toolCall("AskUserQuestion"), start.Add(-time.Hour))})
	if len(*out) != 0 {
		t.Errorf("alerted for an old question: %v", *out)
	}
}
