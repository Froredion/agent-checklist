package main

// Cursor's agent (docs/PLAN.md §5 "Other tools"): the `cursor-agent` CLI, and the editor's agent, which run the same hooks
// from ~/.cursor/hooks.json: {"version": 1, "hooks": {"stop": [{"command": "..."}], ...}}. stop ends a turn (status
// completed, aborted or error), beforeSubmitPrompt starts one, postToolUse runs after each tool, sessionEnd when the chat
// ends. Cursor has no hook for an approval it waits on, so there are no "needs you" alerts from it, and `cursor-agent -p`
// runs no stop hook at all (Cursor's known gap, 2026-08). Written from Cursor's documentation and reports of what its CLI
// sends; not yet run against a signed-in Cursor.
//
// Cursor also runs Claude Code's hooks from ~/.claude/settings.json ("third-party hooks", on by default), with its own
// input. agentping's Claude Code hook leaves those alone (claudeFromCursor), so a Cursor turn alerts once, as Cursor.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

func cursorDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".cursor")
}

func cursorHooksPath() string { return filepath.Join(cursorDir(), "hooks.json") }

var cursorHooks = []hookSpec{
	{"stop", "finished"}, {"beforeSubmitPrompt", "start"}, {"postToolUse", "resolve"}, {"sessionEnd", "end"},
}

// findCursor is a variable so tests can give a fake cursor-agent.
var findCursor = func(path string) string { return lookPathIn("cursor-agent", path) }

func cursorInstalled() bool {
	if findCursor(sessionPath()) != "" {
		return true
	}
	// The editor's agent runs the same hooks, so the Cursor app counts too. ~/.cursor alone can be left over.
	home, _ := os.UserHomeDir()
	for _, p := range []string{cursorHooksPath(), "/Applications/Cursor.app", filepath.Join(home, "Applications", "Cursor.app"),
		filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "cursor", "Cursor.exe")} {
		if _, err := os.Stat(p); err == nil && p != filepath.Join("Programs", "cursor", "Cursor.exe") {
			return true
		}
	}
	return lookPathIn("cursor", sessionPath()) != "" // Linux's AppImage and the editor's shell command
}

func installCursor(exe string) (string, error) {
	if !cursorInstalled() {
		return "- Cursor not found, skipped", nil
	}
	path := cursorHooksPath()
	err := editCursorHooks(path, func(event string, hooks []json.RawMessage) []json.RawMessage {
		for _, h := range cursorHooks {
			if h.event == event {
				return append(cursorWithoutOurs(hooks), marshal(map[string]string{"command": hookCommand(exe, "cursor", h.arg)}))
			}
		}
		return hooks
	}, true)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("✓ Cursor hooks added to %s", path), nil
}

func uninstallCursor() (string, error) {
	path := cursorHooksPath()
	if cursorOurHooks(path) == 0 {
		return "- Cursor: agentping's hooks weren't there", nil
	}
	err := editCursorHooks(path, func(_ string, hooks []json.RawMessage) []json.RawMessage {
		return cursorWithoutOurs(hooks)
	}, false)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("✓ Cursor hooks removed from %s", path), nil
}

func cursorStatus() string {
	n := cursorOurHooks(cursorHooksPath())
	switch {
	case n == 0 && !cursorInstalled():
		return "not found"
	case n == 0:
		return "not installed (agentping install)"
	case n < len(cursorHooks):
		return fmt.Sprintf("%d of %d hooks; run agentping install", n, len(cursorHooks))
	default:
		return "hooks installed"
	}
}

func cursorWithoutOurs(hooks []json.RawMessage) []json.RawMessage {
	out := hooks[:0:0]
	for _, h := range hooks {
		var c struct {
			Command string `json:"command"`
		}
		if json.Unmarshal(h, &c) != nil || !isOurs(c.Command) {
			out = append(out, h)
		}
	}
	return out
}

func cursorOurHooks(path string) int {
	n := 0
	_ = readCursorHooks(path, func(_ string, hooks []json.RawMessage) {
		n += len(hooks) - len(cursorWithoutOurs(hooks))
	})
	return n
}

func readCursorHooks(path string, fn func(event string, hooks []json.RawMessage)) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	file, err := parseObject(trimBOM(data))
	if err != nil {
		return err
	}
	raw, _ := get(file, "hooks")
	events, _ := parseObject(raw)
	for _, m := range events {
		var hooks []json.RawMessage
		if json.Unmarshal(m.val, &hooks) == nil {
			fn(m.key, hooks)
		}
	}
	return nil
}

