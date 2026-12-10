package sigaccounts

import (
	"path/filepath"
	"strings"
	"testing"
)

const ada = "0a1b2c3d-0000-4000-8000-00000000000a"

func TestKeyAndSpec(t *testing.T) {
	if got := Key(ada, "15551234567"); got != "+15551234567" {
		t.Errorf("with a number: %q", got)
	}
	if got := Key(ada, "+1 (555) 123-4567"); got != "+15551234567" {
		t.Errorf("a spelled-out number: %q", got)
	}
	if got := Key(ada, ""); got != ada {
		t.Errorf("without a number: %q", got)
	}
	base := t.TempDir()
	r := &Registry{StoreDir: filepath.Join(base, "store"), Dir: filepath.Join(base, "Signal")}
	a := r.Add(ada, Key(ada, "+15551234567"))
	if err := Claim(r.Root(*a), ada); err != nil {
		t.Fatal(err)
	}
	if err := r.Save(); err != nil {
		t.Fatal(err)
	}
	got, err := Load(r.StoreDir, r.Dir)
	if err != nil || len(got.Accounts) != 1 || got.Accounts[0].ID != ada {
		t.Fatalf("Load = %+v, %v", got, err)
	}
	// Signal ACIs match case-insensitively.
	if list, err := got.Filter(strings.ToUpper(ada)); err != nil || len(list) != 1 || list[0].ID != ada {
		t.Errorf("Filter(upper ACI) = %v, %v", list, err)
	}
}
