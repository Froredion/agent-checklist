package main

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// What testing on a real Windows PC turned up in the watcher. Most of it isn't Windows-only.

// alertedLog is a Claude log whose finished turn the watcher has just alerted for.
func alertedLog(t *testing.T, w *watcher, out *[]sent, now time.Time) (string, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sess-1.jsonl")
	lines := claudeLines(now.Add(-5 * time.Minute))
	f := writeLog(t, path, lines, now.Add(-time.Minute))
	w.scan(now, []watchFile{f})
	if len(*out) != 1 || (*out)[0].path != "/v1/events" {
		t.Fatalf("setup: %v", *out)
	}
	return path, lines
}

// The watcher sees a new prompt up to a poll late. By then a hook may have sent "needs you" for that turn, and a resolve
// would clear it (and the phone's notification) while the question waits.
func TestWatchLateResolveKeepsANewerAlert(t *testing.T) {
	now := time.Now()
	w, out := testWatcher(t, now.Add(-time.Hour))
	path, lines := alertedLog(t, w, out, now)

	prompt := now.Add(-3 * time.Second)
	markPending("sess-1") // the PermissionRequest hook, after the prompt
	f := writeLog(t, path, lines+`{"type":"user","timestamp":"`+ts(prompt)+`","message":{"content":"And the tests"}}`+"\n", prompt)
	w.scan(now, []watchFile{f})
	if len(*out) != 1 {
		t.Fatalf("resolved an alert newer than the prompt: %v", *out)
	}
}

func TestWatchBackgroundTaskIsNotThePersonComingBack(t *testing.T) {
	for _, line := range []string{
		`"message":{"content":"<task-notification>done</task-notification>"}`,
		`"turnOrigin":"task_notification","message":{"content":"a task ended"}`,
		`"turnOrigin":"peer","message":{"content":"from another agent"}`,
		`"isMeta":true,"message":{"content":"from another agent"}`,
	} {
		now := time.Now()
		w, out := testWatcher(t, now.Add(-time.Hour))
		path, lines := alertedLog(t, w, out, now)
		_ = os.Remove(markerPath("sess-1"))
		at := now.Add(time.Minute)
		f := writeLog(t, path, lines+`{"type":"user","timestamp":"`+ts(at)+`",`+line+"}\n", at)
		w.scan(at.Add(time.Second), []watchFile{f})
		if len(*out) != 1 {
			t.Errorf("%s resolved the alert: %v", line, *out)
		}
		// The alert stays open for the person's own next prompt.
		at = at.Add(time.Minute)
		f = writeLog(t, path, lines+`{"type":"user","timestamp":"`+ts(at)+`","message":{"content":"thanks"}}`+"\n", at)
		w.scan(at.Add(time.Second), []watchFile{f})
		if len(*out) != 2 || (*out)[1].path != "/v1/sessions/resolve" {
			t.Errorf("%s: then a real prompt: %v", line, *out)
		}
	}
}

// Long autonomous turns are what people most want to hear about, and they can write more than 4 MB since their prompt.
func TestWatchTurnBiggerThanTheTail(t *testing.T) {
	now := time.Now()
	w, out := testWatcher(t, now.Add(-time.Hour))
	t0 := now.Add(-10 * time.Minute)
	var b strings.Builder
	fmt.Fprintf(&b, `{"type":"user","timestamp":"%s","cwd":"/src/shop","entrypoint":"cli","message":{"content":"Migrate it all"}}`+"\n", ts(t0))
	big := strings.Repeat("x", 200<<10)
	for i := 0; i < 26; i++ {
		fmt.Fprintf(&b, `{"type":"user","timestamp":"%s","message":{"content":[{"type":"tool_result","content":"%s"}]}}`+"\n", ts(t0.Add(time.Second)), big)
	}
	fmt.Fprintf(&b, `{"type":"assistant","timestamp":"%s","message":{"stop_reason":"end_turn","content":[{"type":"text","text":"Done"}]}}`+"\n", ts(now.Add(-time.Minute)))
	path := filepath.Join(t.TempDir(), "big.jsonl")
	f := writeLog(t, path, b.String(), now.Add(-time.Minute))
	w.scan(now, []watchFile{f})
	if len(*out) != 1 || !strings.Contains((*out)[0].body, ts(t0)) {
		t.Fatalf("got %v", *out)
	}
	if got, ok := lastPromptTime(path); !ok || !got.Equal(t0.Truncate(time.Nanosecond)) {
		t.Errorf("the hook's turn id: %v %v, want %v", got, ok, t0)
	}
}

