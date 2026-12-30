package iphone

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The script is valid for the Messages app of this macOS, and osascript hands
// on what looks like an option as the text that it is. Nothing is sent.
func TestScriptCompiles(t *testing.T) {
	cmd := exec.Command("osacompile", "-o", filepath.Join(t.TempDir(), "tell.scpt"), "-")
	cmd.Stdin = strings.NewReader(tell)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("%v: %s", err, b)
	}
	cmd = exec.Command(Osascript, "-", "chat", "-e", `it's "é" \n`)
	cmd.Stdin = strings.NewReader("on run argv\nreturn (item 2 of argv) & \"|\" & (item 3 of argv)\nend run")
	if b, err := cmd.CombinedOutput(); err != nil || strings.TrimSpace(string(b)) != `-e|it's "é" \n` {
		t.Errorf("%v: %s", err, b)
	}
}
