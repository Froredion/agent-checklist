package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Which of this computer's sessions are working right now, for the checklist's "Running" (docs/PLAN.md §3b). agentping
// watch works it out at every poll and tells the server when the set changes, and every runningBeat while it isn't
// empty; the server forgets a report after 150 s, so a watcher that stops (computer asleep, agentping quit) leaves
// nothing showing as running.
//
// Claude Code says what each of its processes is doing in <config>/sessions/<pid>.json: "busy" while it works, "waiting"
// on a permission prompt or question, "idle" between turns. That beats anything the log can say (a long tool call writes
// nothing to it), so it decides whenever the process is alive. A file whose process is gone is a crash, not work. Codex,
// and Claude Code versions without the field, are judged from the log: a turn started and not ended, interrupted or
// waiting on a question, and the log written in the last runningQuiet.
//
// A Claude Code session also counts while it waits on background work it started: a subagent run in the background, a
// background shell command, a monitor. Its turn ends and its status goes "idle", but it isn't done: the task's
// <task-notification> starts its next turn. The log says what was started (the tool result's backgroundTaskId, taskId
// or async_launched agentId) and what finished (the notification's task id). It counts only while the process that
// started the task is alive, and for at most backgroundMax, since a notification that never comes (a dev server left
// running, a version that writes it differently) mustn't leave a session running for good. Monitors that never end
// (persistent) aren't waited on.

const (
	runningBeat = 60 * time.Second
	// runningQuiet is how long a log can go unwritten and its turn still count as running, when nothing better says so.
	runningQuiet = 3 * time.Minute
	// runningBusyQuiet bounds Claude Code's own "busy": a process stuck there with its log untouched this long (a wedged
	// process, or a file left by one whose id was reused) doesn't count.
	runningBusyQuiet = 30 * time.Minute
	runningMax       = 200 // the server takes at most this many
	// backgroundReport is how soon after a session's turn ends with background work still out the watcher reports it
	// again. That turn's "finished" alert ends "running" on the server (an alert newer than the report), and most often
	// arrives just after the report the change caused; this one, newer than the alert, brings it back.
	backgroundReport = 15 * time.Second
	// backgroundMax is the longest a background task keeps its session running without reporting back.
	backgroundMax = 2 * time.Hour
)

// backgroundTask is background work a Claude Code session started and hasn't heard back from.
type backgroundTask struct {
	started time.Time
	until   time.Time // when to stop counting it
}

// noteBackground records a background task from a tool result (the line's toolUseResult) that starts one.
func (t *claudeTail) noteBackground(result json.RawMessage, at time.Time) {
	if !bytes.Contains(result, []byte(`"backgroundTaskId"`)) && !bytes.Contains(result, []byte(`"taskId"`)) &&
		!bytes.Contains(result, []byte(`"agentId"`)) && !bytes.Contains(result, []byte(`"task_id"`)) {
		return
	}
	var r struct {
		BackgroundTaskID string `json:"backgroundTaskId"` // Bash run in the background, or moved there
		TaskID           string `json:"taskId"`           // Monitor (with timeoutMs and persistent)
		TimeoutMs        int64  `json:"timeoutMs"`
		Persistent       bool   `json:"persistent"`
		AgentID          string `json:"agentId"` // Agent, when Status is async_launched
		Status           string `json:"status"`
		Stopped          string `json:"task_id"` // TaskStop
	}
	if json.Unmarshal(result, &r) != nil {
		return
	}
	if r.Stopped != "" {
		delete(t.background, r.Stopped)
		return
	}
	id, limit := "", backgroundMax
	switch {
	case r.BackgroundTaskID != "":
		id = r.BackgroundTaskID
	case r.TaskID != "" && r.TimeoutMs > 0 && !r.Persistent:
		id, limit = r.TaskID, min(limit, time.Duration(r.TimeoutMs)*time.Millisecond)
	case r.AgentID != "" && r.Status == "async_launched":
		id = r.AgentID
	}
	if id == "" {
		return
	}
	if t.background == nil {
		t.background = map[string]backgroundTask{}
	}
	t.background[id] = backgroundTask{started: at, until: at.Add(limit)}
}

var (
	notificationTaskID = regexp.MustCompile(`<task-id>([^<]+)</task-id>`)
	notificationStatus = regexp.MustCompile(`<status>[a-z_]+</status>`)
)

