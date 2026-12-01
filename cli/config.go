package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/zalando/go-keyring"
)

const defaultURL = "https://pingback-api.ericksontalaue.workers.dev"

// Config is what agentping keeps in config.json. The machine token is not in here: it lives in the OS keychain
// (macOS Keychain, Windows Credential Manager, Secret Service on Linux), or in a 0600 file where there is none.
type Config struct {
	URL         string `json:"url"`
	MachineID   string `json:"machine_id,omitempty"`
	MachineName string `json:"machine_name,omitempty"`
	// The account email, so the next login can ask that account's phones to approve.
	Email string `json:"email,omitempty"`
	// Skip "finished" alerts for turns shorter than this. 0 by default: a quick turn is still a turn you may be waiting
	// on. needs_input always goes.
	MinDurationS int `json:"min_duration_s"`
	// Don't send the session's title, its first prompt, or what it's waiting on (`config set alert-details off`).
	HideSessionLabel bool `json:"hide_session_label,omitempty"`
	// Where an alert's "Open session" goes, e.g. https://viewer.example/s/{session_id}; empty uses Claude's own.
	SessionLink string `json:"session_link,omitempty"`
	// The same for one tool (claude, codex, cmd), which wins over SessionLink. See withSessionLink.
	SessionLinks map[string]string `json:"session_links,omitempty"`
	// Web addresses whose links open in an app on this computer, and that app's link (openinapp.go).
	OpenInApp map[string]string `json:"open_in_app,omitempty"`
	// Don't show alerts on this computer too (desktop.go).
	NoDesktopNotifications bool `json:"no_desktop_notifications,omitempty"`
	// Don't show the alerts of the account's other computers here (elsewhere.go).
	NoOtherComputers bool `json:"no_other_computers,omitempty"`
	// Don't sort this computer's sessions into the app's checklist with its own AI (checklist.go).
	NoChecklistAI bool `json:"no_checklist_ai,omitempty"`
	// Don't have the AI name this computer's sessions (names.go).
	NoSessionNames bool `json:"no_session_names,omitempty"`
	// Name sessions on alerts only, leaving Claude Code's and Codex's own titles alone (names.go).
	NoRenameSessions bool `json:"no_rename_sessions,omitempty"`
	// Don't let agentping watch install new versions (update.go).
	NoAutoUpdate bool `json:"no_auto_update,omitempty"`
	// Remote prompts (remote.go): the app may start Claude Code sessions here, in these folders only. Off by default.
	RemotePrompts bool     `json:"remote_prompts,omitempty"`
	RemoteFolders []string `json:"remote_folders,omitempty"`
	// Start remote sessions without the computer use MCP server.
	NoRemoteComputerUse bool `json:"no_remote_computer_use,omitempty"`
	// Log each send to hook.log.
	Debug       bool `json:"debug,omitempty"`
	TokenInFile bool `json:"token_in_file,omitempty"`
}

const keyringService = "Agent Ping"
const keyringUser = "machine-token"

// configDir is ~/.config/agentping (%AppData%\agentping on Windows), or $AGENTPING_HOME for tests.
func configDir() string {
	if d := os.Getenv("AGENTPING_HOME"); d != "" {
		return d
	}
	if runtime.GOOS == "windows" {
		if d, err := os.UserConfigDir(); err == nil {
			return filepath.Join(d, "agentping")
		}
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "agentping")
}

// migrateConfigDir moves ~/.config/pingback (%AppData%\pingback), from when the CLI was called pingback, to
// configDir, so an existing sign-in, settings and queued alerts carry over. It does nothing once the new one exists.
func migrateConfigDir() {
	if os.Getenv("AGENTPING_HOME") != "" {
		return
	}
	dir := configDir()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		return
	}
	old := filepath.Join(filepath.Dir(dir), "pingback")
	if fi, err := os.Stat(old); err == nil && fi.IsDir() {
		if os.Rename(old, dir) != nil && stopWatcher() {
			// The old watcher holds watch.log open, and Windows won't rename a folder with an open file. It answers on the
			// same port as the new one.
			for i := 0; i < 20 && os.Rename(old, dir) != nil; i++ {
				time.Sleep(100 * time.Millisecond)
			}
		}
	}
}

