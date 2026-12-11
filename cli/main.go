// agentping: connects this computer to Agent Checklist and tells it when a Claude Code, Codex or other session finishes
// or needs input (docs/PLAN.md §3, §5). Replaces the Phase 0 bash hook (pingback-notify.sh, since removed).
package main

import (
	"fmt"
	"os"
	"time"
)

const usage = `agentping connects this computer to Agent Checklist.

Usage:
  agentping login [--name NAME] [--email EMAIL] [--pair CODE]
                                   Sign in with a code in the browser or your phone and get a token for this computer
                                   (--pair: the code in a link from the app; no approval needed)
  agentping install [--no-test] [--no-watch]
                                   Add hooks to Claude Code, Codex, Gemini CLI, opencode and Cursor (those installed),
                                   start agentping watch, send a test alert
  agentping uninstall               Remove the hooks, stop agentping watch and remove the desktop app
  agentping desktop-app [install|uninstall|status]
                                   The Agent Checklist app for macOS and Windows: your alerts in a window and the menu bar or tray
  agentping run [--link URL] -- CMD [ARGS...]
                                   Run a command and get an alert when it finishes or fails
  agentping test                    Send a test alert
  agentping status                  Show the account, hooks and queued alerts
  agentping checklist list [--all]  Open items on the checklist of this project (or every project)
  agentping checklist add "TITLE" [--description "TEXT"]
                                   Add an item and put the current session on it, when the AI
                                   didn't (agentping checklist --help says how, also for an AI asked to do it)
  agentping doctor [--test]         Check everything alerts need, and say what to fix
  agentping watch                   Catch turns the hooks miss by reading session logs (runs in the foreground)
  agentping watch --install         ...in the background, and at every login (--uninstall, --stop)
  agentping config                  Show settings you can change
  agentping config set desktop-notifications on|off
                                   Show alerts on this computer too (on by default)
  agentping config set session-link [--tool claude|codex|gemini|opencode|cursor|cmd] URL
                                   Where "Open session" in alerts goes, e.g. "https://viewer.example/s/{session_id}"
                                   ({session_id}, {project}, {tool} are filled in; unset to use Claude's own)
                                   A session on Remote Control keeps its own, and $AGENTPING_SESSION_LINK beats both
  agentping config set open-in-app WEB_ADDRESS APP_LINK
                                   On this computer, open links under a web address in an app instead of the browser,
                                   e.g. "https://panel.example" "vmpanel://" (unset open-in-app [WEB_ADDRESS] to stop)
  agentping config set auto-update on|off
  agentping config set alert-details on|off
                                   Install new versions by itself, through agentping watch (on by default)
  agentping config set remote-prompts on|off
                                   Let the Agent Checklist app start Claude Code sessions here (off by default; anyone who can
                                   sign in to your account could run prompts on this computer)
  agentping config add remote-folder [PATH]
                                   A folder the app may start sessions in (the current one if none given; remove with
                                   config remove remote-folder PATH)
  agentping config set remote-computer-use on|off
                                   Give those sessions the computer use MCP server (on by default)
  agentping config set run-as-admin on|off
                                   Windows: run agentping watch, and sessions the app starts, as administrator, so they
                                   can use admin windows (off by default; asks Windows once)
  agentping access [--request] [--json]
                                   What sessions started from the app can do here: Accessibility and Screen Recording on
                                   macOS (--request has macOS ask), run as administrator on Windows
  agentping hold SECONDS|off|status
                                   Hold notifications on this computer for up to an hour (an app calls it again to
                                   keep holding); off shows the held ones at once, and so does the hold running out
  agentping update [--check]        Install the latest version now
  agentping logout                  Forget this computer's token

Called by the hooks:
  agentping hook claude finished|needs_input|resolve    (hook JSON on stdin)
  agentping hook codex '<json>'
  agentping flush                                       (sends queued alerts)
  agentping focus agentping-pingback://focus/KEY        (a click on a Windows notification)
  agentping remote-session ID                           (agentping watch starts a remote prompt's session)
  agentping admin-task create|delete SID FILE           (run-as-admin's elevated step, started through UAC)
`

// Set at release time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	if len(os.Args) < 2 {
		fmt.Print(usage)
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]
	migrateConfigDir()
	// `run` too: a hanging server mustn't hold up the exit code of a script that wraps a command in it.
	if cmd != "hook" && cmd != "flush" && cmd != "watch" && cmd != "run" {
		client.Timeout = 20 * time.Second
	}
	var err error
	switch cmd {
	case "hook":
		// Never break or slow down the coding tool: hooks always exit 0.
		runHook(args)
		return
	case "flush":
		flush()
		return
	case "focus":
		err = focusCommand(args)
	case "login":
		err = login(args)
	case "install":
		err = install(args)
	case "uninstall":
		err = uninstall()
	case "desktop-app":
		err = desktopAppCommand(args)
	case "run":
		os.Exit(runCommand(args))
	case "test":
		err = sendTest()
	case "status":
		err = status()
	case "checklist":
		err = checklistCommand(args)
	case "doctor":
		err = doctor(args)
	case "watch":
		err = watchCommand(args)
	case "config":
		err = configCommand(args)
	case "app-link":
		err = appLinkCommand(args)
	case "hold":
		err = holdCommand(args)
	case "update":
		err = updateCommand(args)
	case "remote-session":
		err = remoteSessionCommand(args)
	case "access":
		err = accessCommand(args)
	case "admin-task":
		err = adminTaskCommand(args)
	case "logout":
		err = logout()
	case "version", "--version":
		fmt.Println("agentping", version)
	case "help", "-h", "--help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "agentping: unknown command %q\n\n%s", cmd, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "agentping:", err)
		os.Exit(1)
	}
}