// finishBackground forgets the background task a <task-notification> reports as ended. A monitor's notifications
// without a status are its events, not its end.
func (t *claudeTail) finishBackground(text string) {
	if !strings.HasPrefix(text, "<task-notification>") || !notificationStatus.MatchString(text) {
		return
	}
	if m := notificationTaskID.FindStringSubmatch(text); m != nil {
		delete(t.background, m[1])
	}
}

// backgroundTasks is what's still running in the background, oldest first.
func (t *claudeTail) backgroundTasks() []backgroundTask {
	var out []backgroundTask
	for _, b := range t.background {
		out = append(out, b)
	}
	slices.SortFunc(out, func(a, b backgroundTask) int { return a.started.Compare(b.started) })
	return out
}

// waitingOnBackground says whether the session is waiting on background work started by its live process (started
// at procStart; zero when unknown), and since when it has been working: the start of the turn that began the oldest
// such task.
func (s sessionTurn) waitingOnBackground(now, procStart time.Time) (time.Time, bool) {
	if s.ask != nil || s.stopped {
		return time.Time{}, false
	}
	for _, b := range s.background { // oldest first
		if now.Before(b.until) && !b.started.Before(procStart) {
			if !s.started.IsZero() && s.started.Before(b.started) {
				return s.started, true
			}
			return b.started, true
		}
	}
	return time.Time{}, false
}

type runningSession struct {
	Tool    string `json:"tool"`
	Session string `json:"session_id"`
	Since   string `json:"since,omitempty"` // when the running turn started, RFC 3339
	// Background: the turn has ended and the session is waiting on its background work. Not sent; a session switching
	// to it makes the watcher report once more shortly after (backgroundReport).
	Background bool `json:"-"`
}

type runningState struct {
	sent   []runningSession // what the server was last told, sorted
	sentAt time.Time
	failed bool      // the last report didn't get through: send again at the next poll
	again  time.Time // report once more at this time, though nothing changed
}

// claudeProcess is one <config>/sessions/<pid>.json.
type claudeProcess struct {
	Pid             int    `json:"pid"`
	SessionID       string `json:"sessionId"`
	Kind            string `json:"kind"`
	Status          string `json:"status"`
	StartedAt       int64  `json:"startedAt"`
	UpdatedAt       int64  `json:"updatedAt"`
	StatusUpdatedAt int64  `json:"statusUpdatedAt"`
}

// claudeProcesses is what each live Claude Code process says about its session, by session id: the most recently
// updated file when a session has more than one (resumed in a second window). dead lists sessions with a file whose
// process has gone and no live one, so a log that looks mid-turn isn't taken for work.
func claudeProcesses(alive func(int) bool) (live map[string]claudeProcess, dead map[string]bool) {
	live, dead = map[string]claudeProcess{}, map[string]bool{}
	files, _ := filepath.Glob(filepath.Join(filepath.Dir(claudeSettingsPath()), "sessions", "*.json"))
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var p claudeProcess
		if json.Unmarshal(b, &p) != nil || p.SessionID == "" {
			continue
		}
		// Only sessions a person runs; `claude -p` (the checklist's own questions among them) isn't one.
		if p.Kind != "" && p.Kind != "interactive" {
			continue
		}
		if !alive(p.Pid) {
			dead[p.SessionID] = true
			continue
		}
		if old, ok := live[p.SessionID]; !ok || p.UpdatedAt > old.UpdatedAt {
			live[p.SessionID] = p
		}
	}
	for id := range live {
		delete(dead, id)
	}
	return live, dead
}

