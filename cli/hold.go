package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Holding notifications on this computer (docs/PLAN.md §4.4): another app (the SmartBreak Mac app while a flashcard is
// open) runs `agentping hold 90` every so often, and `agentping hold off` at a break. While held, showDesktop keeps each
// alert in held/<id>.json instead of showing it, one per session as on the screen, and shows them all when the hold
// ends. Only notifications here wait: what goes to the server, the phone and email doesn't change.

const maxHold = 3600 // seconds

// Variables so tests can watch what shows instead of putting real notifications on the screen.
var (
	showDesktopPlatform   = showDesktopNow
	removeDesktopPlatform = removeDesktopNow
)

func holdPath() string { return filepath.Join(configDir(), "hold-until") }
func heldDir() string  { return filepath.Join(configDir(), "held") }

// holdUntil is the hold's end, and whether there is a hold file at all (an unreadable one counts as ended).
func holdUntil() (time.Time, bool) {
	b, err := os.ReadFile(holdPath())
	if err != nil {
		return time.Time{}, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return time.Time{}, true
	}
	return time.Unix(n, 0), true
}

func holdActive(now time.Time) bool {
	until, ok := holdUntil()
	return ok && now.Before(until)
}

// showDesktop shows a notification here, or keeps it for later while notifications are held.
func showDesktop(a desktopAlert) {
	now := time.Now()
	if holdActive(now) {
		if saveHeld(a) == nil {
			return
		}
		// A held alert that can't be saved would be lost: show it.
	} else {
		checkHold(now)
	}
	showDesktopPlatform(a)
}

// removeDesktop takes a notification away, and a held one with it: the user went back to the session, or the alert is
// gone elsewhere.
func removeDesktop(id string) {
	if id != "" && !strings.ContainsAny(id, `/\`) {
		_ = os.Remove(filepath.Join(heldDir(), id+".json"))
	}
	removeDesktopPlatform(id)
}

func saveHeld(a desktopAlert) error {
	if a.ID == "" || strings.ContainsAny(a.ID, `/\`) {
		return errors.New("bad alert id")
	}
	if err := os.MkdirAll(heldDir(), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(a)
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(heldDir(), a.ID+".json"), b, 0o600)
}

// checkHold ends a hold that has run out (the app that set it stopped or crashed) and shows what it kept. agentping
// watch calls it on every tick, and showDesktop before it shows anything.
func checkHold(now time.Time) {
	if until, ok := holdUntil(); ok && !now.Before(until) {
		_ = os.Remove(holdPath())
	}
	if !holdActive(now) {
		flushHeld()
	}
}

// flushHeld shows every held alert, oldest first, so the newest ends up on top. Each is claimed with a rename first,
// so a hook and the watcher flushing at once don't both show it.
func flushHeld() int {
	entries, err := os.ReadDir(heldDir())
	if err != nil {
		return 0
	}
	type held struct {
		path string
		mod  time.Time
	}
	var list []held
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		list = append(list, held{filepath.Join(heldDir(), e.Name()), info.ModTime()})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].mod.Before(list[j].mod) })
	off := loadConfig().NoDesktopNotifications
	shown := 0
	for _, h := range list {
		claimed := h.path + ".flushing"
		if os.Rename(h.path, claimed) != nil {
			continue
		}
		b, err := os.ReadFile(claimed)
		_ = os.Remove(claimed)
		var a desktopAlert
		if err != nil || json.Unmarshal(b, &a) != nil || a.ID == "" || off {
			continue
		}
		showDesktopPlatform(a)
		shown++
	}
	return shown
}

func heldCount() int {
	entries, err := os.ReadDir(heldDir())
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") && !strings.HasPrefix(e.Name(), ".") {
			n++
		}
	}
	return n
}

const holdUsage = "usage: agentping hold SECONDS | off | status"

// holdCommand: `agentping hold SECONDS` (quiet: an app calls it every half minute), `agentping hold off`, and
// `agentping hold [status]`.
func holdCommand(args []string) error {
	arg := "status"
	if len(args) > 1 {
		return errors.New(holdUsage)
	}
	if len(args) == 1 {
		arg = args[0]
	}
	now := time.Now()
	switch arg {
	case "status":
		until, ok := holdUntil()
		if ok && now.Before(until) {
			fmt.Printf("Held until %s (%ds left), %d waiting\n", until.Format("15:04:05"), int(until.Sub(now).Seconds()+0.5),
				heldCount())
		} else {
			fmt.Printf("Not held, %d waiting\n", heldCount())
		}
		return nil
	case "off":
		if err := os.Remove(holdPath()); err != nil && !os.IsNotExist(err) {
			return err
		}
		flushHeld()
		return nil
	}
	n, err := strconv.Atoi(arg)
	if err != nil || n <= 0 {
		return errors.New(holdUsage + " (SECONDS is a whole number above 0)")
	}
	if n > maxHold {
		n = maxHold
	}
	if err := os.MkdirAll(configDir(), 0o700); err != nil {
		return err
	}
	return writeFileAtomic(holdPath(), []byte(strconv.FormatInt(now.Add(time.Duration(n)*time.Second).Unix(), 10)+"\n"), 0o600)
}
