package tgaccounts

import (
	"path/filepath"
	"testing"
)

func TestKeyAndSpec(t *testing.T) {
	if got := Key(7, "15551234567"); got != "+15551234567" {
		t.Errorf("with a number: %q", got)
	}
	if got := Key(7, "+1 (555) 123-4567"); got != "+15551234567" {
		t.Errorf("a spelled-out number: %q", got)
	}
	if got := Key(7, ""); got != "id7" {
		t.Errorf("without a number: %q", got)
	}
	base := t.TempDir()
	r := &Registry{StoreDir: filepath.Join(base, "store"), Dir: filepath.Join(base, "Telegram")}
	a := r.Add(7, Key(7, "+15551234567"))
	if err := Claim(r.Root(*a), 7); err != nil {
		t.Fatal(err)
	}
	if err := r.Save(); err != nil {
		t.Fatal(err)
	}
	if got, err := Load(r.StoreDir, r.Dir); err != nil || len(got.Accounts) != 1 || got.Accounts[0].ID != 7 {
		t.Fatalf("Load = %+v, %v", got, err)
	}
}
