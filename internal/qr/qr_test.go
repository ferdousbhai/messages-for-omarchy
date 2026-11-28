package qr

import (
	"bytes"
	"strings"
	"testing"
)

func TestShowPutsTheHeadingOverTheCodeAndClearsOnlyATerminal(t *testing.T) {
	var out bytes.Buffer
	Show(&out, "Scan this.", "https://example.org/link")
	got := out.String()
	if !strings.HasPrefix(got, "Scan this.\n") {
		t.Fatalf("heading first: %q", got[:min(len(got), 40)])
	}
	if !strings.ContainsAny(got, "█▀▄") {
		t.Fatal("no code drawn")
	}
	// A buffer is not a terminal: nothing is cleared, so a log keeps every line.
	if strings.Contains(got, "\x1b[") {
		t.Fatal("escape codes written to something that is not a terminal")
	}
}
