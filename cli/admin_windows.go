//go:build windows

package main

import (
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// The scheduled task behind run-as-admin (admin.go). It's registered by an elevated copy of agentping, started through
// UAC, and runs `agentping watch --detach` elevated at this user's sign-in, under conhost --headless like the Run key.

const adminTaskName = "AgentPingWatch"

func schtasks(args ...string) *exec.Cmd {
	cmd := exec.Command(filepath.Join(systemDir(), "schtasks.exe"), args...)
	hideConsole(cmd)
	return cmd
}

func adminTaskExists() bool {
	return schtasks("/query", "/tn", adminTaskName).Run() == nil
}

func processElevated() bool { return windows.GetCurrentProcessToken().IsElevated() }

// canElevate: already elevated, or an administrator whose rights UAC is holding back. A standard account would need
// someone else's password, and the task would then belong to that other account.
func canElevate() bool {
	t := windows.GetCurrentProcessToken()
	if t.IsElevated() {
		return true
	}
	var kind, n uint32
	if err := windows.GetTokenInformation(t, windows.TokenElevationType, (*byte)(unsafe.Pointer(&kind)), 4, &n); err != nil {
		return false
	}
	return kind == 3 // TokenElevationTypeLimited
}

func currentUserSID() (string, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", err
	}
	return u.User.Sid.String(), nil
}

func createAdminTask() error { return asAdmin("create") }

// deleteAdminTask asks Windows only if the user can't delete the task without admin rights.
func deleteAdminTask() error {
	if schtasks("/delete", "/tn", adminTaskName, "/f").Run() == nil || !adminTaskExists() {
		return nil
	}
	return asAdmin("delete")
}

