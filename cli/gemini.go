package main

// Gemini CLI (docs/PLAN.md §5 "Other tools"). Its hooks have Claude Code's shape, in ~/.gemini/settings.json:
// AfterAgent ends a turn (finished), BeforeAgent starts one (the person is back), Notification is an approval it waits
// on (needs_input), AfterTool runs after each tool, SessionEnd when it quits. Checked against Gemini CLI 0.71.1, run for
// real against a stand-in for Google's API (test/other-tools.mjs).
//
// Gemini CLI runs settings.json hooks only in folders the person has trusted (its folder trust, on by default); in
// others nothing reaches agentping. Its session logs are ~/.gemini/tmp/<project>/chats/session-<time>-<id prefix>.jsonl:
// a line of metadata, then one line per message, with "$set", "$patch" and "$rewindTo" lines that change earlier ones.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Gemini CLI's home is $GEMINI_CLI_HOME/.gemini when that's set, else ~/.gemini.
func geminiDir() string {
	home := os.Getenv("GEMINI_CLI_HOME")
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	return filepath.Join(home, ".gemini")
}

func geminiSettingsPath() string { return filepath.Join(geminiDir(), "settings.json") }

// BeforeAgent both starts a turn and means the person is back; AfterTool keeps a turn counted as running and, after an
// approval, means the person answered it.
var geminiHooks = []hookSpec{
	{"AfterAgent", "finished"}, {"Notification", "needs_input"}, {"BeforeAgent", "start"}, {"AfterTool", "resolve"},
	{"SessionEnd", "end"},
}

// findGemini is a variable so tests can give a fake gemini.
var findGemini = func(path string) string { return lookPathIn("gemini", path) }

func geminiInstalled() bool {
	if findGemini(sessionPath()) != "" {
		return true
	}
	// A folder alone can be what's left of a try long ago; settings are someone using it.
	_, err := os.Stat(geminiSettingsPath())
	return err == nil
}

func installGemini(exe string) (string, error) {
	if !geminiInstalled() {
		return "- Gemini CLI not found, skipped", nil
	}
	path := geminiSettingsPath()
	if err := addHooks(path, geminiHooks, exe, "gemini"); err != nil {
		return "", err
	}
	return fmt.Sprintf("✓ Gemini CLI hooks added to %s (it runs them only in folders you've trusted)", path), nil
}

func uninstallGemini() (string, error) {
	path := geminiSettingsPath()
	if n, _ := ourHooks(path); n == 0 {
		return "- Gemini CLI: agentping's hooks weren't there", nil
	}
	err := editHooks(path, nil, func(_ string, groups []json.RawMessage) []json.RawMessage { return withoutOurs(groups) })
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("✓ Gemini CLI hooks removed from %s", path), nil
}

func geminiStatus() string {
	n, _ := ourHooks(geminiSettingsPath())
	switch {
	case n == 0 && !geminiInstalled():
		return "not found"
	case n == 0:
		return "not installed (agentping install)"
	case n < len(geminiHooks):
		return fmt.Sprintf("%d of %d hooks; run agentping install", n, len(geminiHooks))
	default:
		return "hooks installed"
	}
}

// geminiHookInput is the part of Gemini CLI's hook JSON agentping reads.
type geminiHookInput struct {
	SessionID        string `json:"session_id"`
	TranscriptPath   string `json:"transcript_path"`
	Cwd              string `json:"cwd"`
	HookEventName    string `json:"hook_event_name"`
	Prompt           string `json:"prompt"`
	StopHookActive   bool   `json:"stop_hook_active"`
	NotificationType string `json:"notification_type"`
	Message          string `json:"message"`
	Details          struct {
		Type     string `json:"type"`
		Title    string `json:"title"`
		Command  string `json:"command"`
		FilePath string `json:"filePath"`
		ToolName string `json:"toolName"`
		Prompt   string `json:"prompt"`
	} `json:"details"`
}

