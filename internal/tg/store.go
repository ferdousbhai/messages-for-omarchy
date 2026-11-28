package tg

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
	"github.com/gotd/td/session"
	"github.com/gotd/td/telegram/updates"
)

// File names in Options.Dir.
const (
	sessionFile = "session.json"
	accountFile = "account.json"
	updatesFile = "updates.json"
	peersFile   = "peers.json"
)

// writeJSON replaces path with v, atomically and private to the user.
func writeJSON(path string, v any) error {
	return fsutil.WriteAtomic(path, "", 0o600, func(w *bufio.Writer) error {
		return json.NewEncoder(w).Encode(v)
	})
}

// setAside moves a file that cannot be read out of the way instead of
// deleting it, so that whatever is in it can still be looked at, and
// returns where it went.
func setAside(path string) (string, error) {
	aside := fmt.Sprintf("%s.corrupt-%d", path, time.Now().UnixNano())
	if err := os.Rename(path, aside); err != nil {
		return "", err
	}
	return aside, nil
}

// sessionStorage is gotd's file session storage with an atomic write.
// gotd's own StoreSession truncates the file and writes it in place, so a
// crash in between would leave no session and force a new login; the format
// and the reading are gotd's.
type sessionStorage struct {
	file session.FileStorage
}

func newSessionStorage(dir string) *sessionStorage {
	return &sessionStorage{file: session.FileStorage{Path: filepath.Join(dir, sessionFile)}}
}

func (s *sessionStorage) LoadSession(ctx context.Context) ([]byte, error) {
	return s.file.LoadSession(ctx)
}

func (s *sessionStorage) StoreSession(_ context.Context, data []byte) error {
	return fsutil.WriteAtomic(s.file.Path, "", 0o600, func(w *bufio.Writer) error {
		_, err := w.Write(data)
		return err
	})
}

// loadAccount reads who is signed in. A missing or unreadable file means
// nobody: the session itself is untouched, and the next connect writes the
// file again if the session is still authorized.
func loadAccount(dir string) (Self, bool) {
	raw, err := os.ReadFile(filepath.Join(dir, accountFile))
	if err != nil {
		return Self{}, false
	}
	var s Self
	if err := json.Unmarshal(raw, &s); err != nil || s.ID == 0 {
		return Self{}, false
	}
	return s, true
}

// SignedIn reports who is signed in in dir, as far as its files say (see
// Client.IsAuthed). It needs no api_id and opens nothing else: for commands
// that only look, such as a doctor listing accounts.
func SignedIn(dir string) (Self, bool) { return loadAccount(dir) }

func saveAccount(dir string, s Self) error {
	return writeJSON(filepath.Join(dir, accountFile), s)
}

func removeAccount(dir string) error {
	err := os.Remove(filepath.Join(dir, accountFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// openUpdateState opens the update state: pts, qts, seq and date of the
// account and the pts of each channel. It is gotd's own updates.FileStorage,
// one small JSON file rewritten atomically on every change: no dependency
// beyond gotd, readable with a text editor, and enough for one account (a
// few writes per incoming message). A machine crash can lose the last
// change, which only means those updates are delivered again.
//
// A file that cannot be decoded would make every start fail. It is set
// aside and the state starts empty: the manager then takes the current
// state from the server and reports the hole (AccountGap), and the session
// is not affected.
func openUpdateState(dir string, logf func(string, ...any)) *updates.FileStorage {
	path := filepath.Join(dir, updatesFile)
	if raw, err := os.ReadFile(path); err == nil {
		var probe struct {
			Version int `json:"version"`
		}
		// Version 1 is the only format updates.FileStorage reads.
		if err := json.Unmarshal(raw, &probe); err != nil || probe.Version != 1 {
			if aside, rerr := setAside(path); rerr != nil {
				logf("telegram: update state %s is unreadable and could not be set aside: %v", path, rerr)
			} else {
				logf("telegram: update state was unreadable, set aside as %s; starting from the current state", aside)
			}
		}
	}
	return updates.NewFileStorage(path)
}
