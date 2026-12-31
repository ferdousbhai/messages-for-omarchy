package sigarchiver

import (
	"bytes"
	"fmt"
	"sync"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/backuppb"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigexport"
)

const keysFile = "keys.json"

type keyFileData struct {
	// GroupMasterKeys maps main.jsonl recipient ID -> 32-byte group master key.
	// libsignal >= v0.107 strips masterKey from main.jsonl so operational keys
	// stay in mode-0600 .sigcli/keys.json instead of the plaintext export.
	GroupMasterKeys map[uint64][]byte `json:"group_master_keys,omitempty"`
}

// keyStore holds operational secret keys that libsignal strips from main.jsonl.
type keyStore struct {
	path   string
	mu     sync.Mutex
	groups map[uint64][]byte
	dirty  bool // a key is not on disk yet
}

func loadKeys(path string) (*keyStore, error) {
	k := &keyStore{path: path, groups: map[uint64][]byte{}}
	var d keyFileData
	if err := fsutil.ReadJSON(path, &d); err != nil {
		return nil, err
	}
	for id, mk := range d.GroupMasterKeys {
		if len(mk) == 32 {
			k.groups[id] = bytes.Clone(mk)
		}
	}
	return k, nil
}

func (k *keyStore) group(recipientID uint64, fallback []byte) []byte {
	k.mu.Lock()
	mk := k.groups[recipientID]
	k.mu.Unlock()
	if len(mk) == 32 {
		return bytes.Clone(mk)
	}
	if len(fallback) == 32 {
		return bytes.Clone(fallback)
	}
	return nil
}

// setGroup keeps a group's key and writes it down.
func (k *keyStore) setGroup(recipientID uint64, masterKey []byte) error {
	return k.setGroups(map[uint64][]byte{recipientID: masterKey})
}

func (k *keyStore) setGroups(entries map[uint64][]byte) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	for id, mk := range entries {
		if id == 0 || len(mk) != 32 || bytes.Equal(k.groups[id], mk) {
			continue
		}
		k.groups[id] = bytes.Clone(mk)
		k.dirty = true
	}
	return k.saveLocked()
}

// save writes down the keys a failing disk refused before.
func (k *keyStore) save() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.saveLocked()
}

func (k *keyStore) saveLocked() error {
	if !k.dirty {
		return nil
	}
	if err := writeJSON(k.path, keyFileData{GroupMasterKeys: k.groups}); err != nil {
		return fmt.Errorf("saving a group's key: %w", err)
	}
	k.dirty = false
	return nil
}

// groupMasterKeyInStore returns the 32-byte master key for group recipient r,
// reading .sigcli/keys.json first and falling back to r.GetGroup().GetMasterKey()
// for archives created before libsignal >= v0.107 sanitization.
func groupMasterKeyInStore(store *sigexport.Store, r *backuppb.Recipient) []byte {
	if r == nil {
		return nil
	}
	if mk := r.GetGroup().GetMasterKey(); len(mk) == 32 {
		return mk
	}
	if store == nil {
		return nil
	}
	k, err := loadKeys(store.MetaPath(keysFile))
	if err != nil {
		return nil // the group can't be written to; the sync says why
	}
	return k.group(r.Id, nil)
}
