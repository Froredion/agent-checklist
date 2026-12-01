package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"rsc.io/qr"
)

// qrQuietZone is the blank margin around the code, in modules. The standard asks for 4; scanners need it because the
// terminal's own background may be dark.
const qrQuietZone = 4

// renderQR draws a QR code with half blocks, two modules to a character cell, always black on white: a code drawn in
// the terminal's own colors comes out inverted on a dark theme, and some phones won't read that.
func renderQR(text string) (string, error) {
	code, err := qr.Encode(text, qr.L)
	if err != nil {
		return "", err
	}
	black := func(x, y int) bool {
		x, y = x-qrQuietZone, y-qrQuietZone
		return x >= 0 && y >= 0 && x < code.Size && y < code.Size && code.Black(x, y)
	}
	size := code.Size + 2*qrQuietZone
	var b strings.Builder
	for y := 0; y < size; y += 2 {
		b.WriteString("\x1b[38;5;16;48;5;231m")
		for x := 0; x < size; x++ {
			switch top, bottom := black(x, y), y+1 < size && black(x, y+1); {
			case top && bottom:
				b.WriteRune('█')
			case top:
				b.WriteRune('▀')
			case bottom:
				b.WriteRune('▄')
			default:
				b.WriteByte(' ')
			}
		}
		b.WriteString("\x1b[0m\n")
	}
	return b.String(), nil
}

// canDrawQR says whether a person is looking at a terminal that can draw a code.
func canDrawQR() bool {
	return isTerminal(os.Stdout) && os.Getenv("TERM") != "dumb" && enableTerminalColors(os.Stdout)
}

// printQR draws text as a QR code and says whether it could.
func printQR(w io.Writer, text string) bool {
	code, err := renderQR(text)
	if err != nil {
		return false
	}
	fmt.Fprint(w, code)
	return true
}
