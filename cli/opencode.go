package main

// opencode (docs/PLAN.md §5 "Other tools"). It has no command hooks; it loads JavaScript plugins from
// ~/.config/opencode/plugins/, so install writes one (agentping.js) that hands its session events to `agentping hook
// opencode <what>` with JSON on stdin: start (a turn began: the session went busy), finished (it went idle), failed (an
// error other than the person stopping it), needs_input (a permission or a question), resolve (one was answered) and
// end. Subagent sessions (those with a parent) are left out. opencode keeps sessions in SQLite since 1.2;
// `opencode export <id>` reads one out as JSON, which is what the checklist uses. Checked against opencode 1.19.6, run for
// real with a stand-in model server (test/other-tools.mjs).

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

func opencodeConfigDir() string {
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
		return filepath.Join(d, "opencode")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "opencode")
}

func opencodePluginPath() string {
	return filepath.Join(opencodeConfigDir(), "plugins", "agentping.js")
}

// findOpencode is a variable so tests can give a fake opencode.
var findOpencode = func(path string) string { return lookPathIn("opencode", path) }

func opencodeInstalled() bool {
	if findOpencode(sessionPath()) != "" {
		return true
	}
	// The folder alone can be left over; a config, or our plugin from before, is someone using it.
	for _, name := range []string{"opencode.json", "opencode.jsonc", "config.json", filepath.Join("plugins", "agentping.js")} {
		if _, err := os.Stat(filepath.Join(opencodeConfigDir(), name)); err == nil {
			return true
		}
	}
	return false
}

const opencodePluginMark = "// agentping: written by `agentping install`"

// opencodePlugin is the plugin's source. The event hook isn't awaited by opencode, and the program it starts isn't
// waited for, so the plugin never holds a session up; any error is swallowed for the same reason.
func opencodePlugin(exe string) string {
	exeJS, _ := json.Marshal(exe)
	return opencodePluginMark + `; ` + "`agentping uninstall`" + ` removes it. It tells Agent Checklist when an
// opencode session finishes, fails or needs you, and when you're back. Any change here is lost at the next install.
import { spawn } from "node:child_process";

const AGENTPING = ` + string(exeJS) + `;

export const AgentPing = async ({ client, directory }) => {
  // agentping's own questions to opencode, for the checklist, aren't sessions to alert about.
  if (process.env.AGENTPING_INTERNAL === "1") return {};
  const sessions = new Map();
  const state = (id) => {
    let s = sessions.get(id);
    if (!s) sessions.set(id, (s = {}));
    return s;
  };
  // Whether the session has a parent (a subagent's), and its title, from what opencode has said or by asking it once.
  const known = async (id) => {
    const s = state(id);
    if (s.parent === undefined) {
      try {
        const r = await client.session.get({ path: { id } });
        const info = r?.data ?? r;
        s.parent = info?.parentID ?? null;
        s.title = info?.title;
        s.dir = info?.directory;
      } catch {
        s.parent = null;
      }
    }
    return s;
  };
  const send = (what, id, extra = {}) => {
    const s = state(id);
    const body = JSON.stringify({ session_id: id, directory: s.dir ?? directory, title: s.title, turn: s.turn, ...extra });
    try {
      const child = spawn(AGENTPING, ["hook", "opencode", what], { stdio: ["pipe", "ignore", "ignore"], windowsHide: true });
      child.on("error", () => {});
      child.stdin.on("error", () => {});
      child.stdin.end(body);
      child.unref();
    } catch {}
  };
  return {
    event: async ({ event }) => {
      try {
        const p = event?.properties ?? {};
        switch (event?.type) {
          case "session.created":
          case "session.updated": {
            const i = p.info;
            if (i?.id) Object.assign(state(i.id), { parent: i.parentID ?? null, title: i.title, dir: i.directory });
            return;
          }
          case "message.updated": {
            const i = p.info;
            if (i?.role === "user" && i.sessionID) state(i.sessionID).turn = i.id;
            return;
          }
          case "session.status": {
            if (p.status?.type !== "busy" || !p.sessionID) return;
            const s = await known(p.sessionID);
            if (s.parent || s.busy) return;
            s.busy = true;
            s.stopped = false;
            send("start", p.sessionID);
            return;
          }
          case "session.error": {
            if (!p.sessionID) return;
            const s = await known(p.sessionID);
            if (s.parent) return;
            const name = p.error?.name ?? "";
            if (name === "MessageAbortedError") {
              s.stopped = true; // the person pressed Esc: they're there
            } else {
              s.stopped = true;
              send("failed", p.sessionID, { error: p.error?.data?.message || name || "error" });
            }
            return;
          }
          case "session.idle": {
            if (!p.sessionID) return;
            const s = await known(p.sessionID);
            if (s.parent) return;
            const was = s.busy;
            s.busy = false;
            if (s.stopped) {
              s.stopped = false;
              send("end", p.sessionID);
            } else if (was) {
              send("finished", p.sessionID);
            }
            return;
          }
          case "permission.asked": {
            const s = await known(p.sessionID);
            if (s.parent) return;
            send("needs_input", p.sessionID, { permission: p.permission, patterns: p.patterns ?? [], ask_id: p.id });
            return;
          }
          case "question.asked": {
            const s = await known(p.sessionID);
            if (s.parent) return;
            send("needs_input", p.sessionID, { question: p.questions?.[0]?.question ?? "", ask_id: p.id });
            return;
          }
          case "permission.replied":
          case "question.replied":
          case "question.rejected":
            if (p.sessionID) send("resolve", p.sessionID);
            return;
        }
      } catch {}
    },
  };
};
`
}

