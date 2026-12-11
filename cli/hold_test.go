package main

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// fakeScreen records what would show instead of putting real notifications on the screen.
type fakeScreen struct {
	shown   []string
	removed []string
}

func newFakeScreen(t *testing.T) *fakeScreen {
	t.Setenv("AGENTPING_HOME", t.TempDir())
	f := &fakeScreen{}
	oldShow, oldRemove := showDesktopPlatform, removeDesktopPlatform
	showDesktopPlatform = func(a desktopAlert) { f.shown = append(f.shown, a.ID) }
	removeDesktopPlatform = func(id string) { f.removed = append(f.removed, id) }
	t.Cleanup(func() { showDesktopPlatform, removeDesktopPlatform = oldShow, oldRemove })
	return f
}

func heldFiles(t *testing.T) []string {
	t.Helper()
	entries, _ := os.ReadDir(heldDir())
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func TestHoldKeepsThenShows(t *testing.T) {
	f := newFakeScreen(t)
	showDesktop(desktopAlert{ID: "agentping-before", Title: "x"})
	if len(f.shown) != 1 {
		t.Fatalf("without a hold it shows: %v", f.shown)
	}

	if err := holdCommand([]string{"90"}); err != nil {
		t.Fatal(err)
	}
	until, ok := holdUntil()
	if !ok || until.Sub(time.Now()) < 85*time.Second || until.Sub(time.Now()) > 91*time.Second {
		t.Fatalf("held until now+90: %v %v", until, ok)
	}
	showDesktop(desktopAlert{ID: "agentping-a", Title: "first"})
	showDesktop(desktopAlert{ID: "agentping-b", Title: "b"})
	showDesktop(desktopAlert{ID: "agentping-a", Title: "newer from the same session"})
	if len(f.shown) != 1 {
		t.Fatalf("held, nothing more shows: %v", f.shown)
	}
	if got := heldFiles(t); len(got) != 2 {
		t.Fatalf("one held alert per id: %v", got)
	}

	if err := holdCommand([]string{"off"}); err != nil {
		t.Fatal(err)
	}
	if len(f.shown) != 3 {
		t.Fatalf("off shows the held ones: %v", f.shown)
	}
	if got := heldFiles(t); len(got) != 0 {
		t.Fatalf("the held folder is empty after off: %v", got)
	}
	if _, err := os.Stat(holdPath()); !os.IsNotExist(err) {
		t.Fatalf("off removes the hold file: %v", err)
	}
	showDesktop(desktopAlert{ID: "agentping-after", Title: "x"})
	if len(f.shown) != 4 {
		t.Fatalf("after off it shows again: %v", f.shown)
	}
}

func TestHoldCapped(t *testing.T) {
	newFakeScreen(t)
	if err := holdCommand([]string{"100000"}); err != nil {
		t.Fatal(err)
	}
	until, _ := holdUntil()
	if d := until.Sub(time.Now()); d > time.Hour+time.Second || d < time.Hour-5*time.Second {
		t.Fatalf("a hold is at most an hour: %v", d)
	}
}

func TestHoldExpiredFlushedByWatcher(t *testing.T) {
	f := newFakeScreen(t)
	if err := holdCommand([]string{"60"}); err != nil {
		t.Fatal(err)
	}
	showDesktop(desktopAlert{ID: "agentping-a", Title: "a"})
	showDesktop(desktopAlert{ID: "agentping-b", Title: "b"})
	checkHold(time.Now()) // the watcher's tick while the hold lasts
	if len(f.shown) != 0 || len(heldFiles(t)) != 2 {
		t.Fatalf("still held: %v %v", f.shown, heldFiles(t))
	}

	// The app stopped refreshing: a minute later the watcher's tick shows them.
	checkHold(time.Now().Add(61 * time.Second))
	if len(f.shown) != 2 || len(heldFiles(t)) != 0 {
		t.Fatalf("the watcher flushes an expired hold: %v %v", f.shown, heldFiles(t))
	}
	if _, err := os.Stat(holdPath()); !os.IsNotExist(err) {
		t.Fatalf("an expired hold file is removed: %v", err)
	}
}

func TestHoldExpiredFlushedByNextAlert(t *testing.T) {
	f := newFakeScreen(t)
	if err := saveHeld(desktopAlert{ID: "agentping-old", Title: "old"}); err != nil {
		t.Fatal(err)
	}
	past := strconv.FormatInt(time.Now().Add(-time.Minute).Unix(), 10)
	if err := os.WriteFile(holdPath(), []byte(past), 0o600); err != nil {
		t.Fatal(err)
	}
	showDesktop(desktopAlert{ID: "agentping-new", Title: "new"})
	if len(f.shown) != 2 || f.shown[0] != "agentping-old" || f.shown[1] != "agentping-new" {
		t.Fatalf("held ones first, then the new one: %v", f.shown)
	}
}

func TestRemoveDesktopDropsHeld(t *testing.T) {
	f := newFakeScreen(t)
	if err := holdCommand([]string{"90"}); err != nil {
		t.Fatal(err)
	}
	showDesktop(desktopAlert{ID: "agentping-a", Title: "a"})
	showDesktop(desktopAlert{ID: "agentping-b", Title: "b"})
	removeDesktop("agentping-a") // the user went back to that session
	if _, err := os.Stat(filepath.Join(heldDir(), "agentping-a.json")); !os.IsNotExist(err) {
		t.Fatalf("removeDesktop deletes the held alert: %v", err)
	}
	if len(f.removed) != 1 || f.removed[0] != "agentping-a" {
		t.Fatalf("and still removes it from the screen: %v", f.removed)
	}
	if err := holdCommand([]string{"off"}); err != nil {
		t.Fatal(err)
	}
	if len(f.shown) != 1 || f.shown[0] != "agentping-b" {
		t.Fatalf("only the one still wanted shows: %v", f.shown)
	}
}

func TestHoldBadArgs(t *testing.T) {
	newFakeScreen(t)
	for _, args := range [][]string{{"0"}, {"-5"}, {"abc"}, {"1.5"}, {""}, {"90", "extra"}} {
		if err := holdCommand(args); err == nil {
			t.Errorf("%q is refused", args)
		}
	}
	if _, err := os.Stat(holdPath()); !os.IsNotExist(err) {
		t.Fatalf("a refused hold writes nothing: %v", err)
	}
	if err := holdCommand(nil); err != nil {
		t.Fatalf("no args is the status: %v", err)
	}
	if err := holdCommand([]string{"status"}); err != nil {
		t.Fatal(err)
	}
}
