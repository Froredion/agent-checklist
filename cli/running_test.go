package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// running reads logs the way the watcher does and returns the sessions it'd report, as "tool:session".
func running(t *testing.T, now time.Time, procs map[string]claudeProcess, dead map[string]bool, files ...watchFile) string {
	t.Helper()
	turns := map[string]sessionTurn{}
	for _, f := range files {
		turns[f.path] = parseSessionLog(f)
	}
	var got []string
	for _, r := range runningSessions(now, files, turns, procs, dead) {
		got = append(got, r.Tool+":"+r.Session)
	}
	return strings.Join(got, " ")
}

func TestRunningFromClaudeLog(t *testing.T) {
	now := time.Now()
	dir := t.TempDir()
	t0 := now.Add(-time.Minute)
	lines := strings.Split(claudeLines(t0), "\n")
	working := strings.Join(lines[:3], "\n") + "\n" // a tool call answered, no end_turn yet
	f := writeLog(t, filepath.Join(dir, "work.jsonl"), working, now.Add(-10*time.Second))
	if got := running(t, now, nil, nil, f); got != "claude:work" {
		t.Errorf("mid-turn: %q", got)
	}
	// Quiet for longer than runningQuiet, with nothing else to go by: not counted.
	f = writeLog(t, f.path, working, now.Add(-runningQuiet-time.Second))
	if got := running(t, now, nil, nil, f); got != "" {
		t.Errorf("quiet log: %q", got)
	}
	// Ended.
	f = writeLog(t, f.path, claudeLines(t0), now)
	if got := running(t, now, nil, nil, f); got != "" {
		t.Errorf("ended turn: %q", got)
	}
	// Interrupted, by a prompt-like note or during a tool call.
	stopped := working + `{"type":"user","timestamp":"` + ts(t0.Add(30*time.Second)) + `","message":{"content":[{"type":"text","text":"[Request interrupted by user]"}]}}` + "\n"
	f = writeLog(t, f.path, stopped, now)
	if got := running(t, now, nil, nil, f); got != "" {
		t.Errorf("interrupted: %q", got)
	}
	inTool := strings.Join(lines[:2], "\n") + "\n" + `{"type":"user","timestamp":"` + ts(t0.Add(30*time.Second)) + `","message":{"content":[{"type":"tool_result","content":"stopped","is_error":true},{"type":"text","text":"[Request interrupted by user for tool use]"}]}}` + "\n"
	f = writeLog(t, f.path, inTool, now)
	if got := running(t, now, nil, nil, f); got != "" {
		t.Errorf("interrupted in a tool call: %q", got)
	}
	// Waiting on a question isn't running.
	ask := `{"type":"assistant","timestamp":"` + ts(t0.Add(30*time.Second)) + `","message":{"stop_reason":"tool_use","content":[{"type":"tool_use","id":"toolu_q","name":"AskUserQuestion","input":{}}]}}`
	f = writeLog(t, f.path, working+ask+"\n", now)
	if got := running(t, now, nil, nil, f); got != "" {
		t.Errorf("asking: %q", got)
	}
	// Its process is gone (a crash, a closed terminal): not running, however fresh the log.
	f = writeLog(t, f.path, working, now)
	if got := running(t, now, nil, map[string]bool{"work": true}, f); got != "" {
		t.Errorf("dead process: %q", got)
	}
}

