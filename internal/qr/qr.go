// Package qr prints a QR code in the terminal, for linking a phone.
package qr

import (
	"io"

	"github.com/mdp/qrterminal/v3"
)

// Print draws code in half blocks, small enough for a terminal window.
func Print(w io.Writer, code string) {
	qrterminal.GenerateHalfBlock(code, qrterminal.M, w)
}
