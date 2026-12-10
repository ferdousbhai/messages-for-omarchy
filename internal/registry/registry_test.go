package registry

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

var errNoTestAccount = errors.New("no test account")

type testKind struct{}

func (testKind) Spec() *Spec[int64] {
	return &Spec[int64]{
		MetaDir:   ".testcli",
		Messenger: "Test",
		Env:       "TESTCLI_ACCOUNT",
		Holds:     "chats",
		None:      errNoTestAccount,
		Key: func(id int64, phone string) string {
			if d := Digits(phone); d != "" {
				return "+" + d
			}
			return "id" + strconv.FormatInt(id, 10)
		},
		Format: func(id int64) string { return strconv.FormatInt(id, 10) },
		Parse: func(s string) int64 {
			n, _ := strconv.ParseInt(s, 10, 64)
			return n
		},
	}
}

func newTestRegistry(t *testing.T) *Registry[int64, testKind] {
	base := t.TempDir()
	return &Registry[int64, testKind]{StoreDir: filepath.Join(base, "store"), Dir: filepath.Join(base, "Test")}
}

func TestAddSaveLoadSelectAndRename(t *testing.T) {
	r := newTestRegistry(t)
	a := *r.Add(7, "+15551234567")
	b := *r.Add(8, "id8")
	if a.Folder != "+15551234567" || a.Store != "+15551234567" || b.Folder != "id8" {
		t.Fatalf("added %+v, %+v", a, b)
	}
	if err := r.Save(); err != nil {
		t.Fatal(err)
	}
	got, err := Load[int64, testKind](r.StoreDir, r.Dir)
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
	linked := map[string]bool{got.SessionDir(a): true, got.SessionDir(b): true}
	if _, err := got.Select("", func(dir string) bool { return linked[dir] }); err == nil || !strings.Contains(err.Error(), "--account") {
		t.Errorf("two linked: %v", err)
	}
	delete(linked, got.SessionDir(b))
	if one, err := got.Select("", func(dir string) bool { return linked[dir] }); err != nil || one.ID != 7 {
		t.Errorf("one linked: %+v, %v", one, err)
	}
	if _, err := (&Registry[int64, testKind]{}).Filter(""); !errors.Is(err, errNoTestAccount) {
		t.Errorf("no accounts: %v", err)
	}

	// Renamed folder is found again by its claim file.
	ren := newTestRegistry(t)
	acc := ren.Add(7, "+15551234567")
	if err := Claim[int64, testKind](ren.Root(*acc), 7); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(ren.Root(*acc), filepath.Join(ren.Dir, "Personal")); err != nil {
		t.Fatal(err)
	}
	notes, err := ren.Locate(true)
	if err != nil || len(notes) != 1 || ren.Accounts[0].Folder != "Personal" {
		t.Fatalf("after rename: %v, %v, %+v", notes, err, ren.Accounts)
	}
	if label := ren.Accounts[0].Label(); label != "Personal (+15551234567)" {
		t.Errorf("label %q", label)
	}
	if again, _ := Load[int64, testKind](ren.StoreDir, ren.Dir); len(again.Accounts) != 1 || again.Accounts[0].Folder != "Personal" {
		t.Errorf("the new name was not recorded: %+v", again.Accounts)
	}
	// Someone else's folder under the account's name is not taken.
	other := newTestRegistry(t)
	if err := Claim[int64, testKind](filepath.Join(other.Dir, "id9"), 5); err != nil {
		t.Fatal(err)
	}
	if folder := other.Add(9, "id9").Folder; folder != "id9 (2)" {
		t.Errorf("folder beside another account's: %q", folder)
	}
	// A logged-out account's kept folder is taken up again.
	back := &Registry[int64, testKind]{StoreDir: ren.StoreDir, Dir: ren.Dir}
	if folder := back.Add(7, "+15551234567").Folder; folder != "Personal" {
		t.Errorf("linked again: folder %q", folder)
	}
}
