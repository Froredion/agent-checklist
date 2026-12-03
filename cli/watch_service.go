package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Keeps `agentping watch` running: a launchd agent on macOS, a systemd user unit on Linux, and the user's Run key on
// Windows (docs/PLAN.md §3). All of them run as the user, need no admin rights, and start at login. On Windows,
// `config set run-as-admin on` swaps the Run key for a scheduled task that starts it elevated (admin.go).

const launchdLabel = "com.agentping.watch"
const windowsRunValue = "AgentPingWatch"

func installWatchService() (string, error) {
	// A service wouldn't see a test's AGENTPING_HOME and would read the real logs.
	if os.Getenv("AGENTPING_HOME") != "" {
		return "- AGENTPING_HOME is set, so the watcher isn't installed as a service", nil
	}
	exe, err := installedExe()
	if err != nil {
		return "", err
	}
	switch runtime.GOOS {
	case "darwin":
		path := launchdPlistPath()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(path, []byte(launchdPlist(exe)), 0o644); err != nil {
			return "", err
		}
		domain := fmt.Sprintf("gui/%d", os.Getuid())
		stopWatcher()
		_ = exec.Command("launchctl", "bootout", domain, path).Run()
		if out, err := exec.Command("launchctl", "bootstrap", domain, path).CombinedOutput(); err != nil {
			return "", fmt.Errorf("launchctl bootstrap: %s", strings.TrimSpace(string(out)))
		}
		return "✓ agentping watch runs in the background (launchd agent " + launchdLabel + ")", nil
	case "linux":
		if _, err := exec.LookPath("systemctl"); err != nil {
			return "! No systemd here; start `agentping watch` from your session's startup instead", nil
		}
		path := systemdUnitPath()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(path, []byte(systemdUnit(exe)), 0o644); err != nil {
			return "", err
		}
		stopWatcher()
		removeOldSystemdUnit()
		_ = exec.Command("systemctl", "--user", "daemon-reload").Run()
		if out, err := exec.Command("systemctl", "--user", "enable", "--now", "agentping-watch.service").CombinedOutput(); err != nil {
			return "", fmt.Errorf("systemctl: %s", strings.TrimSpace(string(out)))
		}
		return "✓ agentping watch runs in the background (systemd user unit agentping-watch)", nil
	case "windows":
		if adminTaskExists() {
			// The task starts it at sign-in; a Run key value as well would race it with a watcher that isn't elevated.
			_ = exec.Command("reg", "delete", windowsRunKey, "/v", windowsRunValue, "/f").Run()
			stopWatcher()
			time.Sleep(300 * time.Millisecond)
			if err := startWatcherDetached(); err != nil {
				return "", err
			}
			return "✓ agentping watch runs in the background as administrator, and starts when you sign in to Windows", nil
		}
		value := windowsWatchCommand(exe)
		if out, err := exec.Command("reg", "add", windowsRunKey, "/v", windowsRunValue, "/t", "REG_SZ",
			"/d", value, "/f").CombinedOutput(); err != nil {
			return "", fmt.Errorf("reg add: %s", strings.TrimSpace(string(out)))
		}
		stopWatcher()
		time.Sleep(300 * time.Millisecond)
		if err := startWatcherDetached(); err != nil {
			return "", err
		}
		return "✓ agentping watch runs in the background, and starts when you sign in to Windows", nil
	}
	return "", errors.New("starting agentping watch at login isn't supported on " + runtime.GOOS)
}

func uninstallWatchService() (string, error) {
	// A test's AGENTPING_HOME never added anything to login, so it has nothing to take away from the real one.
	if os.Getenv("AGENTPING_HOME") != "" {
		if stopWatcher() {
			return "✓ agentping watch stopped (AGENTPING_HOME is set, so login items weren't touched)", nil
		}
		return "- AGENTPING_HOME is set, so the watcher isn't installed as a service", nil
	}
	removed := false
	switch runtime.GOOS {
	case "darwin":
		path := launchdPlistPath()
		if _, err := os.Stat(path); err == nil {
			_ = exec.Command("launchctl", "bootout", fmt.Sprintf("gui/%d", os.Getuid()), path).Run()
			removed = os.Remove(path) == nil
		}
	case "linux":
		path := systemdUnitPath()
		if _, err := os.Stat(path); err == nil {
			_ = exec.Command("systemctl", "--user", "disable", "--now", "agentping-watch.service").Run()
			removed = os.Remove(path) == nil
		}
		removed = removeOldSystemdUnit() || removed
		_ = exec.Command("systemctl", "--user", "daemon-reload").Run()
	case "windows":
		removed = exec.Command("reg", "delete", windowsRunKey, "/v", windowsRunValue, "/f").Run() == nil
		if adminTaskExists() {
			if err := deleteAdminTask(); err != nil {
				return "", fmt.Errorf("removing the run-as-admin task: %w", err)
			}
			removed = true
		}
	}
	stopped := stopWatcher()
	if !removed && !stopped {
		return "- agentping watch wasn't installed", nil
	}
	return "✓ agentping watch stopped and removed from login", nil
}

// watchServiceInstalled says whether something starts the watcher at login.
func watchServiceInstalled() bool {
	switch runtime.GOOS {
	case "darwin":
		_, err := os.Stat(launchdPlistPath())
		return err == nil
	case "linux":
		_, err := os.Stat(systemdUnitPath())
		return err == nil
	case "windows":
		return windowsRunValueWorks() || adminTaskExists()
	}
	return false
}

const windowsRunKey = `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`

func launchdPlistPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", launchdLabel+".plist")
}

func systemdUnitPath() string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "systemd", "user", "agentping-watch.service")
}

// removeOldSystemdUnit stops and deletes pingback-watch.service, the unit from when the CLI was called pingback.
func removeOldSystemdUnit() bool {
	old := filepath.Join(filepath.Dir(systemdUnitPath()), "pingback-watch.service")
	if _, err := os.Stat(old); err != nil {
		return false
	}
	_ = exec.Command("systemctl", "--user", "disable", "--now", "pingback-watch.service").Run()
	return os.Remove(old) == nil
}

func launchdPlist(exe string) string {
	esc := func(s string) string {
		return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>%s</string>
  <key>ProgramArguments</key>
  <array><string>%s</string><string>watch</string></array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>ThrottleInterval</key><integer>30</integer>
  <key>ProcessType</key><string>Background</string>
  <key>StandardOutPath</key><string>%s</string>
  <key>StandardErrorPath</key><string>%s</string>
</dict>
</plist>
`, launchdLabel, esc(exe), esc(filepath.Join(configDir(), "watch.log")), esc(filepath.Join(configDir(), "watch.log")))
}

func systemdUnit(exe string) string {
	return fmt.Sprintf(`[Unit]
Description=Agent Checklist watcher (alerts when Claude Code or Codex sessions finish)

[Service]
ExecStart="%s" watch
Restart=always
RestartSec=30

[Install]
WantedBy=default.target
`, exe)
}
