//go:build windows

package main

import (
	"errors"
	"os"
	"sort"
	"strings"
	"sync"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// A Windows pseudo console (ConPTY): the program sees a real console, and its screen comes out of a pipe.
type winPTY struct {
	in, out   *os.File
	console   windows.Handle
	process   windows.Handle
	pid       int
	closeOnce sync.Once
}

const procThreadAttributePseudoConsole = 0x00020016

func startPTY(name string, args []string, dir string, env []string) (ptyProcess, error) {
	var inRead, inWrite, outRead, outWrite windows.Handle
	if err := windows.CreatePipe(&inRead, &inWrite, nil, 0); err != nil {
		return nil, err
	}
	if err := windows.CreatePipe(&outRead, &outWrite, nil, 0); err != nil {
		windows.CloseHandle(inRead)
		windows.CloseHandle(inWrite)
		return nil, err
	}
	var console windows.Handle
	err := windows.CreatePseudoConsole(windows.Coord{X: 200, Y: 50}, inRead, outWrite, 0, &console)
	// The console has its own copies now.
	windows.CloseHandle(inRead)
	windows.CloseHandle(outWrite)
	if err != nil {
		windows.CloseHandle(inWrite)
		windows.CloseHandle(outRead)
		return nil, err
	}
	p := &winPTY{in: os.NewFile(uintptr(inWrite), "conpty-in"), out: os.NewFile(uintptr(outRead), "conpty-out"),
		console: console}

	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		p.Close()
		return nil, err
	}
	defer attrs.Delete()
	// The attribute's value is the console handle itself, not a pointer to it.
	if err := attrs.Update(procThreadAttributePseudoConsole, *(*unsafe.Pointer)(unsafe.Pointer(&console)),
		unsafe.Sizeof(console)); err != nil {
		p.Close()
		return nil, err
	}
	si := windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	si.Cb = uint32(unsafe.Sizeof(si))
	// No standard handles of ours, or the program would write to them instead of the console.
	si.Flags = windows.STARTF_USESTDHANDLES

	cmdLine, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(append([]string{name}, args...)))
	if err != nil {
		p.Close()
		return nil, err
	}
	dirPtr, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		p.Close()
		return nil, err
	}
	block := envBlock(env)
	var pi windows.ProcessInformation
	err = windows.CreateProcess(nil, cmdLine, nil, nil, false,
		windows.EXTENDED_STARTUPINFO_PRESENT|windows.CREATE_UNICODE_ENVIRONMENT, &block[0], dirPtr, &si.StartupInfo, &pi)
	if err != nil {
		p.Close()
		return nil, err
	}
	windows.CloseHandle(pi.Thread)
	p.process, p.pid = pi.Process, int(pi.ProcessId)
	return p, nil
}

// envBlock is env as CreateProcess wants it: sorted, each NUL-terminated, and one more NUL at the end.
func envBlock(env []string) []uint16 {
	env = append([]string(nil), env...)
	sort.Slice(env, func(i, j int) bool { return strings.ToUpper(env[i]) < strings.ToUpper(env[j]) })
	var b []uint16
	for _, kv := range env {
		if strings.ContainsRune(kv, 0) {
			continue
		}
		b = append(b, utf16.Encode([]rune(kv))...)
		b = append(b, 0)
	}
	return append(b, 0)
}

func (p *winPTY) Read(b []byte) (int, error)  { return p.out.Read(b) }
func (p *winPTY) Write(b []byte) (int, error) { return p.in.Write(b) }
func (p *winPTY) Pid() int                    { return p.pid }

func (p *winPTY) Wait() error {
	if p.process == 0 {
		return errors.New("not started")
	}
	_, err := windows.WaitForSingleObject(p.process, windows.INFINITE)
	return err
}

func (p *winPTY) Kill() error {
	if p.process == 0 {
		return nil
	}
	return windows.TerminateProcess(p.process, 1)
}

// Close ends the console, which ends what still runs in it, and frees the handles.
func (p *winPTY) Close() error {
	p.closeOnce.Do(func() {
		windows.ClosePseudoConsole(p.console)
		p.in.Close()
		p.out.Close()
		if p.process != 0 {
			windows.CloseHandle(p.process)
		}
	})
	return nil
}
