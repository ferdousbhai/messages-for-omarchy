package sigarchiver

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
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
}

func loadKeys(path string) *keyStore {
	k := &keyStore{path: path, groups: map[uint64][]byte{}}
	data, err := os.ReadFile(path)
	if err != nil {
		return k
	}
	var d keyFileData
	if json.Unmarshal(data, &d) == nil {
		for id, mk := range d.GroupMasterKeys {
			if len(mk) == 32 {
				k.groups[id] = bytes.Clone(mk)
			}
		}
	}
	return k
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

func (k *keyStore) setGroup(recipientID uint64, masterKey []byte) {
	if recipientID == 0 || len(masterKey) != 32 {
		return
	}
	k.mu.Lock()
	if bytes.Equal(k.groups[recipientID], masterKey) {
		k.mu.Unlock()
		return
	}
	k.groups[recipientID] = bytes.Clone(masterKey)
	snap := k.snapshotLocked()
	k.mu.Unlock()
	k.write(snap)
}

func (k *keyStore) setGroups(entries map[uint64][]byte) {
	if len(entries) == 0 {
		return
	}
	k.mu.Lock()
	changed := false
	for id, mk := range entries {
		if id == 0 || len(mk) != 32 || bytes.Equal(k.groups[id], mk) {
			continue
		}
		k.groups[id] = bytes.Clone(mk)
		changed = true
	}
	if !changed {
		k.mu.Unlock()
		return
	}
	snap := k.snapshotLocked()
	k.mu.Unlock()
	k.write(snap)
}

func (k *keyStore) snapshotLocked() keyFileData {
	d := keyFileData{GroupMasterKeys: make(map[uint64][]byte, len(k.groups))}
	for id, mk := range k.groups {
		d.GroupMasterKeys[id] = bytes.Clone(mk)
	}
	return d
}

func (k *keyStore) write(d keyFileData) {
	if k.path == "" {
		return
	}
	_ = fsutil.WriteAtomic(k.path, filepath.Dir(k.path), 0o600, func(w *bufio.Writer) error {
		return json.NewEncoder(w).Encode(d)
	})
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
	return loadKeys(store.MetaPath(keysFile)).group(r.Id, nil)
}