// runningSessions decides which sessions are working now, from the logs the watcher read (turns, by path) and Claude
// Code's process files.
func runningSessions(now time.Time, files []watchFile, turns map[string]sessionTurn, procs map[string]claudeProcess,
	dead map[string]bool) []runningSession {
	var out []runningSession
	seen, judged := map[string]bool{}, map[string]bool{}
	add := func(tool, session string, since time.Time, background ...bool) {
		if session == "" || seen[tool+"\x00"+session] {
			return
		}
		seen[tool+"\x00"+session] = true
		r := runningSession{Tool: tool, Session: session, Background: len(background) > 0}
		if !since.IsZero() {
			r.Since = since.UTC().Format(time.RFC3339Nano)
		}
		out = append(out, r)
	}
	for _, f := range files {
		t, ok := turns[f.path]
		if !ok || t.sessionID == "" {
			continue
		}
		// An SDK entrypoint never alerts (skip), but one an interactive Claude Code process says it runs (the desktop
		// app's sessions are sdk-ts) is a person's session: its status decides.
		if p, live := procs[t.sessionID]; t.skip && (f.tool != "claude" || !live || p.Status == "") {
			continue
		}
		quiet := now.Sub(f.mod)
		if f.tool == "claude" {
			if p, ok := procs[t.sessionID]; ok && p.Status != "" {
				judged[t.sessionID] = true
				if p.Status == "busy" && quiet < runningBusyQuiet {
					since := t.started
					if !t.ended.IsZero() || since.IsZero() { // the log hasn't caught up with the new turn yet
						since = time.UnixMilli(p.StatusUpdatedAt)
					}
					add("claude", t.sessionID, since)
				} else if p.Status == "idle" {
					if since, ok := t.waitingOnBackground(now, procStarted(p)); ok {
						add("claude", t.sessionID, since, true)
					}
				}
				continue
			}
			if dead[t.sessionID] {
				continue
			}
			// A version without the status: a live process waiting on its background work.
			if p, ok := procs[t.sessionID]; ok && (t.turn == "" || !t.ended.IsZero()) {
				if since, ok := t.waitingOnBackground(now, procStarted(p)); ok {
					add("claude", t.sessionID, since, true)
					continue
				}
			}
		}
		if t.turn != "" && t.ended.IsZero() && t.ask == nil && !t.stopped && quiet < runningQuiet {
			add(f.tool, t.sessionID, t.started)
		}
	}
	// A busy Claude Code whose log the watcher doesn't read (written over a day ago and only now resumed, say).
	for id, p := range procs {
		if !judged[id] && p.Status == "busy" && p.StatusUpdatedAt > 0 && now.Sub(time.UnixMilli(p.StatusUpdatedAt)) < runningBusyQuiet {
			add("claude", id, time.UnixMilli(p.StatusUpdatedAt))
		}
	}
	slices.SortFunc(out, func(a, b runningSession) int {
		return strings.Compare(a.Tool+"\x00"+a.Session, b.Tool+"\x00"+b.Session)
	})
	if len(out) > runningMax {
		out = out[:runningMax]
	}
	return out
}

// procStarted is when a Claude Code process started, or zero when its file doesn't say.
func procStarted(p claudeProcess) time.Time {
	if p.StartedAt <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(p.StartedAt)
}

// reportRunning tells the server which sessions are running when that changes, and again every runningBeat while any
// are, so it can tell a running session from a watcher that went away.
func (w *watcher) reportRunning(now time.Time, files []watchFile) {
	procs, dead := claudeProcesses(processAlive)
	// Gemini CLI, opencode and Cursor say what's running through their hooks (agents.go).
	cur := withHookTurns(runningSessions(now, files, w.turns, procs, dead), hookTurns(now))
	since := now.Sub(w.running.sentAt)
	if w.running.failed && since < watchRetry {
		return
	}
	due := !w.running.again.IsZero() && !now.Before(w.running.again)
	if !w.running.failed && !due && slices.Equal(cur, w.running.sent) && (len(cur) == 0 || since < runningBeat) {
		return
	}
	body := map[string]any{"sessions": cur}
	if cur == nil {
		body["sessions"] = []runningSession{}
	}
	st, err := post(w.cfg, loadToken(w.cfg), "/v1/sessions/running", body, nil)
	// A server from before this answers 404; asking again every few seconds would only add load, so wait a beat.
	w.running.failed = err != nil || (st != 200 && st != 404)
	// The apps show an item as running: tell them now rather than at their next load (live.go).
	if !w.running.failed && !slices.Equal(cur, w.running.sent) {
		w.liveRelay("checklist")
	}
	w.running.again = time.Time{}
	if !due && newlyBackground(cur, w.running.sent) {
		w.running.again = now.Add(backgroundReport)
	}
	w.running.sent, w.running.sentAt = cur, now
}

// newlyBackground says whether a session in cur has started waiting on its background work since prev.
func newlyBackground(cur, prev []runningSession) bool {
	for _, r := range cur {
		if r.Background && !slices.ContainsFunc(prev, func(p runningSession) bool {
			return p.Tool == r.Tool && p.Session == r.Session && p.Background
		}) {
			return true
		}
	}
	return false
}
