//go:build windows

package main

import (
	"encoding/xml"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// psRuns makes runPowerShell wait for its script, and returns each run's environment and output.
func psRuns(t *testing.T, run bool) *[]psRun {
	var runs []psRun
	prev := startPowerShell
	t.Cleanup(func() { startPowerShell = prev })
	startPowerShell = func(cmd *exec.Cmd) {
		r := psRun{env: cmd.Env}
		if run {
			out, err := cmd.CombinedOutput()
			r.out, r.err = string(out), err
		}
		runs = append(runs, r)
	}
	return &runs
}

type psRun struct {
	env []string
	out string
	err error
}

func (r psRun) get(k string) string {
	for _, e := range r.env {
		if v, ok := strings.CutPrefix(e, k+"="); ok {
			return v
		}
	}
	return ""
}

func TestToastXML(t *testing.T) {
	t.Setenv("AGENTPING_HOME", t.TempDir())
	runs := psRuns(t, false)
	showDesktop(desktopAlert{ID: "agentping-abc", Title: `✅ a<b> & "c" finished`, Subtitle: "Claude Code in Windows Terminal",
		Body: "line 1\nline 2", Window: 1234, Exe: `C:\Program Files\WindowsApps\WindowsTerminal.exe`,
		Link: "claude://code/continue?session=local_x&y=1"})
	if len(*runs) != 1 {
		t.Fatalf("%d PowerShell runs, want 1", len(*runs))
	}
	r := (*runs)[0]
	doc := r.get("PB_XML")
	var toast struct {
		Launch string   `xml:"launch,attr"`
		Texts  []string `xml:"visual>binding>text"`
		Image  struct {
			Src string `xml:"src,attr"`
		} `xml:"visual>binding>image"`
	}
	if err := xml.Unmarshal([]byte(doc), &toast); err != nil {
		t.Fatalf("toast XML doesn't parse: %v\n%s", err, doc)
	}
	if len(toast.Texts) != 3 || toast.Texts[0] != `✅ a<b> & "c" finished` {
		t.Fatalf("texts %q", toast.Texts)
	}
	if r.get("PB_TAG") != "agentping-abc" || !strings.HasSuffix(r.get("PB_ICON"), `icons\WindowsTerminal.png`) ||
		!strings.HasPrefix(toast.Image.Src, "file:///") {
		t.Fatalf("tag %q icon %q src %q", r.get("PB_TAG"), r.get("PB_ICON"), toast.Image.Src)
	}
	// The click link names a record on disk with the window and link.
	key, ok := strings.CutPrefix(toast.Launch, focusProtocol+"://focus/")
	if !ok {
		t.Fatalf("launch %q", toast.Launch)
	}
	b, err := os.ReadFile(filepath.Join(toastsDir(), key+".json"))
	if err != nil || !strings.Contains(string(b), `"window":1234`) || !strings.Contains(string(b), `"claude":true`) {
		t.Fatalf("record %s, %v", b, err)
	}
}

func TestFocusCommand(t *testing.T) {
	t.Setenv("AGENTPING_HOME", t.TempDir())
	for _, bad := range []string{"agentping-pingback://focus/../../x", "agentping-pingback://focus/ZZZ"} {
		if focusCommand([]string{bad}) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	// A record whose window is gone and has no link: nothing to do, but the click still counts as looking.
	os.MkdirAll(toastsDir(), 0o700)
	os.MkdirAll(showingDir(), 0o700)
	os.WriteFile(filepath.Join(toastsDir(), "00ff.json"), []byte(`{"id":"agentping-1","window":1}`), 0o600)
	os.WriteFile(filepath.Join(showingDir(), "agentping-1.json"), []byte(`{}`), 0o600)
	if err := focusCommand([]string{"agentping-pingback://focus/00ff/"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(clickedPath("agentping-1")); err != nil {
		t.Fatal("click not recorded")
	}
}

func init() {
	lookAtConsoles = os.Getenv("AGENTPING_TEST_CONPTY_CHILD") != ""
}

// In a plain pseudo console (VS Code's terminal, SSH) the window is hidden, so sessionWindow walks up the ancestors. That mustn't
// cost this process its console: the last line of `agentping test` and of `install` went nowhere.
func TestSessionWindowKeepsThePseudoConsole(t *testing.T) {
	if os.Getenv("AGENTPING_TEST_CONPTY_CHILD") != "" {
		sessionWindow()
		os.Stdout.WriteString("still-printing\n")
		return
	}
	var inR, inW, outR, outW windows.Handle
	if err := windows.CreatePipe(&inR, &inW, nil, 0); err != nil {
		t.Fatal(err)
	}
	if err := windows.CreatePipe(&outR, &outW, nil, 0); err != nil {
		t.Fatal(err)
	}
	var pc windows.Handle
	if err := windows.CreatePseudoConsole(windows.Coord{X: 120, Y: 30}, inR, outW, 0, &pc); err != nil {
		t.Skipf("no pseudo console here: %v", err)
	}
	windows.CloseHandle(inR)
	windows.CloseHandle(outW)
	defer windows.CloseHandle(inW)

	output := make(chan string, 1)
	go func() {
		out := os.NewFile(uintptr(outR), "conpty")
		defer out.Close()
		b, _ := io.ReadAll(out)
		output <- string(b)
	}()

	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		t.Fatal(err)
	}
	defer attrs.Delete()
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, *(*unsafe.Pointer)(unsafe.Pointer(&pc)), unsafe.Sizeof(pc)); err != nil {
		t.Fatal(err)
	}
	si := windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Flags = windows.STARTF_USESTDHANDLES // none, so it gets the pseudo console's and not whatever go test gave this process
	line, _ := windows.UTF16PtrFromString(`"` + os.Args[0] + `" -test.run=^TestSessionWindowKeepsThePseudoConsole$`)
	env := utf16.Encode([]rune(strings.Join(append(os.Environ(), "AGENTPING_TEST_CONPTY_CHILD=1"), "\x00") + "\x00\x00"))
	var pi windows.ProcessInformation
	if err := windows.CreateProcess(nil, line, nil, nil, false,
		windows.EXTENDED_STARTUPINFO_PRESENT|windows.CREATE_UNICODE_ENVIRONMENT, &env[0], nil, &si.StartupInfo, &pi); err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(pi.Process)
	defer windows.CloseHandle(pi.Thread)
	windows.WaitForSingleObject(pi.Process, 30000)
	windows.ClosePseudoConsole(pc)
	select {
	case got := <-output:
		if !strings.Contains(got, "still-printing") {
			t.Fatalf("printed nothing after looking for the window: %q", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no output")
	}
}

// sessionWindow mustn't fail or hang where there's no window at all (a CI runner).
func TestSessionWindow(t *testing.T) {
	w, exe := sessionWindow()
	t.Logf("window %d, exe %q", w, exe)
}

// TestToastForReal shows a toast through Windows and takes it away again. It needs Agent Checklist registered first
// (agentping config set desktop-notifications on, with the same AGENTPING_HOME), so it only runs when asked.
func TestToastForReal(t *testing.T) {
	if os.Getenv("AGENTPING_TOAST_TEST") != "1" {
		t.Skip("set AGENTPING_TOAST_TEST=1 after registering Agent Checklist")
	}
	if st := desktopStatus(); st != "authorized" {
		t.Fatalf("desktopStatus %q, want authorized", st)
	}
	runs := psRuns(t, true)
	exe, _ := os.Executable()
	showDesktop(desktopAlert{ID: "agentping-ci", Title: "✅ ci finished", Subtitle: "Claude Code in CI", Body: "Real toast",
		Exe: exe})
	removeDesktop("agentping-ci-other") // removing one that isn't there is fine
	for _, r := range *runs {
		t.Logf("PowerShell: err=%v\n%s", r.err, r.out)
		if r.err != nil {
			t.Fatalf("PowerShell failed: %v\n%s", r.err, r.out)
		}
	}
	if n := toastCount(t); n != "1" {
		t.Fatalf("%s toasts in Agent Checklist's history, want 1", n)
	}
	if _, err := os.Stat(filepath.Join(configDir(), "icons", strings.TrimSuffix(filepath.Base(exe), ".exe")+".png")); err != nil {
		t.Errorf("app icon not extracted: %v", err)
	}
	removeDesktop("agentping-ci")
	if n := toastCount(t); n != "0" {
		t.Fatalf("%s toasts left after removing, want 0", n)
	}
}

// TestToastForReal waits for its script, so it can't see how a hook really starts PowerShell. This one starts it the real
// way. PowerShell with no console exits 0 having run nothing, and for a while no toast ever showed on any PC while every test
// passed.
func TestToastThroughTheRealStart(t *testing.T) {
	if os.Getenv("AGENTPING_TOAST_TEST") != "1" {
		t.Skip("set AGENTPING_TOAST_TEST=1 after registering Agent Checklist")
	}
	showDesktop(desktopAlert{ID: "agentping-ci-start", Title: "✅ ci started the real way", Subtitle: "Claude Code in CI"})
	defer removeDesktop("agentping-ci-start")
	for i := 0; toastCount(t) != "1"; i++ {
		if i == 40 {
			t.Fatal("no toast in Agent Checklist's history")
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// waitForFile gives a program started in the background time to do its work.
func waitForFile(t *testing.T, path string) []byte {
	t.Helper()
	for i := 0; i < 80; i++ {
		if b, err := os.ReadFile(path); err == nil && len(b) > 0 {
			return b
		}
		time.Sleep(250 * time.Millisecond)
	}
	t.Fatalf("%s never appeared", path)
	return nil
}

// Needs no registration, so it runs everywhere: the script has to really run.
func TestRunPowerShellReallyRuns(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "ran")
	runPowerShell(`Set-Content -LiteralPath $env:PB_MARKER 'yes'`, "PB_MARKER="+marker)
	waitForFile(t, marker)
}

// PSModulePath from a PowerShell 7 terminal must not reach Windows PowerShell.
func TestPowerShellGetsNoPSModulePath(t *testing.T) {
	t.Setenv("PSModulePath", `C:\from\pwsh7`)
	runs := psRuns(t, false)
	runPowerShell("")
	if p := (*runs)[0].get("PSModulePath"); p != "" {
		t.Fatalf("PSModulePath passed on: %q", p)
	}
}

func TestToastCheckRecordOnlyWhenItExists(t *testing.T) {
	t.Setenv("AGENTPING_HOME", t.TempDir())
	runs := psRuns(t, false)
	a := desktopAlert{ID: "agentping-rec", Title: "x", Clicked: clickedPath("agentping-rec")}
	showDesktop(a)
	if p := (*runs)[0].get("PB_SHOWING"); p != "" {
		t.Errorf("no record written, yet the script is told to look for %q", p)
	}
	recordShowing(a.ID, showingRecord{Tool: "claude", Session: "s"})
	showDesktop(a)
	if p := (*runs)[1].get("PB_SHOWING"); !strings.HasSuffix(p, `showing\agentping-rec.json`) {
		t.Errorf("PB_SHOWING %q", p)
	}
}

func TestToastIconPathIsEncoded(t *testing.T) {
	t.Setenv("AGENTPING_HOME", filepath.Join(t.TempDir(), "a b#c%d"))
	runs := psRuns(t, false)
	showDesktop(desktopAlert{ID: "agentping-icon", Title: "x", Exe: `C:\apps\Term.exe`})
	var toast struct {
		Image struct {
			Src string `xml:"src,attr"`
		} `xml:"visual>binding>image"`
	}
	if err := xml.Unmarshal([]byte((*runs)[0].get("PB_XML")), &toast); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(toast.Image.Src, "file:///") || !strings.Contains(toast.Image.Src, "a%20b%23c%25d") {
		t.Fatalf("src %q", toast.Image.Src)
	}
}

func toastCount(t *testing.T) string {
	t.Helper()
	ps := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	out, err := exec.Command(ps, "-NoProfile", "-NonInteractive", "-Command",
		"[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] | Out-Null; "+
			"@([Windows.UI.Notifications.ToastNotificationManager]::History.GetHistory('"+aumid+"')).Count").CombinedOutput()
	if err != nil {
		t.Fatalf("reading toast history: %v\n%s", err, out)
	}
	return strings.TrimSpace(string(out))
}
