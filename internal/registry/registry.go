// Package registry keeps track of the accounts a tool is linked to, for
// the tools whose account is an id with a name recorded beside it (tgcli:
// Telegram's user id; sigcli: Signal's ACI). Each account has a folder
// under the store (<store>/<key>/, holding its session; pending/ while
// linking) and a folder under the messenger's folder (<dir>/<folder>/,
// holding what is saved).
//
// The list lives in <store>/accounts.json. Each account folder holds its
// owner's id in <meta dir>/account, so a folder renamed by hand (say
// "+15551234567" → "Personal") is found again by that file.
//
// internal/accounts is its sibling, not a use of it: a WhatsApp account is
// its JID, which gives its number and so its folders' names, and that
// package also moves wacli's layout from before accounts.
package registry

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
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
)

const (
	registryFile = "accounts.json"
	idFile       = "account"
	// Pending is the store folder a new link signs in in, before its
	// account is known.
	Pending = "pending"
)

// Spec is what tells one messenger's registry from another's.
type Spec[ID comparable] struct {
	MetaDir   string // the account folder's bookkeeping: ".tgcli"
	Messenger string // "Telegram"
	Env       string // the variable that chooses an account: "TGCLI_ACCOUNT"
	Holds     string // what an account folder is said to hold: "chats"
	None      error  // no account has been linked yet
	// Key is how an account is named until its folder is renamed: its
	// phone number as "+<digits>", or something made of its id without one.
	Key func(id ID, phone string) string
	// Format and Parse are the id as <meta dir>/account holds it (Parse:
	// the zero ID for what is none).
	Format func(ID) string
	Parse  func(string) ID
}

// Kind is a type that names a messenger's Spec: a registry's second type
// parameter, so that a Registry needs no setting up to know its messenger.
type Kind[ID comparable] interface{ Spec() *Spec[ID] }

// Digits is the digits of s, and nothing else of it.
func Digits(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
}

// Account is one linked (or once linked) account.
type Account[ID comparable] struct {
	ID     ID     `json:"id"`
	Key    string `json:"key"`    // "+15551234567", or what Spec.Key makes of the id without a number
	Folder string `json:"folder"` // its folder in the messenger's folder
	Store  string `json:"store"`  // its folder in the store
	// Made records that its folder in the messenger's folder was made and
	// saved into. From then on the folder being absent means something is
	// wrong (a disk not mounted), not that it is to be made: see Missing.
	// Only a tool that calls SetMade has it.
	Made bool `json:"made,omitempty"`
}

// Label names the account for people: its folder, and its key if the
// folder was renamed.
func (a Account[ID]) Label() string {
	if strings.EqualFold(a.Folder, a.Key) {
		return a.Folder
	}
	return fmt.Sprintf("%s (%s)", a.Folder, a.Key)
}

// Registry is <store>/accounts.json, for the messenger K describes.
type Registry[ID comparable, K Kind[ID]] struct {
	StoreDir string
	Dir      string // the messenger's folder
	Accounts []Account[ID]
}

type registryJSON[ID comparable] struct {
	Accounts []Account[ID] `json:"accounts"`
}

func (r *Registry[ID, K]) spec() *Spec[ID] { var k K; return k.Spec() }

// Load reads the registry; a store without one has no accounts yet.
func Load[ID comparable, K Kind[ID]](storeDir, dir string) (*Registry[ID, K], error) {
	r := &Registry[ID, K]{StoreDir: storeDir, Dir: dir}
	data, err := os.ReadFile(filepath.Join(storeDir, registryFile))
	if errors.Is(err, os.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return nil, err
	}
	var j registryJSON[ID]
	if err := json.Unmarshal(data, &j); err != nil {
		return nil, fmt.Errorf("%s: %w", registryFile, err)
	}
	r.Accounts = j.Accounts
	return r, nil
}

