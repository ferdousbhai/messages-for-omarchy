package tgaccounts

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestKey(t *testing.T) {
	if got := Key(7, "15551234567"); got != "+15551234567" {
		t.Errorf("with a number: %q", got)
	}
	if got := Key(7, "+1 (555) 123-4567"); got != "+15551234567" {
		t.Errorf("a spelled-out number: %q", got)
	}
	if got := Key(7, ""); got != "id7" {
		t.Errorf("without a number: %q", got)
	}
}

func testRegistry(t *testing.T) *Registry {
	base := t.TempDir()
	return &Registry{StoreDir: filepath.Join(base, "store"), Dir: filepath.Join(base, "Telegram")}
}

func TestAddSaveLoadAndSelect(t *testing.T) {
	r := testRegistry(t)
	a := *r.Add(7, "+15551234567")
	b := *r.Add(8, "id8")
	if a.Folder != "+15551234567" || a.Store != "+15551234567" || b.Folder != "id8" {
		t.Fatalf("added %+v, %+v", a, b)
	}
	if err := r.Save(); err != nil {
		t.Fatal(err)
	}
	got, err := Load(r.StoreDir, r.Dir)
	if err != nil || len(got.Accounts) != 2 {
		t.Fatalf("loaded %+v, %v", got, err)
	}
	for _, sel := range []string{"+15551234567", "1 555 123 4567", "id7"} {
		if list, err := got.Filter(sel); err != nil || len(list) != 1 || list[0].ID != 7 {
			t.Errorf("Filter(%q) = %v, %v", sel, list, err)
		}
	}
	if _, err := got.Filter("nobody"); err == nil || !strings.Contains(err.Error(), "id8") {
		t.Errorf("an unknown account: %v", err)
	}
	// Several linked: one has to be named. One linked: it is the one.
	linked := map[string]bool{got.SessionDir(a): true, got.SessionDir(b): true}
	if _, err := got.Select("", func(dir string) bool { return linked[dir] }); err == nil || !strings.Contains(err.Error(), "--account") {
		t.Errorf("two linked: %v", err)
	}
	delete(linked, got.SessionDir(b))
	if one, err := got.Select("", func(dir string) bool { return linked[dir] }); err != nil || one.ID != 7 {
		t.Errorf("one linked: %+v, %v", one, err)
	}
	if _, err := (&Registry{}).Filter(""); err != ErrNone {
		t.Errorf("no accounts: %v", err)
	}
}

func TestARenamedFolderIsFoundByItsRecord(t *testing.T) {
	r := testRegistry(t)
	a := r.Add(7, "+15551234567")
	if err := Claim(r.Root(*a), 7); err != nil {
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
	if err := Claim(filepath.Join(other.Dir, "id9"), 5); err != nil {
		t.Fatal(err)
	}
	if got := other.Add(9, "id9").Folder; got != "id9 (2)" {
		t.Errorf("folder beside another account's: %q", got)
	}
	// A logged-out account's kept folder is taken up again.
	back := &Registry{StoreDir: r.StoreDir, Dir: r.Dir}
	if got := back.Add(7, "+15551234567").Folder; got != "Personal" {
		t.Errorf("linked again: folder %q", got)
	}
}