// geminiHook handles one Gemini CLI hook call.
func geminiHook(cfg Config, arg string, input []byte, now time.Time) {
	var in geminiHookInput
	if json.Unmarshal(input, &in) != nil || in.SessionID == "" || internalDir(in.Cwd) {
		return
	}
	project := projectName(geminiProjectDir(in))
	switch arg {
	case "start":
		resolvePending("gemini", in.SessionID)
		startHookTurn(hookTurn{Tool: "gemini", Session: in.SessionID, Project: project, Dir: in.Cwd}, now)
	case "resolve":
		touchHookTurn("gemini", in.SessionID, now)
		resolvePending("gemini", in.SessionID)
	case "end":
		endHookTurn("gemini", in.SessionID)
	case "needs_input":
		waitHookTurn("gemini", in.SessionID, now)
		if ev := geminiNeedsInput(cfg, in, project, now); ev != nil {
			sendHookEvent(cfg, ev)
		}
	case "finished":
		started := endHookTurn("gemini", in.SessionID)
		if ev := geminiFinished(cfg, in, project, started, now); ev != nil {
			sendHookEvent(cfg, ev)
		}
	}
}

func geminiFinished(cfg Config, in geminiHookInput, project string, started, now time.Time) *Event {
	if in.StopHookActive {
		return nil // a hook made Gemini go on; the final stop reports
	}
	ev := &Event{Tool: "gemini", Type: "finished", SessionID: in.SessionID, Project: project}
	msgs := geminiLogMessages(in.TranscriptPath)
	turn := lastPersonTurn(msgs)
	if !started.IsZero() {
		d := int(now.Sub(started).Seconds())
		ev.DurationS = &d
		if turn == "" {
			turn = started.UTC().Format(time.RFC3339Nano)
		}
	}
	if turn == "" {
		turn = "t" + strconv.FormatInt(now.Unix(), 10)
	}
	ev.TurnID = turn
	if ev.DurationS != nil && *ev.DurationS < cfg.MinDurationS {
		return nil
	}
	if !cfg.HideSessionLabel {
		ev.SessionLabel = geminiLabel(in.TranscriptPath, msgs)
	}
	ev.App, ev.Tab = appName(), tabHint()
	return ev
}

func geminiNeedsInput(cfg Config, in geminiHookInput, project string, now time.Time) *Event {
	d := in.Details
	var s string
	switch {
	case d.Type == "exec" && d.Command != "":
		s = "Allow running: " + d.Command
	case d.Type == "edit" && d.FilePath != "":
		s = "Allow editing " + d.FilePath
	case d.Type == "mcp" && d.ToolName != "":
		s = "Allow " + d.ToolName
	case d.Prompt != "":
		s = d.Prompt
	case d.Title != "":
		s = d.Title
	default:
		s = in.Message
	}
	ev := &Event{Tool: "gemini", Type: "needs_input", SessionID: in.SessionID, Project: project,
		Summary: truncate(strings.Join(strings.Fields(s), " "), 200),
		// One turn can ask several times; key each ask by time so it gets through the server's dedupe.
		TurnID: "needs:" + lastPersonTurn(geminiLogMessages(in.TranscriptPath)) + ":" + strconv.FormatInt(now.Unix(), 10)}
	if !cfg.HideSessionLabel {
		ev.SessionLabel = geminiLabel(in.TranscriptPath, nil)
	}
	ev.App, ev.Tab = appName(), tabHint()
	return ev
}

// geminiProjectDir is the folder the session works in. Gemini CLI keeps the project's root, not the shell's cwd.
func geminiProjectDir(in geminiHookInput) string {
	if in.Cwd != "" {
		return in.Cwd
	}
	return os.Getenv("GEMINI_PROJECT_DIR")
}

// geminiLabel names the session: Gemini CLI's own summary once it has written one, else the first prompt.
func geminiLabel(path string, msgs []sessionMsg) string {
	if s := geminiSummary(path); s != "" {
		return cleanLabel(s)
	}
	if msgs == nil {
		msgs = geminiLogMessages(path)
	}
	for _, m := range msgs {
		if m.who == "Person" {
			return cleanLabel(m.text)
		}
	}
	return ""
}

