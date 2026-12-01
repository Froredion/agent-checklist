//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"unicode"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// windowsPowerShell is the real Windows PowerShell, never whatever comes first on PATH.
func windowsPowerShell() string {
	return filepath.Join(systemDir(), "WindowsPowerShell", "v1.0", "powershell.exe")
}

// windowsWatchCommand is what the Run key starts at sign-in. A console program started outside a console opens a window, and
// with Windows Terminal as the default console that's a full one, for a moment at every sign-in. conhost --headless runs it
// with none, and `watch --detach` then starts the real watcher and exits.
func windowsWatchCommand(exe string) string {
	return fmt.Sprintf(`"%s" --headless "%s" watch --detach`, filepath.Join(systemDir(), "conhost.exe"), exe)
}

const windowsRunPath = `Software\Microsoft\Windows\CurrentVersion\Run`

var runValueExe = regexp.MustCompile(`"([^"]+)"\s+watch\b`)

// windowsRunValueWorks says whether the Run key would really start the watcher: the program it names has to exist.
func windowsRunValueWorks() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, windowsRunPath, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	v, _, err := k.GetStringValue(windowsRunValue)
	if err != nil {
		return false
	}
	if m := runValueExe.FindStringSubmatch(v); m != nil {
		_, err := os.Stat(m[1])
		return err == nil
	}
	return true
}

// refreshRunValue brings an existing Run value up to the current form, so an update stops the window at sign-in.
func refreshRunValue(exe string) {
	k, err := registry.OpenKey(registry.CURRENT_USER, windowsRunPath, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return
	}
	defer k.Close()
	if v, _, err := k.GetStringValue(windowsRunValue); err == nil && v != windowsWatchCommand(exe) {
		_ = k.SetStringValue(windowsRunValue, windowsWatchCommand(exe))
	}
}

// systemDir is System32, from Windows itself: with SystemRoot unset a path built from it would be relative to the
// session's folder, and a repo could plant System32\...\powershell.exe there.
func systemDir() string {
	if d, err := windows.GetSystemDirectory(); err == nil {
		return d
	}
	return `C:\Windows\System32`
}

// isTerminal: only a console answers GetConsoleMode. Comparing with os.DevNull doesn't work here, since os.SameFile says a
// console and NUL are the same file.
func isTerminal(f *os.File) bool {
	var mode uint32
	return windows.GetConsoleMode(windows.Handle(f.Fd()), &mode) == nil
}

// prepareBatch makes a .bat or .cmd run with exactly the arguments it was given. Started the plain way, cmd.exe parses the
// whole line itself: it strips the quotes from `"C:\a b\x.bat" "c d"`, reads `./x.cmd` as a switch, and runs what follows
// an & in an argument as a command.
func prepareBatch(cmd *exec.Cmd, args []string) {
	switch strings.ToLower(filepath.Ext(cmd.Path)) {
	case ".bat", ".cmd":
		line := batchCommandLine(filepath.FromSlash(cmd.Path), args[1:])
		cmd.Path = filepath.Join(systemDir(), "cmd.exe")
		cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: line}
	}
}

// batchCommandLine quotes for cmd.exe the way Rust's standard library does. /e:on is what makes the %cd:~,% trick below
// work, /v:off keeps ! literal, and /d skips AutoRun.
func batchCommandLine(script string, args []string) string {
	var b strings.Builder
	b.WriteString(`cmd.exe /e:on /v:off /d /c ""`)
	b.WriteString(strings.ReplaceAll(script, "%", "%%cd:~,%"))
	b.WriteByte('"')
	for _, a := range args {
		b.WriteByte(' ')
		writeBatchArg(&b, a)
	}
	b.WriteByte('"')
	return b.String()
}

func writeBatchArg(b *strings.Builder, a string) {
	a = strings.NewReplacer("\r", " ", "\n", " ").Replace(a) // a line break would end the command
	// A trailing backslash needs quotes so that `"%~1"` in the script can't swallow what follows.
	quote := a == "" || strings.HasSuffix(a, `\`)
	for _, r := range a {
		safe := r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune(`#$*+-./:?@\_`, r)) ||
			r > unicode.MaxASCII && !unicode.IsControl(r)
		if !safe {
			quote = true
		}
	}
	if quote {
		b.WriteByte('"')
	}
	backslashes := 0
	for _, r := range a {
		if r == '\\' {
			backslashes++
		} else {
			switch r {
			case '"':
				b.WriteString(strings.Repeat(`\`, backslashes) + `"`)
			case '%':
				// cmd.exe has no escape for % on a command line, so %PATH% would expand. %cd:~,% is an empty substring of a
				// variable that's always set, and it splits the name.
				b.WriteString("%%cd:~,")
			}
			backslashes = 0
		}
		b.WriteRune(r)
	}
	if quote {
		b.WriteString(strings.Repeat(`\`, backslashes) + `"`)
	}
}

// chainedCommand starts the notify program agentping replaced in Codex's config. It may be PowerShell, or anything else
// that needs a console to run at all, so it gets a hidden one and not detach. The payload holds the user's prompts and the
// model's reply, so a batch file has to get it quoted for cmd.exe.
func chainedCommand(argv []string, payload string) *exec.Cmd {
	args := append(argv[:len(argv):len(argv)], payload)
	cmd := exec.Command(args[0], args[1:]...)
	prepareBatch(cmd, args)
	hideConsole(cmd)
	return cmd
}

// tieToThisProcess puts the child in a job that dies with agentping, so killing agentping leaves no orphan. The returned
// function lifts that once the child has ended, so anything it left running on purpose keeps running.
func tieToThisProcess(cmd *exec.Cmd) (release func()) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return func() {}
	}
	set := func(flags uint32) {
		var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
		info.BasicLimitInformation.LimitFlags = flags
		windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
			uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	}
	// BREAKAWAY_OK and not SILENT_BREAKAWAY_OK: the silent one takes every grandchild out of the job, and `cmd /c npm test`
	// would be left running.
	set(windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK)
	if h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid)); err == nil {
		windows.AssignProcessToJobObject(job, h)
		windows.CloseHandle(h)
	}
	return func() {
		set(0)
		windows.CloseHandle(job)
	}
}

// processAlive says a process with this id is still running.
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return err == windows.ERROR_ACCESS_DENIED // it exists, run by someone else
	}
	defer windows.CloseHandle(h)
	var code uint32
	return windows.GetExitCodeProcess(h, &code) == nil && code == 259 // STILL_ACTIVE
}
