package main

// The tools besides Claude Code and Codex (docs/PLAN.md §5 "Other tools"): Gemini CLI (gemini.go), opencode
// (opencode.go) and Cursor's CLI agent (cursor.go). Each tells agentping about its turns through its own hooks (a plugin
// for opencode), so unlike Claude Code and Codex there's no log watching behind them: what the hooks say is what is
// known. What they have in common is here: which session is running, reading a session's conversation for the
// checklist, and which tool's AI is asked.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// otherTools are the tools agentping supports through hooks only, in the order install and status list them.
var otherTools = []string{"gemini", "opencode", "cursor"}

func isOtherTool(tool string) bool { return slices.Contains(otherTools, tool) }

// knownTool is any tool whose sessions agentping can alert about and sort.
func knownTool(tool string) bool { return tool == "claude" || tool == "codex" || isOtherTool(tool) }

// ---- running, from the hooks ----

// A turn the hooks saw start and not yet end: <config>/running/<tool>_<session>, holding the turn's start. Hooks that run
// during the turn touch it, so one that's quiet for runningBusyQuiet (the tool was killed mid-turn and no end came) stops
// counting. A turn waiting on the person (an approval) doesn't count as running.
type hookTurn struct {
	Tool    string `json:"tool"`
	Session string `json:"session_id"`
	Started int64  `json:"started"` // unix ms
	Waiting bool   `json:"waiting,omitempty"`
	Project string `json:"project,omitempty"`
	Dir     string `json:"dir,omitempty"` // the folder the session runs in, for `agentping checklist add` inside it
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9_-]`)

func runningDir() string { return filepath.Join(configDir(), "running") }

func hookTurnPath(tool, session string) string {
	return filepath.Join(runningDir(), tool+"_"+unsafeName.ReplaceAllString(session, "_"))
}

// startHookTurn records a turn starting now, unless one is already going (the plugin can say so twice).
func startHookTurn(t hookTurn, now time.Time) {
	if t.Session == "" {
		return
	}
	path := hookTurnPath(t.Tool, t.Session)
	if old, ok := readHookTurn(path); ok && !old.Waiting && now.Sub(fileMod(path)) < runningBusyQuiet {
		touch(path, now)
		return
	}
	t.Started = now.UnixMilli()
	writeHookTurn(path, t, now)
}

// touchHookTurn says the turn is still going, and no longer waiting on the person.
func touchHookTurn(tool, session string, now time.Time) {
	path := hookTurnPath(tool, session)
	t, ok := readHookTurn(path)
	if !ok {
		return
	}
	if t.Waiting {
		t.Waiting = false
		writeHookTurn(path, t, now)
		return
	}
	touch(path, now)
}

// waitHookTurn marks the turn as waiting on the person.
func waitHookTurn(tool, session string, now time.Time) {
	path := hookTurnPath(tool, session)
	if t, ok := readHookTurn(path); ok && !t.Waiting {
		t.Waiting = true
		writeHookTurn(path, t, now)
	}
}

// endHookTurn forgets the turn and says when it started (zero when no start was seen).
func endHookTurn(tool, session string) time.Time {
	path := hookTurnPath(tool, session)
	t, ok := readHookTurn(path)
	_ = os.Remove(path)
	if !ok || t.Started == 0 {
		return time.Time{}
	}
	return time.UnixMilli(t.Started)
}

func readHookTurn(path string) (hookTurn, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return hookTurn{}, false
	}
	var t hookTurn
	return t, json.Unmarshal(b, &t) == nil && t.Session != ""
}

func writeHookTurn(path string, t hookTurn, now time.Time) {
	b, _ := json.Marshal(t)
	if os.MkdirAll(runningDir(), 0o700) == nil && writeFileAtomic(path, b, 0o600) == nil {
		touch(path, now)
	}
}

func touch(path string, now time.Time) { _ = os.Chtimes(path, now, now) }

func fileMod(path string) time.Time {
	if st, err := os.Stat(path); err == nil {
		return st.ModTime()
	}
	return time.Time{}
}

// hookTurns lists the turns the hooks say are running. Records left by a tool that was killed are deleted once a day old.
func hookTurns(now time.Time) []hookTurn {
	entries, _ := os.ReadDir(runningDir())
	var out []hookTurn
	for _, e := range entries {
		path := filepath.Join(runningDir(), e.Name())
		quiet := now.Sub(fileMod(path))
		if quiet > 24*time.Hour {
			_ = os.Remove(path)
			continue
		}
		t, ok := readHookTurn(path)
		if !ok || t.Waiting || quiet >= runningBusyQuiet {
			continue
		}
		out = append(out, t)
	}
	return out
}

// withHookTurns adds the hooks' running turns to what the logs say, sorted as runningSessions sorts.
func withHookTurns(cur []runningSession, turns []hookTurn) []runningSession {
	for _, t := range turns {
		if slices.ContainsFunc(cur, func(r runningSession) bool { return r.Tool == t.Tool && r.Session == t.Session }) {
			continue
		}
		r := runningSession{Tool: t.Tool, Session: t.Session}
		if t.Started > 0 {
			r.Since = time.UnixMilli(t.Started).UTC().Format(time.RFC3339Nano)
		}
		cur = append(cur, r)
	}
	slices.SortFunc(cur, func(a, b runningSession) int {
		return strings.Compare(a.Tool+"\x00"+a.Session, b.Tool+"\x00"+b.Session)
	})
	if len(cur) > runningMax {
		cur = cur[:runningMax]
	}
	return cur
}

// ---- the conversation, for the checklist ----

// sessionMsg is one message of a session: "Person" or "Assistant", what was said, when (zero when the log doesn't say),
// and the id the turn's alerts carry.
type sessionMsg struct {
	who, text string
	at        time.Time
	turn      string
}

// otherSessionMessages is a session's conversation from Gemini CLI, opencode or Cursor; ok=false for any other tool.
// Variables, so tests can stand in for the tools.
var otherSessionMessages = func(tool, id string) ([]sessionMsg, bool) {
	switch tool {
	case "gemini":
		return geminiMessages(id), true
	case "opencode":
		return opencodeMessages(id), true
	case "cursor":
		return cursorMessages(id), true
	}
	return nil, false
}

// ---- which AI the checklist asks ----

type aiAsker struct {
	name string
	fn   func(aiPrompt, string) (string, string, string)
}

// aiOrder is the tools asked, in order: the session's own tool first, then Claude Code, Codex, Gemini CLI, opencode
// and Cursor. Each says "not installed" quickly when it isn't, so a computer with only one of them uses that one.
func aiOrder(tool string) []aiAsker {
	all := []aiAsker{{"claude", askClaude}, {"codex", askCodex}, {"gemini", askGemini}, {"opencode", askOpencode},
		{"cursor", askCursor}}
	for i, a := range all {
		if a.name == tool && i > 0 {
			return append([]aiAsker{a}, slices.Delete(slices.Clone(all), i, i+1)...)
		}
	}
	return all
}

// jsonObject is the outermost {...} in a model's answer, for tools whose headless mode can't be held to a schema: the
// model may wrap it in a code fence or a sentence.
func jsonObject(s string) string {
	i, j := strings.Index(s, "{"), strings.LastIndex(s, "}")
	if i < 0 || j < i {
		return strings.TrimSpace(s)
	}
	return s[i : j+1]
}

// schemaPrompt is the instructions for a tool that takes no schema: the system prompt, the shape of the answer, and
// the data.
func schemaPrompt(p aiPrompt) string {
	return p.system + "\n\nAnswer with only one JSON object, no other text and no code fence, that matches this JSON " +
		"schema:\n" + p.schema + "\n\nDo not use any tools: everything you need is below.\n\nData:\n" + p.input
}
