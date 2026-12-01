package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// The spool: every alert and resolve is written to disk first, then a detached `agentping flush` sends it. The hook
// returns at once, and what can't be sent (offline, server down) goes out with the next flush (docs/PLAN.md §8).

type spooled struct {
	Path string          `json:"path"`
	Body json.RawMessage `json:"body"`
}

const spoolMaxAge = 24 * time.Hour

func spoolDir() string { return filepath.Join(configDir(), "spool") }

// cleaned is an alert as it may leave this computer: where details get held back and secrets get removed. Everything sent
// goes through it.
func cleaned(body any) any {
	switch ev := body.(type) {
	case Event:
		cfg := loadConfig()
		withPanelName(cfg, &ev)
		withSessionName(cfg, &ev)
		withSessionLink(cfg, &ev)
		sanitizeEvent(cfg, &ev)
		return ev
	case *Event:
		cfg := loadConfig()
		withPanelName(cfg, ev)
		withSessionName(cfg, ev)
		withSessionLink(cfg, ev)
		sanitizeEvent(cfg, ev)
	}
	return body
}

func enqueue(path string, body any) error {
	b, err := json.Marshal(cleaned(body))
	if err != nil {
		return err
	}
	data, _ := json.Marshal(spooled{Path: path, Body: b})
	if err := os.MkdirAll(spoolDir(), 0o700); err != nil {
		return err
	}
	// Names sort in enqueue order, so flush sends in order. The random part only keeps names unique.
	var r [4]byte
	rand.Read(r[:])
	name := fmt.Sprintf("%019d-%s.json", nextSpoolStamp(), hex.EncodeToString(r[:]))
	return writeFileAtomic(filepath.Join(spoolDir(), name), data, 0o600)
}

// spoolNow is a variable so tests can put several enqueues on one clock reading.
var spoolNow = time.Now

// nextSpoolStamp returns a stamp later than every file in the spool. The clock alone can't
// promise that: on Windows it only moves every 0.5 to 15 ms, and any clock can be set back. Hooks are separate
// processes, so the folder is what they share. A file no longer there has been sent, so it can't be overtaken. Two
// enqueues running at the same moment may tie, and then either order is right.
func nextSpoolStamp() int64 {
	stamp := spoolNow().UnixNano()
	entries, _ := os.ReadDir(spoolDir())
	for _, e := range entries {
		digits, _, _ := strings.Cut(e.Name(), "-")
		if n, err := strconv.ParseInt(digits, 10, 64); err == nil && n >= stamp {
			stamp = n + 1
		}
	}
	return stamp
}

func queueAndFlush(path string, body any) {
	if enqueue(path, body) == nil {
		startFlush()
		return
	}
	sendDirect(path, body)
}

// sendDirect is for when the config folder can't be written (disk full, wrong owner). The alert still goes, just without a
// retry.
func sendDirect(path string, body any) {
	cfg := loadConfig()
	if token := loadToken(cfg); token != "" {
		_, _ = post(cfg, token, path, cleaned(body), nil)
	}
}

// startFlush runs `agentping flush` detached from the hook, so the coding tool doesn't wait for the network.
// A variable so tests don't start their own binary.
var startFlush = func() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	cmd := exec.Command(exe, "flush")
	detach(cmd)
	if cmd.Start() == nil {
		_ = cmd.Process.Release()
	}
}

// flush sends everything spooled, one file at a time across all processes, so a resolve can't overtake the alert
// before it. A flush that finds the lock taken leaves its file to the flush holding it, which looks again after letting
// go, so what was queued in the meantime still goes out. A crash mid-send means the file is sent again next time, which
// the server dedupes.
func flush() {
	cfg := loadConfig()
	token := loadToken(cfg)
	if token == "" {
		return
	}
	for {
		unlock, ok := lockSpool()
		if !ok {
			return
		}
		finished := sendAllSpooled(cfg, token)
		unlock()
		if !finished || spoolCount() == 0 {
			break
		}
	}
	// After the alerts, so none waits for an AI.
	runChecklistJobs(cfg, token)
	runNameJobs(cfg, token)
}

