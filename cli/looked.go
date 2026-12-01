package main

import (
	"cmp"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Looking at a session on the computer handles its alert (docs/PLAN.md §3): a notification nobody types back into
// otherwise stays on the phone and the computer for good. While a notification shows here, its session has a record
// in showing/. agentping watch resolves the session when its notification is clicked (the notifier leaves a .clicked
// file) or, on macOS, when its tab is in front for two checks in a row and the keyboard or mouse was used since the
// alert came in, so a tab left in front by someone who walked away doesn't count.

type showingRecord struct {
	Tool    string `json:"tool"`
	Session string `json:"session"`
	Bundle  string `json:"bundle,omitempty"`
	ITerm   string `json:"iterm,omitempty"`
	TTY     string `json:"tty,omitempty"`
	Tmux    string `json:"tmux,omitempty"`
	Shown   int64  `json:"shown"` // unix seconds
}

const (
	// A record lives as long as its notification might: Notification Center keeps them until something removes them,
	// and archived alerts are deleted after 7 days.
	showingMaxAge = 7 * 24 * time.Hour
	lookedMaxAge  = 24 * time.Hour // past this a tab in front no longer counts: its tty may belong to something else
)

func showingDir() string { return filepath.Join(configDir(), "showing") }

func clickedPath(id string) string { return filepath.Join(showingDir(), id+".clicked") }

func recordShowing(id string, r showingRecord) {
	if r.Session == "" || os.MkdirAll(showingDir(), 0o700) != nil {
		return
	}
	b, _ := json.Marshal(r)
	_ = os.Remove(clickedPath(id))
	_ = writeFileAtomic(filepath.Join(showingDir(), id+".json"), b, 0o600)
}

func forgetShowing(id string) {
	_ = os.Remove(filepath.Join(showingDir(), id+".json"))
	_ = os.Remove(clickedPath(id))
}

// frontSession is what's in front on this computer right now, as far as matching a session goes.
type frontSession struct {
	idle   time.Duration // since the last keyboard or mouse input
	bundle string        // the frontmost app
	iterm  string        // its current session, when it's iTerm
	tty    string        // its selected tab's tty, when it's Terminal
	locked bool
}

// lookFront reports what's in front, asking about iTerm or Terminal's tab only when one of `bundles` is frontmost.
// ok is false where it can't tell (not macOS). A variable so tests can stand in for the screen.
var lookFront = frontNow

// showingRecords reads what's showing, dropping records that are unreadable or too old.
func showingRecords(now time.Time) map[string]showingRecord {
	entries, err := os.ReadDir(showingDir())
	if err != nil {
		return nil
	}
	records := map[string]showingRecord{}
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok {
			continue
		}
		var r showingRecord
		b, err := os.ReadFile(filepath.Join(showingDir(), e.Name()))
		if err != nil || json.Unmarshal(b, &r) != nil || r.Session == "" {
			_ = os.Remove(filepath.Join(showingDir(), e.Name()))
			continue
		}
		if now.Sub(time.Unix(r.Shown, 0)) > showingMaxAge {
			forgetShowing(id)
			continue
		}
		records[id] = r
	}
	return records
}

// checkLooked resolves the sessions the user has looked at since their alert. Called on every watcher poll.
func (w *watcher) checkLooked(now time.Time) {
	records := showingRecords(now)
	for id, r := range records {
		if _, err := os.Stat(clickedPath(id)); err == nil {
			w.resolve(r.Tool, r.Session)
			forgetShowing(id)
			delete(records, id)
		} else if now.Sub(time.Unix(r.Shown, 0)) > lookedMaxAge {
			delete(records, id)
		}
	}

	// Only sessions whose tab can be told apart from the app's others, and only when there's been input since.
	var bundles []string
	for _, r := range records {
		if r.Bundle != "" && (r.ITerm != "" || r.TTY != "" || r.Tmux != "") {
			bundles = append(bundles, r.Bundle)
		}
	}
	looking := map[string]int{}
	if len(bundles) > 0 {
		if front, ok := lookFront(bundles); ok && !front.locked {
			for id, r := range records {
				if now.Sub(time.Unix(r.Shown, 0)) > front.idle && inFront(r, front) {
					looking[id] = w.looking[id] + 1
				}
			}
		}
	}
	w.looking = looking
	for id, n := range looking {
		if n >= 2 {
			r := records[id]
			w.resolve(r.Tool, r.Session)
			forgetShowing(id)
			delete(w.looking, id)
		}
	}
}

