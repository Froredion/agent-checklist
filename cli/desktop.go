package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Notifications on this computer (docs/PLAN.md §4.4): every alert the hooks or agentping watch send also shows here,
// says which app the session runs in, and a click brings that session back. Each platform has its own file:
// desktop_darwin.go (the Agent Ping notifier app), desktop_windows.go (toasts), desktop_other.go (notify-send).

// desktopAlert is one notification, with what a click needs to find the session again. Only the CLI and the
// notifier see it; none of the local fields go to the server.
type desktopAlert struct {
	ID       string `json:"id"` // one per session: a new alert replaces the session's last
	Title    string `json:"title"`
	Subtitle string `json:"subtitle,omitempty"`
	Body     string `json:"body,omitempty"`
	Bundle   string `json:"bundle,omitempty"` // macOS bundle id of the app the session runs in
	Link     string `json:"link,omitempty"`
	ITerm    string `json:"iterm,omitempty"` // iTerm session unique id
	TTY      string `json:"tty,omitempty"`   // /dev/ttys004
	Tmux     string `json:"tmux,omitempty"`  // tmux pane id
	Window   uint64 `json:"window,omitempty"`
	Exe      string `json:"exe,omitempty"`     // Windows: the program that owns Window, for its icon
	Clicked  string `json:"clicked,omitempty"` // macOS: the file the notifier creates when it's clicked (looked.go)
}

var toolNames = map[string]string{"claude": "Claude Code", "codex": "Codex", "gemini": "Gemini CLI", "opencode": "opencode",
	"cursor": "Cursor", "cmd": "Command"}

// desktopAllowed: tests run with AGENTPING_HOME and get no desktop notifications unless they ask for them.
func desktopAllowed() bool {
	return os.Getenv("AGENTPING_HOME") == "" || os.Getenv("AGENTPING_DESKTOP") == "1"
}

// desktopEnabled: on unless turned off.
func desktopEnabled(cfg Config) bool {
	return !cfg.NoDesktopNotifications && desktopAllowed()
}

// newDesktopAlert words an alert the way the phone's push does (services/api/src/events.ts), without the
// computer's name: it's this one.
func newDesktopAlert(ev *Event) desktopAlert {
	name := ev.Project
	if name == "" {
		name = toolNames[ev.Tool]
	}
	var title string
	switch ev.Type {
	case "needs_input":
		title = "⏳ " + name + " needs you"
	case "failed":
		title = "❌ " + name + " failed"
	default:
		title = "✅ " + name + " finished"
	}
	tool := toolNames[ev.Tool]
	if tool == "" {
		tool = ev.Tool
	}
	sub := tool
	if ev.App != "" {
		sub += " in " + ev.App
	}
	if ev.Tab != "" {
		sub += " (" + ev.Tab + ")"
	}
	var lines []string
	if ev.SessionLabel != "" {
		lines = append(lines, ev.SessionLabel)
	}
	if ev.Summary != "" {
		lines = append(lines, ev.Summary)
	}
	if ev.DurationS != nil && ev.Type != "needs_input" {
		lines = append(lines, "Took "+formatDuration(*ev.DurationS))
	}
	link := ev.Link
	if ev.LocalLink != "" {
		link = ev.LocalLink
	}
	return desktopAlert{ID: desktopID(ev.Tool, ev.SessionID), Title: title, Subtitle: sub,
		Body: strings.Join(lines, "\n"), Link: link}
}

func desktopID(tool, session string) string {
	if session == "" {
		return fmt.Sprintf("agentping-%d", time.Now().UnixNano())
	}
	sum := sha256.Sum256([]byte(tool + "\n" + session))
	return "agentping-" + hex.EncodeToString(sum[:8])
}

func formatDuration(s int) string {
	switch {
	case s < 60:
		return fmt.Sprintf("%ds", s)
	case s < 3600:
		return fmt.Sprintf("%dm %ds", s/60, s%60)
	default:
		return fmt.Sprintf("%dh %dm", s/3600, s/60%60)
	}
}

