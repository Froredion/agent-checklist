package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"sort"
	"strings"
	"time"
)

// runCommand runs CMD with the terminal attached and sends finished or failed from its exit code.
func runCommand(args []string) int {
	link := ""
	if len(args) > 1 && args[0] == "--link" {
		link, args = args[1], args[2:]
		if err := checkSessionLinkTemplate(link); err != nil {
			fmt.Fprintln(os.Stderr, "agentping:", err)
			return 2
		}
	}
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: agentping run [--link URL] -- CMD [ARGS...]")
		return 2
	}
	start := time.Now()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	prepareBatch(cmd, args)
	// Ctrl+C reaches the child too, on the same console. What it does about that is its business, so wait for it and
	// return its code.
	interrupted := make(chan os.Signal, 1)
	signal.Notify(interrupted, os.Interrupt)
	err := cmd.Start()
	if err == nil {
		release := tieToThisProcess(cmd)
		err = cmd.Wait()
		release()
	}

	code := 0
	var startErr error
	var exitErr *exec.ExitError
	switch {
	case errors.As(err, &exitErr):
		code = exitErr.ExitCode()
	case err != nil:
		fmt.Fprintln(os.Stderr, "agentping:", err)
		code = 127
		startErr = err
	}

	cfg := loadConfig()
	// Whoever pressed Ctrl+C is right there, so no alert.
	if token := loadToken(cfg); token != "" && len(interrupted) == 0 {
		d := int(time.Since(start).Seconds())
		ev := Event{Tool: "cmd", Type: "finished", Project: projectName(""), DurationS: &d, App: appName(), Tab: tabHint()}
		if !cfg.HideSessionLabel {
			ev.SessionLabel = cleanLabel(strings.Join(args, " "))
		}
		if code != 0 {
			ev.Type = "failed"
			ev.Summary = fmt.Sprintf("Exit code %d", code)
			if startErr != nil {
				ev.Summary = truncate("Couldn't start: "+startErr.Error(), 200)
			}
		}
		if link != "" {
			os.Setenv(sessionLinkEnv, link) // set this late so CMD didn't inherit it
		}
		// The command is done, so there's time to send now; flush also retries anything queued earlier.
		if enqueue("/v1/events", &ev) == nil {
			flush()
		} else {
			_, _ = post(cfg, token, "/v1/events", ev, nil) // the config folder can't be written
		}
		notifyDesktop(cfg, &ev, currentPlace())
	}
	return code
}

func sendTest() error {
	cfg := loadConfig()
	token := loadToken(cfg)
	if token == "" {
		return errors.New("not signed in; run agentping login")
	}
	return sendTestWith(cfg, token)
}

// errTokenRefused means this computer's token no longer works: usually it was removed in the app.
var errTokenRefused = errors.New("the server doesn't know this computer's token; run agentping login")

func sendTestWith(cfg Config, token string) error {
	ev := Event{Tool: "cmd", Type: "finished", Project: "agentping test", SessionLabel: "Test alert",
		TurnID: fmt.Sprint(time.Now().UnixNano()), App: appName(), Tab: tabHint()}
	var res struct {
		HeldS *int `json:"held_s"`
		apiError
	}
	st, err := post(cfg, token, "/v1/events", ev, &res)
	if err != nil {
		return fmt.Errorf("couldn't reach %s: %w", cfg.URL, err)
	}
	switch {
	case st == 401:
		return errTokenRefused
	case st >= 300:
		return fmt.Errorf("test alert refused (%d %s)", st, res.Error)
	}
	notifyDesktop(cfg, &ev, currentPlace())
	switch {
	case res.HeldS != nil && *res.HeldS > 0:
		fmt.Printf("✓ Test alert sent. It arrives in about %ds on your phone (and by email if that is on).\n", *res.HeldS)
	default:
		fmt.Println("✓ Test alert sent. Check your phone (and email, if email alerts are on).")
	}
	return nil
}

