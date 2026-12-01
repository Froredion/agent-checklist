package main

import (
	"bufio"
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Event is the body of POST /v1/events (docs/PLAN.md §8). The server knows the machine from the token.
type Event struct {
	Tool         string `json:"tool"`
	Type         string `json:"type"`
	Project      string `json:"project,omitempty"`
	SessionID    string `json:"session_id,omitempty"`
	SessionLabel string `json:"session_label,omitempty"`
	TurnID       string `json:"turn_id,omitempty"`
	DurationS    *int   `json:"duration_s,omitempty"`
	Summary      string `json:"summary,omitempty"`
	App          string `json:"app,omitempty"`
	Tab          string `json:"tab,omitempty"`
	Link         string `json:"link,omitempty"`
	// What this computer's own notification opens when Link is for other devices. Never sent.
	LocalLink string `json:"-"`
}

// claudeHookInput is the part of Claude Code's (and Codex's) hook JSON agentping reads.
type claudeHookInput struct {
	SessionID        string          `json:"session_id"`
	TurnID           string          `json:"turn_id"` // Codex only
	TranscriptPath   string          `json:"transcript_path"`
	Cwd              string          `json:"cwd"`
	Message          string          `json:"message"`
	StopHookActive   bool            `json:"stop_hook_active"`
	HookEventName    string          `json:"hook_event_name"`
	NotificationType string          `json:"notification_type"`
	ToolName         string          `json:"tool_name"`
	ToolInput        json.RawMessage `json:"tool_input"`
}

var sessionIDPattern = regexp.MustCompile(`"session_id"\s*:\s*"([^"]+)"`)

// maxHookInput is well past any real payload. A Write of a big file can be several megabytes, and cutting it short makes
// the JSON unreadable and loses the alert.
const maxHookInput = 64 << 20

// readHookInput is the hook's JSON from stdin. Windows PowerShell puts a BOM in front when it pipes to a program.
func readHookInput() []byte {
	input, _ := io.ReadAll(io.LimitReader(os.Stdin, maxHookInput))
	return trimBOM(input)
}

// runHook turns a Claude Code or Codex hook call into a queued alert or resolve. It never fails loudly.
func runHook(args []string) {
	defer func() { _ = recover() }()
	// agentping's own AI run for the checklist (checklist.go) isn't a session to alert about.
	if len(args) < 2 || os.Getenv(internalEnv) == "1" {
		return
	}
	// The program Codex's notify ran before agentping must keep working, signed in or not.
	if args[0] == "codex" && len(args) > 3 && args[1] == "--chain" {
		runChained(args[2:len(args)-1], args[len(args)-1])
		args = []string{"codex", args[len(args)-1]}
	}
	cfg := loadConfig()
	if loadToken(cfg) == "" {
		return
	}
	switch args[0] {
	case "gemini":
		geminiHook(cfg, args[1], readHookInput(), time.Now())
	case "opencode":
		opencodeHook(cfg, args[1], readHookInput(), time.Now())
	case "cursor":
		cursorHook(cfg, args[1], readHookInput(), time.Now())
	case "claude":
		input := readHookInput()
		// Cursor runs Claude Code's hooks too, with its own input; its own hooks (cursor.go) report its turns.
		if claudeFromCursor(input) {
			return
		}
		if args[1] == "resolve" {
			claudeResolve(input)
			return
		}
		if ev := claudeEvent(cfg, args[1], input, time.Now()); ev != nil {
			markPending(ev.SessionID)
			queueAndFlush("/v1/events", ev)
			notifyDesktop(cfg, ev, currentPlace())
		}
	case "codex":
		// Codex's hooks.json hooks (`hook codex needs_input|resolve`) get JSON on stdin; its notify gets it as the
		// last argument.
		switch args[1] {
		case "resolve":
			codexResolve(readHookInput())
		case "needs_input":
			if ev := codexNeedsInput(readHookInput(), time.Now()); ev != nil {
				markPending(ev.SessionID)
				queueAndFlush("/v1/events", ev)
				notifyDesktop(cfg, ev, currentPlace())
			}
		default:
			if ev := codexEvent([]byte(args[len(args)-1])); ev != nil {
				markPending(ev.SessionID) // so the next prompt clears it, as for Claude
				queueAndFlush("/v1/events", ev)
				notifyDesktop(cfg, ev, currentPlace())
			}
		}
	}
}

// runChained starts the notify program agentping replaced in Codex's config, with the same JSON, and doesn't wait.
func runChained(argv []string, payload string) {
	if len(argv) == 0 {
		return
	}
	cmd := chainedCommand(argv, payload)
	if cmd.Start() == nil {
		_ = cmd.Process.Release()
	}
}

// sendHookEvent sends an alert from a hook, marks the session as alerted (so the person coming back clears it) and shows
// it on this computer.
func sendHookEvent(cfg Config, ev *Event) {
	markPending(ev.SessionID)
	queueAndFlush("/v1/events", ev)
	notifyDesktop(cfg, ev, currentPlace())
}

// resolvePending clears a session's alerts when the person is back at it, if any went out: one stat otherwise.
func resolvePending(tool, id string) {
	if id == "" || os.Remove(markerPath(id)) != nil {
		return
	}
	queueAndFlush("/v1/sessions/resolve", map[string]string{"tool": tool, "session_id": id})
	clearDesktop(loadConfig(), tool, id)
}

// claudeResolve runs after every tool call, so it does the least it can: no marker for the session, no network.
func claudeResolve(input []byte) {
	m := sessionIDPattern.FindSubmatch(input)
	if m == nil {
		return
	}
	id := string(m[1])
	// `claude -p` and a panel's Agent SDK session end the moment their turn ends (SessionEnd, reason "other"), which would
	// clear the alert just sent. Nobody came back, so the alert stays, and so does its marker: the session's next prompt
	// still has to clear it. An interactive /exit gives another reason.
	var end struct {
		HookEventName string `json:"hook_event_name"`
		Reason        string `json:"reason"`
	}
	if json.Unmarshal(input, &end) == nil && end.HookEventName == "SessionEnd" && end.Reason == "other" {
		return
	}
	if os.Remove(markerPath(id)) != nil {
		return
	}
	queueAndFlush("/v1/sessions/resolve", map[string]string{"tool": "claude", "session_id": id})
	clearDesktop(loadConfig(), "claude", id)
}

// codexResolve is claudeResolve for Codex's PostToolUse and UserPromptSubmit hooks.
func codexResolve(input []byte) {
	m := sessionIDPattern.FindSubmatch(input)
	if m == nil || os.Remove(markerPath(string(m[1]))) != nil {
		return
	}
	queueAndFlush("/v1/sessions/resolve", map[string]string{"tool": "codex", "session_id": string(m[1])})
	clearDesktop(loadConfig(), "codex", string(m[1]))
}

// codexNeedsInput reads Codex's PermissionRequest hook: an approval Codex is waiting on. Codex doesn't write these
// to its session log, so agentping watch can't see them; this hook is the only signal.
func codexNeedsInput(input []byte, now time.Time) *Event {
	var in claudeHookInput
	if json.Unmarshal(input, &in) != nil || in.SessionID == "" {
		return nil
	}
	return &Event{Tool: "codex", Type: "needs_input", SessionID: in.SessionID, Project: projectName(in.Cwd),
		Summary: needsSummary(in.ToolName, in.ToolInput),
		// One turn can ask several times; key each ask by time so it gets through the server's dedupe.
		TurnID: "needs:" + in.TurnID + ":" + strconv.FormatInt(now.Unix(), 10),
		App:    appName(), Tab: tabHint(), LocalLink: codexAppLink(in.SessionID)}
}

// needsSummary says what a session is waiting on, from the tool it wants to use: the question it asks, the plan it
// wants approved, or the command it wants to run.
func needsSummary(tool string, input json.RawMessage) string {
	var in struct {
		Questions []struct {
			Question string `json:"question"`
		} `json:"questions"`
		Description string `json:"description"`
		Command     string `json:"command"`
		FilePath    string `json:"file_path"`
		URL         string `json:"url"`
	}
	_ = json.Unmarshal(input, &in)
	var s string
	switch {
	case tool == "AskUserQuestion" && len(in.Questions) > 0:
		s = in.Questions[0].Question
	case tool == "ExitPlanMode":
		s = "Plan ready for your review"
	case in.Description != "" && strings.HasSuffix(in.Description, "?"):
		s = in.Description // Codex phrases it as the question: "Allow the exact command to …?"
	default:
		s = "Allow " + tool
		for _, d := range []string{in.Description, in.Command, in.FilePath, in.URL} {
			if d != "" {
				s += ": " + d
				break
			}
		}
	}
	return truncate(strings.Join(strings.Fields(s), " "), 200)
}

func claudeEvent(cfg Config, typ string, input []byte, now time.Time) *Event {
	if typ != "finished" && typ != "needs_input" {
		return nil
	}
	var in claudeHookInput
	if json.Unmarshal(input, &in) != nil {
		return nil
	}
	// A Stop hook that blocked and re-ran Claude fires again; only report the final stop.
	if in.StopHookActive {
		return nil
	}
	ev := &Event{Tool: "claude", Type: typ, SessionID: in.SessionID, Project: projectName(claudeProjectDir(in))}
	if in.TranscriptPath != "" {
		if started, ok := lastPromptTime(in.TranscriptPath); ok {
			d := int(now.Sub(started).Seconds())
			ev.DurationS = &d
			ev.TurnID = started.UTC().Format(time.RFC3339Nano)
		}
		if !cfg.HideSessionLabel {
			ev.SessionLabel = sessionLabel(in.TranscriptPath)
		}
	}
	if typ == "finished" && ev.DurationS != nil && *ev.DurationS < cfg.MinDurationS {
		return nil
	}
	if typ == "needs_input" {
		promptTurn := ev.TurnID
		// needs_input can repeat within one turn; key it by time so each prompt gets through.
		ev.TurnID = "needs:" + strconv.FormatInt(now.Unix(), 10)
		switch {
		case in.HookEventName == "PermissionRequest":
			// Every approval, question and plan comes through here. Key it the way agentping watch keys questions, so
			// the server dedupes the two.
			ev.Summary = needsSummary(in.ToolName, in.ToolInput)
			if promptTurn != "" {
				ev.TurnID = askTurnID(promptTurn, in.ToolName, in.ToolInput)
			}
		case in.NotificationType == "permission_prompt":
			return nil // the prompt PermissionRequest already sent, six seconds later
		case in.NotificationType == "idle_prompt":
			return nil // a minute after every finished turn, which Stop (or agentping watch) already sent
		default:
			ev.Summary = truncate(in.Message, 200)
		}
	}
	ev.App, ev.Tab, ev.Link = appName(), tabHint(), claudeSessionLink()
	return ev
}

// codexEvent reads Codex's notify JSON. Codex only sends agent-turn-complete today.
func codexEvent(arg []byte) *Event {
	var in struct {
		Type          string   `json:"type"`
		ThreadID      string   `json:"thread-id"`
		SessionID     string   `json:"session-id"`
		TurnID        string   `json:"turn-id"`
		Cwd           string   `json:"cwd"`
		InputMessages []string `json:"input-messages"`
	}
	if json.Unmarshal(arg, &in) != nil || in.Type != "agent-turn-complete" || importedTurn(in.TurnID) {
		return nil
	}
	ev := &Event{Tool: "codex", Type: "finished", SessionID: in.ThreadID, TurnID: in.TurnID, Project: projectName(in.Cwd)}
	if ev.SessionID == "" {
		ev.SessionID = in.SessionID
	}
	if !codexThreadSaved(ev.SessionID) || codexThreadIgnored(ev.SessionID) {
		return nil
	}
	// Codex's name for the thread, else the turn's first prompt (a new thread isn't named yet).
	if !loadConfig().HideSessionLabel {
		if _, name := codexThreadNames(ev.SessionID); name != "" {
			ev.SessionLabel = cleanLabel(name)
		} else if len(in.InputMessages) > 0 {
			ev.SessionLabel = cleanLabel(in.InputMessages[0])
		}
	}
	ev.App, ev.Tab, ev.LocalLink = appName(), tabHint(), codexAppLink(ev.SessionID)
	return ev
}

// codexThreadSaved reports whether Codex keeps a session log for the thread. Codex runs side threads of its own
// (titling a session, for one) that it never saves, and notify reports their turns like any other; nobody is
// waiting on those. When there are no session logs at all, every thread counts.
func codexThreadSaved(id string) bool {
	dir := codexSessionsDir()
	if _, err := os.Stat(dir); err != nil || id == "" {
		return true
	}
	return codexThreadLog(id) != ""
}

// codexThreadLog finds a thread's log: sessions/YYYY/MM/DD/rollout-<time>-<thread id>.jsonl. Not Glob: a [ in the folder's name
// makes a pattern of it, and every alert from that Codex would be dropped as a side thread's.
func codexThreadLog(id string) string {
	found := ""
	filepath.WalkDir(codexSessionsDir(), func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasPrefix(d.Name(), "rollout-") && strings.HasSuffix(d.Name(), id+".jsonl") {
			found = path
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

// codexThreadIgnored says notify is reporting a subagent's or an SDK run's turn. Notify fires for those like any other.
func codexThreadIgnored(id string) bool {
	if id == "" {
		return false
	}
	path := codexThreadLog(id)
	if path == "" {
		return false
	}
	f, err := openLog(path)
	if err != nil {
		return false
	}
	defer f.Close()
	first, _ := bufio.NewReaderSize(f, 64<<10).ReadBytes('\n')
	var l codexLine
	return json.Unmarshal(trimBOM(first), &l) == nil && l.Type == "session_meta" && l.nobodyWaits()
}

// claudeProjectDir is the folder a Claude Code session was started in. The hook's cwd is where the session is now, and
// Claude's Bash tool keeps a cd (into apps/mobile to run expo, say), so a turn that ended there would name the project
// "mobile" and file its checklist item under it. The transcript's first cwd is the start, and the watcher reads the same
// one, so both agree; CLAUDE_PROJECT_DIR (set by Claude Code for its hooks) covers a transcript we can't read.
func claudeProjectDir(in claudeHookInput) string {
	return cmp.Or(sessionStartDir(in.TranscriptPath), os.Getenv("CLAUDE_PROJECT_DIR"), in.Cwd)
}

// sessionStartDir is the cwd on the first line of a Claude Code transcript that has one, or "". The first lines are
// bookkeeping without a cwd; the first prompt has it. It gives up after a few lines rather than read a long log.
func sessionStartDir(transcript string) string {
	if transcript == "" {
		return ""
	}
	f, err := openLog(transcript)
	if err != nil {
		return ""
	}
	defer f.Close()
	br := bufio.NewReaderSize(io.LimitReader(f, 16<<20), 64<<10)
	for range 200 {
		line, err := br.ReadBytes('\n')
		if bytes.Contains(line, []byte(`"cwd"`)) {
			var l struct {
				Cwd string `json:"cwd"`
			}
			if json.Unmarshal(trimBOM(bytes.TrimLeft(line, "\x00")), &l) == nil && l.Cwd != "" {
				return l.Cwd
			}
		}
		if err != nil {
			return ""
		}
	}
	return ""
}

func projectName(cwd string) string {
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	base := filepath.Base(cwd)
	if base == "." || base == string(filepath.Separator) {
		return "" // the root of a drive or share has no name; alerts fall back to the tool's
	}
	return truncate(base, 80)
}

// transcriptLine is the part of a Claude Code transcript line agentping reads.
type transcriptLine struct {
	Type        string `json:"type"`
	Timestamp   string `json:"timestamp"`
	CustomTitle string `json:"customTitle"`
	AITitle     string `json:"aiTitle"`
	Message     struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

type contentBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// promptText is a user line's typed prompt, or ok=false for a tool result.
func promptText(content json.RawMessage) (text string, ok bool) {
	var s string
	if json.Unmarshal(content, &s) == nil {
		return s, true
	}
	var blocks []contentBlock
	if json.Unmarshal(content, &blocks) != nil {
		return "", false
	}
	for _, b := range blocks {
		if b.Type == "tool_result" {
			return "", false
		}
	}
	for _, b := range blocks {
		if b.Type == "text" {
			return b.Text, true
		}
	}
	return "", true
}

// lastPromptTime is when the user last typed a prompt (not a tool result): the start of the turn that just ended.
// It's the turn id too, read the same way agentping watch reads it (watch.go), so the server dedupes the two.
func lastPromptTime(path string) (time.Time, bool) {
	t, ok := readClaudeTail(path)
	return t.lastPrompt, ok && t.found
}

// askTurnID keys a question or approval by its turn and what it asks. The PermissionRequest hook runs before the
// tool call reaches the transcript, so the call's own id isn't there to share with agentping watch; this is.
func askTurnID(turn, tool string, input json.RawMessage) string {
	sum := sha256.Sum256([]byte(tool + "\n" + needsSummary(tool, input)))
	return "needs:" + turn + ":" + hex.EncodeToString(sum[:6])
}

// sessionLabel names the session the way Claude Code shows it: a /rename title, else its auto title, else the
// first prompt.
func sessionLabel(path string) string {
	f, err := openLog(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	var custom, ai, first string
	n := 0
	eachLine(f, func(line []byte) {
		n++
		if bytes.Contains(line, []byte(`-title"`)) {
			var l transcriptLine
			if json.Unmarshal(line, &l) == nil {
				switch l.Type {
				case "custom-title":
					custom = l.CustomTitle
				case "ai-title":
					ai = l.AITitle
				}
			}
			return
		}
		if first == "" && n <= 200 && bytes.Contains(line, []byte(`"user"`)) {
			var l transcriptLine
			if json.Unmarshal(line, &l) == nil && l.Type == "user" {
				// Skip the wrappers Claude Code adds around commands and caveats.
				if t, ok := promptText(l.Message.Content); ok && !strings.HasPrefix(strings.TrimSpace(t), "<") {
					first = t
				}
			}
		}
	})
	for _, s := range []string{custom, ai, first} {
		if l := cleanLabel(s); l != "" {
			return l
		}
	}
	return ""
}

// eachLine calls fn for every line, however long (tool results can be megabytes on one line).
func eachLine(r io.Reader, fn func([]byte)) {
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		line, err := br.ReadBytes('\n')
		// A crash can leave NULs before a line, and some editors a BOM at the top: neither should cost the line after it.
		if line = trimBOM(bytes.TrimLeft(line, "\x00")); len(line) > 0 {
			fn(line)
		}
		if err != nil {
			return
		}
	}
}

func cleanLabel(s string) string {
	return truncate(strings.Join(strings.Fields(s), " "), 60)
}

// truncate cuts s to at most n characters, on a character boundary.
func truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n])
}

// Sessions agentping alerted for that the user hasn't come back to: one empty file per session, so the resolve hook
// can check with a single stat. Same layout as the bash hook's, so switching keeps them.
func markerPath(sessionID string) string {
	safe := regexp.MustCompile(`[^A-Za-z0-9_-]`).ReplaceAllString(sessionID, "_")
	return filepath.Join(configDir(), "pending", safe)
}

func markPending(sessionID string) {
	if sessionID == "" {
		return
	}
	p := markerPath(sessionID)
	if os.MkdirAll(filepath.Dir(p), 0o700) == nil {
		_ = os.WriteFile(p, nil, 0o600)
		// Rewriting an empty file doesn't change its time everywhere, and alertedSince reads it.
		now := time.Now()
		_ = os.Chtimes(p, now, now)
	}
}