func TestRunningFromClaudeStatus(t *testing.T) {
	now := time.Now()
	dir := t.TempDir()
	t0 := now.Add(-time.Hour)
	working := strings.Join(strings.Split(claudeLines(t0), "\n")[:3], "\n") + "\n"
	// A long tool call: the log has been quiet 10 minutes, but Claude Code says it's busy.
	f := writeLog(t, filepath.Join(dir, "long.jsonl"), working, now.Add(-10*time.Minute))
	busy := map[string]claudeProcess{"long": {Status: "busy", StatusUpdatedAt: t0.UnixMilli()}}
	if got := running(t, now, busy, nil, f); got != "claude:long" {
		t.Errorf("busy: %q", got)
	}
	// Waiting on a permission prompt or idle: not running, even with the log mid-turn and fresh.
	f = writeLog(t, f.path, working, now)
	for _, status := range []string{"waiting", "idle"} {
		if got := running(t, now, map[string]claudeProcess{"long": {Status: status}}, nil, f); got != "" {
			t.Errorf("%s: %q", status, got)
		}
	}
	// Busy, but nothing written for half an hour: stuck, or another process's id.
	f = writeLog(t, f.path, working, now.Add(-runningBusyQuiet-time.Minute))
	if got := running(t, now, busy, nil, f); got != "" {
		t.Errorf("busy and silent: %q", got)
	}
	// A new turn the log hasn't shown yet (the last one ended): busy wins, from when the status changed.
	f = writeLog(t, f.path, claudeLines(t0), now)
	changed := now.Add(-5 * time.Second)
	procs := map[string]claudeProcess{"long": {Status: "busy", StatusUpdatedAt: changed.UnixMilli()}}
	turns := map[string]sessionTurn{f.path: parseSessionLog(f)}
	got := runningSessions(now, []watchFile{f}, turns, procs, nil)
	if len(got) != 1 || got[0].Since != ts(time.UnixMilli(changed.UnixMilli())) {
		t.Errorf("new turn: %+v", got)
	}
	// A busy session whose log the watcher doesn't read.
	if got := running(t, now, procs, nil); got != "claude:long" {
		t.Errorf("no log: %q", got)
	}
}

func TestRunningFromCodexLog(t *testing.T) {
	now := time.Now()
	path := filepath.Join(t.TempDir(), "rollout-1.jsonl")
	meta := `{"timestamp":"` + ts(now.Add(-time.Minute)) + `","type":"session_meta","payload":{"id":"thread-1","cwd":"/src/shop"}}`
	started := `{"timestamp":"` + ts(now.Add(-time.Minute)) + `","type":"event_msg","payload":{"type":"task_started","turn_id":"turn-1"}}`
	f := writeLog(t, path, meta+"\n"+started+"\n", now)
	if got := running(t, now, nil, nil, f); got != "codex:thread-1" {
		t.Errorf("started: %q", got)
	}
	aborted := `{"timestamp":"` + ts(now) + `","type":"event_msg","payload":{"type":"turn_aborted","turn_id":"turn-1"}}`
	f = writeLog(t, path, meta+"\n"+started+"\n"+aborted+"\n", now)
	if got := running(t, now, nil, nil, f); got != "" {
		t.Errorf("aborted: %q", got)
	}
	done := `{"timestamp":"` + ts(now) + `","type":"event_msg","payload":{"type":"task_complete","turn_id":"turn-1"}}`
	f = writeLog(t, path, meta+"\n"+started+"\n"+done+"\n", now)
	if got := running(t, now, nil, nil, f); got != "" {
		t.Errorf("complete: %q", got)
	}
}

func TestClaudeProcesses(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	os.MkdirAll(filepath.Join(dir, "sessions"), 0o755)
	write := func(pid int, body string) {
		os.WriteFile(filepath.Join(dir, "sessions", fmt.Sprintf("%d.json", pid)), []byte(body), 0o644)
	}
	write(1, `{"pid":1,"sessionId":"a","kind":"interactive","status":"idle","updatedAt":1}`)
	write(2, `{"pid":2,"sessionId":"a","kind":"interactive","status":"busy","updatedAt":2}`) // the newer file wins
	write(3, `{"pid":3,"sessionId":"b","kind":"interactive","status":"busy","updatedAt":1}`) // its process is gone
	write(4, `{"pid":4,"sessionId":"c","kind":"print","status":"busy","updatedAt":1}`)       // claude -p
	live, dead := claudeProcesses(func(pid int) bool { return pid != 3 })
	if len(live) != 1 || live["a"].Status != "busy" || !dead["b"] || len(dead) != 1 {
		t.Errorf("live %+v dead %v", live, dead)
	}
}

