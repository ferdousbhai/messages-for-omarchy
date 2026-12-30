// Package tgaccounts keeps track of the Telegram accounts tgcli is linked
// to: each has a folder under the store (<store>/<key>/, holding its
// session, peers and update state; pending/ while linking) and a folder
// under the Telegram folder (<dir>/<folder>/, holding its chat folders).
//
// The list lives in <store>/accounts.json. Each account folder holds its
// owner's user id in .tgcli/account, so a folder renamed by hand (say
// "+15551234567" → "Personal") is found again by that file.
//
// All of that is internal/registry, which sigcli's accounts use too; here
// is only what is Telegram's: an account is a user id, and the name of its
// folders (its phone number, if Telegram shows one) is not in the id and
// is recorded beside it.
package tgaccounts

import (
	"errors"
	"strconv"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/registry"
)

// Pending is the store folder a new link signs in in, before its account
// is known.
const Pending = registry.Pending

// kind is Telegram's registry (internal/registry).
type kind struct{}

var spec = registry.Spec[int64]{
	MetaDir: ".tgcli", Messenger: "Telegram", Env: "TGCLI_ACCOUNT", Holds: "chats",
	None: ErrNone, Key: Key,
	Format: func(id int64) string { return strconv.FormatInt(id, 10) },
	Parse: func(s string) int64 {
		id, _ := strconv.ParseInt(s, 10, 64)
		return id
	},
}

func (kind) Spec() *registry.Spec[int64] { return &spec }

type (
	// Account is one linked (or once linked) Telegram account: its ID is
	// the account's user id.
	Account = registry.Account[int64]
	// Registry is <store>/accounts.json.
	Registry = registry.Registry[int64, kind]
)

// ErrNone is returned when no account has been linked yet.
var ErrNone = out.NotLinked(errors.New("no Telegram account is linked"), "Try: tgcli auth")

// ErrNoSuch is an account that was named and is none of those there are.
var ErrNoSuch = registry.ErrNoSuch

// Key is how an account is named until its folder is renamed: its phone
// number as "+<digits>", or "id<user id>" if Telegram does not reveal one.
func Key(id int64, phone string) string {
	if digits := registry.Digits(phone); digits != "" {
		return "+" + digits
	}
	return "id" + strconv.FormatInt(id, 10)
}

// Load reads the registry; a store without one has no accounts yet.
func Load(storeDir, dir string) (*Registry, error) {
	return registry.Load[int64, kind](storeDir, dir)
}

// Claim marks root as the account folder of the account's user id.
func Claim(root string, id int64) error { return registry.Claim[int64, kind](root, id) }