func installOpencode(exe string) (string, error) {
	if !opencodeInstalled() {
		return "- opencode not found, skipped", nil
	}
	path := opencodePluginPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	if b, err := os.ReadFile(path); err == nil && !bytes.HasPrefix(b, []byte(opencodePluginMark)) {
		return fmt.Sprintf("! opencode: %s is someone else's file, so it's left alone", path), nil
	}
	if err := writeFileAtomic(path, []byte(opencodePlugin(exe)), 0o644); err != nil {
		return "", err
	}
	return fmt.Sprintf("✓ opencode plugin written to %s (opencode loads it the next time it starts)", path), nil
}

func uninstallOpencode() (string, error) {
	path := opencodePluginPath()
	b, err := os.ReadFile(path)
	if err != nil || !bytes.HasPrefix(b, []byte(opencodePluginMark)) {
		return "- opencode: agentping's plugin wasn't there", nil
	}
	if err := os.Remove(path); err != nil {
		return "", err
	}
	return fmt.Sprintf("✓ opencode plugin removed from %s", filepath.Dir(path)), nil
}

func opencodeStatus() string {
	b, err := os.ReadFile(opencodePluginPath())
	switch {
	case err == nil && bytes.HasPrefix(b, []byte(opencodePluginMark)):
		if exe, err := installedExe(); err == nil && !bytes.Equal(b, []byte(opencodePlugin(exe))) {
			return "plugin from another agentping; run agentping install"
		}
		return "plugin installed"
	case !opencodeInstalled():
		return "not found"
	default:
		return "not installed (agentping install)"
	}
}

// opencodePluginExe is the program the installed plugin starts, for doctor.
func opencodePluginExe() string {
	b, err := os.ReadFile(opencodePluginPath())
	if err != nil {
		return ""
	}
	m := regexp.MustCompile(`(?m)^const AGENTPING = (".*");$`).FindSubmatch(b)
	var exe string
	if m == nil || json.Unmarshal(m[1], &exe) != nil {
		return ""
	}
	return exe
}

type opencodeHookInput struct {
	SessionID  string   `json:"session_id"`
	Directory  string   `json:"directory"`
	Title      string   `json:"title"`
	Turn       string   `json:"turn"`
	Error      string   `json:"error"`
	Permission string   `json:"permission"`
	Patterns   []string `json:"patterns"`
	Question   string   `json:"question"`
	AskID      string   `json:"ask_id"`
}

// opencodeDefaultTitle is the title opencode gives a session until it has named it.
var opencodeDefaultTitle = regexp.MustCompile(`^(New|Child) session - \d{4}-`)

