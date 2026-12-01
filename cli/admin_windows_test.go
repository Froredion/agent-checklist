//go:build windows

package main

import (
	"strings"
	"testing"
	"unicode/utf16"
)

func TestAdminTaskXML(t *testing.T) {
	x := adminTaskXML("S-1-5-21-1-2-3-1001", `C:\Users\A&B\AppData\Local\agentping\agentping.exe`)
	for _, want := range []string{
		"<UserId>S-1-5-21-1-2-3-1001</UserId>",
		"<LogonType>InteractiveToken</LogonType>",
		"<RunLevel>HighestAvailable</RunLevel>",
		"<ExecutionTimeLimit>PT0S</ExecutionTimeLimit>", // the default stops it after 72 hours
		"<DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>",
		`--headless "C:\Users\A&amp;B\AppData\Local\agentping\agentping.exe" watch --detach`,
	} {
		if !strings.Contains(x, want) {
			t.Errorf("task XML lacks %s:\n%s", want, x)
		}
	}
	b := utf16LE("<é")
	if b[0] != 0xFF || b[1] != 0xFE || string(utf16.Decode([]uint16{uint16(b[2]) | uint16(b[3])<<8})) != "<" {
		t.Errorf("not UTF-16LE with a BOM: %v", b)
	}
}