func status() error {
	cfg := loadConfig()
	fmt.Println("Server:   ", cfg.URL)
	if loadToken(cfg) == "" {
		fmt.Println("Computer:  not signed in (agentping login)")
	} else {
		name := cfg.MachineName
		if name == "" {
			name = "signed in"
		}
		where := keychainName()
		if os.Getenv("AGENTPING_TOKEN") != "" {
			where = "AGENTPING_TOKEN"
		} else if cfg.TokenInFile {
			where = "token file"
		}
		fmt.Printf("Computer:  %s (token in %s)\n", name, where)
	}
	fmt.Println("Claude:   ", claudeStatus())
	fmt.Println("Codex:    ", codexStatus())
	for _, t := range otherToolSetups {
		if st := t.status(); st != "not found" {
			fmt.Printf("%-10s %s\n", strings.SplitN(t.name, " ", 2)[0]+":", st)
		}
	}
	switch running := watcherVersion() != ""; {
	case running && watchServiceInstalled():
		fmt.Println("Watch:     running, starts at login")
	case running:
		fmt.Println("Watch:     running")
	default:
		fmt.Println("Watch:     not running (agentping watch --install)")
	}
	if p := desktopAppPath(); p != "" {
		fmt.Println("App:      ", desktopVersionSummary(p))
	}
	switch {
	case cfg.NoDesktopNotifications:
		fmt.Println("Desktop:   off (agentping config set desktop-notifications on)")
	case desktopStatus() == "authorized" || desktopStatus() == "provisional":
		fmt.Println("Desktop:   alerts show on this computer too")
	case desktopStatus() == "denied":
		fmt.Println("Desktop:   turned off for Agent Checklist in the system's notification settings")
	default:
		fmt.Println("Desktop:   not set up (agentping config set desktop-notifications on)")
	}
	if n := spoolCount(); n > 0 {
		fmt.Printf("Queued:    %d alert(s) waiting to send\n", n)
	}
	if loadToken(cfg) != "" {
		fmt.Println("\nAdd another computer by running this there:")
		fmt.Println("  macOS, Linux:  curl -fsSL https://agent-checklist.com/install.sh | sh")
		fmt.Println("  Windows:       irm https://agent-checklist.com/install.ps1 | iex")
	}
	return nil
}

// configCommand shows or changes the settings in config.json that are meant to be changed by hand.
func configCommand(args []string) error {
	cfg := loadConfig()
	switch {
	case len(args) == 0:
		link := cfg.SessionLink
		if link == "" {
			link = "(Claude's own: claude.ai, or the Claude desktop app)"
		}
		fmt.Println("session-link          ", link)
		tools := make([]string, 0, len(cfg.SessionLinks))
		for tool := range cfg.SessionLinks {
			tools = append(tools, tool)
		}
		sort.Strings(tools)
		for _, tool := range tools {
			fmt.Printf("session-link --tool %-6s %s\n", tool, cfg.SessionLinks[tool])
		}
		printOpenInApp(cfg)
		fmt.Println("desktop-notifications ", onOff(!cfg.NoDesktopNotifications))
		fmt.Println("other-computers       ", onOff(!cfg.NoOtherComputers))
		fmt.Println("checklist-ai          ", onOff(checklistEnabled(cfg)))
		fmt.Println("session-names         ", onOff(!cfg.NoSessionNames))
		fmt.Println("rename-sessions       ", onOff(!cfg.NoRenameSessions))
		fmt.Println("auto-update           ", onOff(!cfg.NoAutoUpdate))
		fmt.Println("alert-details         ", onOff(!cfg.HideSessionLabel))
		fmt.Println("remote-prompts        ", onOff(cfg.RemotePrompts))
		for _, f := range cfg.RemoteFolders {
			fmt.Println("remote-folder         ", f)
		}
		fmt.Println("remote-computer-use   ", onOff(!cfg.NoRemoteComputerUse))
		if runtime.GOOS == "windows" {
			fmt.Println("run-as-admin          ", onOff(adminTaskExists()))
		}
		return nil
	case len(args) >= 2 && args[1] == "remote-prompts" || len(args) >= 2 && args[1] == "remote-folder" ||
		len(args) >= 2 && args[1] == "remote-computer-use":
		return remoteConfigCommand(cfg, args, os.Stdin, os.Stdout)
	case len(args) == 3 && args[0] == "set" && args[1] == "run-as-admin" && (args[2] == "on" || args[2] == "off"):
		return runAsAdminCommand(args[2] == "on")
	case len(args) >= 2 && (args[0] == "set" || args[0] == "unset") && args[1] == "session-link":
		return sessionLinkCommand(cfg, args[0] == "set", args[2:])
	case len(args) >= 2 && (args[0] == "set" || args[0] == "unset") && args[1] == "open-in-app":
		return openInAppCommand(cfg, args[0] == "set", args[2:])
	case len(args) == 3 && args[0] == "set" && args[1] == "desktop-notifications" &&
		(args[2] == "on" || args[2] == "off"):
		cfg.NoDesktopNotifications = args[2] == "off"
		if err := saveConfig(cfg); err != nil {
			return err
		}
		if cfg.NoDesktopNotifications {
			fmt.Println("✓ Alerts no longer show on this computer.")
			return nil
		}
		msg, err := setupDesktop()
		if err != nil {
			return err
		}
		fmt.Println(msg)
		return nil
	case len(args) == 3 && args[0] == "set" && args[1] == "alert-details" && (args[2] == "on" || args[2] == "off"):
		cfg.HideSessionLabel = args[2] == "off"
		if err := saveConfig(cfg); err != nil {
			return err
		}
		if cfg.HideSessionLabel {
			fmt.Println("✓ Alerts no longer carry the session's title, first prompt, or the command it's waiting on.")
		} else {
			fmt.Println("✓ Alerts carry the session's title or first prompt, and what it's waiting on, with secrets removed.")
		}
		return nil
	case len(args) == 3 && args[0] == "set" && args[1] == "other-computers" && (args[2] == "on" || args[2] == "off"):
		cfg.NoOtherComputers = args[2] == "off"
		if err := saveConfig(cfg); err != nil {
			return err
		}
		switch {
		case cfg.NoOtherComputers:
			fmt.Println("✓ This computer shows only its own sessions' alerts.")
		case cfg.NoDesktopNotifications:
			fmt.Println("✓ On, but alerts on this computer are off: agentping config set desktop-notifications on")
		default:
			fmt.Println("✓ Alerts from your other computers show on this one too.")
		}
		return nil
	case len(args) == 3 && args[0] == "set" && args[1] == "checklist-ai" && (args[2] == "on" || args[2] == "off"):
		cfg.NoChecklistAI = args[2] == "off"
		if err := saveConfig(cfg); err != nil {
			return err
		}
		if cfg.NoChecklistAI {
			fmt.Println("✓ New sessions from this computer get a checklist item named after them, without asking an AI.")
		} else {
			fmt.Println("✓ This computer's Claude Code (or Codex) sorts its new sessions into the app's checklist.")
		}
		return nil
	case len(args) == 3 && args[0] == "set" && args[1] == "session-names" && (args[2] == "on" || args[2] == "off"):
		cfg.NoSessionNames = args[2] == "off"
		if err := saveConfig(cfg); err != nil {
			return err
		}
		if cfg.NoSessionNames {
			fmt.Println("✓ Sessions keep the names Claude Code and Codex give them.")
		} else {
			fmt.Println("✓ This computer's Claude Code (or Codex) names its sessions for what they're working on.")
		}
		return nil
	case len(args) == 3 && args[0] == "set" && args[1] == "rename-sessions" && (args[2] == "on" || args[2] == "off"):
		cfg.NoRenameSessions = args[2] == "off"
		if err := saveConfig(cfg); err != nil {
			return err
		}
		if cfg.NoRenameSessions {
			fmt.Println("✓ Session names go on alerts only; Claude Code's and Codex's own titles are left alone.")
		} else {
			fmt.Println("✓ Session names are also set in Claude Code and Codex, unless you named the session yourself.")
		}
		return nil
	case len(args) == 3 && args[0] == "set" && args[1] == "auto-update" && (args[2] == "on" || args[2] == "off"):
		cfg.NoAutoUpdate = args[2] == "off"
		if err := saveConfig(cfg); err != nil {
			return err
		}
		if cfg.NoAutoUpdate {
			fmt.Println("✓ New versions won't install by themselves. Run agentping update when you want one.")
		} else {
			fmt.Println("✓ New versions install by themselves, through agentping watch.")
		}
		return nil
	default:
		return errors.New("usage: agentping config [" + sessionLinkUsage + " | " + openInAppUsage + " | " +
			"set desktop-notifications on|off | set other-computers on|off | set checklist-ai on|off | set session-names on|off | set rename-sessions on|off | set auto-update on|off | set alert-details on|off | " +
			remoteConfigUsage + " | " +
			runAsAdminUsage + "]")
	}
}