// defaultMinDurationS: "finished" alerts skip turns shorter than this, so by default none are skipped.
const defaultMinDurationS = 0

// trimBOM drops the UTF-8 BOM that Windows PowerShell and older editors put at the start of a file, which JSON and TOML
// parsers refuse.
func trimBOM(b []byte) []byte {
	return []byte(strings.TrimPrefix(string(b), "\xef\xbb\xbf"))
}

func loadConfig() Config {
	cfg := Config{URL: defaultURL, MinDurationS: defaultMinDurationS}
	if b, err := os.ReadFile(filepath.Join(configDir(), "config.json")); err == nil {
		_ = json.Unmarshal(trimBOM(b), &cfg)
	}
	// 30 was the default until 2026-11-06 and 2 until 2026-11-07, and saveConfig wrote them to every config.json. No
	// command sets this, so either one there is an old default rather than anyone's choice.
	if cfg.MinDurationS == 30 || cfg.MinDurationS == 2 {
		cfg.MinDurationS = defaultMinDurationS
	}
	if u := os.Getenv("AGENTPING_URL"); u != "" {
		cfg.URL = u
	}
	cfg.URL = strings.TrimRight(cfg.URL, "/")
	return cfg
}

func saveConfig(cfg Config) error {
	if err := os.MkdirAll(configDir(), 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(cfg, "", "  ")
	return writeFileAtomic(filepath.Join(configDir(), "config.json"), append(b, '\n'), 0o600)
}

// loadToken returns the machine token: $AGENTPING_TOKEN, else the keychain, else the token file.
func loadToken(cfg Config) string {
	if t := os.Getenv("AGENTPING_TOKEN"); t != "" {
		return t
	}
	if !cfg.TokenInFile && os.Getenv("AGENTPING_NO_KEYRING") == "" {
		if t, err := keyring.Get(keyringService, keyringUser); err == nil {
			return t
		}
	}
	b, err := os.ReadFile(filepath.Join(configDir(), "token"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// saveToken stores the token in the keychain, falling back to a 0600 file. It reports which it used.
func saveToken(cfg *Config, token string) (where string, err error) {
	if os.Getenv("AGENTPING_NO_KEYRING") == "" {
		if err := keyring.Set(keyringService, keyringUser, token); err == nil {
			cfg.TokenInFile = false
			_ = os.Remove(filepath.Join(configDir(), "token"))
			return keychainName(), nil
		}
	}
	if err := os.MkdirAll(configDir(), 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(configDir(), "token")
	if err := writeFileAtomic(path, []byte(token+"\n"), 0o600); err != nil {
		return "", err
	}
	cfg.TokenInFile = true
	return path, nil
}

// keychainName is what people call the place the token is kept.
func keychainName() string {
	if runtime.GOOS == "windows" {
		return "Windows Credential Manager"
	}
	return "the system keychain"
}

func deleteToken() error {
	var err error
	if os.Getenv("AGENTPING_NO_KEYRING") == "" {
		err = keyring.Delete(keyringService, keyringUser)
		if errors.Is(err, keyring.ErrNotFound) {
			err = nil
		}
	}
	if rmErr := os.Remove(filepath.Join(configDir(), "token")); rmErr != nil && !os.IsNotExist(rmErr) {
		return rmErr
	}
	return err
}

// writeFileAtomic writes next to path and renames, so a crash never leaves a half-written settings file.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil && runtime.GOOS != "windows" {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	// On Windows a rename fails while anyone has the file open, and a hook reading config.json or antivirus looking at a new
	// file does for a moment. Without this, enqueue drops the alert and config set fails with "Access is denied".
	for i := 0; ; i++ {
		err := os.Rename(tmp.Name(), path)
		if err == nil || runtime.GOOS != "windows" || i == 40 {
			return err
		}
		time.Sleep(25 * time.Millisecond)
	}
}