// editCursorHooks rewrites each event's list with fn, keeping everything else and the file's key order. With add, the
// events agentping uses are created when missing.
func editCursorHooks(path string, fn func(event string, hooks []json.RawMessage) []json.RawMessage, add bool) error {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		data = []byte(`{"version": 1}`)
	} else if err != nil {
		return err
	}
	file, err := parseObject(trimBOM(data))
	if err != nil {
		return fmt.Errorf("%s isn't valid JSON: %w", path, err)
	}
	if _, ok := get(file, "version"); !ok {
		file = append([]member{{"version", json.RawMessage("1")}}, file...)
	}
	var events []member
	if raw, ok := get(file, "hooks"); ok {
		if events, err = parseObject(raw); err != nil {
			return fmt.Errorf("%s: \"hooks\" isn't an object", path)
		}
	}
	if add {
		for _, h := range cursorHooks {
			if _, ok := get(events, h.event); !ok {
				events = append(events, member{h.event, json.RawMessage("[]")})
			}
		}
	}
	kept := events[:0:0]
	for _, m := range events {
		var hooks []json.RawMessage
		if json.Unmarshal(m.val, &hooks) != nil {
			kept = append(kept, m)
			continue
		}
		if hooks = fn(m.key, hooks); len(hooks) > 0 {
			kept = append(kept, member{m.key, marshal(hooks)})
		}
	}
	file = set(file, "hooks", renderObject(kept, "  "))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if _, err := os.Stat(path); err == nil {
		if err := backupOnce(path, data); err != nil {
			return err
		}
	}
	return writeFileAtomic(path, renderObject(file, ""), 0o644)
}

type cursorHookInput struct {
	ConversationID string   `json:"conversation_id"`
	GenerationID   string   `json:"generation_id"`
	HookEventName  string   `json:"hook_event_name"`
	WorkspaceRoots []string `json:"workspace_roots"`
	TranscriptPath string   `json:"transcript_path"`
	CursorVersion  string   `json:"cursor_version"`
	Status         string   `json:"status"`
	LoopCount      int      `json:"loop_count"`
	Prompt         string   `json:"prompt"`
	Cwd            string   `json:"cwd"`
}

// claudeFromCursor says a Claude Code hook call is Cursor running Claude Code's hooks: its input names Cursor.
func claudeFromCursor(input []byte) bool {
	return bytes.Contains(input, []byte(`"cursor_version"`))
}

// cursorHook handles one Cursor hook call, and prints what Cursor expects back: nothing it would act on.
func cursorHook(cfg Config, arg string, input []byte, now time.Time) {
	if arg == "start" {
		fmt.Println(`{"continue": true}`)
	} else {
		fmt.Println(`{}`)
	}
	var in cursorHookInput
	if json.Unmarshal(input, &in) != nil || in.ConversationID == "" {
		return
	}
	dir := cursorProjectDir(in)
	if internalDir(dir) {
		return
	}
	project := projectName(dir)
	switch arg {
	case "start":
		resolvePending("cursor", in.ConversationID)
		startHookTurn(hookTurn{Tool: "cursor", Session: in.ConversationID, Project: project, Dir: dir}, now)
	case "resolve":
		touchHookTurn("cursor", in.ConversationID, now)
		resolvePending("cursor", in.ConversationID)
	case "end":
		endHookTurn("cursor", in.ConversationID)
	case "finished":
		started := endHookTurn("cursor", in.ConversationID)
		if in.Status == "aborted" || in.LoopCount > 0 {
			return // the person stopped it, so they're there; or a hook's follow-up, whose own stop reports
		}
		ev := &Event{Tool: "cursor", Type: "finished", SessionID: in.ConversationID, Project: project,
			TurnID: cmpOr(in.GenerationID, "t"+strconv.FormatInt(now.Unix(), 10))}
		if in.Status == "error" {
			ev.Type, ev.Summary, ev.TurnID = "failed", "The agent stopped with an error", "failed:"+ev.TurnID
		}
		if !started.IsZero() {
			d := int(now.Sub(started).Seconds())
			ev.DurationS = &d
			if ev.Type == "finished" && d < cfg.MinDurationS {
				return
			}
		}
		if !cfg.HideSessionLabel {
			for _, m := range cursorLogMessages(cmpOr(in.TranscriptPath, cursorLogPath(in.ConversationID))) {
				if m.who == "Person" {
					ev.SessionLabel = cleanLabel(m.text)
					break
				}
			}
		}
		ev.App, ev.Tab = appName(), tabHint()
		if ev.App == "" {
			ev.App = "Cursor"
		}
		sendHookEvent(cfg, ev)
	}
}