// Save writes the registry atomically.
func (r *Registry[ID, K]) Save() error {
	if err := fsutil.EnsurePrivateDir(r.StoreDir); err != nil {
		return err
	}
	return fsutil.WriteAtomic(filepath.Join(r.StoreDir, registryFile), "", 0o600, func(w *bufio.Writer) error {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(registryJSON[ID]{Accounts: r.Accounts})
	})
}

// Find returns the account with this id.
func (r *Registry[ID, K]) Find(id ID) (*Account[ID], bool) {
	for i := range r.Accounts {
		if r.Accounts[i].ID == id {
			return &r.Accounts[i], true
		}
	}
	return nil, false
}

// Root is the account's folder in the messenger's folder.
func (r *Registry[ID, K]) Root(a Account[ID]) string { return filepath.Join(r.Dir, a.Folder) }

// SessionDir is the account's folder in the store.
func (r *Registry[ID, K]) SessionDir(a Account[ID]) string { return filepath.Join(r.StoreDir, a.Store) }

// Missing reports an account whose folder was saved into before and is not
// there now, with nothing claiming to be it elsewhere in the messenger's
// folder: the disk it is on is not mounted, or it was moved away. Saving
// would start a new, empty folder beside the real one's place.
func (r *Registry[ID, K]) Missing(a Account[ID]) bool {
	return a.Made && !exists(r.Root(a))
}

// SetMade records that the account's folder is made.
func (r *Registry[ID, K]) SetMade(id ID) error {
	a, ok := r.Find(id)
	if !ok || a.Made {
		return nil
	}
	a.Made = true
	return r.Save()
}

// Add registers a newly linked account. Its folder is the one claiming it
// (kept from before, maybe renamed), else a free one named after its key.
func (r *Registry[ID, K]) Add(id ID, key string) *Account[ID] {
	folder, ok := r.claims()[id]
	if !ok || r.taken(folder, id) {
		folder = r.freeFolder(id, key)
	}
	r.Accounts = append(r.Accounts, Account[ID]{ID: id, Key: key, Folder: folder, Store: key})
	sort.SliceStable(r.Accounts, func(i, j int) bool { return r.Accounts[i].Key < r.Accounts[j].Key })
	a, _ := r.Find(id)
	return a
}

// freeFolder is key, or "key (2)" … when that name is taken by a folder
// that isn't this account's, or by another account.
func (r *Registry[ID, K]) freeFolder(id ID, key string) string {
	for n := 1; ; n++ {
		name := key
		if n > 1 {
			name = fmt.Sprintf("%s (%d)", key, n)
		}
		path := filepath.Join(r.Dir, name)
		if owner := r.readID(path); !r.taken(name, id) && (owner == id || !exists(path)) {
			return name
		}
	}
}

// taken is whether another account than id has folder.
func (r *Registry[ID, K]) taken(folder string, id ID) bool {
	for _, a := range r.Accounts {
		if a.ID != id && strings.EqualFold(a.Folder, folder) {
			return true
		}
	}
	return false
}

