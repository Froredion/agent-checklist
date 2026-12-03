package main

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"time"
)

// Run as administrator (docs/PLAN.md §3a, Windows only). Windows won't let a program click or type into a window running
// with more rights than it has (UIPI), so a session the app starts here can't use an installer, Task Manager or an admin
// terminal. With this on, a scheduled task starts agentping watch elevated at sign-in instead of the Run key, and every
// session it starts is elevated too. Setting it up asks Windows (UAC) once; after that nothing asks.
//
// The setting is the task itself, not a line in config.json: config.json is the user's to write, and a task that runs
// elevated needs an admin to create or remove.

const runAsAdminUsage = "set run-as-admin on|off"

const runAsAdminWarning = `Agent Checklist's watcher will run as administrator, and so will every session the Agent Checklist app starts on this
computer. Anyone who can sign in to your Agent Checklist account could then run prompts here with admin rights, and anything
running as you could get admin through it. Windows will ask once.`

func runAsAdminCommand(on bool) error {
	if runtime.GOOS != "windows" {
		return errors.New("run-as-admin is for Windows only. On a Mac, sessions get control of the screen through Privacy & " +
			"Security → Accessibility and Screen Recording instead")
	}
	if os.Getenv("AGENTPING_HOME") != "" {
		return errors.New("AGENTPING_HOME is set, so the watcher isn't installed as a service and can't run as administrator")
	}
	if !on {
		if !adminTaskExists() {
			fmt.Println("- agentping watch wasn't running as administrator")
			return nil
		}
		if err := deleteAdminTask(); err != nil {
			return err
		}
		stopWatcher()
		time.Sleep(300 * time.Millisecond)
		msg, err := installWatchService()
		if err != nil {
			return err
		}
		fmt.Println(msg)
		fmt.Println("✓ agentping watch no longer runs as administrator, and new sessions from the app won't either")
		return nil
	}
	if !canElevate() {
		return errors.New("this Windows account isn't an administrator, so Agent Checklist can't run as one")
	}
	fmt.Println(runAsAdminWarning)
	if err := createAdminTask(); err != nil {
		return err
	}
	msg, err := installWatchService()
	if err != nil {
		return err
	}
	fmt.Println(msg)
	fmt.Println("✓ Sessions the app starts here can use admin windows now. Windows' own \"Allow this app?\" prompts still " +
		"can't be answered remotely; that screen is out of reach of every program")
	return nil
}
