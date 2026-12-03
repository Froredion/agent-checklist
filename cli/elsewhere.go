package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Alerts from the account's other computers show on this one too (docs/PLAN.md §4.4). A computer's own notifications
// never leave it, so a session that finished on another computer used to reach the phones and nothing else.
// agentping watch asks the server for the other computers' alerts sent since it last asked, shows each one, and takes
// it away again once it's handled or archived anywhere. On unless `agentping config set other-computers off`, and only
// while notifications on this computer are on at all.

type elsewhereAlert struct {
	ID           string `json:"id"`
	Type         string `json:"type"`
	Tool         string `json:"tool"`
	Machine      string `json:"machine"`
	Project      string `json:"project"`
	SessionLabel string `json:"session_label"`
	SessionNote  string `json:"session_note"`
	Summary      string `json:"summary"`
	DurationS    *int   `json:"duration_s"`
	App          string `json:"app"`
	Link         string `json:"link"`
}

type elsewhereAnswer struct {
	Cursor string           `json:"cursor"`
	Alerts []elsewhereAlert `json:"alerts"`
	Gone   []string         `json:"gone"`
	PollS  int              `json:"poll_s"`
}

// elsewhereState is kept in elsewhere.json, so a restarted watcher (an update) neither shows an alert twice nor
// forgets one it has to take away.
type elsewhereState struct {
	Cursor string           `json:"cursor,omitempty"` // the server's, handed back as it came
	Shown  map[string]int64 `json:"shown,omitempty"`  // event id → when it was shown, unix seconds
}

const (
	elsewherePollDefault = 15 * time.Second
	elsewherePollMax     = time.Hour
	elsewhereMaxAsked    = 100
	// The Agent Checklist desktop app: a click on an alert with no link of its own brings its list forward.
	agentPingAppBundle = "com.agentping.desktop"
)

func elsewherePath() string { return filepath.Join(configDir(), "elsewhere.json") }

func loadElsewhere() elsewhereState {
	var st elsewhereState
	if b, err := os.ReadFile(elsewherePath()); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	if st.Shown == nil {
		st.Shown = map[string]int64{}
	}
	return st
}

func saveElsewhere(st elsewhereState) {
	b, _ := json.Marshal(st)
	if os.MkdirAll(configDir(), 0o700) == nil {
		_ = writeFileAtomic(elsewherePath(), b, 0o600)
	}
}

// askElsewhere asks the server. A variable so tests can answer for it.
var askElsewhere = func(cfg Config, cursor string, shown []string) (elsewhereAnswer, bool) {
	var out elsewhereAnswer
	body := map[string]any{"shown": shown}
	if cursor != "" {
		body["since"] = cursor
	}
	status, err := post(cfg, loadToken(cfg), "/v1/alerts/elsewhere", body, &out)
	return out, err == nil && status == 200
}

// Variables so tests can watch what shows instead of putting real notifications on the screen.
var (
	showElsewhere   = showDesktop
	removeElsewhere = removeDesktop
)

// elsewhereID is the notification's id: one per alert. A session's newer alert makes the server call the older one
// gone, so each session still shows one at a time.
func elsewhereID(event string) string { return "agentping-else-" + event }

// newElsewhereAlert words the alert the way the phone's push does (services/api/src/events.ts), computer's name
// included: it isn't this one.
func newElsewhereAlert(cfg Config, a elsewhereAlert) desktopAlert {
	machine := a.Machine
	if machine == "" {
		machine = "Another computer"
	}
	var title string
	switch a.Type {
	case "needs_input":
		title = "⏳ " + machine + " needs you"
	case "failed":
		title = "❌ " + machine + " failed"
	default:
		title = "✅ " + machine + " finished"
	}
	tool := toolNames[a.Tool]
	if tool == "" {
		tool = a.Tool
	}
	if a.App != "" {
		tool += " in " + a.App
	}
	sub := tool
	if a.Project != "" {
		sub = a.Project + " · " + tool
	}
	var lines []string
	if a.SessionLabel != "" {
		lines = append(lines, a.SessionLabel)
	}
	if a.SessionNote != "" {
		lines = append(lines, "📝 "+a.SessionNote)
	}
	if a.Summary != "" {
		lines = append(lines, a.Summary)
	}
	if a.DurationS != nil && a.Type != "needs_input" {
		lines = append(lines, "Took "+formatDuration(*a.DurationS))
	}
	d := desktopAlert{ID: elsewhereID(a.ID), Title: title, Subtitle: sub, Body: strings.Join(lines, "\n")}
	// Only a web address opens from here: claude:// and other app links point into the other computer.
	if (strings.HasPrefix(a.Link, "https://") || strings.HasPrefix(a.Link, "http://")) && validSessionLink(a.Link) {
		d.Link = appLink(cfg, a.Link)
	} else {
		d.Bundle = agentPingAppBundle
	}
	return d
}

// forgetElsewhere takes away what's showing and starts over: the setting was turned off. Turning it on again begins
// from then, with no backlog.
func (w *watcher) forgetElsewhere() {
	if _, err := os.Stat(elsewherePath()); err != nil {
		return
	}
	for id := range loadElsewhere().Shown {
		removeElsewhere(elsewhereID(id))
	}
	_ = os.Remove(elsewherePath())
	w.elsewhereAt = time.Time{}
}

// checkElsewhere shows the other computers' new alerts and removes the ones no longer open. Called on every watcher
// poll; it asks the server as often as the server's last answer said.
func (w *watcher) checkElsewhere(now time.Time) {
	wait := w.elsewherePoll
	if wait == 0 {
		wait = elsewherePollDefault
	}
	if w.liveUp() { // the server says when there's something new (live.go)
		wait = max(wait, liveElsewhereEvery)
	}
	if now.Sub(w.elsewhereAt) < wait {
		return
	}
	w.elsewhereAt = now

	st := loadElsewhere()
	for id, at := range st.Shown {
		if now.Sub(time.Unix(at, 0)) > showingMaxAge {
			removeElsewhere(elsewhereID(id))
			delete(st.Shown, id)
		}
	}
	asked := make([]string, 0, len(st.Shown))
	for id := range st.Shown {
		asked = append(asked, id)
	}
	slices.SortFunc(asked, func(a, b string) int { return int(st.Shown[b] - st.Shown[a]) })
	asked = asked[:min(len(asked), elsewhereMaxAsked)]

	ans, ok := askElsewhere(w.cfg, st.Cursor, asked)
	if !ok {
		return // the same question again at the next check
	}
	w.elsewherePoll = min(max(time.Duration(ans.PollS)*time.Second, 5*time.Second), elsewherePollMax)
	for _, id := range ans.Gone {
		if _, shown := st.Shown[id]; shown {
			removeElsewhere(elsewhereID(id))
			delete(st.Shown, id)
		}
	}
	for _, a := range ans.Alerts {
		if _, shown := st.Shown[a.ID]; shown || a.ID == "" {
			continue // the cursor overlaps a few seconds
		}
		st.Shown[a.ID] = now.Unix()
		showElsewhere(newElsewhereAlert(w.cfg, a))
	}
	if ans.Cursor != "" {
		st.Cursor = ans.Cursor
	}
	saveElsewhere(st)
}