// notifyDesktop shows ev here, once: the hook and agentping watch report the same turn with the same ids, and only
// the first shows. where says how to get back to the session; the watcher doesn't know, so it passes nil.
func notifyDesktop(cfg Config, ev *Event, where *sessionPlace) {
	if !desktopEnabled(cfg) || skipFinished(ev) || !firstShowing(ev) {
		return
	}
	a := newDesktopAlert(ev)
	if where != nil {
		a.Bundle, a.ITerm, a.TTY, a.Tmux, a.Window, a.Exe = where.bundle, where.iterm, where.tty, where.tmux,
			where.window, where.exe
	} else {
		// agentping watch knows the app by name only; that's enough for its icon and to bring it forward.
		for bundle, name := range bundleApps {
			if name == ev.App && !strings.HasPrefix(bundle, "io.") {
				a.Bundle = bundle
			}
		}
	}
	// A session in a terminal or an app is brought forward itself; only a link the click would open goes to an app.
	if a.Bundle == "" {
		a.Link = appLink(cfg, a.Link)
	}
	if ev.SessionID != "" {
		recordShowing(a.ID, showingRecord{Tool: ev.Tool, Session: ev.SessionID, Bundle: a.Bundle, ITerm: a.ITerm,
			TTY: a.TTY, Tmux: a.Tmux, Shown: time.Now().Unix()})
		a.Clicked = clickedPath(a.ID)
	}
	showDesktop(a)
}

// skipFinished: the user turned off "finished" alerts in the app, and this is one from a session. `agentping run` and
// `agentping test` (tool cmd) are the user asking for that one alert, as on the server.
func skipFinished(ev *Event) bool {
	if ev.Type != "finished" || ev.Tool == "cmd" {
		return false
	}
	_, err := os.Stat(finishedOffPath())
	return err == nil
}

func finishedOffPath() string { return filepath.Join(configDir(), "finished-off") }

// rememberFinishedOff keeps what the server last said about the setting. The notification shows before the alert is
// sent, so a change in the app takes effect here from the alert after next.
func rememberFinishedOff(off bool) {
	if off {
		_ = os.WriteFile(finishedOffPath(), nil, 0o600)
	} else {
		_ = os.Remove(finishedOffPath())
	}
}

// clearDesktop takes a session's notification away once the user is back at it.
func clearDesktop(_ Config, tool, session string) {
	// Not desktopEnabled: one shown before the user turned them off still has to go.
	if desktopAllowed() && session != "" {
		removeDesktop(desktopID(tool, session))
		forgetShowing(desktopID(tool, session))
	}
}

// firstShowing claims a turn's notification with a file only one process can create. Claims are kept a day.
func firstShowing(ev *Event) bool {
	if ev.SessionID == "" || ev.TurnID == "" {
		return true
	}
	dir := filepath.Join(configDir(), "shown")
	if os.MkdirAll(dir, 0o700) != nil {
		return true
	}
	sum := sha256.Sum256([]byte(ev.Tool + "\n" + ev.SessionID + "\n" + ev.Type + "\n" + ev.TurnID))
	f, err := os.OpenFile(filepath.Join(dir, hex.EncodeToString(sum[:12])), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return !os.IsExist(err)
	}
	f.Close()
	if entries, err := os.ReadDir(dir); err == nil && len(entries) > 200 {
		for _, e := range entries {
			if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > 24*time.Hour {
				_ = os.Remove(filepath.Join(dir, e.Name()))
			}
		}
	}
	return true
}

func startDetached(cmd *exec.Cmd) {
	detach(cmd)
	if cmd.Start() == nil {
		reapLater(cmd)
	}
}

// reapLater waits for a started child in the background instead of releasing it. Release doesn't reap on Unix, so in
// a long-lived process (agentping watch) every notification, flush or osascript it started stayed a zombie until the
// watcher exited: 152 in two and a half hours on a Mac. In a short-lived hook the goroutine just dies with the process.
func reapLater(cmd *exec.Cmd) {
	go func() { _ = cmd.Wait() }()
}
