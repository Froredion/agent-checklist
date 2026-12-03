//go:build windows

package main

import (
	"crypto/rand"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// Toasts on Windows, shown as "Agent Checklist" (an AppUserModelID registered under HKCU) through Windows PowerShell's
// WinRT access, so agentping needs no cgo. A click opens agentping-pingback://focus/<key>, which Windows hands to
// `agentping focus`; the key names a record on disk, so a web page can't make the handler open anything.

//go:embed assets/agentping.png
var agentPingIcon []byte

const (
	aumid         = "AgentPing.Pingback"
	toastGroup    = "agentping"
	focusProtocol = "agentping-pingback"
)

var (
	user32                       = windows.NewLazySystemDLL("user32.dll")
	kernel32                     = windows.NewLazySystemDLL("kernel32.dll")
	procGetConsoleWindow         = kernel32.NewProc("GetConsoleWindow")
	procGetAncestor              = user32.NewProc("GetAncestor")
	procIsWindowVisible          = user32.NewProc("IsWindowVisible")
	procIsWindow                 = user32.NewProc("IsWindow")
	procIsIconic                 = user32.NewProc("IsIconic")
	procShowWindow               = user32.NewProc("ShowWindow")
	procSetForegroundWindow      = user32.NewProc("SetForegroundWindow")
	procEnumWindows              = user32.NewProc("EnumWindows")
	procGetWindow                = user32.NewProc("GetWindow")
	procGetWindowThreadProcessId = user32.NewProc("GetWindowThreadProcessId")
	procKeybdEvent               = user32.NewProc("keybd_event")
	procAttachConsole            = kernel32.NewProc("AttachConsole")
	procFreeConsole              = kernel32.NewProc("FreeConsole")
	shell32                      = windows.NewLazySystemDLL("shell32.dll")
	procShellExecute             = shell32.NewProc("ShellExecuteW")
)

func iconPath() string  { return filepath.Join(configDir(), "agentping.png") }
func toastsDir() string { return filepath.Join(configDir(), "toasts") }

// setupDesktop registers Agent Checklist as a toast sender and the click handler.
func setupDesktop() (string, error) {
	exe, err := installedExe()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(configDir(), 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(iconPath(), agentPingIcon, 0o644); err != nil {
		return "", err
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, `Software\Classes\AppUserModelId\`+aumid, registry.SET_VALUE)
	if err != nil {
		return "", err
	}
	_ = k.SetStringValue("DisplayName", "Agent Checklist")
	_ = k.SetStringValue("IconUri", iconPath())
	k.Close()

	k, _, err = registry.CreateKey(registry.CURRENT_USER, `Software\Classes\`+focusProtocol, registry.SET_VALUE)
	if err != nil {
		return "", err
	}
	_ = k.SetStringValue("", "URL:Agent Checklist")
	_ = k.SetStringValue("URL Protocol", "")
	k.Close()
	k, _, err = registry.CreateKey(registry.CURRENT_USER, `Software\Classes\`+focusProtocol+`\shell\open\command`,
		registry.SET_VALUE)
	if err != nil {
		return "", err
	}
	// conhost --headless runs the console program without opening a window (or a Windows Terminal tab).
	conhost := filepath.Join(systemDir(), "conhost.exe")
	_ = k.SetStringValue("", `"`+conhost+`" --headless "`+exe+`" focus "%1"`)
	k.Close()
	if desktopStatus() == "denied" {
		return "! Notifications from Agent Checklist are off: turn them on in Settings > System > Notifications", nil
	}
	return "✓ Notifications on this PC are on (Agent Checklist)", nil
}

func uninstallDesktop() {
	// A toast left in the notification center would open Windows' "Pick an app" once the link is gone.
	runPowerShell(clearScript)
	_ = registry.DeleteKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Notifications\Settings\`+aumid)
	_ = registry.DeleteKey(registry.CURRENT_USER, `Software\Classes\AppUserModelId\`+aumid)
	for _, k := range []string{`\shell\open\command`, `\shell\open`, `\shell`, ``} {
		_ = registry.DeleteKey(registry.CURRENT_USER, `Software\Classes\`+focusProtocol+k)
	}
	_ = os.RemoveAll(toastsDir())
	_ = os.RemoveAll(showingDir())
	_ = os.RemoveAll(filepath.Join(configDir(), "icons"))
	_ = os.Remove(iconPath())
}

// desktopStatus: authorized once registered, denied when the user turned Agent Checklist off in Settings.
func desktopStatus() string {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Classes\AppUserModelId\`+aumid, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	k.Close()
	k, err = registry.OpenKey(registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\Notifications\Settings\`+aumid, registry.QUERY_VALUE)
	if err == nil {
		defer k.Close()
		if v, _, err := k.GetIntegerValue("Enabled"); err == nil && v == 0 {
			return "denied"
		}
	}
	return "authorized"
}

// The toast script reads everything from the environment, so nothing needs quoting for PowerShell.
const toastScript = `
$ErrorActionPreference = 'Stop'
$xml = $env:PB_XML
if ($env:PB_EXE -and -not (Test-Path -LiteralPath $env:PB_ICON)) {
  try {
    Add-Type -AssemblyName System.Drawing
    New-Item -ItemType Directory -Force -Path (Split-Path $env:PB_ICON) | Out-Null
    [System.Drawing.Icon]::ExtractAssociatedIcon($env:PB_EXE).ToBitmap().Save($env:PB_ICON)
  } catch {}
}
if (-not ($env:PB_ICON -and (Test-Path -LiteralPath $env:PB_ICON))) { $xml = $xml -replace '<image [^>]*/>', '' }
[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] | Out-Null
[Windows.Data.Xml.Dom.XmlDocument, Windows.Data.Xml.Dom.XmlDocument, ContentType = WindowsRuntime] | Out-Null
$doc = New-Object Windows.Data.Xml.Dom.XmlDocument
$doc.LoadXml($xml)
$toast = [Windows.UI.Notifications.ToastNotification]::new($doc)
$toast.Tag = $env:PB_TAG
$toast.Group = $env:PB_GROUP
# Starting PowerShell takes longer than a resolve can: if this alert was cleared meanwhile, there's nothing to show.
if ($env:PB_SHOWING -and -not (Test-Path -LiteralPath $env:PB_SHOWING)) { return }
[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier($env:PB_AUMID).Show($toast)
`

const clearScript = `
[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] | Out-Null
[Windows.UI.Notifications.ToastNotificationManager]::History.Clear($env:PB_AUMID)
`

const removeScript = `
[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] | Out-Null
[Windows.UI.Notifications.ToastNotificationManager]::History.Remove($env:PB_TAG, $env:PB_GROUP, $env:PB_AUMID)
`

func showDesktop(a desktopAlert) {
	if desktopStatus() == "" || !handlerIsThisExe() {
		// Not registered yet (install never ran): register on the way. Without it Windows drops the toast.
		// Registered from another path (the exe moved): without this a click silently does nothing.
		_, _ = setupDesktop()
	}
	key := saveToastRecord(a)
	var icon string
	if a.Exe != "" {
		icon = filepath.Join(configDir(), "icons", strings.TrimSuffix(filepath.Base(a.Exe), ".exe")+".png")
	}
	var b strings.Builder
	b.WriteString(`<toast activationType="protocol" launch="` + focusProtocol + `://focus/` + key + `"><visual>`)
	b.WriteString(`<binding template="ToastGeneric">`)
	for _, t := range []string{a.Title, a.Subtitle, a.Body} {
		if t != "" {
			b.WriteString("<text>" + xmlText(t) + "</text>")
		}
	}
	if icon != "" {
		src := url.URL{Scheme: "file", Path: "/" + filepath.ToSlash(icon)}
		b.WriteString(`<image placement="appLogoOverride" src="` + xmlText(src.String()) + `"/>`)
	}
	b.WriteString(`</binding></visual></toast>`)
	var showing string
	if p := filepath.Join(showingDir(), a.ID+".json"); a.Clicked != "" {
		// Only if the record was really written: in a read-only config folder the toast must still show.
		if _, err := os.Stat(p); err == nil {
			showing = p
		}
	}
	runPowerShell(toastScript, "PB_XML="+b.String(), "PB_TAG="+a.ID, "PB_EXE="+a.Exe, "PB_ICON="+icon, "PB_SHOWING="+showing)
}

// handlerIsThisExe says whether a click on a toast would run this copy of agentping.
func handlerIsThisExe() bool {
	exe, err := os.Executable()
	if err != nil {
		return true
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Classes\`+focusProtocol+`\shell\open\command`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	v, _, err := k.GetStringValue("")
	return err == nil && strings.Contains(strings.ToLower(v), strings.ToLower(`"`+exe+`"`))
}

func removeDesktop(id string) {
	runPowerShell(removeScript, "PB_TAG="+id)
}

func runPowerShell(script string, env ...string) {
	ps := filepath.Join(systemDir(), "WindowsPowerShell", "v1.0", "powershell.exe")
	// -EncodedCommand takes the script as base64 of UTF-16LE, so the hook can start it and leave.
	u := utf16.Encode([]rune(script))
	b := make([]byte, 2*len(u))
	for i, c := range u {
		b[2*i], b[2*i+1] = byte(c), byte(c>>8)
	}
	cmd := exec.Command(ps, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-EncodedCommand",
		base64.StdEncoding.EncodeToString(b))
	// Inherited from a PowerShell 7 terminal, PSModulePath stops Windows PowerShell loading its own cmdlets (update.go).
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); !strings.EqualFold(name, "PSModulePath") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, append(env, "PB_GROUP="+toastGroup, "PB_AUMID="+aumid)...)
	startPowerShell(cmd)
}

// startPowerShell is a variable so tests can wait for the script and read its errors. Not detach: PowerShell started
// without a console exits 0 having run nothing, so no toast would ever show (found on a real PC).
var startPowerShell = func(cmd *exec.Cmd) {
	hideConsole(cmd)
	if cmd.Start() == nil {
		_ = cmd.Process.Release()
	}
}

func xmlText(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// The record a click looks up: which window to bring forward, or which link to open.
type toastRecord struct {
	ID     string `json:"id,omitempty"` // the session's notification id: a click counts as looking at it (looked.go)
	Window uint64 `json:"window,omitempty"`
	Link   string `json:"link,omitempty"`
	Claude bool   `json:"claude,omitempty"` // the Claude desktop app: its link selects the session
}

func saveToastRecord(a desktopAlert) string {
	var r [8]byte
	rand.Read(r[:])
	key := hex.EncodeToString(r[:])
	if os.MkdirAll(toastsDir(), 0o700) != nil {
		return key
	}
	if entries, err := os.ReadDir(toastsDir()); err == nil {
		for _, e := range entries {
			if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > 7*24*time.Hour {
				_ = os.Remove(filepath.Join(toastsDir(), e.Name()))
			}
		}
	}
	b, _ := json.Marshal(toastRecord{ID: a.ID, Window: a.Window, Link: a.Link, Claude: strings.HasPrefix(a.Link, "claude://")})
	_ = os.WriteFile(filepath.Join(toastsDir(), key+".json"), b, 0o600)
	return key
}

// focusCommand handles a click on a toast: agentping-pingback://focus/<key>.
func focusCommand(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: agentping focus agentping-pingback://focus/KEY")
	}
	key := strings.Trim(strings.TrimPrefix(args[0], focusProtocol+"://focus/"), "/")
	for _, c := range key {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return errors.New("bad focus key")
		}
	}
	b, err := os.ReadFile(filepath.Join(toastsDir(), key+".json"))
	if err != nil {
		return err
	}
	var rec toastRecord
	if err := json.Unmarshal(b, &rec); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(showingDir(), rec.ID+".json")); rec.ID != "" && err == nil {
		_ = os.WriteFile(clickedPath(rec.ID), nil, 0o600)
	}
	if rec.Claude || rec.Window == 0 || !bringForward(uintptr(rec.Window)) {
		if rec.Link != "" && validSessionLink(rec.Link) {
			return shellOpen(rec.Link)
		}
	}
	return nil
}

func bringForward(hwnd uintptr) bool {
	if ok, _, _ := procIsWindow.Call(hwnd); ok == 0 {
		return false
	}
	if iconic, _, _ := procIsIconic.Call(hwnd); iconic != 0 {
		procShowWindow.Call(hwnd, 9) // SW_RESTORE
	}
	// Windows only lets the process that has the user's last input take the foreground; a tap of Alt counts.
	procKeybdEvent.Call(0x12, 0, 0, 0)
	procKeybdEvent.Call(0x12, 0, 2, 0) // KEYEVENTF_KEYUP
	ok, _, _ := procSetForegroundWindow.Call(hwnd)
	return ok != 0
}

func shellOpen(link string) error {
	verb, _ := syscall.UTF16PtrFromString("open")
	file, err := syscall.UTF16PtrFromString(link)
	if err != nil {
		return err
	}
	r, _, _ := procShellExecute.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(file)), 0, 0, 1)
	if r <= 32 {
		return errors.New("couldn't open " + link)
	}
	return nil
}

// sessionWindow finds the top-level window the session runs in: the console's owner (Windows Terminal owns the
// pseudo console's window), else the first ancestor process with a visible window (VS Code, Cursor).
func sessionWindow() (uint64, string) {
	if h, _, _ := procGetConsoleWindow.Call(); h != 0 {
		root, _, _ := procGetAncestor.Call(h, 3) // GA_ROOTOWNER
		if vis, _, _ := procIsWindowVisible.Call(root); root != 0 && vis != 0 {
			return uint64(root), windowExe(root)
		}
	}
	// Looking at another process's console means leaving this one, and whatever this prints afterwards goes nowhere. A hook
	// prints to no console; `agentping test` in VS Code's terminal or over SSH, a pseudo console with a hidden window, does.
	consoles := lookAtConsoles && !isTerminal(os.Stdin) && !isTerminal(os.Stdout) && !isTerminal(os.Stderr)
	parents := parentPIDs()
	pid := uint32(os.Getpid())
	for i := 0; i < 16; i++ {
		ppid, ok := parents[pid]
		if !ok || ppid == 0 || ppid == pid {
			break
		}
		pid = ppid
		// A console first: a real Claude Code hook has none of its own, and when Windows hands a console started from the
		// Start menu or Run to Windows Terminal, Terminal isn't an ancestor. The first ancestor with a window would be
		// Explorer's invisible helper (found on a real PC).
		if consoles {
			if h := consoleWindowOf(pid); h != 0 {
				return uint64(h), windowExe(h)
			}
		}
		if h := visibleWindowOf(pid); h != 0 {
			return uint64(h), windowExe(h)
		}
	}
	return 0, ""
}

// lookAtConsoles is off in go test, which needs its console: without one, each program a later test starts opens its own.
var lookAtConsoles = true

// consoleWindowOf is the visible top-level window of pid's console. Windows Terminal owns its pseudo console's window, so
// this finds it wherever the session started.
func consoleWindowOf(pid uint32) uintptr {
	procFreeConsole.Call()
	if ok, _, _ := procAttachConsole.Call(uintptr(pid)); ok == 0 {
		return 0
	}
	defer procFreeConsole.Call()
	h, _, _ := procGetConsoleWindow.Call()
	if h == 0 {
		return 0
	}
	root, _, _ := procGetAncestor.Call(h, 3) // GA_ROOTOWNER
	if vis, _, _ := procIsWindowVisible.Call(root); root != 0 && vis != 0 {
		return root
	}
	return 0
}

func parentPIDs() map[uint32]uint32 {
	m := map[uint32]uint32{}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return m
	}
	defer windows.CloseHandle(snap)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		m[e.ProcessID] = e.ParentProcessID
	}
	return m
}

func visibleWindowOf(pid uint32) uintptr {
	var found uintptr
	cb := syscall.NewCallback(func(h, _ uintptr) uintptr {
		var p uint32
		procGetWindowThreadProcessId.Call(h, uintptr(unsafe.Pointer(&p)))
		if p != pid {
			return 1
		}
		vis, _, _ := procIsWindowVisible.Call(h)
		owner, _, _ := procGetWindow.Call(h, 4) // GW_OWNER
		if vis != 0 && owner == 0 {
			found = h
			return 0
		}
		return 1
	})
	procEnumWindows.Call(cb, 0)
	return found
}

func windowExe(h uintptr) string {
	var pid uint32
	procGetWindowThreadProcessId.Call(h, uintptr(unsafe.Pointer(&pid)))
	p, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(p)
	buf := make([]uint16, windows.MAX_PATH)
	n := uint32(len(buf))
	if windows.QueryFullProcessImageName(p, 0, &buf[0], &n) != nil {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}

// Windows: only a click on a toast counts as looking (looked.go); which console tab is in front isn't known.
func frontNow([]string) (frontSession, bool) { return frontSession{}, false }

func tmuxPaneActive(string) bool { return false }