// A log that can't be opened for a moment says nothing about it. Remembered as read, a finished log is never looked at again.
func TestWatchLogThatCouldntBeReadIsTriedAgain(t *testing.T) {
	now := time.Now()
	w, out := testWatcher(t, now.Add(-time.Hour))
	path := filepath.Join(t.TempDir(), "locked.jsonl")
	lines := claudeLines(now.Add(-5 * time.Minute))
	mod := now.Add(-time.Minute)
	w.scan(now, []watchFile{{path: path, tool: "claude", size: int64(len(lines)), mod: mod}})
	if len(*out) != 0 || w.files[path] != nil {
		t.Fatalf("sent %v, state %+v", *out, w.files[path])
	}
	f := writeLog(t, path, lines, mod)
	w.scan(now.Add(time.Second), []watchFile{f})
	if len(*out) != 1 {
		t.Fatalf("the alert was lost: %v", *out)
	}
}

func TestWatchCodexRunsNobodyWaitsOn(t *testing.T) {
	now := time.Now()
	t0 := now.Add(-5 * time.Minute)
	body := `{"timestamp":"` + ts(t0) + `","type":"event_msg","payload":{"type":"task_started","turn_id":"turn-1"}}` + "\n" +
		`{"timestamp":"` + ts(now.Add(-time.Minute)) + `","type":"event_msg","payload":{"type":"task_complete","turn_id":"turn-1"}}` + "\n"
	for meta, wantAlert := range map[string]bool{
		`"source":{"subagent":{"thread_spawn":{}}},"originator":"codex_cli_rs"`: false,
		`"source":"exec","originator":"codex_exec"`:                             false,
		`"source":"vscode","originator":"codex_sdk_ts"`:                         false,
		`"source":"vscode","originator":"codex_vscode"`:                         true,
		`"source":"cli","originator":"codex_cli_rs"`:                            true,
	} {
		w, out := testWatcher(t, now.Add(-time.Hour))
		path := filepath.Join(t.TempDir(), "rollout-2026-11-06T10-00-00-thread-1.jsonl")
		first := `{"timestamp":"` + ts(t0) + `","type":"session_meta","payload":{"id":"thread-1","cwd":"/w/api",` + meta + `}}` + "\n"
		w.scan(now, []watchFile{writeLog(t, path, first+body, now.Add(-time.Minute))})
		if got := len(*out) == 1; got != wantAlert {
			t.Errorf("%s: alert %v, want %v", meta, got, wantAlert)
		}
	}
}

// A late resolve can clear a Codex approval just the same: its PermissionRequest hook marks the session too.
func TestWatchLateResolveKeepsANewerCodexAlert(t *testing.T) {
	now := time.Now()
	w, out := testWatcher(t, now.Add(-time.Hour))
	path := filepath.Join(t.TempDir(), "rollout-2026-11-06T10-00-00-thread-1.jsonl")
	first := `{"timestamp":"` + ts(now.Add(-10*time.Minute)) + `","type":"session_meta","payload":{"id":"thread-1","cwd":"/w/api"}}` + "\n"
	turn1 := first + `{"timestamp":"` + ts(now.Add(-5*time.Minute)) + `","type":"event_msg","payload":{"type":"task_started","turn_id":"t1"}}` + "\n" +
		`{"timestamp":"` + ts(now.Add(-time.Minute)) + `","type":"event_msg","payload":{"type":"task_complete","turn_id":"t1"}}` + "\n"
	w.scan(now, []watchFile{writeLog(t, path, turn1, now.Add(-time.Minute))})
	if len(*out) != 1 {
		t.Fatalf("setup: %v", *out)
	}
	prompt := now.Add(-3 * time.Second)
	markPending("thread-1")
	turn2 := turn1 + `{"timestamp":"` + ts(prompt) + `","type":"event_msg","payload":{"type":"task_started","turn_id":"t2"}}` + "\n"
	w.scan(now, []watchFile{writeLog(t, path, turn2, prompt)})
	if len(*out) != 1 {
		t.Fatalf("resolved an alert newer than the prompt: %v", *out)
	}
}

