//go:build !darwin && !windows

package main

import (
	"errors"
	"os/exec"
)

// Linux and the rest: notify-send where it's installed. No click action yet.

func showDesktopNow(a desktopAlert) {
	if p, err := exec.LookPath("notify-send"); err == nil {
		startDetached(exec.Command(p, "--app-name=Agent Checklist", a.Title, a.Subtitle+"\n"+a.Body))
	}
}

func removeDesktopNow(string) {}

func setupDesktop() (string, error) {
	if _, err := exec.LookPath("notify-send"); err != nil {
		return "", errors.New("notify-send isn't installed (libnotify)")
	}
	return "✓ Notifications on this computer are on (notify-send)", nil
}

func desktopStatus() string {
	if _, err := exec.LookPath("notify-send"); err != nil {
		return ""
	}
	return "authorized"
}

func uninstallDesktop() {}

func sessionWindow() (uint64, string) { return 0, "" }

func focusCommand([]string) error { return errors.New("agentping focus is for Windows") }

func frontNow([]string) (frontSession, bool) { return frontSession{}, false }

func tmuxPaneActive(string) bool { return false }