const sessionLinkUsage = "set session-link [--tool claude|codex|gemini|opencode|cursor|cmd] URL | unset session-link [--tool claude|codex|gemini|opencode|cursor|cmd]"

// sessionLinkCommand handles what comes after `config set session-link` or `config unset session-link`.
func sessionLinkCommand(cfg Config, set bool, args []string) error {
	tool := ""
	if len(args) >= 2 && args[0] == "--tool" {
		tool, args = args[1], args[2:]
		if !sessionLinkTools[tool] {
			return fmt.Errorf("--tool takes claude, codex, gemini, opencode, cursor or cmd, not %q", tool)
		}
	}
	if (set && len(args) != 1) || (!set && len(args) != 0) {
		return errors.New("usage: agentping config [" + sessionLinkUsage + "]")
	}
	link := ""
	if set {
		link = args[0]
		if err := checkSessionLinkTemplate(link); err != nil {
			return err
		}
	}
	switch {
	case tool == "":
		cfg.SessionLink = link
	case link == "":
		delete(cfg.SessionLinks, tool)
	default:
		if cfg.SessionLinks == nil {
			cfg.SessionLinks = map[string]string{}
		}
		cfg.SessionLinks[tool] = link
	}
	if err := saveConfig(cfg); err != nil {
		return err
	}
	who := "sessions on this computer"
	if tool != "" {
		who = tool + " on this computer"
	}
	switch {
	case link == "" && tool != "":
		fmt.Printf("✓ Alerts from %s no longer have a link of their own.\n", who)
	case link == "":
		fmt.Println("✓ Alerts link to sessions the way Claude gives them.")
	case !strings.Contains(link, "{session_id}"):
		fmt.Printf("✓ Alerts from %s now open %s, the same page for every session.\n", who, link)
	default:
		fmt.Printf("✓ Alerts from %s now open %s.\n", who, link)
	}
	if link != "" {
		fmt.Println("  A session on Remote Control or in the cloud keeps its own link.")
	}
	return nil
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}
