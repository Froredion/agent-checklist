package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Session links the server takes: any http(s) address or app scheme, except ones that run code or read local data,
// with nothing that could break out of an HTML attribute (migration 20261104020000_custom_session_links.sql).
var sessionLinkPattern = regexp.MustCompile("^[a-z][a-z0-9+.-]{0,31}://[^\\s\\x00-\\x1f\\x7f\"<>\\\\`]+$")

var refusedSchemes = map[string]bool{"javascript": true, "vbscript": true, "data": true, "file": true, "blob": true,
	"about": true}

func validSessionLink(link string) bool {
	scheme, _, _ := strings.Cut(link, ":")
	return len(link) <= 500 && sessionLinkPattern.MatchString(link) && !refusedSchemes[scheme]
}

// sessionLinkEnv lets whatever started a session say where it opens, so a viewer, wrapper or phone app needs nothing
// in config.json and Agent Checklist needs to know nothing about it. It takes the same placeholders as a template.
const sessionLinkEnv = "AGENTPING_SESSION_LINK"

// sessionLinkTools are the tools a template can be set for: what Event.Tool says.
var sessionLinkTools = map[string]bool{"claude": true, "codex": true, "gemini": true, "opencode": true, "cursor": true,
	"cmd": true}

// expandSessionLink fills a session-link template for one session. Values are escaped, so a project name can't
// change where the link goes.
func expandSessionLink(tmpl string, ev *Event) string {
	return strings.NewReplacer(
		"{session_id}", url.PathEscape(ev.SessionID),
		"{project}", url.PathEscape(ev.Project),
		"{tool}", url.PathEscape(ev.Tool),
	).Replace(tmpl)
}

// checkSessionLinkTemplate says what's wrong with a template before it's saved, so alerts don't quietly lose it. A
// template without {session_id} is fine: it's a fixed address, for setups with one page and no address per session.
func checkSessionLinkTemplate(tmpl string) error {
	sample := expandSessionLink(tmpl, &Event{Tool: "claude", SessionID: "8f2c1d0e-0000-4000-8000-000000000000",
		Project: "my-project"})
	if !validSessionLink(sample) {
		return fmt.Errorf("%q isn't a link alerts can carry: use http(s):// or an app's own scheme (lower case), "+
			"with no spaces, quotes or <>", tmpl)
	}
	return nil
}

// sessionLinkFrom is the template's link for this alert, or "" if it can't make one: an alert with no session (from
// agentping run) can't fill {session_id}, and a bad template shouldn't cost the alert.
func sessionLinkFrom(tmpl string, ev *Event) string {
	if tmpl == "" || (ev.SessionID == "" && strings.Contains(tmpl, "{session_id}")) {
		return ""
	}
	if link := expandSessionLink(tmpl, ev); validSessionLink(link) {
		return link
	}
	return ""
}

// liveRemoteLink is a link to a session that can be reached from anywhere right now: Remote Control or cloud
// (claudeSessionLink). Being on it was chosen for this session, so it beats a template set for the whole computer.
// The Claude desktop app's link doesn't count, since it only opens on this computer.
func liveRemoteLink(link string) bool {
	return strings.HasPrefix(link, "https://claude.ai/code/session_")
}

// claudeSessionFile is what a running Claude Code says about itself in <config dir>/sessions/<pid>.json. The desktop
// app's Remote Control switch doesn't set CLAUDE_CODE_BRIDGE_SESSION_ID, so this is the only place a hook, or agentping
// watch, can learn the session's address. A crash can leave an old file behind, so the most recently updated one counts.
func claudeSessionFile(sessionID string) (remoteLink, desktopLink string) {
	if sessionID == "" {
		return "", ""
	}
	dir := filepath.Join(filepath.Dir(claudeSettingsPath()), "sessions")
	files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	var newest int64 = -1
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var s struct {
			SessionID       string `json:"sessionId"`
			BridgeSessionID string `json:"bridgeSessionId"`
			HostSessionID   string `json:"hostSessionId"`
			Entrypoint      string `json:"entrypoint"`
			UpdatedAt       int64  `json:"updatedAt"`
		}
		if json.Unmarshal(b, &s) != nil || s.SessionID != sessionID || s.UpdatedAt <= newest {
			continue
		}
		newest, remoteLink, desktopLink = s.UpdatedAt, "", ""
		if m := remoteSessionID.FindStringSubmatch(s.BridgeSessionID); m != nil {
			remoteLink = "https://claude.ai/code/session_" + m[2]
		}
		if strings.Contains(s.Entrypoint, "desktop") {
			desktopLink = desktopAppLink(s.HostSessionID)
		}
	}
	return remoteLink, desktopLink
}

// withSessionLink decides where an alert opens. In order: the link whatever started the session passed, the session's
// live remote link, this tool's template, the computer's template, and whatever the hook found (the desktop app's).
// A desktop-app session on Remote Control keeps its own link for this computer's notification, which opens the app.
//
// agentping watch runs as a service without the session's environment, so an alert only it catches skips the first.
func withSessionLink(cfg Config, ev *Event) {
	if link := sessionLinkFrom(os.Getenv(sessionLinkEnv), ev); link != "" {
		ev.Link = link
		return
	}
	if liveRemoteLink(ev.Link) {
		return
	}
	if ev.Tool == "claude" {
		if remote, desktop := claudeSessionFile(ev.SessionID); remote != "" {
			ev.Link, ev.LocalLink = remote, desktop
			return
		}
	}
	tmpl := cfg.SessionLinks[ev.Tool]
	if tmpl == "" {
		tmpl = cfg.SessionLink
	}
	if link := sessionLinkFrom(tmpl, ev); link != "" {
		ev.Link = link
	}
}
