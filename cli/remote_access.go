package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"runtime"
	"strings"
	"time"
)

// What sessions started from the phone (remote prompts, docs/PLAN.md §3a) can do on this computer, for the desktop app's
// guide and for people at a terminal. macOS: whether agentping has Accessibility and Screen Recording, which computer use
// needs and macOS grants per app. It has to be asked inside agentping watch: a check run from a terminal answers for the
// terminal. Windows: whether run-as-admin is on (admin.go).
//
// Turning any of it on happens at the computer: macOS only grants these in System Settings, after a password or Touch
// ID, and Windows' UAC prompt is on a screen no program can click. Nothing here can be changed from the phone.

type computerAccess struct {
	Platform        string `json:"platform"`
	RemotePrompts   bool     `json:"remote_prompts"`
	RemoteFolders   []string `json:"remote_folders"`
	ComputerUse     bool     `json:"computer_use"`
	Watcher         bool   `json:"watcher"`
	Accessibility   *bool  `json:"accessibility,omitempty"`
	ScreenRecording *bool  `json:"screen_recording,omitempty"`
	RunAsAdmin      *bool  `json:"run_as_admin,omitempty"`
	CanRunAsAdmin   *bool  `json:"can_run_as_admin,omitempty"`
	Error           string `json:"error,omitempty"`
}

func accessCommand(args []string) error {
	fs := flag.NewFlagSet("access", flag.ExitOnError)
	asJSON := fs.Bool("json", false, "print JSON (the desktop app reads it)")
	request := fs.Bool("request", false, "macOS: have macOS ask for what's missing")
	fs.Parse(args)
	a := readAccess(*request)
	if *asJSON {
		b, _ := json.Marshal(a)
		fmt.Println(string(b))
		return nil
	}
	yes := func(b *bool) string {
		if b != nil && *b {
			return "✓"
		}
		return "✗"
	}
	fmt.Println("remote prompts        ", onOff(a.RemotePrompts))
	switch runtime.GOOS {
	case "darwin":
		if a.Accessibility == nil {
			fmt.Println("! " + a.Error)
			return nil
		}
		fmt.Println(yes(a.Accessibility), "Accessibility (mouse and keyboard)")
		fmt.Println(yes(a.ScreenRecording), "Screen Recording (seeing the screen)")
		if !*a.Accessibility || !*a.ScreenRecording {
			fmt.Println("Turn on agentping in System Settings → Privacy & Security for each ✗ (agentping access --request adds it there).")
		}
	case "windows":
		fmt.Println(yes(a.RunAsAdmin), "Runs as administrator (agentping config set run-as-admin on|off)")
	}
	return nil
}

func readAccess(request bool) computerAccess {
	cfg := loadConfig()
	a := computerAccess{Platform: runtime.GOOS, RemotePrompts: cfg.RemotePrompts, RemoteFolders: cfg.RemoteFolders,
		ComputerUse: !cfg.NoRemoteComputerUse, Watcher: watcherVersion() != ""}
	if a.RemoteFolders == nil {
		a.RemoteFolders = []string{}
	}
	switch runtime.GOOS {
	case "darwin":
		if !a.Watcher {
			a.Error = "agentping watch isn't running, and only it can say what its sessions may do: run agentping watch --install"
			return a
		}
		cmd := "access"
		if request {
			cmd = "request-access"
		}
		line, err := watchRequestFor(cmd, 20*time.Second)
		var got struct {
			Accessibility   *bool  `json:"accessibility"`
			ScreenRecording *bool  `json:"screen_recording"`
			Error           string `json:"error"`
		}
		if err == nil {
			err = json.Unmarshal([]byte(line), &got)
		}
		switch {
		case err != nil:
			a.Error = "agentping watch didn't answer; it may be an older version: run agentping update"
		case got.Error != "":
			a.Error = got.Error
		default:
			a.Accessibility, a.ScreenRecording = got.Accessibility, got.ScreenRecording
		}
	case "windows":
		on, can := adminTaskExists(), canElevate()
		a.RunAsAdmin, a.CanRunAsAdmin = &on, &can
	}
	return a
}

// watchRequestFor is watchRequest for a command that takes a while to answer.
func watchRequestFor(cmd string, wait time.Duration) (string, error) {
	c, err := net.DialTimeout("tcp", watchAddr, time.Second)
	if err != nil {
		return "", err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(wait))
	fmt.Fprintln(c, cmd)
	line, err := bufio.NewReader(c).ReadString('\n')
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "agentping watch ") { // an older watcher answers everything with its version
		return "", errors.New("no answer")
	}
	return line, err
}

// watchAccess answers the access commands inside the watcher.
func watchAccess(cmd string) string {
	out, err := macAccess(cmd == "request-access")
	if err != nil {
		b, _ := json.Marshal(map[string]string{"error": err.Error()})
		return string(b)
	}
	return out
}