// runAdminTask starts the watcher through the task, so it comes up elevated even when asked by a program that isn't.
func runAdminTask() error {
	if out, err := schtasks("/run", "/tn", adminTaskName).CombinedOutput(); err != nil {
		return fmt.Errorf("schtasks /run: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

// asAdmin does what (create or delete) right here when this process is elevated, and otherwise in a copy of agentping
// that Windows starts elevated after asking.
func asAdmin(what string) error {
	sid, err := currentUserSID()
	if err != nil {
		return err
	}
	if processElevated() {
		return adminTaskWork(what, sid)
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	result, err := os.CreateTemp("", "agentping-admin-*.txt")
	if err != nil {
		return err
	}
	result.Close()
	defer os.Remove(result.Name())
	params := strings.Join([]string{"admin-task", what, sid, windows.EscapeArg(result.Name())}, " ")
	code, err := shellExecuteRunAs(exe, params)
	if errors.Is(err, windows.ERROR_CANCELLED) {
		return errors.New("Windows asked and the answer was no, so nothing changed")
	}
	if err != nil {
		return err
	}
	if code != 0 {
		msg, _ := os.ReadFile(result.Name())
		if s := strings.TrimSpace(string(msg)); s != "" {
			return errors.New(s)
		}
		return fmt.Errorf("the admin copy of agentping exited with %d", code)
	}
	return nil
}

// adminTaskCommand is `agentping admin-task create|delete SID RESULTFILE`, run elevated by asAdmin. It only acts for the
// account that started it: an administrator's password typed for a standard account would make SID someone else.
func adminTaskCommand(args []string) error {
	if len(args) != 3 || (args[0] != "create" && args[0] != "delete") {
		return errors.New("usage: agentping admin-task create|delete SID RESULTFILE")
	}
	err := func() error {
		if !processElevated() {
			return errors.New("not running as administrator")
		}
		sid, err := currentUserSID()
		if err != nil {
			return err
		}
		if sid != args[1] {
			return errors.New("Windows started this as a different account; sign in to Windows as an administrator and try again")
		}
		if args[0] == "create" && !uacAsks() && !confirmedAtThePC() {
			return errors.New("not turned on: it has to be confirmed on this computer")
		}
		return adminTaskWork(args[0], sid)
	}()
	if err != nil {
		_ = os.WriteFile(args[2], []byte(err.Error()), 0o600)
	}
	return err
}

// uacAsks says whether Windows shows its prompt before elevating an administrator's program. Set to elevate without
// asking (ConsentPromptBehaviorAdmin 0), a session the app started could run run-as-admin on and nothing would stop it.
func uacAsks() bool {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System`,
		registry.QUERY_VALUE)
	if err != nil {
		return true // the defaults ask
	}
	defer k.Close()
	if v, _, err := k.GetIntegerValue("ConsentPromptBehaviorAdmin"); err == nil && v == 0 {
		return false
	}
	return true
}

// confirmedAtThePC asks in a box shown by this elevated process. A program without admin rights, such as computer use in
// a session the app started, can't click a window of a process with more rights (UIPI), so only a person at the PC can.
func confirmedAtThePC() bool {
	const mbYesNo, mbIconWarning, mbDefButton2, mbSystemModal, mbSetForeground, mbTopmost = 0x4, 0x30, 0x100, 0x1000,
		0x10000, 0x40000
	title, _ := windows.UTF16PtrFromString("Agent Checklist")
	text, _ := windows.UTF16PtrFromString("Run Agent Checklist as administrator?\n\n" + runAsAdminWarning)
	r, _ := windows.MessageBox(0, text, title, mbYesNo|mbIconWarning|mbDefButton2|mbSystemModal|mbSetForeground|mbTopmost)
	return r == 6 // IDYES
}

func adminTaskWork(what, sid string) error {
	if what == "delete" {
		if out, err := schtasks("/delete", "/tn", adminTaskName, "/f").CombinedOutput(); err != nil && adminTaskExists() {
			return fmt.Errorf("schtasks /delete: %s", strings.TrimSpace(string(out)))
		}
		return nil
	}
	exe, err := installedExe()
	if err != nil {
		return err
	}
	f, err := os.CreateTemp("", "agentping-task-*.xml")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(utf16LE(adminTaskXML(sid, exe)))
	f.Close()
	if err != nil {
		return err
	}
	if out, err := schtasks("/create", "/tn", adminTaskName, "/xml", f.Name(), "/f").CombinedOutput(); err != nil {
		return fmt.Errorf("schtasks /create: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

// adminTaskXML: at this user's sign-in, in their session (InteractiveToken, so no password is stored and computer use sees
// their desktop), with the most rights they have. No time limit (the default stops a task after 72 hours), on battery
// too, normal priority (the default is below normal, which every session would inherit).
func adminTaskXML(sid, exe string) string {
	esc := func(s string) string {
		var b strings.Builder
		_ = xml.EscapeText(&b, []byte(s))
		return b.String()
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Description>Starts agentping watch as administrator when you sign in (agentping config set run-as-admin off removes it).</Description>
  </RegistrationInfo>
  <Triggers>
    <LogonTrigger>
      <Enabled>true</Enabled>
      <UserId>%[1]s</UserId>
    </LogonTrigger>
  </Triggers>
  <Principals>
    <Principal id="Author">
      <UserId>%[1]s</UserId>
      <LogonType>InteractiveToken</LogonType>
      <RunLevel>HighestAvailable</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <AllowHardTerminate>true</AllowHardTerminate>
    <StartWhenAvailable>false</StartWhenAvailable>
    <RunOnlyIfNetworkAvailable>false</RunOnlyIfNetworkAvailable>
    <AllowStartOnDemand>true</AllowStartOnDemand>
    <Enabled>true</Enabled>
    <Hidden>false</Hidden>
    <RunOnlyIfIdle>false</RunOnlyIfIdle>
    <WakeToRun>false</WakeToRun>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
    <Priority>5</Priority>
  </Settings>
  <Actions Context="Author">
    <Exec>
      <Command>%[2]s</Command>
      <Arguments>--headless "%[3]s" watch --detach</Arguments>
    </Exec>
  </Actions>
</Task>
`, esc(sid), esc(filepath.Join(systemDir(), "conhost.exe")), esc(exe))
}

// utf16LE with a byte order mark: what schtasks /xml reads without complaint.
func utf16LE(s string) []byte {
	u := utf16.Encode([]rune(s))
	b := []byte{0xFF, 0xFE}
	for _, c := range u {
		b = append(b, byte(c), byte(c>>8))
	}
	return b
}

type shellExecuteInfo struct {
	cbSize       uint32
	fMask        uint32
	hwnd         windows.Handle
	lpVerb       *uint16
	lpFile       *uint16
	lpParameters *uint16
	lpDirectory  *uint16
	nShow        int32
	hInstApp     windows.Handle
	lpIDList     uintptr
	lpClass      *uint16
	hkeyClass    windows.Handle
	dwHotKey     uint32
	hIcon        windows.Handle
	hProcess     windows.Handle
}

var procShellExecuteEx = windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW")

// shellExecuteRunAs starts exe elevated (Windows shows its UAC prompt), waits for it, and returns its exit code.
func shellExecuteRunAs(exe, params string) (uint32, error) {
	const seeMaskNoCloseProcess, seeMaskNoAsync = 0x40, 0x100
	verb, _ := windows.UTF16PtrFromString("runas")
	file, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return 0, err
	}
	p, err := windows.UTF16PtrFromString(params)
	if err != nil {
		return 0, err
	}
	info := shellExecuteInfo{fMask: seeMaskNoCloseProcess | seeMaskNoAsync, lpVerb: verb, lpFile: file,
		lpParameters: p, nShow: windows.SW_HIDE}
	info.cbSize = uint32(unsafe.Sizeof(info))
	if r, _, e := procShellExecuteEx.Call(uintptr(unsafe.Pointer(&info))); r == 0 {
		if errno, ok := e.(syscall.Errno); ok && errno != 0 {
			return 0, errno
		}
		return 0, errors.New("ShellExecuteEx failed")
	}
	if info.hProcess == 0 {
		return 0, errors.New("Windows didn't start the admin copy of agentping")
	}
	defer windows.CloseHandle(info.hProcess)
	if _, err := windows.WaitForSingleObject(info.hProcess, windows.INFINITE); err != nil {
		return 0, err
	}
	var code uint32
	if err := windows.GetExitCodeProcess(info.hProcess, &code); err != nil {
		return 0, err
	}
	return code, nil
}
