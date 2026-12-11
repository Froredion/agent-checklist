package main

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// agentping watch: the backup for hooks that don't fire (docs/PLAN.md §3). It reads Claude Code transcripts and
// Codex session logs, and when a turn has ended and the file has been quiet for watchSettle, sends the same
// `finished` the hook would, with the same turn id, so the server's dedupe drops whichever comes second. A new
// prompt in a session it alerted for resolves that session, which is how Codex alerts get cleared at all.
//
// It also sends `needs_input` for a Claude Code question or plan nobody has answered, which is the only signal from
// the desktop app. Codex doesn't write approval prompts to its log; those come only from its PermissionRequest hook.

const (
	watchPoll   = 5 * time.Second
	watchSettle = 20 * time.Second
	watchWindow = 24 * time.Hour // files untouched for longer are ignored
	watchStale  = 10 * time.Minute
	watchRetry  = 30 * time.Second
)

// One watcher per user; doctor, `watch --stop` and `update` talk to it here. Tests set their own, so they never reach
// the real one.
var watchAddr = cmp.Or(os.Getenv("AGENTPING_WATCH_ADDR"), "127.0.0.1:47621")

func watchCommand(args []string) error {
	fs := flag.NewFlagSet("watch", flag.ExitOnError)
	doInstall := fs.Bool("install", false, "start the watcher now and at every login")
	doUninstall := fs.Bool("uninstall", false, "stop the watcher and remove it from login")
	stop := fs.Bool("stop", false, "stop a running watcher")
	background := fs.Bool("detach", false, "run in the background, detached from this terminal")
	fs.Parse(args)
	switch {
	case *doInstall:
		msg, err := installWatchService()
		if err == nil {
			fmt.Println(msg)
		}
		return err
	case *doUninstall:
		msg, err := uninstallWatchService()
		if err == nil {
			fmt.Println(msg)
		}
		return err
	case *stop:
		if !stopWatcher() {
			fmt.Println("- agentping watch isn't running")
		}
		return nil
	case *background:
		return startWatcherDetached()
	}
	return runWatcher()
}

func runWatcher() error {
	ln, err := net.Listen("tcp", watchAddr)
	if err != nil {
		if v := watcherVersion(); v != "" {
			return errors.New("agentping watch is already running")
		}
		return fmt.Errorf("can't listen on %s: %w", watchAddr, err)
	}
	go serveWatchControl(ln)

	updated := make(chan string, 1)
	if version != "dev" {
		// A copy an update moved aside couldn't be deleted while it ran, and that one has stopped by now.
		if exe, err := os.Executable(); err == nil {
			removeOldCopies(exe)
		}
		go autoUpdateLoop(updated)
	}

	pruneStartedMarkers(time.Now())
	w := newWatcher(time.Now())
	w.live = startLive() // live updates (live.go)
	var lastFlush time.Time
	for {
		select {
		case exe := <-updated:
			return restartAfterUpdate(ln, exe)
		default:
		}
		// A hold the app that set it stopped refreshing ends here, and what it kept shows (hold.go).
		checkHold(time.Now())
		cfg := loadConfig()
		if loadToken(cfg) != "" {
			w.cfg = cfg
			files := watchFiles()
			if w.scan(time.Now(), files) {
				w.saveState()
			}
			w.reportRunning(time.Now(), files)
			if desktopEnabled(cfg) {
				w.checkLooked(time.Now())
				w.checkCleared(time.Now())
			}
			if desktopEnabled(cfg) && !cfg.NoOtherComputers {
				w.checkElsewhere(time.Now())
			} else {
				w.forgetElsewhere()
			}
			w.checkRemotePrompts(time.Now())
			w.checkChecklistJobs(time.Now())
			// Alerts that couldn't be sent wait in the spool, and nothing else would retry them until the next alert. A laptop
			// waking with no network yet does this.
			if time.Since(lastFlush) >= watchRetry && spoolCount() > 0 {
				lastFlush = time.Now()
				flush()
			}
		}
		w.waitForWork(watchPoll)
	}
}

