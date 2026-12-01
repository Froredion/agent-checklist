package main

import "testing"

func TestNewDesktopAlert(t *testing.T) {
	d := 95
	a := newDesktopAlert(&Event{Tool: "claude", Type: "finished", Project: "agentping", SessionID: "s1",
		SessionLabel: "Fix the hook", App: "iTerm", Tab: "window 1, tab 2", DurationS: &d})
	if a.Title != "✅ agentping finished" || a.Subtitle != "Claude Code in iTerm (window 1, tab 2)" ||
		a.Body != "Fix the hook\nTook 1m 35s" {
		t.Fatalf("got %+v", a)
	}
	n := newDesktopAlert(&Event{Tool: "codex", Type: "needs_input", Project: "api", SessionID: "s1",
		Summary: "Allow Bash: rm -rf build", DurationS: &d})
	if n.Title != "⏳ api needs you" || n.Subtitle != "Codex" || n.Body != "Allow Bash: rm -rf build" {
		t.Fatalf("got %+v", n)
	}
	// One notification per session, so a new alert replaces the last.
	if a.ID == "" || a.ID != desktopID("claude", "s1") || a.ID == n.ID {
		t.Fatalf("ids %q %q", a.ID, n.ID)
	}
}

func TestFirstShowing(t *testing.T) {
	t.Setenv("AGENTPING_HOME", t.TempDir())
	ev := &Event{Tool: "claude", Type: "finished", SessionID: "s1", TurnID: "t1"}
	if !firstShowing(ev) {
		t.Fatal("first showing refused")
	}
	// agentping watch reports the turn the hook already did.
	if firstShowing(ev) {
		t.Fatal("same turn shown twice")
	}
	if !firstShowing(&Event{Tool: "claude", Type: "finished", SessionID: "s1", TurnID: "t2"}) {
		t.Fatal("next turn refused")
	}
}

func TestDesktopEnabled(t *testing.T) {
	t.Setenv("AGENTPING_HOME", t.TempDir())
	t.Setenv("AGENTPING_DESKTOP", "")
	if desktopEnabled(Config{}) {
		t.Fatal("tests must not show notifications")
	}
	t.Setenv("AGENTPING_DESKTOP", "1")
	if !desktopEnabled(Config{}) || desktopEnabled(Config{NoDesktopNotifications: true}) {
		t.Fatal("AGENTPING_DESKTOP or the setting ignored")
	}
}

func TestSkipFinished(t *testing.T) {
	t.Setenv("AGENTPING_HOME", t.TempDir())
	session := &Event{Tool: "claude", Type: "finished"}
	if skipFinished(session) {
		t.Fatal("finished alerts show until the server says they're off")
	}
	rememberFinishedOff(true)
	if !skipFinished(session) {
		t.Fatal("turned off")
	}
	if skipFinished(&Event{Tool: "claude", Type: "needs_input"}) || skipFinished(&Event{Tool: "claude", Type: "failed"}) {
		t.Fatal("only finished alerts are skipped")
	}
	if skipFinished(&Event{Tool: "cmd", Type: "finished"}) {
		t.Fatal("agentping run and test always show")
	}
	rememberFinishedOff(false)
	if skipFinished(session) {
		t.Fatal("turned back on")
	}
}
