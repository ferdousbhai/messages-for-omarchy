// Package qr prints a QR code in the terminal, for linking a phone.
package qr

import (
	"fmt"
	"io"
	"os"

	"github.com/mdp/qrterminal/v3"
	"golang.org/x/term"
)

// Print draws code in half blocks, small enough for a terminal window.
func Print(w io.Writer, code string) {
	qrterminal.GenerateHalfBlock(code, qrterminal.M, w)
}

// Show draws a code under a line saying what to do with it. Linking codes
// last under a minute and are replaced: on a terminal the window is cleared
// first, so only the code that still works is on show (a stale one left
// above the new one gets scanned). Elsewhere, a log say, nothing is cleared.
func Show(w io.Writer, heading, code string) {
	if f, ok := w.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		fmt.Fprint(f, "\x1b[H\x1b[2J\x1b[3J")
	}
	fmt.Fprintln(w, heading)
	Print(w, code)
}
