package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Looking at a session resolves it (looked.go). The screen is faked through lookFront.

func fakeFront(t *testing.T, f *frontSession) {
	old := lookFront
	lookFront = func([]string) (frontSession, bool) { return *f, true }
	t.Cleanup(func() { lookFront = old })
}

func resolvedSessions(out []sent) []string {
	var ids []string
	for _, s := range out {
		if s.path == "/v1/sessions/resolve" {
			ids = append(ids, s.body)
		}
	}
	return ids
}

func TestLookedAtTabResolves(t *testing.T) {
	now := time.Now()
	w, out := testWatcher(t, now)
	recordShowing("a", showingRecord{Tool: "claude", Session: "s1", Bundle: "com.googlecode.iterm2", ITerm: "AB-1",
		Shown: now.Add(-time.Minute).Unix()})
	front := frontSession{idle: 2 * time.Second, bundle: "com.googlecode.iterm2", iterm: "AB-1"}
	fakeFront(t, &front)

	w.checkLooked(now)
	if len(*out) != 0 {
		t.Fatalf("one glance is not enough: %v", *out)
	}
	w.checkLooked(now.Add(5 * time.Second))
	if got := resolvedSessions(*out); len(got) != 1 || got[0] != `{"session_id":"s1","tool":"claude"}` {
		t.Fatalf("in front for two checks resolves the session, got %v", got)
	}
	if _, err := os.Stat(filepath.Join(showingDir(), "a.json")); !os.IsNotExist(err) {
		t.Fatal("and forgets the notification")
	}
}

func TestLookedNeedsInputSinceAlert(t *testing.T) {
	now := time.Now()
	w, out := testWatcher(t, now)
	recordShowing("a", showingRecord{Tool: "claude", Session: "s1", Bundle: "com.apple.Terminal", TTY: "/dev/ttys004",
		Shown: now.Add(-time.Minute).Unix()})
	// The tab is in front, but nobody has touched the keyboard or mouse since before the alert: they walked away.
	front := frontSession{idle: 5 * time.Minute, bundle: "com.apple.Terminal", tty: "/dev/ttys004"}
	fakeFront(t, &front)
	for i := range 3 {
		w.checkLooked(now.Add(time.Duration(i) * 5 * time.Second))
	}
	if len(*out) != 0 {
		t.Fatalf("a tab left in front doesn't count: %v", *out)
	}
	front.locked, front.idle = true, time.Second
	for i := range 3 {
		w.checkLooked(now.Add(time.Duration(i) * 5 * time.Second))
	}
	if len(*out) != 0 {
		t.Fatalf("nor does a locked screen: %v", *out)
	}
}

func TestLookedOtherTabOrGlance(t *testing.T) {
	now := time.Now()
	w, out := testWatcher(t, now)
	recordShowing("a", showingRecord{Tool: "codex", Session: "s2", Bundle: "com.googlecode.iterm2", ITerm: "AB-1",
		Shown: now.Add(-time.Minute).Unix()})
	front := frontSession{idle: time.Second, bundle: "com.googlecode.iterm2", iterm: "AB-1"}
	fakeFront(t, &front)
	w.checkLooked(now)
	front.iterm = "OTHER"
	w.checkLooked(now.Add(5 * time.Second))
	front.iterm = "AB-1"
	w.checkLooked(now.Add(10 * time.Second))
	if len(*out) != 0 {
		t.Fatalf("passing through the tab isn't looking at it: %v", *out)
	}
	w.checkLooked(now.Add(15 * time.Second))
	if len(resolvedSessions(*out)) != 1 {
		t.Fatalf("staying on it is: %v", *out)
	}
}

func TestLookedClickResolves(t *testing.T) {
	now := time.Now()
	w, out := testWatcher(t, now)
	fakeFront(t, &frontSession{})
	// The Claude desktop app: no tab to match, but a click on its notification counts.
	recordShowing("a", showingRecord{Tool: "claude", Session: "s3", Bundle: "com.anthropic.claudefordesktop",
		Shown: now.Unix()})
	w.checkLooked(now)
	if len(*out) != 0 {
		t.Fatalf("nothing to go on yet: %v", *out)
	}
	os.WriteFile(clickedPath("a"), nil, 0o600)
	w.checkLooked(now)
	if got := resolvedSessions(*out); len(got) != 1 {
		t.Fatalf("a click resolves the session, got %v", *out)
	}
}

func TestLookedForgetsOldNotifications(t *testing.T) {
	now := time.Now()
	w, out := testWatcher(t, now)
	fakeFront(t, &frontSession{idle: time.Second, bundle: "com.apple.Terminal", tty: "/dev/ttys001"})
	recordShowing("a", showingRecord{Tool: "claude", Session: "s4", Bundle: "com.apple.Terminal", TTY: "/dev/ttys001",
		Shown: now.Add(-25 * time.Hour).Unix()})
	w.checkLooked(now)
	w.checkLooked(now.Add(5 * time.Second))
	if len(*out) != 0 {
		t.Fatalf("looking at a day-old notification's tab doesn't resolve it: %v", *out)
	}
	if _, err := os.Stat(filepath.Join(showingDir(), "a.json")); err != nil {
		t.Fatal("its record stays, so archiving the alert can still remove it")
	}
	w.checkLooked(now.Add(8 * 24 * time.Hour))
	if _, err := os.Stat(filepath.Join(showingDir(), "a.json")); !os.IsNotExist(err) {
		t.Fatal("after a week its record is gone")
	}
}