// cursorProjectDir is the workspace the chat runs in. User-level hooks run in ~/.cursor, so the cwd says nothing.
func cursorProjectDir(in cursorHookInput) string {
	if len(in.WorkspaceRoots) > 0 && in.WorkspaceRoots[0] != "" {
		return in.WorkspaceRoots[0]
	}
	if d := os.Getenv("CURSOR_PROJECT_DIR"); d != "" {
		return d
	}
	return in.Cwd
}

// cursorLogPath finds a chat's transcript: ~/.cursor/projects/<project>/agent-transcripts/<id>/<id>.jsonl, or <id>.jsonl
// directly in agent-transcripts in older versions.
func cursorLogPath(id string) string {
	if id == "" || strings.ContainsAny(id, `/\`) || strings.Contains(id, "..") {
		return ""
	}
	found := ""
	filepath.WalkDir(filepath.Join(cursorDir(), "projects"), func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Name() == id+".jsonl" && strings.Contains(path, "agent-transcripts") &&
			!strings.Contains(path, "subagents") {
			found = path
			return fs.SkipAll
		}
		return nil
	})
	return found
}

func cursorMessages(id string) []sessionMsg { return cursorLogMessages(cursorLogPath(id)) }

var userQuery = regexp.MustCompile(`(?s)<user_query>\s*(.*?)\s*</user_query>`)

// cursorLogMessages reads a transcript: one {"role", "message": {"content": [...]}} per line, the person's words wrapped
// in <user_query>. It has no times, so a turn is named by its number.
func cursorLogMessages(path string) []sessionMsg {
	if path == "" {
		return nil
	}
	f, err := openLog(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []sessionMsg
	n := 0
	eachLine(f, func(line []byte) {
		var l struct {
			Role    string `json:"role"`
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &l) != nil {
			return
		}
		text := geminiText(l.Message.Content) // a string, or blocks with text
		if text == "" {
			var blocks []contentBlock
			json.Unmarshal(l.Message.Content, &blocks)
			for _, b := range blocks {
				if b.Type == "text" {
					text += b.Text
				}
			}
		}
		text = strings.TrimSpace(text)
		switch l.Role {
		case "user":
			if m := userQuery.FindStringSubmatch(text); m != nil {
				text = m[1]
			} else if strings.HasPrefix(text, "<") {
				return // a notice Cursor adds as a user line
			}
			if text != "" {
				n++
				out = append(out, sessionMsg{who: "Person", text: text, turn: "p" + strconv.Itoa(n)})
			}
		case "assistant":
			if text != "" {
				out = append(out, sessionMsg{who: "Assistant", text: text})
			}
		}
	})
	return out
}

// askCursor asks cursor-agent in its print mode, read-only (ask mode). It takes no schema, so it's in the prompt.
func askCursor(p aiPrompt, path string) (out, model, fail string) {
	agent := findCursor(path)
	if agent == "" {
		return "", "", "not installed"
	}
	if runtime.GOOS == "windows" && strings.EqualFold(filepath.Ext(agent), ".cmd") {
		return "", "", "only cursor-agent.cmd here, which isn't run"
	}
	ctx, cancel := context.WithTimeout(context.Background(), checklistTimeout)
	defer cancel()
	cmd := internalCommand(ctx, agent, []string{"-p", "--output-format", "json", "--mode", "ask", "--trust",
		schemaPrompt(p)}, path)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var res struct {
		IsError bool   `json:"is_error"`
		Result  string `json:"result"`
		Model   string `json:"model"`
	}
	parsed := json.Unmarshal([]byte(jsonObject(stdout.String())), &res) == nil
	switch {
	case ctx.Err() != nil:
		return "", "", "timed out after " + checklistTimeout.String()
	case err != nil:
		return "", "", "exited: " + err.Error() + firstLine(stderr.String(), stdout.String())
	case !parsed:
		return "", "", "unreadable output" + firstLine(stdout.String())
	case res.IsError:
		return "", res.Model, "error" + firstLine(res.Result)
	case strings.TrimSpace(res.Result) == "":
		return "", res.Model, "empty answer"
	}
	return jsonObject(res.Result), res.Model, ""
}
