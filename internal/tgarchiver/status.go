package tgarchiver

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
	"github.com/ferdousbhai/messages-for-omarchy/internal/lock"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tg"
)

// Status is .tgcli/status.json, written by a running sync so that `tgcli
// doctor` (and a person checking on a service) can see what it is doing.
type Status struct {
	PID           int       `json:"pid"`
	PIDNamespace  string    `json:"pid_namespace,omitempty"` // see lock.PIDNamespace
	StartedAt     time.Time `json:"started_at"`
	UpdatedAt     time.Time `json:"updated_at"`
	Connected     bool      `json:"connected"`
	LastConnected time.Time `json:"last_connected,omitzero"`
	LastSaved     time.Time `json:"last_saved,omitzero"`
	LoggedOut     bool      `json:"logged_out,omitempty"`
	LoggedOutAt   time.Time `json:"logged_out_at,omitzero"`
	Halted        string    `json:"halted,omitempty"` // why the sync stopped, other than unlinking
	HaltedAt      time.Time `json:"halted_at,omitzero"`
	NewMessages   int64     `json:"new_messages"`
	Stopped       bool      `json:"stopped,omitempty"` // the sync ended (cleanly)
	PendingMedia  int       `json:"pending_media"`
	HistoryLeft   int       `json:"chats_history_left"` // chats whose older history is still being paged
	Problems      []string  `json:"problems,omitempty"`
}

func statusPath(root string) string { return filepath.Join(root, metaDir, "status.json") }

// ReadStatus returns the last status a sync wrote for the account folder.
func ReadStatus(root string) (Status, error) {
	var s Status
	data, err := os.ReadFile(statusPath(root))
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal(data, &s)
}

type statusTracker struct {
	mu sync.Mutex
	s  Status
}

func newStatusTracker(root string) *statusTracker {
	s := Status{PID: os.Getpid(), PIDNamespace: lock.PIDNamespace(), StartedAt: time.Now()}
	// Why the last sync stopped stays on show until a connection succeeds.
	if old, err := ReadStatus(root); err == nil {
		s.LoggedOut, s.LoggedOutAt, s.Halted, s.HaltedAt = old.LoggedOut, old.LoggedOutAt, old.Halted, old.HaltedAt
		s.LastSaved = old.LastSaved
	}
	return &statusTracker{s: s}
}

// connection follows the connection's own reports.
func (a *Archiver) connection(ev tg.ConnectionState) {
	switch ev.State {
	case tg.Connected:
		a.connected(true)
	case tg.Disconnected:
		a.connected(false)
	case tg.LoggedOut:
		a.MarkLoggedOut()
	}
}

func (a *Archiver) connected(on bool) {
	t := a.status
	t.mu.Lock()
	t.s.Connected = on
	if on {
		t.s.LastConnected = time.Now()
		t.s.LoggedOut, t.s.LoggedOutAt, t.s.Halted, t.s.HaltedAt = false, time.Time{}, "", time.Time{}
	}
	t.mu.Unlock()
	a.writeStatus()
	a.notifyBar()
}

// MarkLoggedOut records that Telegram no longer accepts this device's
// session: `tgcli auth` links it again.
func (a *Archiver) MarkLoggedOut() {
	t := a.status
	t.mu.Lock()
	already := t.s.LoggedOut
	t.s.Connected, t.s.LoggedOut = false, true
	if !already {
		t.s.LoggedOutAt = time.Now()
	}
	t.mu.Unlock()
	a.writeStatus()
	a.notifyBar()
}

// Halt records that the sync stopped for a reason a restart would not fix.
func (a *Archiver) Halt(reason string) {
	t := a.status
	t.mu.Lock()
	t.s.Connected, t.s.Halted, t.s.HaltedAt = false, reason, time.Now()
	t.mu.Unlock()
	a.logf("stopping: %s", reason)
	a.writeStatus()
	a.notifyBar()
}

// Standing is how the account's sync stands, in a word: "connected",
// "connecting", "unlinked" (the session is gone: `tgcli auth`) or "stopped"
// (it won't reconnect by itself: `tgcli doctor` says why).
func (a *Archiver) Standing() string {
	t := a.status
	t.mu.Lock()
	defer t.mu.Unlock()
	switch {
	case t.s.LoggedOut:
		return "unlinked"
	case t.s.Halted != "":
		return "stopped"
	case t.s.Connected:
		return "connected"
	}
	return "connecting"
}

func (a *Archiver) writeStatus() {
	t := a.status
	t.mu.Lock()
	defer t.mu.Unlock() // also serializes writers of the file
	t.s.UpdatedAt = time.Now()
	if n := a.added.Load(); n > t.s.NewMessages {
		t.s.LastSaved = time.Unix(0, a.lastActivity.Load())
	}
	t.s.NewMessages = a.added.Load()
	t.s.PendingMedia = a.media.len()
	t.s.HistoryLeft = a.hist.left()
	t.s.Problems = append(a.store.Problems(), a.hist.notes()...)
	data, err := json.MarshalIndent(t.s, "", "  ")
	if err != nil {
		return
	}
	_ = fsutil.WriteFile(statusPath(a.store.Root()), a.tmpDir(), 0o600, data)
}

// How often a running sync writes status.json, and how soon a change to
// what is unread is on disk (variables for tests).
var (
	statusEvery = 30 * time.Second
	unreadSoon  = 2 * time.Second
)

func (a *Archiver) reportStatus(ctx context.Context) {
	// What is unread is read beside the sync too (`tgcli chats`, an app
	// listing the chats), so a change is flushed within unreadSoon via
	// dirtyCh without polling when idle; status.json is written every half
	// minute.
	every := time.NewTicker(statusEvery)
	defer every.Stop()
	var soonT *time.Timer
	var soonC <-chan time.Time
	defer func() {
		if soonT != nil {
			soonT.Stop()
		}
	}()
	a.writeStatus()
	for {
		select {
		case <-ctx.Done():
			a.status.mu.Lock()
			a.status.s.Connected, a.status.s.Stopped = false, true
			a.status.mu.Unlock()
			a.writeStatus()
			return
		case <-a.unread.dirtyCh:
			if soonC == nil {
				if soonT == nil {
					soonT = time.NewTimer(unreadSoon)
				} else {
					soonT.Reset(unreadSoon)
				}
				soonC = soonT.C
			}
		case <-soonC:
			soonC = nil
			a.unread.save()
		case <-every.C:
			a.unread.save()
			a.writeStatus()
		}
	}
}
