// Package sigaccounts keeps track of the Signal accounts sigcli is linked
// to: each has a folder under the store (<store>/<key>/, holding its
// session database; pending/ while linking) and a folder under the Signal
// folder (<dir>/<folder>/, holding its main.jsonl and files).
//
// The list lives in <store>/accounts.json. Each account folder holds its
// owner's account id (ACI) in .sigcli/account, so a folder renamed by hand
// (say "+15551234567" → "Personal") is found again by that file.
//
// It is internal/tgaccounts' sibling in the root module, keyed by the
// account's ACI, a UUID, where that one has Telegram's numeric user id.
package sigaccounts

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
)

const (
	registryFile = "accounts.json"
	metaDir      = ".sigcli" // the account folder's bookkeeping
	idFile       = "account"
	// Pending is the store folder a new link signs in in, before its
	// account is known.
	Pending = "pending"
)

// Account is one linked (or once linked) Signal account.
type Account struct {
	ID     string `json:"id"`     // the account's ACI, a UUID
	Key    string `json:"key"`    // "+15551234567", or the ACI for an account without a number
	Folder string `json:"folder"` // its folder in the Signal folder
	Store  string `json:"store"`  // its folder in the store
}

// Key is how an account is named until its folder is renamed: its phone
// number as "+<digits>", or its ACI if it has none.
func Key(id, phone string) string {
	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, phone)
	if digits == "" {
		return strings.ToLower(id)
	}
	return "+" + digits
}

// Label names the account for people: its folder, and its key if the
// folder was renamed.
func (a Account) Label() string {
	if strings.EqualFold(a.Folder, a.Key) {
		return a.Folder
	}
	return fmt.Sprintf("%s (%s)", a.Folder, a.Key)
}

// Registry is <store>/accounts.json.
type Registry struct {
	StoreDir string
	Dir      string // the Signal folder
	Accounts []Account
}

type registryJSON struct {
	Accounts []Account `json:"accounts"`
}

// Load reads the registry; a store without one has no accounts yet.
func Load(storeDir, dir string) (*Registry, error) {
	r := &Registry{StoreDir: storeDir, Dir: dir}
	data, err := os.ReadFile(filepath.Join(storeDir, registryFile))
	if errors.Is(err, os.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return nil, err
	}
	var j registryJSON
	if err := json.Unmarshal(data, &j); err != nil {
		return nil, fmt.Errorf("%s: %w", registryFile, err)
	}
	r.Accounts = j.Accounts
	return r, nil
}

// Save writes the registry atomically.
func (r *Registry) Save() error {
	if err := fsutil.EnsurePrivateDir(r.StoreDir); err != nil {
		return err
	}
	return fsutil.WriteAtomic(filepath.Join(r.StoreDir, registryFile), "", 0o600, func(w *bufio.Writer) error {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(registryJSON{Accounts: r.Accounts})
	})
}

// Find returns the account with this ACI.
func (r *Registry) Find(id string) (*Account, bool) {
	for i := range r.Accounts {
		if r.Accounts[i].ID == id {
			return &r.Accounts[i], true
		}
	}
	return nil, false
}

// Root is the account's folder in the Signal folder.
func (r *Registry) Root(a Account) string { return filepath.Join(r.Dir, a.Folder) }

// SessionDir is the account's folder in the store.
func (r *Registry) SessionDir(a Account) string { return filepath.Join(r.StoreDir, a.Store) }

// Add registers a newly linked account. Its folder is the one claiming it
// (kept from before, maybe renamed), else a free one named after its key.
func (r *Registry) Add(id, key string) *Account {
	folder, ok := r.claims()[id]
	if !ok || r.taken(folder, id) {
		folder = r.freeFolder(id, key)
	}
	r.Accounts = append(r.Accounts, Account{ID: id, Key: key, Folder: folder, Store: key})
	sort.SliceStable(r.Accounts, func(i, j int) bool { return r.Accounts[i].Key < r.Accounts[j].Key })
	a, _ := r.Find(id)
	return a
}

// freeFolder is key, or "key (2)" … when that name is taken by a folder
// that isn't this account's, or by another account.
func (r *Registry) freeFolder(id, key string) string {
	for n := 1; ; n++ {
		name := key
		if n > 1 {
			name = fmt.Sprintf("%s (%d)", key, n)
		}
		path := filepath.Join(r.Dir, name)
		if owner := readID(path); !r.taken(name, id) && (owner == id || !exists(path)) {
			return name
		}
	}
}