// serveWatchControl answers each connection with the version, exits on "stop", and answers "access" and
// "request-access" (remote_access.go).
func serveWatchControl(ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		// One goroutine each and a size limit: idle connections mustn't make the watcher look stopped, and a flood mustn't
		// fill its memory.
		go func(c net.Conn) {
			defer c.Close()
			c.SetDeadline(time.Now().Add(2 * time.Second))
			line, _ := bufio.NewReader(io.LimitReader(c, 64)).ReadString('\n')
			switch strings.TrimSpace(line) {
			case "stop":
				c.Write([]byte("stopping\n"))
				c.Close()
				os.Exit(0)
			case "access", "request-access": // what remote sessions may do here (remote_access.go)
				c.SetDeadline(time.Now().Add(20 * time.Second))
				fmt.Fprintln(c, watchAccess(strings.TrimSpace(line)))
				return
			}
			fmt.Fprintf(c, "agentping watch %s\n", version)
		}(c)
	}
}

// watcherVersion is the running watcher's version line, or "" when none answers. Another program can hold the port, so
// any other answer doesn't count.
func watcherVersion() string {
	if v := watchRequest("version"); strings.HasPrefix(v, "agentping watch ") {
		return v
	}
	return ""
}

// stopWatcher stops the running watcher, which can be a copy from when the CLI was called pingback: an install or an upgrade
// has to get that one out of the way too.
func stopWatcher() bool {
	v := watchRequest("version")
	if !strings.HasPrefix(v, "agentping watch ") && !strings.HasPrefix(v, "pingback watch ") {
		return false
	}
	return watchRequest("stop") == "stopping"
}

func watchRequest(cmd string) string {
	c, err := net.DialTimeout("tcp", watchAddr, time.Second)
	if err != nil {
		return ""
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(2 * time.Second))
	fmt.Fprintln(c, cmd)
	line, _ := bufio.NewReader(c).ReadString('\n')
	return strings.TrimSpace(line)
}

func startWatcherDetached() error {
	if watcherVersion() != "" {
		return nil
	}
	// Run as administrator: only the task can start it elevated. The task itself runs this elevated, and goes on below.
	if adminTaskExists() && !processElevated() {
		if err := runAdminTask(); err != nil {
			return err
		}
		return waitForWatcher()
	}
	exe, err := installedExe()
	if err != nil {
		return err
	}
	if err := startWatcherFrom(exe); err != nil {
		return err
	}
	return waitForWatcher()
}

// waitForWatcher sees the watcher answer. It can exit at once, on a port it can't bind for one, and says why only in its log.
// Each look takes seconds when a program holds the port and never answers, so this counts time and not looks.
func waitForWatcher() error {
	for start := time.Now(); time.Since(start) < 5*time.Second; time.Sleep(100 * time.Millisecond) {
		if watcherVersion() != "" {
			return nil
		}
	}
	return fmt.Errorf("it didn't start; see %s", filepath.Join(configDir(), "watch.log"))
}

