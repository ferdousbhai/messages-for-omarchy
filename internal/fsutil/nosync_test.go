package fsutil

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNoSync(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "WhatsApp")
	if err := NoSync(dir); err != nil {
		t.Fatalf("a folder that is not there: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the folder was made: %v", err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, NoSyncFile)
	for range 2 { // the second run finds it there
		if err := NoSync(dir); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(marker)
		if err != nil || !info.Mode().IsRegular() || info.Size() != 0 {
			t.Fatalf("marker: %v, %v", info, err)
		}
	}
	// One the person wrote into is left as it is.
	if err := os.WriteFile(marker, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := NoSync(dir); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(marker); string(got) != "mine" {
		t.Fatalf("marker rewritten: %q", got)
	}
}

func TestNoSyncCannotWrite(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes anywhere")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o700)
	if err := NoSync(dir); err == nil {
		t.Fatal("no error for a folder that can't be written to")
	}
}