func opencodeHook(cfg Config, arg string, input []byte, now time.Time) {
	var in opencodeHookInput
	if json.Unmarshal(input, &in) != nil || in.SessionID == "" || internalDir(in.Directory) {
		return
	}
	project := projectName(in.Directory)
	switch arg {
	case "start":
		resolvePending("opencode", in.SessionID)
		startHookTurn(hookTurn{Tool: "opencode", Session: in.SessionID, Project: project, Dir: in.Directory}, now)
	case "resolve":
		touchHookTurn("opencode", in.SessionID, now)
		resolvePending("opencode", in.SessionID)
	case "end":
		endHookTurn("opencode", in.SessionID)
	case "needs_input":
		waitHookTurn("opencode", in.SessionID, now)
		var s string
		if in.Question != "" {
			s = in.Question
		} else {
			s = "Allow " + cmpOr(in.Permission, "a tool")
			if len(in.Patterns) > 0 && in.Patterns[0] != "*" {
				s += ": " + strings.Join(in.Patterns, ", ")
			}
		}
		ev := opencodeEvent(cfg, in, "needs_input", project)
		ev.Summary = truncate(strings.Join(strings.Fields(s), " "), 200)
		ev.TurnID = "needs:" + in.Turn + ":" + cmpOr(in.AskID, fmt.Sprint(now.Unix()))
		sendHookEvent(cfg, ev)
	case "finished", "failed":
		started := endHookTurn("opencode", in.SessionID)
		ev := opencodeEvent(cfg, in, arg, project)
		if !started.IsZero() {
			d := int(now.Sub(started).Seconds())
			ev.DurationS = &d
		}
		ev.TurnID = in.Turn
		if ev.TurnID == "" && !started.IsZero() {
			ev.TurnID = started.UTC().Format(time.RFC3339Nano)
		}
		if arg == "failed" {
			ev.Summary = truncate(strings.Join(strings.Fields(in.Error), " "), 200)
			ev.TurnID = "failed:" + ev.TurnID
		} else if ev.DurationS != nil && *ev.DurationS < cfg.MinDurationS {
			return
		}
		sendHookEvent(cfg, ev)
	}
}

func opencodeEvent(cfg Config, in opencodeHookInput, typ, project string) *Event {
	ev := &Event{Tool: "opencode", Type: typ, SessionID: in.SessionID, Project: project}
	if !cfg.HideSessionLabel && !opencodeDefaultTitle.MatchString(in.Title) {
		ev.SessionLabel = cleanLabel(in.Title)
	}
	ev.App, ev.Tab = appName(), tabHint()
	return ev
}

// opencodeExport is `opencode export <id>`'s answer, the parts agentping reads.
type opencodeExport struct {
	Info struct {
		Title     string `json:"title"`
		Directory string `json:"directory"`
	} `json:"info"`
	Messages []struct {
		Info struct {
			ID   string `json:"id"`
			Role string `json:"role"`
			Time struct {
				Created int64 `json:"created"`
			} `json:"time"`
		} `json:"info"`
		Parts []struct {
			Type      string `json:"type"`
			Text      string `json:"text"`
			Synthetic bool   `json:"synthetic"`
			Ignored   bool   `json:"ignored"`
			Tool      string `json:"tool"`
			State     struct {
				Input json.RawMessage `json:"input"`
			} `json:"state"`
		} `json:"parts"`
	} `json:"messages"`
}