func TestReportRunning(t *testing.T) {
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/sessions/running" {
			t.Errorf("path %s", r.URL.Path)
		}
		var b struct {
			Sessions []runningSession `json:"sessions"`
		}
		json.NewDecoder(r.Body).Decode(&b)
		var ids []string
		for _, s := range b.Sessions {
			ids = append(ids, s.Session)
		}
		bodies = append(bodies, strings.Join(ids, ","))
		rw.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	start := time.Now()
	w, _ := testWatcher(t, start)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	w.cfg.URL = srv.URL
	t.Setenv("AGENTPING_TOKEN", "pb_test")
	path := filepath.Join(t.TempDir(), "s1.jsonl")
	working := strings.Join(strings.Split(claudeLines(start.Add(-time.Minute)), "\n")[:3], "\n") + "\n"
	f := writeLog(t, path, working, start)
	w.turns[path] = parseSessionLog(f)

	w.reportRunning(start, nil) // nothing running and nothing said yet: nothing to send
	w.reportRunning(start, []watchFile{f})
	w.reportRunning(start.Add(10*time.Second), []watchFile{f}) // unchanged, within the beat
	w.reportRunning(start.Add(runningBeat+time.Second), []watchFile{f})
	f = writeLog(t, path, claudeLines(start.Add(-time.Minute)), start.Add(70*time.Second))
	w.turns[path] = parseSessionLog(f)
	w.reportRunning(start.Add(75*time.Second), []watchFile{f})
	w.reportRunning(start.Add(10*time.Minute), []watchFile{f}) // still nothing: no beat for an empty set
	if strings.Join(bodies, "|") != "s1|s1|" {
		t.Errorf("sent %q", bodies)
	}
}

// By hand: AGENTPING_REAL_RUNNING=1 go test -run TestRealRunning -v . lists what this computer's real sessions would be
// reported as (reads ~/.claude and ~/.codex, sends nothing).
func TestRealRunning(t *testing.T) {
	if os.Getenv("AGENTPING_REAL_RUNNING") == "" {
		t.Skip("set AGENTPING_REAL_RUNNING=1")
	}
	files := watchFiles()
	turns := map[string]sessionTurn{}
	for _, f := range files {
		turns[f.path] = parseSessionLog(f)
	}
	procs, dead := claudeProcesses(processAlive)
	for id, p := range procs {
		t.Logf("process %d: %s %s", p.Pid, id, p.Status)
	}
	t.Logf("%d logs, %d dead processes", len(files), len(dead))
	for _, f := range files {
		if bg := turns[f.path].background; len(bg) > 0 {
			t.Logf("background: %s %d task(s), oldest started %s", turns[f.path].sessionID, len(bg), bg[0].started.Format(time.Kitchen))
		}
	}
	for _, r := range runningSessions(time.Now(), files, turns, procs, dead) {
		t.Logf("running: %s %s since %s", r.Tool, r.Session, r.Since)
	}
}