func startWatcherFrom(exe string) error {
	cmd := exec.Command(exe, "watch")
	detach(cmd)
	if log, err := openWatchLog(); err == nil {
		cmd.Stdout, cmd.Stderr = log, log
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	reapLater(cmd)
	return nil
}

func openWatchLog() (*os.File, error) {
	if err := os.MkdirAll(configDir(), 0o700); err != nil {
		return nil, err
	}
	return os.OpenFile(filepath.Join(configDir(), "watch.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
}

// ---- which files ----

type watchFile struct {
	path string
	tool string // claude or codex
	size int64
	mod  time.Time
}

func claudeProjectsDir() string {
	return filepath.Join(filepath.Dir(claudeSettingsPath()), "projects")
}

func codexSessionsDir() string {
	return filepath.Join(filepath.Dir(codexConfigPath()), "sessions")
}

// watchFiles lists the session logs written in the last day: ~/.claude/projects/<project>/<session>.jsonl (not the
// subagent transcripts in folders below) and every ~/.codex/sessions/YYYY/MM/DD/rollout-*.jsonl.
func watchFiles() []watchFile {
	cutoff := time.Now().Add(-watchWindow)
	var out []watchFile
	add := func(path, tool string) {
		if st, err := os.Stat(path); err == nil && st.ModTime().After(cutoff) {
			out = append(out, watchFile{path, tool, st.Size(), st.ModTime()})
		}
	}
	// Not Glob: a [ in the config folder's name makes a pattern of it.
	projects, _ := os.ReadDir(claudeProjectsDir())
	for _, p := range projects {
		dir := filepath.Join(claudeProjectsDir(), p.Name())
		logs, _ := os.ReadDir(dir)
		for _, l := range logs {
			if strings.HasSuffix(l.Name(), ".jsonl") {
				add(filepath.Join(dir, l.Name()), "claude")
			}
		}
	}
	filepath.WalkDir(codexSessionsDir(), func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasPrefix(d.Name(), "rollout-") && strings.HasSuffix(d.Name(), ".jsonl") {
			add(path, "codex")
		}
		return nil
	})
	return out
}

// ---- deciding what to send ----

// sessionTurn is what a log says about its session's latest turn.
type sessionTurn struct {
	sessionID string
	project   string
	label     string
	app       string
	turn      string    // the latest turn's id: the same one the hook sends
	started   time.Time // when that turn started
	ended     time.Time // when that turn finished, zero while it's running or was interrupted
	ask       *toolUse  // a question or plan in that turn the user hasn't answered yet
	durationS *int
	skip      bool // never alert for this session (an Agent SDK run)
	human     bool // the latest turn was started by a person, not a background task or another agent
	unread    bool // the log couldn't be opened just now (locked), so this says nothing about it
	stopped   bool // the latest turn was interrupted (Claude's "[Request interrupted by user]", Codex's turn_aborted)
	// background is the Claude Code session's background work that hasn't reported back: subagents started in the
	// background, background shell commands, monitors (running.go). Its turn can end while they work.
	background []backgroundTask
}

// fileState is what the watcher remembers per log across restarts.
type fileState struct {
	Seen    string `json:"seen"`               // the latest turn seen
	Done    string `json:"done"`               // the latest turn alerted for, or decided not to
	Alerted bool   `json:"alerted"`            // an alert went out for Done and the user hasn't been back since
	Asked   string `json:"asked,omitempty"`    // the latest question alerted for, or decided not to
	AskOpen bool   `json:"ask_open,omitempty"` // an alert went out for Asked and it hasn't been answered
	Session string `json:"session"`
	Size    int64  `json:"size"`
	Mod     int64  `json:"mod"`
}

type watcher struct {
	cfg       Config
	started   time.Time
	files     map[string]*fileState
	turns     map[string]sessionTurn // parsed logs, kept until the file changes
	send      func(path string, body any)
	looking   map[string]int       // notifications whose session was in front at the last checks (looked.go)
	clearedAt time.Time            // when the server was last asked about archived alerts (looked.go)
	readAt    map[string]time.Time // when a log that took long to read may be read again
	remote    remoteState          // remote prompts (remote.go)
	// The other computers' alerts (elsewhere.go): when the server was last asked, and how soon it said to ask again.
	elsewhereAt   time.Time
	elsewherePoll time.Duration
	checklistAt   time.Time    // when the server was last asked for sessions waiting to be sorted (checklist.go)
	running       runningState // which sessions are working right now, as last told to the server (running.go)
	live          *liveClient  // the server's live updates (live.go); nil in tests
}

func newWatcher(now time.Time) *watcher {
	w := &watcher{started: now, files: map[string]*fileState{}, turns: map[string]sessionTurn{}, readAt: map[string]time.Time{}, send: sendNow}
	if b, err := os.ReadFile(watchStatePath()); err == nil {
		_ = json.Unmarshal(b, &w.files)
	}
	if w.files == nil { // the file held `null`
		w.files = map[string]*fileState{}
	}
	return w
}

func watchStatePath() string { return filepath.Join(configDir(), "watch.json") }

func (w *watcher) saveState() {
	b, _ := json.Marshal(w.files)
	if os.MkdirAll(configDir(), 0o700) == nil {
		_ = writeFileAtomic(watchStatePath(), b, 0o600)
	}
}

// sendNow spools and sends at once: the watcher is already in the background.
func sendNow(path string, body any) {
	if enqueue(path, body) == nil {
		flush()
		return
	}
	sendDirect(path, body)
}

// scan looks at every log once and reports whether anything worth saving changed.
func (w *watcher) scan(now time.Time, files []watchFile) bool {
	changed := false
	present := map[string]bool{}
	for _, f := range files {
		present[f.path] = true
		st := w.files[f.path]
		turn, parsed := w.turns[f.path]
		fresh := st == nil || st.Size != f.size || st.Mod != f.mod.UnixNano()
		// A very long turn means reading far back to its prompt at every change, so a log waits ten times as long as it took to
		// read. That keeps this under a tenth of a core however big the log, and this is the backup to the hooks.
		if parsed && fresh && now.Before(w.readAt[f.path]) {
			fresh = false
		}
		if fresh || !parsed {
			began := time.Now()
			turn = parseSessionLog(f)
			if turn.unread {
				continue // try again at the next poll: remembered as read, a finished log would never be looked at again
			}
			w.turns[f.path] = turn
			w.readAt[f.path] = now.Add(10 * time.Since(began))
		}
		if st == nil {
			st = &fileState{}
			w.files[f.path] = st
			// Logs that were already quiet when the watcher started are history, not news. So is an old session whose
			// log was written again after a day out of the window (the desktop app does that): its turn ended long ago.
			stale := !turn.ended.IsZero() && now.Sub(turn.ended) > watchStale
			if f.mod.Before(w.started.Add(-2*time.Minute)) || stale {
				st.Seen = turn.turn
				if !turn.ended.IsZero() { // a turn still going (a long quiet tool call) will be news when it ends
					st.Done = turn.turn
				}
				if turn.ask != nil {
					st.Asked = turn.ask.ID
				}
			}
		}
		if fresh {
			st.Size, st.Mod, st.Session = f.size, f.mod.UnixNano(), turn.sessionID
			changed = true
		}
		// A session another agent started: its hook found that out and sent nothing (generated.go).
		if turn.turn == "" || turn.skip || startedByAnotherSession(turn.sessionID) {
			continue
		}
		// A new prompt or an answered question: the user is back at this session, so its alert is handled.
		back := false
		if turn.turn != st.Seen {
			// A background task finishing or a message from another agent starts a turn too, but nobody came back.
			if turn.human {
				back, st.Alerted = st.Alerted, false
				// This poll can come seconds after the prompt. If a hook has alerted since, resolving would clear that alert (the
				// server resolves the whole session), and the phone's notification with it.
				if back && alertedSince(st.Session, turn.started) {
					back = false
				}
			}
			st.Seen = turn.turn
			changed = true
		}
		if st.AskOpen && (turn.ask == nil || turn.ask.ID != st.Asked) {
			back, st.AskOpen = true, false
			changed = true
		}
		if back {
			w.resolve(f.tool, st.Session)
		}
		// A question or plan waiting on the user. The desktop app runs no hook for these, so this is the only signal
		// there; in the terminal the PermissionRequest hook sends the same alert first.
		if turn.ask != nil && turn.ask.ID != st.Asked && now.Sub(f.mod) >= watchSettle {
			st.Asked = turn.ask.ID
			st.AskOpen = w.ask(f.tool, turn)
			changed = true
		}
		if turn.ended.IsZero() || turn.turn == st.Done || now.Sub(f.mod) < watchSettle {
			continue
		}
		st.Done = turn.turn
		st.Alerted = w.alert(f.tool, turn)
		changed = true
	}
	for path := range w.files {
		if !present[path] {
			delete(w.files, path)
			delete(w.turns, path)
			delete(w.readAt, path)
			changed = true
		}
	}
	return changed
}

// alertedSince says a hook marked this session pending after the turn started.
func alertedSince(session string, started time.Time) bool {
	if session == "" || started.IsZero() {
		return false
	}
	info, err := os.Stat(markerPath(session))
	return err == nil && info.ModTime().After(started)
}

func (w *watcher) alert(tool string, t sessionTurn) bool {
	if t.durationS != nil && *t.durationS < w.cfg.MinDurationS {
		return false
	}
	ev := Event{Tool: tool, Type: "finished", SessionID: t.sessionID, TurnID: t.turn, Project: t.project,
		DurationS: t.durationS, App: t.app}
	if !w.cfg.HideSessionLabel {
		ev.SessionLabel = t.label
	}
	if tool == "claude" {
		markPending(t.sessionID)
	}
	w.send("/v1/events", &ev) // a pointer: the desktop alert below shows the name and redactions it gets
	notifyDesktop(w.cfg, &ev, nil)
	return true
}

// ask sends needs_input for the question in t.ask, with the turn id the PermissionRequest hook uses for it.
func (w *watcher) ask(tool string, t sessionTurn) bool {
	ev := Event{Tool: tool, Type: "needs_input", SessionID: t.sessionID, TurnID: askTurnID(t.turn, t.ask.Name, t.ask.Input),
		Project: t.project, Summary: needsSummary(t.ask.Name, t.ask.Input), App: t.app}
	if !w.cfg.HideSessionLabel {
		ev.SessionLabel = t.label
	}
	markPending(t.sessionID)
	w.send("/v1/events", &ev) // a pointer: the desktop alert below shows the name and redactions it gets
	notifyDesktop(w.cfg, &ev, nil)
	return true
}

func (w *watcher) resolve(tool, session string) {
	if session == "" {
		return
	}
	_ = os.Remove(markerPath(session)) // the resolve hook would send the same thing again
	w.send("/v1/sessions/resolve", map[string]string{"tool": tool, "session_id": session})
	clearDesktop(w.cfg, tool, session)
}

// ---- reading the logs ----

func parseSessionLog(f watchFile) sessionTurn {
	if f.tool == "codex" {
		return parseCodexLog(f.path)
	}
	return parseClaudeTranscript(f.path)
}

// claudeTail is what the end of a Claude Code transcript says about its latest turn.
type claudeTail struct {
	lastPrompt time.Time
	found      bool
	endedAt    time.Time // the assistant's end_turn after the last prompt
	cwd        string
	entrypoint string
	human      bool                      // the last prompt came from a person
	stopped    bool                      // the last prompt is Claude Code's note that the user interrupted it
	pending    []toolUse                 // tool calls in the latest turn with no result yet, oldest first
	background map[string]backgroundTask // background tasks started and not yet finished, by task id
}

type toolUse struct {
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

// waitingOnUser is the tool calls that can only be waiting on the user: a question or a plan to approve. Any other
// call with no result is as likely to be running as waiting for approval; only the PermissionRequest hook knows.
var waitingOnUser = map[string]bool{"AskUserQuestion": true, "ExitPlanMode": true}

// maxLookBack bounds what a Stop hook can wait for. The longest turn on a heavily used PC was 6 MB since its prompt.
const maxLookBack = 256 << 20

// readClaudeTail reads the transcript's last 4 MB. lastPromptTime (the hook's turn id) uses it too, so the watcher
// and the hook always agree on which turn it is.
func readClaudeTail(path string) (claudeTail, bool) {
	f, err := openLog(path)
	if err != nil {
		return claudeTail{}, false
	}
	defer f.Close()
	// A long autonomous turn can write more than that since its prompt, so look further back when there's no prompt in it.
	for tail := int64(4 << 20); ; tail *= 4 {
		t, more := readClaudeFrom(f, tail)
		if t.found || !more || tail >= maxLookBack {
			return t, true
		}
	}
}

// openLog opens a session log for reading the way the tools themselves share it: os.Open leaves out FILE_SHARE_DELETE on
// Windows, so while it's open nobody can rename or delete the log. os.Root's handles share delete. It refuses a link that
// points out of the folder, which os.Open will still read.
func openLog(path string) (*os.File, error) {
	if f, err := os.OpenInRoot(filepath.Dir(path), filepath.Base(path)); err == nil {
		return f, nil
	}
	return os.Open(path)
}

func readClaudeFrom(f *os.File, tail int64) (claudeTail, bool) {
	more := false
	if st, err := f.Stat(); err == nil && st.Size() > tail {
		f.Seek(-tail, io.SeekEnd)
		more = true
	} else {
		f.Seek(0, io.SeekStart)
	}
	var t claudeTail
	eachLine(f, func(line []byte) {
		// A background task's end is queued as a <task-notification> the moment it happens, even while Claude is busy.
		if bytes.Contains(line, []byte(`"queue-operation"`)) {
			var q struct {
				Operation string `json:"operation"`
				Content   string `json:"content"`
			}
			if json.Unmarshal(line, &q) == nil && q.Operation == "enqueue" {
				t.finishBackground(q.Content)
			}
			return
		}
		isUser, isAssistant := bytes.Contains(line, []byte(`"user"`)), bytes.Contains(line, []byte(`"assistant"`))
		if !isUser && !isAssistant {
			return
		}
		var l struct {
			transcriptLine
			Cwd        string          `json:"cwd"`
			Entrypoint string          `json:"entrypoint"`
			Sidechain  bool            `json:"isSidechain"`
			Meta       bool            `json:"isMeta"`
			Origin     string          `json:"turnOrigin"`
			Result     json.RawMessage `json:"toolUseResult"`
			Message    struct {
				Content    json.RawMessage `json:"content"`
				StopReason string          `json:"stop_reason"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &l) != nil {
			return
		}
		if l.Cwd != "" {
			t.cwd = l.Cwd
		}
		if l.Entrypoint != "" {
			t.entrypoint = l.Entrypoint
		}
		ts, err := time.Parse(time.RFC3339Nano, l.Timestamp)
		var blocks []struct {
			toolUse
			Type      string `json:"type"`
			ToolUseID string `json:"tool_use_id"`
		}
		if !l.Sidechain && bytes.Contains(line, []byte(`"tool_`)) {
			_ = json.Unmarshal(l.Message.Content, &blocks)
		}
		if l.Type == "user" && !l.Sidechain && len(l.Result) > 0 && err == nil {
			t.noteBackground(l.Result, ts)
		}
		for _, b := range blocks {
			switch {
			case l.Type == "assistant" && b.Type == "tool_use" && b.ID != "":
				t.pending = append(t.pending, b.toolUse)
			case l.Type == "user" && b.Type == "tool_result":
				t.pending = slices.DeleteFunc(t.pending, func(u toolUse) bool { return u.ID == b.ToolUseID })
			}
		}
		switch {
		case l.Type == "user":
			// "[Request interrupted by user]" counts too: it starts a turn (the hook's ids match) that never ends.
			text, ok := promptText(l.Message.Content)
			if !ok || err != nil {
				// Stopped during a tool call: the note comes with the tool's result, so it isn't a prompt, but the turn is over.
				if !l.Sidechain && bytes.Contains(line, []byte(`[Request interrupted by user`)) {
					t.stopped = true
				}
				return
			}
			t.finishBackground(text)
			t.lastPrompt, t.found = ts, true
			t.endedAt, t.pending = time.Time{}, nil
			t.human = !l.Meta && (l.Origin == "" || l.Origin == "human") && !strings.HasPrefix(text, "<task-notification")
			t.stopped = strings.HasPrefix(strings.TrimSpace(text), "[Request interrupted by user")
		case l.Type == "assistant" && !l.Sidechain && err == nil:
			if l.Message.StopReason == "end_turn" {
				t.endedAt = ts
			} else if l.Message.StopReason != "" {
				t.endedAt = time.Time{} // more tool calls after an earlier end_turn
			}
		}
	})
	return t, more
}

func parseClaudeTranscript(path string) sessionTurn {
	t, ok := readClaudeTail(path)
	if !ok {
		return sessionTurn{unread: true}
	}
	if !t.found {
		return sessionTurn{}
	}
	// The project is where the session started, not where its last cd left it (claudeProjectDir).
	s := sessionTurn{
		sessionID:  strings.TrimSuffix(filepath.Base(path), ".jsonl"),
		project:    projectName(cmp.Or(sessionStartDir(path), t.cwd)),
		turn:       t.lastPrompt.UTC().Format(time.RFC3339Nano),
		started:    t.lastPrompt,
		ended:      t.endedAt,
		human:      t.human,
		stopped:    t.stopped,
		background: t.backgroundTasks(),
		// Agent SDK runs (orchestrators, scripts) end many turns nobody is waiting on.
		skip: strings.HasPrefix(t.entrypoint, "sdk"),
	}
	if strings.Contains(t.entrypoint, "desktop") {
		s.app = "Claude app"
	} else if strings.Contains(t.entrypoint, "vscode") {
		s.app = "VS Code"
	}
	for i := len(t.pending) - 1; i >= 0; i-- {
		if waitingOnUser[t.pending[i].Name] {
			s.ask = &t.pending[i]
			break
		}
	}
	if !s.ended.IsZero() || s.ask != nil {
		s.label = sessionLabel(path)
	}
	if !s.ended.IsZero() {
		d := int(s.ended.Sub(t.lastPrompt).Seconds())
		s.durationS = &d
	}
	return s
}

// codexLine is the part of a Codex session log line agentping reads: {"timestamp", "type", "payload": {...}}.
type codexLine struct {
	Timestamp string `json:"timestamp"`
	Type      string `json:"type"`
	Payload   struct {
		Type       string          `json:"type"`
		ID         string          `json:"id"`
		Cwd        string          `json:"cwd"`
		Originator string          `json:"originator"`
		Source     json.RawMessage `json:"source"`
		TurnID     string          `json:"turn_id"`
		DurationMS json.Number     `json:"duration_ms"`
		Role       string          `json:"role"`
		Content    json.RawMessage `json:"content"`
	} `json:"payload"`
}

// nobodyWaits says a rollout's session_meta line is a subagent's thread or an SDK run: nobody is waiting on its turns, like
// Claude's sdk-*.
func (l codexLine) nobodyWaits() bool {
	return strings.Contains(string(l.Payload.Source), `"subagent"`) || strings.Contains(l.Payload.Originator, "sdk")
}

// importedTurn says a Codex turn was copied in from another tool's history ("Import from Claude Code" writes one rollout
// per old session, turns "external-import-turn-N", all at once), not run now: nobody is waiting on it. On a real PC on
// 2026-11-14 one import sent 25 "finished" alerts in 25 seconds. A real turn in an imported thread gets a normal id.
func importedTurn(id string) bool {
	return strings.HasPrefix(id, "external-import")
}

// parseCodexLog reads the session_meta line at the top for the session id and folder, then the tail for the
// latest turn: task_started opens it, task_complete ends it, turn_aborted is an interrupt.
func parseCodexLog(path string) sessionTurn {
	f, err := openLog(path)
	if err != nil {
		return sessionTurn{unread: true}
	}
	defer f.Close()
	s := sessionTurn{human: true}
	if first, err := bufio.NewReaderSize(f, 64<<10).ReadBytes('\n'); err == nil || len(first) > 0 {
		var l codexLine
		if json.Unmarshal(trimBOM(first), &l) == nil && l.Type == "session_meta" {
			s.sessionID, s.project = l.Payload.ID, projectName(l.Payload.Cwd)
			// `codex exec` too, for the watcher: like `claude -p`, its alert comes from notify or not at all.
			s.skip = l.nobodyWaits() || string(l.Payload.Source) == `"exec"`
		}
	}
	if s.sessionID == "" {
		return sessionTurn{}
	}
	for tail := int64(4 << 20); ; tail *= 4 {
		more := readCodexFrom(f, tail, &s)
		if s.turn != "" || !more || tail >= maxLookBack {
			s.skip = s.skip || importedTurn(s.turn)
			return s
		}
	}
}

func readCodexFrom(f *os.File, tail int64, s *sessionTurn) bool {
	more := false
	if st, err := f.Stat(); err == nil && st.Size() > tail {
		f.Seek(-tail, io.SeekEnd)
		more = true
	} else {
		f.Seek(0, io.SeekStart)
	}
	eachLine(f, func(line []byte) {
		if !bytes.Contains(line, []byte(`"task_`)) && !bytes.Contains(line, []byte(`"turn_aborted"`)) &&
			!bytes.Contains(line, []byte(`"user"`)) {
			return
		}
		var l codexLine
		if json.Unmarshal(line, &l) != nil {
			return
		}
		ts, _ := time.Parse(time.RFC3339Nano, l.Timestamp)
		switch l.Payload.Type {
		case "task_started":
			s.turn, s.ended, s.durationS, s.label, s.started, s.stopped = l.Payload.TurnID, time.Time{}, nil, "", ts, false
		case "task_complete":
			if l.Payload.TurnID != "" && l.Payload.TurnID == s.turn {
				s.ended = ts
				if ms, err := l.Payload.DurationMS.Int64(); err == nil {
					d := int(ms / 1000)
					s.durationS = &d
				} else if !s.started.IsZero() {
					d := int(ts.Sub(s.started).Seconds())
					s.durationS = &d
				}
			}
		case "turn_aborted":
			s.ended, s.stopped = time.Time{}, true
		case "message":
			if l.Payload.Role == "user" && s.label == "" && s.turn != "" {
				s.label = codexPrompt(l.Payload.Content)
			}
		}
	})
	return more
}

// codexPrompt is a user message's typed text, skipping the context Codex adds as user messages (AGENTS.md,
// <environment_context>, ...).
func codexPrompt(content json.RawMessage) string {
	var blocks []contentBlock
	if json.Unmarshal(content, &blocks) != nil {
		return ""
	}
	for _, b := range blocks {
		t := strings.TrimSpace(b.Text)
		if b.Type != "input_text" || t == "" || strings.HasPrefix(t, "<") || strings.HasPrefix(t, "# AGENTS.md") {
			continue
		}
		return cleanLabel(t)
	}
	return ""
}
