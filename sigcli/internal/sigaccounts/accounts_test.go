package sigaccounts

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	ada = "0a1b2c3d-0000-4000-8000-00000000000a"
	bo  = "0a1b2c3d-0000-4000-8000-00000000000b"
	cy  = "0a1b2c3d-0000-4000-8000-00000000000c"
)

func TestKey(t *testing.T) {
	if got := Key(ada, "15551234567"); got != "+15551234567" {
		t.Errorf("with a number: %q", got)
	}
	if got := Key(ada, "+1 (555) 123-4567"); got != "+15551234567" {
		t.Errorf("a spelled-out number: %q", got)
	}
	if got := Key(ada, ""); got != ada {
		t.Errorf("without a number: %q", got)
	}
}

func testRegistry(t *testing.T) *Registry {
	base := t.TempDir()
	return &Registry{StoreDir: filepath.Join(base, "store"), Dir: filepath.Join(base, "Signal")}
}

func TestAddSaveLoadAndSelect(t *testing.T) {
	r := testRegistry(t)
	a := *r.Add(ada, "+15551234567")
	b := *r.Add(bo, bo)
	if a.Folder != "+15551234567" || a.Store != "+15551234567" || b.Folder != bo {
		t.Fatalf("added %+v, %+v", a, b)
	}
	if err := r.Save(); err != nil {
		t.Fatal(err)
	}
	got, err := Load(r.StoreDir, r.Dir)
	if err != nil || len(got.Accounts) != 2 {
		t.Fatalf("loaded %+v, %v", got, err)
	}
	for _, sel := range []string{"+15551234567", "1 555 123 4567", strings.ToUpper(ada)} {
		if list, err := got.Filter(sel); err != nil || len(list) != 1 || list[0].ID != ada {
			t.Errorf("Filter(%q) = %v, %v", sel, list, err)
		}
	}
	if _, err := got.Filter("nobody"); err == nil || !strings.Contains(err.Error(), bo) {
		t.Errorf("an unknown account: %v", err)
	}
	// Several linked: one has to be named. One linked: it is the one.
	linked := map[string]bool{got.SessionDir(a): true, got.SessionDir(b): true}
	if _, err := got.Select("", func(dir string) bool { return linked[dir] }); err == nil || !strings.Contains(err.Error(), "--account") {
		t.Errorf("two linked: %v", err)
	}
	delete(linked, got.SessionDir(b))
	if one, err := got.Select("", func(dir string) bool { return linked[dir] }); err != nil || one.ID != ada {
		t.Errorf("one linked: %+v, %v", one, err)
	}
	if _, err := (&Registry{}).Filter(""); err != ErrNone {
		t.Errorf("no accounts: %v", err)
	}
}

func TestARenamedFolderIsFoundByItsRecord(t *testing.T) {
	r := testRegistry(t)
	a := r.Add(ada, "+15551234567")
	if err := Claim(r.Root(*a), ada); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(r.Root(*a), filepath.Join(r.Dir, "Personal")); err != nil {
		t.Fatal(err)
	}
	notes, err := r.Locate(true)
	if err != nil || len(notes) != 1 || r.Accounts[0].Folder != "Personal" {
		t.Fatalf("after the rename: %v, %v, %+v", notes, err, r.Accounts)
	}
	if got := r.Accounts[0].Label(); got != "Personal (+15551234567)" {
		t.Errorf("label %q", got)
	}
	if again, _ := Load(r.StoreDir, r.Dir); len(again.Accounts) != 1 || again.Accounts[0].Folder != "Personal" {
		t.Errorf("the new name was not recorded: %+v", again.Accounts)
	}
	// Someone else's folder under the account's name is not taken.
	other := testRegistry(t)
	if err := Claim(filepath.Join(other.Dir, cy), "someone-else"); err != nil {
		t.Fatal(err)
	}
	if got := other.Add(cy, cy).Folder; got != cy+" (2)" {
		t.Errorf("folder beside another account's: %q", got)
	}
	// A logged-out account's kept folder is taken up again.
	back := &Registry{StoreDir: r.StoreDir, Dir: r.Dir}
	if got := back.Add(ada, "+15551234567").Folder; got != "Personal" {
		t.Errorf("linked again: folder %q", got)
	}
}