// How often to ask the server whether showing notifications were archived on another device, or in the desktop app.
// Only while one is showing. Most never get touched and could sit for days, so old ones are asked about less often.
const (
	clearedPollRecent = 15 * time.Second
	clearedPollOld    = 2 * time.Minute
	clearedRecentAge  = time.Hour
	clearedMaxAsked   = 100
)

type clearedQuery struct {
	Tool    string `json:"tool"`
	Session string `json:"session_id"`
}

type clearedSession struct {
	clearedQuery
	ArchivedS int64 `json:"archived_s"`
}

// askCleared asks the server which of these sessions were archived. A variable so tests can answer for it.
var askCleared = func(cfg Config, sessions []clearedQuery) []clearedSession {
	var out struct {
		Cleared []clearedSession `json:"cleared"`
	}
	status, err := post(cfg, loadToken(cfg), "/v1/sessions/cleared", map[string]any{"sessions": sessions}, &out)
	if err != nil || status != 200 {
		return nil // try again at the next check
	}
	return out.Cleared
}

// checkCleared removes the notifications of alerts archived anywhere: "Clear all" on a phone or in the desktop app
// never reaches this computer otherwise. Only an archive newer than the notification counts; an older one means the
// notification is for an alert the server hasn't got yet (it shows here first).
func (w *watcher) checkCleared(now time.Time) {
	records := showingRecords(now)
	if len(records) == 0 {
		return
	}
	var newest int64
	shown := make([]showingRecord, 0, len(records))
	for _, r := range records {
		newest = max(newest, r.Shown)
		shown = append(shown, r)
	}
	wait := clearedPollOld
	if now.Sub(time.Unix(newest, 0)) < clearedRecentAge {
		wait = clearedPollRecent
	}
	if w.liveUp() { // the server says when alerts were archived (live.go)
		wait = liveClearedEvery
	}
	if now.Sub(w.clearedAt) < wait {
		return
	}
	w.clearedAt = now

	slices.SortFunc(shown, func(a, b showingRecord) int { return cmp.Compare(b.Shown, a.Shown) })
	asked := make([]clearedQuery, 0, min(len(shown), clearedMaxAsked))
	for _, r := range shown[:min(len(shown), clearedMaxAsked)] {
		asked = append(asked, clearedQuery{Tool: r.Tool, Session: r.Session})
	}
	archived := map[clearedQuery]int64{}
	for _, c := range askCleared(w.cfg, asked) {
		archived[c.clearedQuery] = c.ArchivedS
	}
	for id, r := range records {
		at, ok := archived[clearedQuery{Tool: r.Tool, Session: r.Session}]
		if !ok || at < r.Shown {
			continue
		}
		clearDesktop(w.cfg, r.Tool, r.Session)
		forgetShowing(id)
		delete(w.looking, id)
	}
}

// inFront: the session's own tab is the one in front. In tmux, its pane must also be the active one.
func inFront(r showingRecord, f frontSession) bool {
	if r.Bundle == "" || r.Bundle != f.bundle {
		return false
	}
	if r.Tmux != "" {
		return tmuxPaneActive(r.Tmux)
	}
	if r.ITerm != "" {
		return r.ITerm == f.iterm
	}
	return r.TTY != "" && r.TTY == f.tty
}
