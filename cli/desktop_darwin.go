//go:build darwin

package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// The Agent Ping notifier (cli/macnotify), zipped by its build.sh. A build without it shows plain notifications
// through osascript, which can't bring the session back and show up as Script Editor's.
//
//go:embed macnotify/dist
var macnotify embed.FS

const lsregister = "/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister"

func notifierDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "Application Support", "Agent Ping")
}

func notifierExe() string {
	return filepath.Join(notifierDir(), "Agent Ping.app", "Contents", "MacOS", "AgentPingNotify")
}

var errNoNotifier = errors.New("this build of agentping has no notifier app")

// ensureNotifier unpacks the notifier app when it's missing or from another build, and registers it with macOS so a
// click on its notification can start it.
func ensureNotifier() (string, error) {
	zipped, err := macnotify.ReadFile("macnotify/dist/AgentPing.zip")
	if err != nil {
		return "", errNoNotifier
	}
	sum := sha256.Sum256(zipped)
	stamp := hex.EncodeToString(sum[:])
	stampPath := filepath.Join(notifierDir(), "version")
	if b, _ := os.ReadFile(stampPath); string(b) == stamp {
		if _, err := os.Stat(notifierExe()); err == nil {
			return notifierExe(), nil
		}
	}
	if err := os.MkdirAll(notifierDir(), 0o755); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(notifierDir(), ".unpack-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	if err := unzip(zipped, tmp); err != nil {
		return "", err
	}
	app := filepath.Join(notifierDir(), "Agent Ping.app")
	_ = os.RemoveAll(app)
	if err := os.Rename(filepath.Join(tmp, "Agent Ping.app"), app); err != nil {
		return "", err
	}
	_ = exec.Command(lsregister, "-f", app).Run()
	if err := os.WriteFile(stampPath, []byte(stamp), 0o644); err != nil {
		return "", err
	}
	return notifierExe(), nil
}

