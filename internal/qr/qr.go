// Package qr prints a QR code in the terminal, for linking a phone.
package qr

import (
	"fmt"
	"io"
	"strings"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
)

// Show draws a code under a line saying what to do with it. Linking codes
// last under a minute and are replaced: on a terminal the window is cleared
// first, so only the code that still works is on show (a stale one left
// above the new one gets scanned). Elsewhere, a log say, nothing is cleared.
func Show(w io.Writer, heading, code string) {
	if out.Terminal(w) {
		fmt.Fprint(w, "\x1b[H\x1b[2J\x1b[3J")
	}
	fmt.Fprintln(w, heading)
	q, err := encode(code) // EC level M: small enough for a terminal window
	if err != nil {
		return
	}
	// Render two module rows per terminal line with a 1-module quiet zone;
	// light modules are drawn filled so the code scans on dark terminals.
	var b strings.Builder
	light := func(x, y int) bool {
		if x < 0 || y < 0 || x >= q.size || y >= q.size {
			return true
		}
		return !q.black(x, y)
	}
	for y := -1; y <= q.size; y += 2 {
		for x := -1; x <= q.size; x++ {
			top, bot := light(x, y), y+1 <= q.size && light(x, y+1)
			switch {
			case top && bot:
				b.WriteRune('█')
			case top:
				b.WriteRune('▀')
			case bot:
				b.WriteRune('▄')
			default:
				b.WriteByte(' ')
			}
		}
		b.WriteByte('\n')
	}
	_, _ = io.WriteString(w, b.String())
}
