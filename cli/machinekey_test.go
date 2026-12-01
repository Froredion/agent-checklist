package main

import "testing"

// The same input and output as the desktop app's test (apps/desktop/src-tauri/src/lib.rs), so the two can't drift.
func TestMachineKeyMatchesTheDesktopApp(t *testing.T) {
	const want = "5713e6a3001f95da4e6f5cca923172ef9444fe98c913a4e49b6196ee51596671"
	if got := machineKeyOf("00000000-0000-0000-0000-000000000001"); got != want {
		t.Fatalf("machineKeyOf = %s, want %s", got, want)
	}
	if id := hardwareID(); id != "" {
		t.Logf("this computer: %s", machineKeyOf(id))
	}
}