// Archiving an alert anywhere removes its notification here (checkCleared). The server is faked through askCleared.
func fakeCleared(t *testing.T, answer func([]clearedQuery) []clearedSession) *int {
	asked := 0
	old := askCleared
	askCleared = func(_ Config, q []clearedQuery) []clearedSession {
		asked++
		return answer(q)
	}
	t.Cleanup(func() { askCleared = old })
	return &asked
}

func showing(id string) bool {
	_, err := os.Stat(filepath.Join(showingDir(), id+".json"))
	return err == nil
}

func TestClearedRemovesNotification(t *testing.T) {
	now := time.Now()
	w, out := testWatcher(t, now)
	fakeCleared(t, func(q []clearedQuery) []clearedSession {
		return []clearedSession{{clearedQuery{"claude", "gone"}, now.Unix()}}
	})
	recordShowing("a", showingRecord{Tool: "claude", Session: "gone", Shown: now.Add(-time.Minute).Unix()})
	recordShowing("b", showingRecord{Tool: "claude", Session: "open", Shown: now.Add(-time.Minute).Unix()})
	recordShowing("c", showingRecord{Tool: "codex", Session: "gone", Shown: now.Add(-time.Minute).Unix()})
	w.checkCleared(now)
	if showing("a") {
		t.Fatal("an archived alert's notification goes")
	}
	if !showing("b") || !showing("c") {
		t.Fatal("others stay, including another tool's session of the same name")
	}
	if len(*out) != 0 {
		t.Fatalf("archiving isn't the user coming back to the session, so nothing is resolved: %v", *out)
	}
}

// The real askCleared reads what the Worker's /v1/sessions/cleared sends (services/api/test/phase1.mjs checks that end).
func TestAskClearedReadsTheReply(t *testing.T) {
	t.Setenv("AGENTPING_HOME", t.TempDir())
	t.Setenv("AGENTPING_TOKEN", "pb_m_test")
	var path, auth, body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		path, auth, body = r.URL.Path, r.Header.Get("Authorization"), string(b)
		w.Write([]byte(`{"cleared":[{"tool":"claude","session_id":"s1","archived_s":1793970492}]}`))
	}))
	defer srv.Close()

	got := askCleared(Config{URL: srv.URL}, []clearedQuery{{"claude", "s1"}})
	if len(got) != 1 || got[0].clearedQuery != (clearedQuery{"claude", "s1"}) || got[0].ArchivedS != 1793970492 {
		t.Fatalf("reply: %+v", got)
	}
	if want := `{"sessions":[{"tool":"claude","session_id":"s1"}]}`; path != "/v1/sessions/cleared" || auth != "Bearer pb_m_test" || body != want {
		t.Fatalf("request: %s %s %s", path, auth, body)
	}
}

func TestClearedKeepsNewerNotification(t *testing.T) {
	now := time.Now()
	w, _ := testWatcher(t, now)
	fakeCleared(t, func(q []clearedQuery) []clearedSession {
		return []clearedSession{{clearedQuery{"claude", "s"}, now.Add(-time.Minute).Unix()}}
	})
	recordShowing("a", showingRecord{Tool: "claude", Session: "s", Shown: now.Unix()})
	w.checkCleared(now)
	if !showing("a") {
		t.Fatal("a notification newer than the archive is for an alert the server hasn't got yet")
	}
}

func TestClearedAsksOnlyWhileShowing(t *testing.T) {
	now := time.Now()
	w, _ := testWatcher(t, now)
	asked := fakeCleared(t, func([]clearedQuery) []clearedSession { return nil })

	w.checkCleared(now)
	if *asked != 0 {
		t.Fatal("nothing showing, nothing to ask")
	}
	recordShowing("a", showingRecord{Tool: "claude", Session: "s", Shown: now.Unix()})
	w.checkCleared(now)
	w.checkCleared(now.Add(5 * time.Second))
	if *asked != 1 {
		t.Fatalf("not at every poll: asked %d times", *asked)
	}
	w.checkCleared(now.Add(clearedPollRecent))
	if *asked != 2 {
		t.Fatalf("again after the interval: asked %d times", *asked)
	}

	// A notification left for hours is asked about less often.
	later := now.Add(2 * time.Hour)
	w.checkCleared(later)
	w.checkCleared(later.Add(clearedPollRecent))
	if *asked != 3 {
		t.Fatalf("old notifications wait longer: asked %d times", *asked)
	}
	w.checkCleared(later.Add(clearedPollOld))
	if *asked != 4 {
		t.Fatalf("but are still asked about: asked %d times", *asked)
	}
}