// taken is whether another account than id has folder.
func (r *Registry) taken(folder, id string) bool {
	for _, a := range r.Accounts {
		if a.ID != id && strings.EqualFold(a.Folder, folder) {
			return true
		}
	}
	return false
}

// Claim marks root as the folder of the account with this ACI.
func Claim(root, id string) error {
	if readID(root) == id {
		return nil
	}
	dir := filepath.Join(root, metaDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return fsutil.WriteAtomic(filepath.Join(dir, idFile), "", 0o600, func(w *bufio.Writer) error {
		_, err := w.WriteString(id + "\n")
		return err
	})
}

// readID is the ACI root's .sigcli/account names ("" without one).
func readID(root string) string {
	data, err := os.ReadFile(filepath.Join(root, metaDir, idFile))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// Locate finds each account's folder: the registered one if its
// .sigcli/account names the account (or names nobody, and no other folder
// claims it), else the folder whose .sigcli/account names it (renamed by
// hand). A registered folder another account claims is given up for a new
// one. It returns what changed, for the caller to log, and saves when save.
func (r *Registry) Locate(save bool) ([]string, error) {
	var notes []string
	claims := r.claims()
	for i := range r.Accounts {
		a := &r.Accounts[i]
		owner := readID(filepath.Join(r.Dir, a.Folder))
		if owner == a.ID {
			continue
		}
		if found, ok := claims[a.ID]; ok {
			notes = append(notes, fmt.Sprintf("account %s: its folder %q is now %q", a.Key, a.Folder, found))
			a.Folder = found
			continue
		}
		if owner == "" {
			continue // not made yet, or made before it was claimed
		}
		old := a.Folder
		a.Folder = r.freeFolder(a.ID, a.Key)
		notes = append(notes, fmt.Sprintf("account %s: %q belongs to another account, so its messages go to %q", a.Key, old, a.Folder))
	}
	if len(notes) > 0 && save {
		return notes, r.Save()
	}
	return notes, nil
}

// claims maps each ACI to the folder that claims it (the first by name
// if a copy claims it too).
func (r *Registry) claims() map[string]string {
	out := map[string]string{}
	entries, err := os.ReadDir(r.Dir)
	if err != nil {
		return out
	}
	for _, e := range entries { // sorted by name; a symlink to a folder counts
		if id := readID(filepath.Join(r.Dir, e.Name())); id != "" {
			if _, ok := out[id]; !ok {
				out[id] = e.Name()
			}
		}
	}
	return out
}

// ErrNone is returned when no account has been linked yet.
var ErrNone = errors.New("no Signal account is linked")

// ErrNoSuch is an account that was named and is none of those there are.
var ErrNoSuch = errors.New("no account")

// Filter returns the accounts sel names (all of them for ""): a folder
// name, a number in any spelling, or the ACI.
func (r *Registry) Filter(sel string) ([]Account, error) {
	sel = strings.TrimSpace(sel)
	if len(r.Accounts) == 0 {
		return nil, ErrNone
	}
	if sel == "" {
		return r.Accounts, nil
	}
	number := ""
	if strings.Trim(sel, "+0123456789 -()") == "" {
		number = Key("", sel)
	}
	for _, a := range r.Accounts {
		if strings.EqualFold(a.Folder, sel) || strings.EqualFold(a.Key, sel) || (number != "" && number == a.Key) ||
			strings.EqualFold(sel, a.ID) {
			return []Account{a}, nil
		}
	}
	return nil, fmt.Errorf("%w %q; the accounts are %s", ErrNoSuch, sel, labels(r.Accounts))
}

// Select returns the one account sel names. sel may be empty when one
// account is registered, or only one of several is linked (linked tells by
// its store folder); logged-out accounts stay registered for their folders.
func (r *Registry) Select(sel string, linked func(dir string) bool) (Account, error) {
	list, err := r.Filter(sel)
	if err != nil {
		return Account{}, err
	}
	if len(list) == 1 {
		return list[0], nil
	}
	var live []Account
	for _, a := range list {
		if linked(r.SessionDir(a)) {
			live = append(live, a)
		}
	}
	switch len(live) {
	case 0:
		return Account{}, ErrNone
	case 1:
		return live[0], nil
	}
	return Account{}, fmt.Errorf("%d Signal accounts are linked; choose one with --account (or SIGCLI_ACCOUNT): %s", len(live), labels(live))
}

func labels(list []Account) string {
	var names []string
	for _, a := range list {
		names = append(names, a.Label())
	}
	return strings.Join(names, ", ")
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}
