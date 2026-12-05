//go:build windows

package main

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// processTable lists every process with its parent and executable name. Windows gives no command lines here, so an
// agent installed from npm (node.exe) isn't recognised; the native claude.exe and codex.exe are.
func processTable() map[int]procInfo {
	m := map[int]procInfo{}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return m
	}
	defer windows.CloseHandle(snap)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		name := windows.UTF16ToString(e.ExeFile[:])
		m[int(e.ProcessID)] = procInfo{ppid: int(e.ParentProcessID), exe: func() string { return name }}
	}
	return m
}
