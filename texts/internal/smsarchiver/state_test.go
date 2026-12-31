package smsarchiver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A chat's details that can't be read stop the start and stay as they are:
// taken for none, the next message would write over the files still to fetch.
func TestUnreadableDetailsAreNotTakenForNone(t *testing.T) {
	root := t.TempDir()
	const chat, content = "+15550101", `{"7":{"rcs":true,`
	path := detailsPath(root, chat)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(Options{Root: root, Phone: "phone", Logf: t.Logf}); err == nil || !strings.Contains(err.Error(), path) {
		t.Errorf("err = %v, want one naming %s", err, path)
	}
	if got, _ := os.ReadFile(path); string(got) != content {
		t.Errorf("the file was changed to %q", got)
	}
	if err := os.WriteFile(path, []byte(`{"7":{"rcs":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := New(Options{Root: root, Phone: "phone", Logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	if !a.det.get(chat, "7").RCS {
		t.Error("the saved detail was not read")
	}
}