// Claim marks root as the folder of the account id, of the messenger K
// describes.
func Claim[ID comparable, K Kind[ID]](root string, id ID) error {
	var k K
	s := k.Spec()
	if readID(s, root) == id {
		return nil
	}
	dir := filepath.Join(root, s.MetaDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return fsutil.WriteFile(filepath.Join(dir, idFile), "", 0o600, []byte(s.Format(id)+"\n"))
}

// readID is the account root's <meta dir>/account names (the zero ID
// without one).
func readID[ID comparable](s *Spec[ID], root string) ID {
	data, err := os.ReadFile(filepath.Join(root, s.MetaDir, idFile))
	if err != nil {
		var none ID
		return none
	}
	return s.Parse(strings.TrimSpace(string(data)))
}

func (r *Registry[ID, K]) readID(root string) ID { return readID(r.spec(), root) }

// Locate finds each account's folder: the registered one if its
// <meta dir>/account names the account (or names nobody, and no other folder
// claims it), else the folder whose <meta dir>/account names it (renamed by
// hand). A registered folder another account claims is given up for a new
// one. It returns what changed, for the caller to log, and saves when save.
func (r *Registry[ID, K]) Locate(save bool) ([]string, error) {
	var notes []string
	var none ID
	claims := r.claims()
	for i := range r.Accounts {
		a := &r.Accounts[i]
		owner := r.readID(filepath.Join(r.Dir, a.Folder))
		if owner == a.ID {
			continue
		}
		if found, ok := claims[a.ID]; ok {
			notes = append(notes, fmt.Sprintf("account %s: its folder %q is now %q", a.Key, a.Folder, found))
			a.Folder = found
			continue
		}
		if owner == none {
			continue // not made yet, or made before it was claimed
		}
		old := a.Folder
		a.Folder = r.freeFolder(a.ID, a.Key)
		notes = append(notes, fmt.Sprintf("account %s: %q belongs to another account, so its %s go to %q", a.Key, old, r.spec().Holds, a.Folder))
	}
	if len(notes) > 0 && save {
		return notes, r.Save()
	}
	return notes, nil
}

// claims maps each account to the folder that claims it (the first by name
// if a copy claims it too).
func (r *Registry[ID, K]) claims() map[ID]string {
	var none ID
	out := map[ID]string{}
	entries, err := os.ReadDir(r.Dir)
	if err != nil {
		return out
	}
	for _, e := range entries { // sorted by name; a symlink to a folder counts
		if id := r.readID(filepath.Join(r.Dir, e.Name())); id != none {
			if _, ok := out[id]; !ok {
				out[id] = e.Name()
			}
		}
	}
	return out
}

// ErrNoSuch is an account that was named and is none of those there are.
var ErrNoSuch = errors.New("no account")

// NoSuch is the error for sel, which names none of the accounts listed.
func NoSuch(sel, listed string) error {
	return out.WithHint(out.NotFound(fmt.Errorf("%w %q; the accounts are %s", ErrNoSuch, sel, listed)), "pass --account with one of these accounts")
}

// Filter returns the accounts sel names (all of them for ""): a folder
// name, a number in any spelling, or what its key is without a number.
func (r *Registry[ID, K]) Filter(sel string) ([]Account[ID], error) {
	sel = strings.TrimSpace(sel)
	if len(r.Accounts) == 0 {
		return nil, r.spec().None
	}
	if sel == "" {
		return r.Accounts, nil
	}
	number := ""
	if strings.Trim(sel, "+0123456789 -()") == "" {
		var none ID
		number = r.spec().Key(none, sel)
	}
	for _, a := range r.Accounts {
		if strings.EqualFold(a.Folder, sel) || strings.EqualFold(a.Key, sel) || (number != "" && number == a.Key) ||
			strings.EqualFold(sel, r.spec().Key(a.ID, "")) {
			return []Account[ID]{a}, nil
		}
	}
	return nil, NoSuch(sel, labels(r.Accounts))
}

// Select returns the one account sel names. sel may be empty when one
// account is registered, or only one of several is linked (linked tells by
// its store folder); logged-out accounts stay registered for their folders.
func (r *Registry[ID, K]) Select(sel string, linked func(dir string) bool) (Account[ID], error) {
	list, err := r.Filter(sel)
	if err != nil {
		return Account[ID]{}, err
	}
	if len(list) == 1 {
		return list[0], nil
	}
	var live []Account[ID]
	for _, a := range list {
		if linked(r.SessionDir(a)) {
			live = append(live, a)
		}
	}
	switch len(live) {
	case 0:
		return Account[ID]{}, r.spec().None
	case 1:
		return live[0], nil
	}
	return Account[ID]{}, fmt.Errorf("%d %s accounts are linked; choose one with --account (or %s): %s", len(live), r.spec().Messenger, r.spec().Env, labels(live))
}

func labels[ID comparable](list []Account[ID]) string {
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
