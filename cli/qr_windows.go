//go:build windows

package main

import (
	"os"

	"golang.org/x/sys/windows"
)

// enableTerminalColors turns on escape sequences, which an older console window ignores (and prints) until asked.
func enableTerminalColors(f *os.File) bool {
	h := windows.Handle(f.Fd())
	var mode uint32
	if windows.GetConsoleMode(h, &mode) != nil {
		return false
	}
	return windows.SetConsoleMode(h, mode|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING) == nil
}