// A turn that ended while its background work goes on: a subagent, a shell command, a monitor. The lines are shaped
// like Claude Code 2.1's.
func TestRunningWhileWaitingOnBackground(t *testing.T) {
	now := time.Now()
	dir := t.TempDir()
	t0 := now.Add(-10 * time.Minute)
	launched := func(at time.Time, result string) string {
		return `{"type":"user","timestamp":"` + ts(at) + `","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_x","content":"started"}]},"toolUseResult":` + result + `}`
	}
	notified := func(at time.Time, id, status string) string {
		s := `<task-notification>\n<task-id>` + id + `</task-id>\n`
		if status != "" {
			s += `<status>` + status + `</status>\n`
		}
		return `{"type":"queue-operation","operation":"enqueue","timestamp":"` + ts(at) + `","content":"` + s + `</task-notification>"}`
	}
	agent := launched(t0.Add(30*time.Second), `{"isAsync":true,"status":"async_launched","agentId":"a1"}`)
	shell := launched(t0.Add(40*time.Second), `{"stdout":"","backgroundTaskId":"b1"}`)
	monitor := launched(t0.Add(50*time.Second), `{"taskId":"m1","timeoutMs":1800000,"persistent":false}`)
	forever := launched(t0.Add(50*time.Second), `{"taskId":"m2","timeoutMs":3600000,"persistent":true}`)
	idle := map[string]claudeProcess{"bg": {Status: "idle", StartedAt: t0.Add(-time.Hour).UnixMilli()}}
	check := func(name, want string, procs map[string]claudeProcess, extra ...string) {
		t.Helper()
		f := writeLog(t, filepath.Join(dir, "bg.jsonl"), claudeLines(t0, extra...), now.Add(-5*time.Minute))
		if got := running(t, now, procs, nil, f); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}

	check("nothing in the background", "", idle)
	check("a subagent", "claude:bg", idle, agent)
	check("a shell command", "claude:bg", idle, shell)
	check("a monitor", "claude:bg", idle, monitor)
	check("a monitor that never ends", "", idle, forever)
	check("a monitor's event isn't its end", "claude:bg", idle, monitor, notified(t0.Add(time.Minute), "m1", ""))
	check("all reported back", "", idle, agent, shell, monitor,
		notified(t0.Add(2*time.Minute), "a1", "completed"), notified(t0.Add(2*time.Minute), "b1", "failed"),
		notified(t0.Add(2*time.Minute), "m1", "killed"))
	check("one still out", "claude:bg", idle, agent, shell, notified(t0.Add(2*time.Minute), "a1", "completed"))
	stop := `{"type":"user","timestamp":"` + ts(t0.Add(time.Minute)) + `","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_s","content":"stopped"}]},"toolUseResult":{"task_id":"b1","task_type":"local_bash"}}`
	check("stopped by TaskStop", "", idle, shell, stop)
	// The notification arriving as the next prompt ends the task too, and that prompt's turn is the work now.
	prompt := `{"type":"user","timestamp":"` + ts(t0.Add(3*time.Minute)) + `","message":{"content":"<task-notification>\n<task-id>a1</task-id>\n<status>completed</status>\n</task-notification>"}}`
	check("reported in a prompt", "", idle, agent, prompt,
		`{"type":"assistant","timestamp":"`+ts(t0.Add(4*time.Minute))+`","message":{"stop_reason":"end_turn","content":[{"type":"text","text":"ok"}]}}`)

	// Not while it needs the person, or with its process gone, or a process started after the task (a resumed session),
	// or once the task is older than backgroundMax.
	check("waiting on a permission prompt", "", map[string]claudeProcess{"bg": {Status: "waiting"}}, agent)
	check("no process", "", nil, agent)
	f := writeLog(t, filepath.Join(dir, "bg.jsonl"), claudeLines(t0, agent), now)
	if got := running(t, now, nil, map[string]bool{"bg": true}, f); got != "" {
		t.Errorf("dead process: %q", got)
	}
	check("resumed after the task", "", map[string]claudeProcess{"bg": {Status: "idle", StartedAt: now.Add(-time.Minute).UnixMilli()}}, agent)
	old := launched(now.Add(-backgroundMax-time.Minute), `{"backgroundTaskId":"b9"}`)
	check("too old", "", idle, old)
	// A version without the status field: its live process and the log decide.
	check("no status", "claude:bg", map[string]claudeProcess{"bg": {}}, shell)

	// The desktop app's sessions have an SDK entrypoint, which never alerts; an interactive process still makes it a
	// person's session. Without one (an Agent SDK run), it never counts.
	sdk := strings.Replace(claudeLines(t0, agent), `"entrypoint":"cli"`, `"entrypoint":"sdk-ts"`, 1)
	f = writeLog(t, filepath.Join(dir, "bg.jsonl"), sdk, now)
	if got := running(t, now, idle, nil, f); got != "claude:bg" {
		t.Errorf("desktop app session: %q", got)
	}
	if got := running(t, now, map[string]claudeProcess{"bg": {}}, nil, f); got != "" {
		t.Errorf("SDK run: %q", got)
	}

	// Running since the start of the turn that began it.
	f = writeLog(t, filepath.Join(dir, "bg.jsonl"), claudeLines(t0, agent), now)
	got := runningSessions(now, []watchFile{f}, map[string]sessionTurn{f.path: parseSessionLog(f)}, idle, nil)
	if len(got) != 1 || got[0].Since != ts(t0) {
		t.Errorf("since: %+v", got)
	}
}

