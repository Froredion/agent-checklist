package main

import (
	"strings"
	"testing"

	"rsc.io/qr"
)

// The drawing must hold exactly the code's modules: read them back from the half blocks and compare.
func TestRenderQRDrawsEveryModule(t *testing.T) {
	const url = "https://agent-ping.com/activate?code=ABCD-2345"
	code, err := qr.Encode(url, qr.L)
	if err != nil {
		t.Fatal(err)
	}
	out, err := renderQR(url)
	if err != nil {
		t.Fatal(err)
	}
	size := code.Size + 2*qrQuietZone
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if want := (size + 1) / 2; len(lines) != want {
		t.Fatalf("got %d lines, want %d", len(lines), want)
	}
	for row, line := range lines {
		if !strings.HasPrefix(line, "\x1b[38;5;16;48;5;231m") || !strings.HasSuffix(line, "\x1b[0m") {
			t.Fatalf("line %d doesn't set its own colors: %q", row, line)
		}
		cells := []rune(strings.TrimSuffix(strings.TrimPrefix(line, "\x1b[38;5;16;48;5;231m"), "\x1b[0m"))
		if len(cells) != size {
			t.Fatalf("line %d has %d cells, want %d", row, len(cells), size)
		}
		for x, cell := range cells {
			top, bottom := cell == '█' || cell == '▀', cell == '█' || cell == '▄'
			check := func(black bool, y int) {
				mx, my := x-qrQuietZone, y-qrQuietZone
				want := mx >= 0 && my >= 0 && mx < code.Size && my < code.Size && code.Black(mx, my)
				if black != want {
					t.Fatalf("module (%d,%d): got %v, want %v", x, y, black, want)
				}
			}
			check(top, row*2)
			if row*2+1 < size {
				check(bottom, row*2+1)
			}
		}
	}
}
