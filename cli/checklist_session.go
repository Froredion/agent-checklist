package main

// What the checklist's AI reads about a session (docs/PLAN.md §3b): the conversation itself, from the session's log on
// this computer, not just its name. Only what was said goes in: the person's prompts and the assistant's replies, no
// tool calls or their output, except Claude Code's questions to the person (AskUserQuestion), the plans it asks them to
// approve (ExitPlanMode) and their answers, since a session that stopped to ask is still work that was asked for. Secrets are redacted, each message is cut short, and the whole is bounded: the first
// prompt (what the session set out to do) and as much of the latest exchange as fits.

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	digestMessageMax = 1500  // characters kept of one message
	digestMax        = 16000 // characters of conversation in all
)

// sessionLogPath finds a session's log: ~/.claude/projects/<project>/<id>.jsonl, or the Codex rollout whose name ends in
// the id. "" when there's none on this computer.
func sessionLogPath(tool, id string) string {
	if id == "" || strings.ContainsAny(id, `/\`) || strings.Contains(id, "..") {
		return ""
	}
	switch tool {
	case "gemini":
		return geminiLogPath(id)
	case "cursor":
		return cursorLogPath(id)
	case "opencode":
		return "" // in opencode's database (opencodeMessages)
	}
	if tool == "codex" {
		found := ""
		filepath.WalkDir(codexSessionsDir(), func(path string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() && strings.HasPrefix(d.Name(), "rollout-") && d.Name() != "" &&
				strings.HasSuffix(d.Name(), id+".jsonl") {
				found = path
				return fs.SkipAll
			}
			return nil
		})
		return found
	}
	projects, _ := os.ReadDir(claudeProjectsDir())
	for _, p := range projects {
		path := filepath.Join(claudeProjectsDir(), p.Name(), id+".jsonl")
		if st, err := os.Stat(path); err == nil && !st.IsDir() {
			return path
		}
	}
	return ""
}

// sessionDigest is the session's conversation as the AI reads it: "Person: ..." and "Assistant: ..." lines.
func sessionDigest(tool, id string) string {
	var first string
	var recent []string
	size := 0
	add := func(who, text string) {
		text = strings.TrimSpace(spaces.ReplaceAllString(redactSecrets(text), " "))
		if text == "" {
			return
		}
		if r := []rune(text); len(r) > digestMessageMax {
			text = string(r[:digestMessageMax]) + " …"
		}
		line := who + ": " + text
		if first == "" && who == "Person" {
			first = line
			return
		}
		recent = append(recent, line)
		size += len(line)
		for size > digestMax-len(first) && len(recent) > 1 {
			size -= len(recent[0])
			recent = recent[1:]
		}
	}
	if msgs, ok := otherSessionMessages(tool, id); ok {
		for _, m := range msgs {
			add(m.who, m.text)
		}
	} else {
		path := sessionLogPath(tool, id)
		if path == "" {
			return ""
		}
		f, err := openLog(path)
		if err != nil {
			return ""
		}
		defer f.Close()
		asks := map[string]string{} // tool_use id → AskUserQuestion or ExitPlanMode, for the person's answers to them
		eachLine(f, func(line []byte) {
			if tool == "codex" {
				codexDigestLine(line, add)
			} else {
				claudeDigestLine(line, asks, add)
			}
		})
	}
	out := first
	if len(recent) > 0 {
		if out != "" {
			out += "\n…\n"
		}
		out += strings.Join(recent, "\n")
	}
	return out
}

func claudeDigestLine(line []byte, asks map[string]string, add func(who, text string)) {
	if !strings.Contains(string(line), `"user"`) && !strings.Contains(string(line), `"assistant"`) {
		return
	}
	var l struct {
		Type      string `json:"type"`
		Sidechain bool   `json:"isSidechain"`
		Meta      bool   `json:"isMeta"`
		Message   struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &l) != nil || l.Sidechain || l.Meta {
		return
	}
	switch l.Type {
	case "user":
		if answer := askAnswer(l.Message.Content, asks); answer != "" {
			add("Person", answer)
			return
		}
		text, ok := promptText(l.Message.Content)
		// Skip what Claude Code adds as user lines: command output, task notifications, interrupts.
		if ok && !strings.HasPrefix(strings.TrimSpace(text), "<") && !strings.HasPrefix(text, "[Request interrupted") {
			add("Person", text)
		}
	case "assistant":
		var blocks []askBlock
		if json.Unmarshal(l.Message.Content, &blocks) == nil {
			for _, b := range blocks {
				switch {
				case b.Type == "text":
					add("Assistant", b.Text)
				case b.Type == "tool_use" && b.Name == "AskUserQuestion" && asks != nil:
					asks[b.ID] = b.Name
					add("Assistant", askQuestionText(b.Input))
				case b.Type == "tool_use" && b.Name == "ExitPlanMode" && asks != nil:
					asks[b.ID] = b.Name
					var in struct {
						Plan string `json:"plan"`
					}
					json.Unmarshal(b.Input, &in)
					if strings.TrimSpace(in.Plan) != "" {
						add("Assistant", "(plan, asking the person to approve it before starting) "+in.Plan)
					}
				}
			}
		}
	}
}

// askBlock is an assistant content block, with what a tool call needs.
type askBlock struct {
	Type  string          `json:"type"`
	Text  string          `json:"text"`
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

// askQuestionText is an AskUserQuestion call as the assistant's words: each question and its options.
func askQuestionText(input json.RawMessage) string {
	var in struct {
		Questions []struct {
			Question string `json:"question"`
			Options  []struct {
				Label string `json:"label"`
			} `json:"options"`
		} `json:"questions"`
	}
	if json.Unmarshal(input, &in) != nil || len(in.Questions) == 0 {
		return ""
	}
	parts := []string{"(asking the person to decide)"}
	for _, q := range in.Questions {
		labels := make([]string, 0, len(q.Options))
		for _, o := range q.Options {
			labels = append(labels, o.Label)
		}
		part := q.Question
		if len(labels) > 0 {
			part += " Options: " + strings.Join(labels, "; ") + "."
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, " ")
}

// askAnswer is the person's answer to an AskUserQuestion or ExitPlanMode call in a user line's tool result, "" for
// any other line.
func askAnswer(content json.RawMessage, asks map[string]string) string {
	var blocks []struct {
		Type    string          `json:"type"`
		ID      string          `json:"tool_use_id"`
		Content json.RawMessage `json:"content"`
	}
	if len(asks) == 0 || json.Unmarshal(content, &blocks) != nil {
		return ""
	}
	for _, b := range blocks {
		name := asks[b.ID]
		if b.Type != "tool_result" || name == "" {
			continue
		}
		text, _ := promptText(b.Content)
		if text == "" {
			var parts []contentBlock
			json.Unmarshal(b.Content, &parts)
			for _, p := range parts {
				text += p.Text
			}
		}
		text = strings.TrimSpace(text)
		switch {
		case name == "ExitPlanMode" && strings.HasPrefix(text, "User has approved"):
			return "(approved the plan)"
		case strings.HasPrefix(text, "The user doesn't want to proceed"):
			return "(declined to answer)"
		case text != "":
			return "(answer) " + text
		}
	}
	return ""
}

func codexDigestLine(line []byte, add func(who, text string)) {
	if !strings.Contains(string(line), `"message"`) {
		return
	}
	var l codexLine
	if json.Unmarshal(line, &l) != nil || l.Payload.Type != "message" {
		return
	}
	switch l.Payload.Role {
	case "user":
		if text := codexPromptText(l.Payload.Content); text != "" {
			add("Person", text)
		}
	case "assistant":
		var blocks []contentBlock
		if json.Unmarshal(l.Payload.Content, &blocks) == nil {
			for _, b := range blocks {
				if b.Type == "output_text" {
					add("Assistant", b.Text)
				}
			}
		}
	}
}

// codexPromptText is a user message's typed text in full, skipping the context Codex adds as user messages.
func codexPromptText(content json.RawMessage) string {
	var blocks []contentBlock
	if json.Unmarshal(content, &blocks) != nil {
		return ""
	}
	var parts []string
	for _, b := range blocks {
		t := strings.TrimSpace(b.Text)
		if b.Type != "input_text" || t == "" || strings.HasPrefix(t, "<") || strings.HasPrefix(t, "# AGENTS.md") {
			continue
		}
		parts = append(parts, t)
	}
	return strings.Join(parts, "\n")
}

// promptsMax bounds the prompt list the AI reads. Prompts are kept whole (user's call); past this the middle ones are
// left out, numbers kept, so a session of huge pasted logs can't run the AI out of room.
const promptsMax = 60000

// sessionPrompt is one prompt the person typed, in full, when, and the id its turn's alerts carry (a Claude Code turn
// is named by its prompt's time, a Codex turn by the id in its log), so the server can tell which alerts it made.
type sessionPrompt struct {
	N    int       `json:"n"`
	Text string    `json:"text"`
	At   time.Time `json:"-"`
	Turn string    `json:"-"`
}

// sessionPromptList is every prompt the person typed in the session, numbered from 1, secrets redacted. It's what the
// AI reads to tell separate asks apart: the conversation alone keeps only the first prompt and the latest exchange.
func sessionPromptList(tool, id string) []sessionPrompt {
	if msgs, ok := otherSessionMessages(tool, id); ok {
		var out []sessionPrompt
		for _, m := range msgs {
			if text := strings.TrimSpace(redactSecrets(m.text)); m.who == "Person" && text != "" {
				out = append(out, sessionPrompt{N: len(out) + 1, Text: text, At: m.at, Turn: m.turn})
			}
		}
		return out
	}
	path := sessionLogPath(tool, id)
	if path == "" {
		return nil
	}
	f, err := openLog(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []sessionPrompt
	var at time.Time
	codexTurn := ""
	add := func(who, text string) {
		text = strings.TrimSpace(redactSecrets(text))
		if who != "Person" || text == "" {
			return
		}
		p := sessionPrompt{N: len(out) + 1, Text: text, At: at, Turn: codexTurn}
		if tool != "codex" && !at.IsZero() {
			p.Turn = at.UTC().Format(time.RFC3339Nano) // as the hook and the watcher name the turn
		}
		out = append(out, p)
	}
	eachLine(f, func(line []byte) {
		var l struct {
			Timestamp string `json:"timestamp"`
			Payload   struct {
				Type   string `json:"type"`
				TurnID string `json:"turn_id"`
			} `json:"payload"`
		}
		at = time.Time{}
		if json.Unmarshal(line, &l) == nil {
			at, _ = time.Parse(time.RFC3339Nano, l.Timestamp)
			if l.Payload.Type == "task_started" && l.Payload.TurnID != "" {
				codexTurn = l.Payload.TurnID
			}
		}
		if tool == "codex" {
			codexDigestLine(line, add)
		} else {
			claudeDigestLine(line, nil, add) // answers to questions aren't prompts: they start no turn
		}
	})
	return out
}

// promptsForAI is the list as the AI reads it: whole prompts, the first and the newest kept when it's too long.
func promptsForAI(prompts []sessionPrompt) []sessionPrompt {
	size := 0
	for _, p := range prompts {
		size += len(p.Text)
	}
	if size <= promptsMax || len(prompts) < 3 {
		return prompts
	}
	keep := []sessionPrompt{prompts[0]}
	size = len(prompts[0].Text)
	var tail []sessionPrompt
	for i := len(prompts) - 1; i > 0; i-- {
		if size+len(prompts[i].Text) > promptsMax && len(tail) > 0 {
			break
		}
		size += len(prompts[i].Text)
		tail = append([]sessionPrompt{prompts[i]}, tail...)
	}
	return append(keep, tail...)
}