// Started for the first time during a long quiet tool call, the watcher mustn't take the turn for history.
func TestWatchFirstStartDuringAQuietToolCall(t *testing.T) {
	now := time.Now()
	w, out := testWatcher(t, now)
	t0 := now.Add(-20 * time.Minute)
	path := filepath.Join(t.TempDir(), "long.jsonl")
	running := `{"type":"user","timestamp":"` + ts(t0) + `","cwd":"/src/shop","entrypoint":"cli","message":{"content":"Build it"}}` + "\n"
	w.scan(now, []watchFile{writeLog(t, path, running, now.Add(-5*time.Minute))})
	if len(*out) != 0 {
		t.Fatalf("alerted for a running turn: %v", *out)
	}
	ended := now.Add(time.Minute)
	done := running + `{"type":"assistant","timestamp":"` + ts(ended) + `","message":{"stop_reason":"end_turn","content":[{"type":"text","text":"Done"}]}}` + "\n"
	w.scan(ended.Add(time.Minute), []watchFile{writeLog(t, path, done, ended)})
	if len(*out) != 1 {
		t.Fatalf("the turn was lost: %v", *out)
	}
}

// `null` in watch.json crashed every start, and nothing restarts the watcher on Windows.
func TestWatchStateHoldingNull(t *testing.T) {
	t.Setenv("AGENTPING_HOME", t.TempDir())
	os.WriteFile(watchStatePath(), []byte("null"), 0o600)
	w := newWatcher(time.Now())
	w.send = func(string, any) {}
	path := filepath.Join(t.TempDir(), "s.jsonl")
	w.scan(time.Now(), []watchFile{writeLog(t, path, claudeLines(time.Now().Add(-time.Hour)), time.Now())})
}

// listen gives a test its own control port.
func listen(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	prev := watchAddr
	watchAddr = ln.Addr().String()
	t.Cleanup(func() { watchAddr = prev; ln.Close() })
	return ln
}

// Another program on the port isn't our watcher, and it mustn't be told to stop.
func TestAnotherProgramOnTheControlPort(t *testing.T) {
	ln := listen(t)
	got := make(chan string, 8)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			b := make([]byte, 64)
			n, _ := c.Read(b)
			got <- strings.TrimSpace(string(b[:n]))
			c.Write([]byte("HELLO FROM SOMETHING ELSE\n"))
			c.Close()
		}
	}()
	if v := watcherVersion(); v != "" {
		t.Errorf("taken for our watcher: %q", v)
	}
	if stopWatcher() {
		t.Error("claimed to have stopped it")
	}
	close(got)
	for s := range got {
		if s == "stop" {
			t.Error("told it to stop")
		}
	}
}

// A running watcher from when the CLI was called pingback answers under that name, and an upgrade has to stop it: it holds the
// port and the old config folder.
func TestStopsAWatcherFromTheOldName(t *testing.T) {
	ln := listen(t)
	stopped := make(chan bool, 1)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			line, _ := bufio.NewReader(c).ReadString('\n')
			if strings.TrimSpace(line) == "stop" {
				// Before replying: stopWatcher returns on the reply, and the test looks straight after.
				stopped <- true
				c.Write([]byte("stopping\n"))
			} else {
				c.Write([]byte("pingback watch 0.1.0\n"))
			}
			c.Close()
		}
	}()
	if !stopWatcher() {
		t.Fatal("couldn't stop it")
	}
	if len(stopped) != 1 {
		t.Fatal("it wasn't told to stop")
	}
	// It still doesn't count as this CLI's watcher running.
	if v := watcherVersion(); v != "" {
		t.Fatalf("taken for the current watcher: %q", v)
	}
}

