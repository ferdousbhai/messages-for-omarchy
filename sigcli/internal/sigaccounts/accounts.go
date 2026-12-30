// Package sigaccounts keeps track of the Signal accounts sigcli is linked
// to: each has a folder under the store (<store>/<key>/, holding its
// session database; pending/ while linking) and a folder under the Signal
// folder (<dir>/<folder>/, holding its main.jsonl and files).
//
// The list lives in <store>/accounts.json. Each account folder holds its
// owner's account id (ACI) in .sigcli/account, so a folder renamed by hand
// (say "+15551234567" → "Personal") is found again by that file.
//
// All of that is the root module's internal/registry, which tgcli's
// accounts use too; here is only what is Signal's: an account is its ACI.
package sigaccounts

import (
	"errors"
	"strings"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/registry"
)

// Pending is the store folder a new link signs in in, before its account
// is known.
const Pending = registry.Pending

// kind is Signal's registry (internal/registry).
type kind struct{}

var spec = registry.Spec[string]{
	MetaDir: ".sigcli", Messenger: "Signal", Env: "SIGCLI_ACCOUNT", Holds: "messages",
	None: ErrNone, Key: Key,
	Format: func(id string) string { return id },
	Parse:  func(s string) string { return s },
}

func (kind) Spec() *registry.Spec[string] { return &spec }

type (
	// Account is one linked (or once linked) Signal account: its ID is
	// the account's ACI, a UUID.
	Account = registry.Account[string]
	// Registry is <store>/accounts.json.
	Registry = registry.Registry[string, kind]
)

// ErrNone is returned when no account has been linked yet.
var ErrNone = out.NotLinked(errors.New("no Signal account is linked"), "Try: sigcli auth")

// ErrNoSuch is an account that was named and is none of those there are.
var ErrNoSuch = registry.ErrNoSuch

// Key is how an account is named until its folder is renamed: its phone
// number as "+<digits>", or its ACI if it has none.
func Key(id string, phone string) string {
	if digits := registry.Digits(phone); digits != "" {
		return "+" + digits
	}
	return strings.ToLower(id)
}

// Load reads the registry; a store without one has no accounts yet.
func Load(storeDir, dir string) (*Registry, error) {
	return registry.Load[string, kind](storeDir, dir)
}

// Claim marks root as the account folder of the account's ACI, a UUID.
func Claim(root string, id string) error { return registry.Claim[string, kind](root, id) }
