// Package iphone is an iPhone as imsgcli sees it, in the terms package gm has
// for an Android phone. There is no web page to stand in for here, so it
// comes from two places:
//
//   - a backup of the phone on this computer (backup.go, history.go): every
//     message with its files, reactions and quotes, and the address book;
//   - Bluetooth (live.go, obex.go): what comes in now, and sending, as a car
//     does it (MAP). The phone gives a car text alone, does not say that a
//     message is a group's, and does not show what was sent from the phone.
//
// On a Mac the Messages app has all of it, live (mac.go), in a database like
// the backup's.
//
// The next backup fills in what Bluetooth left out: History.Meet finds the
// messages that came both ways.
package iphone

import (
	"cmp"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
	"github.com/ferdousbhai/messages-for-omarchy/texts/internal/gm"
)

const (
	phoneFile = "iphone.json" // which phone
	knownFile = "known.json"  // what the last backup said of its chats
)

// Phone is an iPhone's entry in its account's store folder.
type Phone struct {
	ID      string `json:"id"`                // made up here
	Address string `json:"address,omitempty"` // on Bluetooth; "" for one known from a backup alone
	UDID    string `json:"udid,omitempty"`    // on the cable
	Mac     bool   `json:"mac,omitempty"`     // through this Mac's Messages app
}

// Linked reports whether new messages come from it, and not from backups alone.
func (p Phone) Linked() bool { return p.Address != "" || p.Mac }

// NewPhone is one not seen before.
func NewPhone() Phone { return Phone{ID: "iphone-" + strings.ToLower(rand.Text())} }

// Load is the iPhone the store folder dir is of; ok is false for another
// phone's, or none.
func Load(dir string) (p Phone, ok bool) {
	b, err := os.ReadFile(filepath.Join(dir, phoneFile))
	if err != nil || json.Unmarshal(b, &p) != nil || p.ID == "" {
		return Phone{}, false
	}
	return p, true
}

// Save writes p into the store folder dir.
func (p Phone) Save(dir string) error {
	if err := fsutil.EnsurePrivateDir(dir); err != nil {
		return err
	}
	return writeJSON(filepath.Join(dir, phoneFile), p)
}

func writeJSON(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return fsutil.WriteFile(path, "", 0o600, b)
}

// known is what a backup leaves behind for Bluetooth, which has no groups
// and hardly any names.
type known struct {
	Names  map[string]string  `json:"names"`  // by address
	Chats  map[string]gm.Chat `json:"chats"`  // by id
	Recent []arrived          `json:"recent"` // what came in lately, oldest first
}

// arrived is a message the backup had: enough to know it again.
type arrived struct {
	ID   string `json:"id"`
	Chat string `json:"chat"`
	From string `json:"from"`
	At   int64  `json:"at"`
	Sum  string `json:"sum"` // of its text, which is in the chat's folder and need not be here
}

// recently is how far back the phone may list over Bluetooth what a backup
// had already.
const recently = 90 * 24 * time.Hour

func loadKnown(dir string) (known, error) {
	k := known{}
	b, err := os.ReadFile(filepath.Join(dir, knownFile))
	if err == nil {
		err = json.Unmarshal(b, &k)
	} else if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if k.Names == nil {
		k.Names = map[string]string{}
	}
	if k.Chats == nil {
		k.Chats = map[string]gm.Chat{}
	}
	return k, err
}

func sum(text string) string {
	h := sha256.Sum256([]byte(strings.TrimSpace(text)))
	return hex.EncodeToString(h[:8])
}

// address is a number or an Apple account's e-mail address in one spelling:
// both name a chat.
func address(s string) string {
	s = strings.TrimSpace(s)
	if strings.Contains(s, "@") {
		return strings.ToLower(s)
	}
	if strings.IndexFunc(s, func(r rune) bool { return !strings.ContainsRune("+0123456789 -().\u00a0", r) }) >= 0 {
		return s // a sender that is a name
	}
	return strings.Map(func(r rune) rune {
		if r == '+' || r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
}

// me is you, whichever number or account a message went out from.
var me = gm.Person{ID: "me", Me: true}

func person(addr, name string) gm.Person {
	return gm.Person{ID: addr, Number: addr, Name: name, Contact: name != ""}
}

// direct is the chat with one person.
func direct(addr, name string) gm.Chat {
	return gm.Chat{ID: addr, People: []gm.Person{me, person(addr, name)}, Outgoing: me.ID, ReadOnly: !answerable(addr)}
}

// answerable: a bank that writes as "MYBANK" can't be written to.
func answerable(addr string) bool {
	return strings.Contains(addr, "@") || addr != "" && strings.Trim(addr, "+0123456789") == ""
}

// names looks people up in the phone's address book, where a number may be
// written without its country code.
type names struct{ whole, tail map[string]string }

func newNames() names { return names{map[string]string{}, map[string]string{}} }

// tailOf is the end of a number that is long enough to stand for it.
func tailOf(addr string) string {
	n := strings.TrimLeft(strings.TrimPrefix(addr, "+"), "0")
	if strings.Contains(addr, "@") || len(n) < 9 {
		return ""
	}
	return n[len(n)-9:]
}

func (n names) add(addr, name string) {
	if addr = address(addr); addr == "" || name == "" {
		return
	}
	n.whole[addr] = cmp.Or(n.whole[addr], name)
	if t := tailOf(addr); t != "" {
		if old, ok := n.tail[t]; ok && old != name {
			name = "" // two people: neither
		}
		n.tail[t] = name
	}
}

func (n names) of(addr string) string { return cmp.Or(n.whole[addr], n.tail[tailOf(addr)]) }