// lockSpool takes the lock that only one flush can hold, and reports false if another has it. It's an OS lock because
// a rename isn't a claim: on Windows two flushes can both rename the same file and both send it. The OS lets go when
// the holder dies, so nothing can get stuck. Where locks don't work at all, sending out of order beats not sending.
func lockSpool() (unlock func(), ok bool) {
	unlock = func() {}
	if os.MkdirAll(configDir(), 0o700) != nil {
		return unlock, true
	}
	// Beside the spool and never deleted: deleting a locked file would let a second flush lock a new one.
	f, err := os.OpenFile(filepath.Join(configDir(), "spool.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return unlock, true
	}
	if lockedByAnother(f) {
		f.Close()
		return unlock, false
	}
	return func() { f.Close() }, true
}

// sendAllSpooled reports whether every file it saw is gone, in name order, so whatever is in the spool afterwards is
// new and flush can't go round forever on a file it can't deal with. Only call it holding the lock.
func sendAllSpooled(cfg Config, token string) bool {
	// Older CLIs claimed a file by adding .sending, and one that died mid-send left it behind.
	claims, _ := filepath.Glob(filepath.Join(spoolDir(), "*.sending"))
	for _, c := range claims {
		if os.Rename(c, strings.TrimSuffix(c, ".sending")) != nil {
			return false
		}
	}
	entries, err := os.ReadDir(spoolDir())
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		path := filepath.Join(spoolDir(), e.Name())
		info, err := e.Info()
		if err != nil {
			return false
		}
		if time.Since(info.ModTime()) <= spoolMaxAge && !sendSpooled(cfg, token, path) {
			return false // offline or the server is down: keep the rest for next time, in order
		}
		if removeSent(path) != nil {
			return false // looking again would only send it again
		}
	}
	return true
}

// removeSent removes a file that was sent. On Windows a scanner looking at it makes the first tries fail, and one left
// behind goes out again at the next flush.
func removeSent(path string) error {
	var err error
	for range 40 {
		if err = os.Remove(path); err == nil || os.IsNotExist(err) {
			return nil
		}
		if runtime.GOOS != "windows" {
			return err
		}
		time.Sleep(25 * time.Millisecond)
	}
	return err
}

// sendSpooled reports whether the file is done with: sent, or refused for good (a 4xx other than rate limiting).
func sendSpooled(cfg Config, token, path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		// Only a file that's gone is done with. A failed read (antivirus has it, say) doesn't mean it was sent.
		return os.IsNotExist(err)
	}
	var s spooled
	if json.Unmarshal(data, &s) != nil {
		return true
	}
	var res struct {
		FinishedOff *bool         `json:"finished_off"`
		Checklist   *checklistJob `json:"checklist"`
	}
	st, err := post(cfg, token, s.Path, s.Body, &res)
	if cfg.Debug {
		logSend(st, err, s)
	}
	// No status means it never got there. A reply that isn't JSON still has one, which decides as usual below.
	if err != nil && st == 0 {
		return false
	}
	if res.FinishedOff != nil {
		rememberFinishedOff(*res.FinishedOff)
	}
	saveChecklistJob(res.Checklist)
	// A checklist job names the session as it sorts it; any other alert may queue a name of its own.
	if res.Checklist == nil && st >= 200 && st < 300 && s.Path == "/v1/events" {
		var ev struct {
			Tool    string `json:"tool"`
			Session string `json:"session_id"`
		}
		if json.Unmarshal(s.Body, &ev) == nil {
			maybeQueueName(cfg, ev.Tool, ev.Session)
		}
	}
	return st < 500 && st != 408 && st != 429
}

func logSend(st int, err error, s spooled) {
	f, ferr := os.OpenFile(filepath.Join(configDir(), "hook.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if ferr != nil {
		return
	}
	defer f.Close()
	result := fmt.Sprint(st)
	if err != nil {
		result = "error: " + err.Error()
	}
	fmt.Fprintf(f, "%s %s %s %s\n", time.Now().Format("2006-01-02 15:04:05"), result, s.Path, s.Body)
}

func spoolCount() int {
	entries, _ := os.ReadDir(spoolDir())
	n := 0
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".json") || strings.HasSuffix(e.Name(), ".sending") {
			n++
		}
	}
	return n
}