// opencodeMessages reads a session out of opencode, without its plugins (so ours doesn't see it).
func opencodeMessages(id string) []sessionMsg {
	if !strings.HasPrefix(id, "ses_") || strings.ContainsAny(id, " \t\n/\\") {
		return nil
	}
	path := sessionPath()
	opencode := findOpencode(path)
	if opencode == "" || (runtime.GOOS == "windows" && strings.EqualFold(filepath.Ext(opencode), ".cmd")) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := internalCommand(ctx, opencode, []string{"export", id, "--pure"}, path)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if cmd.Run() != nil {
		return nil
	}
	var ex opencodeExport
	if json.Unmarshal([]byte(jsonObject(stdout.String())), &ex) != nil {
		return nil
	}
	var out []sessionMsg
	for _, m := range ex.Messages {
		var texts []string
		for _, p := range m.Parts {
			switch {
			case p.Type == "text" && !p.Synthetic && !p.Ignored:
				texts = append(texts, p.Text)
			case p.Type == "tool" && p.Tool == "question" && m.Info.Role == "assistant":
				// A question to the person is work that was asked for, as with Claude Code's AskUserQuestion.
				texts = append(texts, "(asking the person) "+string(p.State.Input))
			}
		}
		text := strings.TrimSpace(strings.Join(texts, "\n"))
		if text == "" {
			continue
		}
		at := time.UnixMilli(m.Info.Time.Created)
		switch m.Info.Role {
		case "user":
			out = append(out, sessionMsg{who: "Person", text: text, at: at, turn: m.Info.ID})
		case "assistant":
			out = append(out, sessionMsg{who: "Assistant", text: text, at: at})
		}
	}
	return out
}

// askOpencode asks opencode through `opencode run`, as an agent of agentping's own that may use no tool, with the
// person's default model. The run saves a session, which is deleted afterwards.
func askOpencode(p aiPrompt, path string) (out, model, fail string) {
	opencode := findOpencode(path)
	if opencode == "" {
		return "", "", "not installed"
	}
	if runtime.GOOS == "windows" && strings.EqualFold(filepath.Ext(opencode), ".cmd") {
		return "", "", "only opencode.cmd here, which isn't run"
	}
	agent, _ := json.Marshal(map[string]any{"agent": map[string]any{"agentping": map[string]any{
		"description": "Agent Checklist's checklist", "mode": "primary", "permission": map[string]string{"*": "deny"},
		"prompt": p.system,
	}}})
	ctx, cancel := context.WithTimeout(context.Background(), checklistTimeout)
	defer cancel()
	cmd := internalCommand(ctx, opencode, []string{"run", "--pure", "--format", "json", "--agent", "agentping",
		"Answer with the JSON object only."}, path)
	cmd.Env = append(cmd.Env, "OPENCODE_CONFIG_CONTENT="+string(agent))
	cmd.Stdin = strings.NewReader(schemaPrompt(aiPrompt{schema: p.schema, input: p.input})) // opencode adds stdin to the message
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var text strings.Builder
	session, errMsg := "", ""
	eachLine(&stdout, func(line []byte) {
		var l struct {
			Type      string `json:"type"`
			SessionID string `json:"sessionID"`
			Part      struct {
				Text string `json:"text"`
			} `json:"part"`
			Error json.RawMessage `json:"error"`
		}
		if json.Unmarshal(line, &l) != nil {
			return
		}
		session = cmpOr(session, l.SessionID)
		switch l.Type {
		case "text":
			text.WriteString(l.Part.Text)
		case "error":
			errMsg = string(l.Error)
		}
	})
	if session != "" {
		del := internalCommand(context.Background(), opencode, []string{"session", "delete", session, "--pure"}, path)
		_ = del.Run()
	}
	switch {
	case ctx.Err() != nil:
		return "", "", "timed out after " + checklistTimeout.String()
	case errMsg != "":
		return "", "", "error" + firstLine(errMsg)
	case err != nil:
		return "", "", "exited: " + err.Error() + firstLine(stderr.String(), stdout.String())
	case strings.TrimSpace(text.String()) == "":
		return "", "", "empty answer"
	}
	return jsonObject(text.String()), opencodeModel(), ""
}

// opencodeModel is the model set in opencode's config, if any.
func opencodeModel() string {
	for _, name := range []string{"opencode.json", "opencode.jsonc", "config.json"} {
		b, err := os.ReadFile(filepath.Join(opencodeConfigDir(), name))
		if err != nil {
			continue
		}
		if m := regexp.MustCompile(`"model"\s*:\s*"([^"]+)"`).FindSubmatch(b); m != nil {
			return string(m[1])
		}
	}
	return ""
}