func unzip(data []byte, dir string) error {
	r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return err
	}
	for _, f := range r.File {
		// macOS metadata (AppleDouble files) would break the app's signature.
		if strings.HasPrefix(f.Name, "__MACOSX/") || strings.HasPrefix(filepath.Base(f.Name), "._") {
			continue
		}
		path := filepath.Join(dir, f.Name)
		if !strings.HasPrefix(path, filepath.Clean(dir)+string(os.PathSeparator)) {
			return errors.New("bad path in notifier zip: " + f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(path, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, f.Mode().Perm()|0o600)
		if err == nil {
			_, err = io.Copy(out, rc)
			if cerr := out.Close(); err == nil {
				err = cerr
			}
		}
		rc.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func showDesktopNow(a desktopAlert) {
	exe, err := ensureNotifier()
	if err != nil {
		// No click action, but at least it shows.
		script := "display notification " + appleString(a.Body) + " with title " + appleString(a.Title) +
			" subtitle " + appleString(a.Subtitle) + " sound name \"default\""
		startDetached(exec.Command("osascript", "-e", script))
		return
	}
	b, _ := json.Marshal(a)
	startDetached(exec.Command(exe, "post", string(b)))
}

func removeDesktopNow(id string) {
	if _, err := os.Stat(notifierExe()); err == nil {
		startDetached(exec.Command(notifierExe(), "remove", id))
	}
}

// setupDesktop unpacks the notifier and has macOS ask for permission to show its notifications.
func setupDesktop() (string, error) {
	exe, err := ensureNotifier()
	if err != nil {
		return "", err
	}
	switch desktopStatus() {
	case "authorized", "provisional":
		return "✓ Notifications on this Mac are on (Agent Checklist)", nil
	case "denied":
		return "! Notifications from Agent Checklist are off: turn them on in System Settings > Notifications > Agent Checklist", nil
	}
	// The prompt waits for an answer; don't hold up install for it.
	startDetached(exec.Command(exe, "authorize"))
	return "✓ Notifications on this Mac: click Allow when macOS asks about Agent Checklist", nil
}

// desktopStatus is the notifier's permission: authorized, denied, provisional, notDetermined, or "" without one.
func desktopStatus() string {
	if _, err := os.Stat(notifierExe()); err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, notifierExe(), "status").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func uninstallDesktop() {
	app := filepath.Join(notifierDir(), "Agent Ping.app")
	_ = exec.Command(lsregister, "-u", app).Run()
	_ = os.RemoveAll(notifierDir())
}

// appleString quotes s for AppleScript.
func appleString(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

func sessionWindow() (uint64, string) { return 0, "" }

func focusCommand([]string) error { return errors.New("agentping focus is for Windows") }

// frontNow: input idle time from IOKit, the frontmost app from Launch Services, and for iTerm or Terminal the tab
// in front, from the notifier. It asks through `open` so macOS asks about controlling iTerm or Terminal for Agent
// Ping, the same permission a click on its notification uses, and only when one of `bundles` is in front.
func frontNow(bundles []string) (frontSession, bool) {
	idle, ok := hidIdle()
	if !ok {
		return frontSession{}, false
	}
	f := frontSession{idle: idle, bundle: frontBundle()}
	if f.bundle != "com.googlecode.iterm2" && f.bundle != "com.apple.Terminal" {
		return f, true
	}
	wanted := false
	for _, b := range bundles {
		wanted = wanted || b == f.bundle
	}
	if !wanted {
		return f, true
	}
	if _, err := os.Stat(notifierExe()); err != nil {
		return f, true
	}
	out := filepath.Join(showingDir(), "front.out")
	_ = os.Remove(out)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	app := filepath.Join(notifierDir(), "Agent Ping.app")
	if exec.CommandContext(ctx, "open", "-n", "-g", "-W", app, "--args", "front", out).Run() != nil {
		return f, true
	}
	var got struct {
		ITerm  string `json:"iterm"`
		TTY    string `json:"tty"`
		Locked bool   `json:"locked"`
	}
	if b, err := os.ReadFile(out); err == nil && json.Unmarshal(b, &got) == nil {
		f.iterm, f.tty, f.locked = got.ITerm, got.TTY, got.Locked
	}
	return f, true
}

var hidIdleTime = regexp.MustCompile(`"HIDIdleTime" = (\d+)`)

func hidIdle() (time.Duration, bool) {
	out, err := exec.Command("ioreg", "-c", "IOHIDSystem", "-d", "4", "-r", "-k", "HIDIdleTime").Output()
	if err != nil {
		return 0, false
	}
	m := hidIdleTime.FindSubmatch(out)
	if m == nil {
		return 0, false
	}
	ns, err := strconv.ParseInt(string(m[1]), 10, 64)
	return time.Duration(ns), err == nil
}

var lsBundle = regexp.MustCompile(`"CFBundleIdentifier"="([^"]+)"`)

func frontBundle() string {
	asn, err := exec.Command("lsappinfo", "front").Output()
	if err != nil {
		return ""
	}
	out, err := exec.Command("lsappinfo", "info", "-only", "bundleid", strings.TrimSpace(string(asn))).Output()
	if err != nil {
		return ""
	}
	if m := lsBundle.FindSubmatch(out); m != nil {
		return string(m[1])
	}
	return ""
}

// tmuxPaneActive: the pane is the active one of its window, the window the active one of its session, and a client
// is attached to that session.
func tmuxPaneActive(pane string) bool {
	if !regexp.MustCompile(`^%[0-9]{1,6}$`).MatchString(pane) {
		return false
	}
	for _, p := range []string{"/opt/homebrew/bin/tmux", "/usr/local/bin/tmux", "/usr/bin/tmux"} {
		if _, err := os.Stat(p); err == nil {
			out, err := exec.Command(p, "display-message", "-p", "-t", pane,
				"#{pane_active}#{window_active}#{?session_attached,1,0}").Output()
			return err == nil && strings.TrimSpace(string(out)) == "111"
		}
	}
	return false
}
