package main

import (
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

// Where a session runs, read from the environment the hook inherits from the terminal (docs/PLAN.md §3).

var bundleApps = map[string]string{
	"com.apple.Terminal":             "Terminal",
	"com.googlecode.iterm2":          "iTerm",
	"com.microsoft.VSCode":           "VS Code",
	"com.microsoft.VSCodeInsiders":   "VS Code Insiders",
	"com.todesktop.230313mzl4w4u92":  "Cursor",
	"com.exafunction.windsurf":       "Windsurf",
	"dev.zed.Zed":                    "Zed",
	"dev.warp.Warp-Stable":           "Warp",
	"com.mitchellh.ghostty":          "Ghostty",
	"com.github.wez.wezterm":         "WezTerm",
	"net.kovidgoyal.kitty":           "kitty",
	"org.alacritty":                  "Alacritty",
	"io.alacritty":                   "Alacritty",
	"co.zeit.hyper":                  "Hyper",
	"com.anthropic.claudefordesktop": "Claude app",
	"com.openai.codex":               "Codex app",
	"com.google.android.studio":      "JetBrains",
}

// appName: the macOS bundle id first, since it tells Cursor from VS Code (both set TERM_PROGRAM=vscode).
func appName() string {
	if strings.Contains(os.Getenv("CLAUDE_CODE_ENTRYPOINT"), "desktop") {
		return "Claude app"
	}
	bundle := os.Getenv("__CFBundleIdentifier")
	if a, ok := bundleApps[bundle]; ok {
		return a
	}
	if strings.HasPrefix(bundle, "com.jetbrains.") {
		return "JetBrains"
	}
	switch tp := os.Getenv("TERM_PROGRAM"); tp {
	case "Apple_Terminal":
		return "Terminal"
	case "iTerm.app":
		return "iTerm"
	case "vscode":
		if os.Getenv("CURSOR_TRACE_ID") != "" {
			return "Cursor"
		}
		return "VS Code"
	case "WarpTerminal":
		return "Warp"
	case "":
		if codexDesktopApp() {
			return "Codex app"
		}
		if os.Getenv("WT_SESSION") != "" {
			return "Windows Terminal"
		}
		return ""
	default:
		return truncate(tp, 40)
	}
}

// codexDesktopApp: the session runs in OpenAI's Codex desktop app (ChatGPT.app on macOS). Its app server gives hooks
// neither a bundle id nor TERM_PROGRAM, only its own CODEX_ variables.
func codexDesktopApp() bool {
	return os.Getenv("CODEX_INTERNAL_ORIGINATOR_OVERRIDE") != "" || os.Getenv("CODEX_APP_RUNTIME_CLI_PATH") != ""
}

// codexAppLink selects a thread in the Codex desktop app. Only this computer's notification uses it: phones can't open
// it.
func codexAppLink(threadID string) string {
	if threadID == "" || !codexDesktopApp() || os.Getenv("TERM_PROGRAM") != "" {
		return ""
	}
	return "codex://threads/" + url.PathEscape(threadID)
}

var itermSession = regexp.MustCompile(`^w(\d+)t(\d+)p(\d+):`)

// tabHint is a short hint a person can match to their screen; the TTY when the terminal gives nothing better.
func tabHint() string {
	if pane := os.Getenv("TMUX_PANE"); pane != "" {
		if out, err := exec.Command("tmux", "display-message", "-p", "-t", pane, "#S:#I.#P").Output(); err == nil {
			if t := strings.TrimSpace(string(out)); t != "" {
				return truncate("tmux "+t, 40)
			}
		}
	}
	if m := itermSession.FindStringSubmatch(os.Getenv("ITERM_SESSION_ID")); m != nil {
		w, _ := strconv.Atoi(m[1])
		t, _ := strconv.Atoi(m[2])
		p, _ := strconv.Atoi(m[3])
		hint := fmt.Sprintf("window %d, tab %d", w+1, t+1)
		if p != 0 {
			hint += fmt.Sprintf(", pane %d", p+1)
		}
		return hint
	}
	if id := os.Getenv("KITTY_WINDOW_ID"); id != "" {
		return truncate("window "+id, 40)
	}
	if id := os.Getenv("WEZTERM_PANE"); id != "" {
		return truncate("pane "+id, 40)
	}
	return truncate(ttyName(), 40)
}

// ttyName is the hook's terminal, e.g. ttys004, or "" when it has none.
func ttyName() string {
	if runtime.GOOS == "windows" {
		return ""
	}
	out, err := exec.Command("ps", "-o", "tty=", "-p", strconv.Itoa(os.Getpid())).Output()
	if err != nil {
		return ""
	}
	switch t := strings.TrimSpace(string(out)); t {
	case "", "?", "??":
		return ""
	default:
		return t
	}
}

// sessionPlace is where a session runs on this computer, so a click on its notification can bring it back
// (desktop.go). It's read in the hook, which inherits the terminal's environment.
type sessionPlace struct {
	bundle, iterm, tty, tmux string
	window                   uint64 // Windows: the top-level window the session runs in
	exe                      string
}

func currentPlace() *sessionPlace {
	p := &sessionPlace{bundle: os.Getenv("__CFBundleIdentifier"), tmux: os.Getenv("TMUX_PANE")}
	if strings.Contains(os.Getenv("CLAUDE_CODE_ENTRYPOINT"), "desktop") {
		p.bundle = "com.anthropic.claudefordesktop"
	} else if p.bundle == "" && os.Getenv("TERM_PROGRAM") == "" && codexDesktopApp() {
		p.bundle = "com.openai.codex"
	}
	if _, id, ok := strings.Cut(os.Getenv("ITERM_SESSION_ID"), ":"); ok {
		p.iterm = id
	}
	if t := ttyName(); t != "" {
		p.tty = "/dev/" + t
	}
	p.window, p.exe = sessionWindow()
	return p
}

var (
	remoteSessionID  = regexp.MustCompile(`^(session|cse)_([A-Za-z0-9_-]+)$`)
	desktopSessionID = regexp.MustCompile(`^local_[A-Za-z0-9-]{1,64}$`)
)

// claudeSessionLink opens the session again from an alert, where Claude Code gives it an address: claude.ai for a
// Remote Control or cloud session (it works from the phone too), else the Claude desktop app's link for one of its
// local sessions. A plain terminal session has none.
//
// Apps started from a desktop-app session inherit its CLAUDE_CODE_HOST_SESSION_ID (VS Code did), so that one only
// counts when this session is the desktop app's own.
func claudeSessionLink() string {
	for _, k := range []string{"CLAUDE_CODE_BRIDGE_SESSION_ID", "CLAUDE_CODE_REMOTE_SESSION_ID"} {
		// claude.ai names sessions session_…; Claude Code may hold the same id as cse_….
		if m := remoteSessionID.FindStringSubmatch(os.Getenv(k)); m != nil {
			return "https://claude.ai/code/session_" + m[2]
		}
	}
	if !strings.Contains(os.Getenv("CLAUDE_CODE_ENTRYPOINT"), "desktop") {
		return ""
	}
	return desktopAppLink(os.Getenv("CLAUDE_CODE_HOST_SESSION_ID"))
}

func desktopAppLink(hostSessionID string) string {
	if desktopSessionID.MatchString(hostSessionID) {
		return "claude://code/continue?session=" + hostSessionID
	}
	return ""
}