// geminiSummary is the newest "$set" summary in a session log.
func geminiSummary(path string) string {
	f, err := openLog(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	summary := ""
	eachLine(f, func(line []byte) {
		if !bytes.Contains(line, []byte(`"summary"`)) {
			return
		}
		var l struct {
			Set struct {
				Summary string `json:"summary"`
			} `json:"$set"`
			Summary string `json:"summary"` // the metadata line can carry it too
		}
		if json.Unmarshal(line, &l) == nil {
			if s := cmpOr(l.Set.Summary, l.Summary); s != "" {
				summary = s
			}
		}
	})
	return summary
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// lastPersonTurn is the id of the person's latest prompt: the id a Gemini CLI turn's alerts carry.
func lastPersonTurn(msgs []sessionMsg) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].who == "Person" {
			return msgs[i].turn
		}
	}
	return ""
}

// geminiLogPath finds a session's log: the first line of session-*-<first 8 of id>.jsonl names the session.
func geminiLogPath(id string) string {
	if len(id) < 8 || strings.ContainsAny(id, `/\`) {
		return ""
	}
	found := ""
	filepath.WalkDir(filepath.Join(geminiDir(), "tmp"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasPrefix(d.Name(), "session-") ||
			!strings.HasSuffix(d.Name(), "-"+id[:8]+".jsonl") {
			return nil
		}
		if geminiLogSession(path) == id {
			found = path
			return fs.SkipAll
		}
		return nil
	})
	return found
}

func geminiLogSession(path string) string {
	f, err := openLog(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	id := ""
	n := 0
	eachLine(f, func(line []byte) {
		n++
		if n > 1 || id != "" {
			return
		}
		var l struct {
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal(line, &l) == nil {
			id = l.SessionID
		}
	})
	return id
}

func geminiMessages(id string) []sessionMsg { return geminiLogMessages(geminiLogPath(id)) }

// geminiLogMessages reads a session log the way Gemini CLI does: a message line adds or replaces a message, "$rewindTo"
// drops a message and everything after it, "$patch" changes or removes messages.
func geminiLogMessages(path string) []sessionMsg {
	if path == "" {
		return nil
	}
	f, err := openLog(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	type msg struct {
		id   string
		at   time.Time
		kind string
		text string
	}
	var msgs []msg
	index := func(id string) int {
		for i, m := range msgs {
			if m.id == id {
				return i
			}
		}
		return -1
	}
	eachLine(f, func(line []byte) {
		var l struct {
			ID        string          `json:"id"`
			Timestamp string          `json:"timestamp"`
			Type      string          `json:"type"`
			Content   json.RawMessage `json:"content"`
			Rewind    *string         `json:"$rewindTo"`
			Patch     *struct {
				ID        string          `json:"id"`
				Content   json.RawMessage `json:"content"`
				RemoveIDs []string        `json:"removeIds"`
				Updates   []struct {
					ID      string          `json:"id"`
					Content json.RawMessage `json:"content"`
				} `json:"updates"`
			} `json:"$patch"`
		}
		if json.Unmarshal(line, &l) != nil {
			return
		}
		switch {
		case l.Rewind != nil:
			if i := index(*l.Rewind); i >= 0 {
				msgs = msgs[:i]
			} else {
				msgs = nil
			}
		case l.Patch != nil:
			patch := func(id string, content json.RawMessage) {
				if i := index(id); i >= 0 && len(content) > 0 {
					msgs[i].text = geminiText(content)
				}
			}
			patch(l.Patch.ID, l.Patch.Content)
			for _, u := range l.Patch.Updates {
				patch(u.ID, u.Content)
			}
			for _, id := range l.Patch.RemoveIDs {
				if i := index(id); i >= 0 {
					msgs = append(msgs[:i], msgs[i+1:]...)
				}
			}
		case l.ID != "" && l.Type != "":
			at, _ := time.Parse(time.RFC3339Nano, l.Timestamp)
			m := msg{id: l.ID, at: at, kind: l.Type, text: geminiText(l.Content)}
			if i := index(l.ID); i >= 0 {
				msgs[i] = m
			} else {
				msgs = append(msgs, m)
			}
		}
	})
	var out []sessionMsg
	for _, m := range msgs {
		t := strings.TrimSpace(m.text)
		switch {
		case t == "":
		case m.kind == "user" && !strings.HasPrefix(t, "<"): // Gemini CLI's own <session_context> comes as a user message
			out = append(out, sessionMsg{who: "Person", text: t, at: m.at, turn: m.id})
		case m.kind == "gemini":
			out = append(out, sessionMsg{who: "Assistant", text: t, at: m.at})
		}
	}
	return out
}

// geminiText is a message's text: a string, or the text of its parts.
func geminiText(content json.RawMessage) string {
	var s string
	if json.Unmarshal(content, &s) == nil {
		return s
	}
	var parts []struct {
		Text    string `json:"text"`
		Thought bool   `json:"thought"`
	}
	if json.Unmarshal(content, &parts) != nil {
		var one struct {
			Text string `json:"text"`
		}
		json.Unmarshal(content, &one)
		return one.Text
	}
	var texts []string
	for _, p := range parts {
		if p.Text != "" && !p.Thought {
			texts = append(texts, p.Text)
		}
	}
	return strings.Join(texts, "\n")
}

// askGemini asks Gemini CLI in its headless mode. It takes no schema, so the schema goes in the prompt. It always saves a
// session, which is deleted afterwards; it runs in agentping's own folder, which the hooks ignore.
func askGemini(p aiPrompt, path string) (out, model, fail string) {
	gemini := findGemini(path)
	if gemini == "" {
		return "", "", "not installed"
	}
	name, args := geminiCommand(gemini, path)
	if name == "" {
		return "", "", "only gemini.cmd here, without its script"
	}
	args = append(args, "--skip-trust", "--approval-mode", "plan", "-o", "json", "-p",
		"Answer the request above with the JSON object only.")
	ctx, cancel := context.WithTimeout(context.Background(), checklistTimeout)
	defer cancel()
	cmd := internalCommand(ctx, name, args, path)
	cmd.Stdin = strings.NewReader(schemaPrompt(p)) // Gemini CLI puts stdin before the -p prompt
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var res struct {
		SessionID string `json:"session_id"`
		Response  string `json:"response"`
		Stats     struct {
			Models map[string]json.RawMessage `json:"models"`
		} `json:"stats"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	parsed := json.Unmarshal([]byte(jsonObject(stdout.String())), &res) == nil
	if parsed && res.SessionID != "" {
		removeGeminiSession(res.SessionID)
	}
	for m := range res.Stats.Models {
		if model == "" || m > model {
			model = m
		}
	}
	switch {
	case ctx.Err() != nil:
		return "", "", "timed out after " + checklistTimeout.String()
	case parsed && res.Error != nil:
		return "", model, "error" + firstLine(res.Error.Message)
	case err != nil:
		return "", "", "exited: " + err.Error() + firstLine(stderr.String(), stdout.String())
	case !parsed:
		return "", "", "unreadable output" + firstLine(stdout.String())
	case strings.TrimSpace(res.Response) == "":
		return "", model, "empty answer"
	}
	return jsonObject(res.Response), model, ""
}

// geminiCommand is how to run Gemini CLI. On Windows npm installs gemini.cmd, which would need cmd.exe and its quoting; its
// script is run with node instead.
func geminiCommand(gemini, path string) (string, []string) {
	if runtime.GOOS != "windows" || !strings.EqualFold(filepath.Ext(gemini), ".cmd") {
		return gemini, nil
	}
	script := filepath.Join(filepath.Dir(gemini), "node_modules", "@google", "gemini-cli", "bundle", "gemini.js")
	node := lookPathIn("node", path)
	if _, err := os.Stat(script); err != nil || node == "" {
		return "", nil
	}
	return node, []string{script}
}

// removeGeminiSession deletes the session a question to Gemini CLI saved, so it isn't in the person's /resume list.
func removeGeminiSession(id string) {
	if p := geminiLogPath(id); p != "" && strings.HasPrefix(p, filepath.Join(geminiDir(), "tmp")) {
		_ = os.Remove(p)
	}
}

// internalDir says a hook came from a session agentping started for itself, in its own folder. The environment says so
// too (internalEnv), but a tool can be set up to clean it out of its hooks' environment.
func internalDir(dir string) bool {
	if dir == "" {
		return false
	}
	work := checklistWorkDir()
	if dir == work {
		return true
	}
	// macOS's /tmp and /var are links; compare where they lead.
	a, err1 := filepath.EvalSymlinks(dir)
	b, err2 := filepath.EvalSymlinks(work)
	return err1 == nil && err2 == nil && a == b
}