// A turn that ends with background work still out is reported again backgroundReport later, so the report is newer
// than the turn's "finished" alert, which ends "running" on the server.
func TestReportRunningAgainAfterTurnEndsInBackground(t *testing.T) {
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		var b struct {
			Sessions []runningSession `json:"sessions"`
		}
		json.NewDecoder(r.Body).Decode(&b)
		var ids []string
		for _, s := range b.Sessions {
			ids = append(ids, s.Session)
		}
		bodies = append(bodies, strings.Join(ids, ","))
		rw.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	start := time.Now()
	w, _ := testWatcher(t, start)
	cfgDir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfgDir)
	w.cfg.URL = srv.URL
	t.Setenv("AGENTPING_TOKEN", "pb_test")
	setStatus := func(status string) {
		b, _ := json.Marshal(claudeProcess{Pid: os.Getpid(), SessionID: "s1", Kind: "interactive", Status: status,
			StartedAt: start.Add(-time.Hour).UnixMilli(), StatusUpdatedAt: start.UnixMilli()})
		os.MkdirAll(filepath.Join(cfgDir, "sessions"), 0o755)
		os.WriteFile(filepath.Join(cfgDir, "sessions", fmt.Sprint(os.Getpid())+".json"), b, 0o644)
	}
	path := filepath.Join(t.TempDir(), "s1.jsonl")
	t0 := start.Add(-time.Minute)
	agent := `{"type":"user","timestamp":"` + ts(t0.Add(30*time.Second)) + `","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_a","content":"started"}]},"toolUseResult":{"status":"async_launched","agentId":"a1"}}`
	working := strings.Join(strings.Split(claudeLines(t0), "\n")[:3], "\n") + "\n" + agent + "\n"
	f := writeLog(t, path, working, start)
	w.turns[path] = parseSessionLog(f)
	setStatus("busy")
	w.reportRunning(start, []watchFile{f}) // busy: sent

	f = writeLog(t, path, claudeLines(t0, agent), start.Add(20*time.Second))
	w.turns[path] = parseSessionLog(f)
	setStatus("idle")
	w.reportRunning(start.Add(20*time.Second), []watchFile{f}) // the turn ended, the subagent works on: sent
	w.reportRunning(start.Add(25*time.Second), []watchFile{f}) // nothing new
	w.reportRunning(start.Add(20*time.Second+backgroundReport), []watchFile{f})
	w.reportRunning(start.Add(40*time.Second), []watchFile{f}) // once only

	done := `{"type":"queue-operation","operation":"enqueue","timestamp":"` + ts(start.Add(45*time.Second)) + `","content":"<task-notification>\n<task-id>a1</task-id>\n<status>completed</status>\n</task-notification>"}`
	f = writeLog(t, path, claudeLines(t0, agent, done), start.Add(45*time.Second))
	w.turns[path] = parseSessionLog(f)
	w.reportRunning(start.Add(45*time.Second), []watchFile{f}) // done: an empty report
	if got := strings.Join(bodies, "|"); got != "s1|s1|s1|" {
		t.Errorf("sent %q", got)
	}
}