// A program holding the port that never answers mustn't make install look hung for minutes.
func TestStartWatcherGivesUpInSeconds(t *testing.T) {
	ln := listen(t)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close() // holds it open and says nothing
		}
	}()
	t.Setenv("AGENTPING_HOME", t.TempDir())
	began := time.Now()
	if waitForWatcher() == nil {
		t.Fatal("said it started")
	}
	if d := time.Since(began); d > 10*time.Second {
		t.Fatalf("took %v", d)
	}
}

// A log that takes long to read isn't read again at every poll, and what's in it still arrives.
func TestSlowLogIsReadLessOften(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("AGENTPING_HOME", t.TempDir())
	path := filepath.Join(dir, "s.jsonl")
	prompt := func(text, at string) []byte {
		return []byte(`{"type":"user","message":{"content":"` + text + `"},"timestamp":"` + at + `","sessionId":"s"}` + "\n")
	}
	os.WriteFile(path, prompt("go", "2026-11-03T10:00:00.000Z"), 0o600)
	now := time.Now()
	w := newWatcher(now.Add(-time.Hour))
	w.send = func(string, any) {}
	files := func(size int64) []watchFile { return []watchFile{{path, "claude", size, now}} }
	w.scan(now, files(1))
	first := w.turns[path]
	if first.turn == "" {
		t.Fatal("found no turn")
	}
	w.readAt[path] = now.Add(5 * time.Minute) // as if that read took 30 s
	os.WriteFile(path, prompt("again", "2026-11-03T11:00:00.000Z"), 0o600)
	w.scan(now.Add(5*time.Second), files(2))
	if w.turns[path].turn != first.turn {
		t.Fatal("read it again too soon")
	}
	if w.files[path].Size != 1 {
		t.Fatal("remembered as read, so the change would never be looked at")
	}
	w.scan(now.Add(6*time.Minute), files(2))
	if w.turns[path].turn == first.turn {
		t.Fatal("never read it again")
	}
}

// Idle connections mustn't make the watcher look stopped.
func TestControlPortAnswersPastIdleConnections(t *testing.T) {
	ln := listen(t)
	go serveWatchControl(ln)
	for i := 0; i < 4; i++ {
		c, err := net.Dial("tcp", watchAddr)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
	}
	if v := watcherVersion(); !strings.HasPrefix(v, "agentping watch ") {
		t.Fatalf("got %q", v)
	}
}

// While the watcher reads a log, the tool that owns it must still be able to rename or delete it.
func TestOpenLogSharesDelete(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s.jsonl")
	os.WriteFile(path, []byte("x\n"), 0o644)
	f, err := openLog(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := os.Rename(path, path+".moved"); err != nil {
		t.Errorf("rename while open: %v", err)
	}
	if err := os.Remove(path + ".moved"); err != nil {
		t.Errorf("delete while open: %v", err)
	}
}

// Config folders may hold a [ ; Glob would read it as a pattern and see no logs at all.
func TestBracketsInConfigFolders(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cfg [old]")
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	t.Setenv("CODEX_HOME", filepath.Join(dir, "codex"))
	log := filepath.Join(dir, "projects", "C--work", "s.jsonl")
	os.MkdirAll(filepath.Dir(log), 0o755)
	os.WriteFile(log, []byte("{}\n"), 0o644)
	rollout := filepath.Join(dir, "codex", "sessions", "2026", "11", "06", "rollout-2026-11-06T10-00-00-thread-7.jsonl")
	os.MkdirAll(filepath.Dir(rollout), 0o755)
	os.WriteFile(rollout, []byte("{}\n"), 0o644)
	if files := watchFiles(); len(files) != 2 {
		t.Errorf("found %v", files)
	}
	if !codexThreadSaved("thread-7") {
		t.Error("the thread's log wasn't found, so its alert would be dropped")
	}
	if codexThreadSaved("thread-8") {
		t.Error("a thread with no log counted as saved")
	}
}

// A test's AGENTPING_HOME mustn't remove the real login item.
func TestUninstallUnderATestHomeLeavesLoginAlone(t *testing.T) {
	t.Setenv("AGENTPING_HOME", t.TempDir())
	ln := listen(t)
	ln.Close()
	msg, err := uninstallWatchService()
	if err != nil || !strings.Contains(msg, "AGENTPING_HOME is set") {
		t.Fatalf("%q %v", msg, err)
	}
}
