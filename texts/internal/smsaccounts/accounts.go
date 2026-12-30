// Package smsaccounts keeps track of the phones a tool is paired with: each
// has a folder under the store (<store>/<key>/, holding its pairing; pending/
// while pairing) and one under the messages folder (<dir>/<folder>/, holding its
// chats). It is internal/registry, which tgcli's and sigcli's accounts use
// too; here is only what is a phone's.
//
// An account is an id made up when it is paired, not the phone's own: a
// phone that was reset, or replaced, is paired again into the same account.
package smsaccounts

import (
	"errors"
	"strings"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/registry"
	"github.com/ferdousbhai/messages-for-omarchy/texts/internal/tool"
)

// Pending is the store folder a new pairing is made in.
const Pending = registry.Pending

type kind struct{}

var spec registry.Spec[string]

// Use has the registry speak of the running tool. Called once, first.
func Use() {
	ErrNone = out.NotLinked(errors.New("no phone is paired"), tool.Text("Try: {tool} auth"))
	spec.MetaDir, spec.Messenger, spec.Env, spec.None = tool.MetaDir(), tool.Current.Messenger, tool.Env("ACCOUNT"), ErrNone
}

func init() {
	spec = registry.Spec[string]{
		Holds:  "messages",
		Key:    func(id, phone string) string { return id },
		Format: func(id string) string { return id },
		Parse:  func(s string) string { return s },
	}
}

func (kind) Spec() *registry.Spec[string] { return &spec }

type (
	// Account is one phone, paired now or once.
	Account = registry.Account[string]
	// Registry is <store>/accounts.json.
	Registry = registry.Registry[string, kind]
)

// ErrNone is returned when no phone has been paired yet.
var ErrNone error

// ErrNoSuch is an account that was named and is none of those there are.
var ErrNoSuch = registry.ErrNoSuch

// CleanName is what a phone may be called: one folder's name. "" when it
// can't be.
func CleanName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" || strings.HasPrefix(name, ".") || strings.EqualFold(name, Pending) || strings.ContainsAny(name, "/\\\x00\n\r\t") || len(name) > 60 {
		return ""
	}
	return name
}

// Load reads the registry; a store without one has no accounts yet.
func Load(storeDir, dir string) (*Registry, error) {
	return registry.Load[string, kind](storeDir, dir)
}

// Claim marks root as the account's folder.
func Claim(root, id string) error { return registry.Claim[string, kind](root, id) }
