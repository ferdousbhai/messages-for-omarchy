package archiver

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"

	"go.mau.fi/whatsmeow/types"
)

// unread is the chats holding a message that arrived while the sync ran and
// that you haven't read yet, on any of your devices: what the bar widget
// lights up for. A message from someone else adds its chat; reading the
// chat anywhere, answering in it, or marking it read takes it out. Kept in
// .wacli/unread.json so a restart doesn't forget.
//
// It starts empty at linking: what was unread on the phone before that
// isn't counted.
type unread struct {
	mu    sync.Mutex
	path  string
	tmp   string
	chats map[string]bool // chat key → has unread messages
	dirty bool            // changed since the last save

	// quiet counts, without the muted and archived chats: looked up again
	// when the set changed, and now and then (a mute can end).
	counted   int
	countedAt time.Time
	stale     bool
}

// recount is how long a count is kept while the set doesn't change.
const recount = 30 * time.Second

func loadUnread(root, tmp string) *unread {
	u := &unread{path: filepath.Join(root, ".wacli", "unread.json"), tmp: tmp, chats: map[string]bool{}, stale: true}
	var keys []string
	if data, err := os.ReadFile(u.path); err == nil && json.Unmarshal(data, &keys) == nil {
		for _, k := range keys {
			u.chats[k] = true
		}
	}
	return u
}

// set puts chat among the unread ones, or takes it out.
func (u *unread) set(chat string, on bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.chats[chat] == on {
		return
	}
	if on {
		u.chats[chat] = true
	} else {
		delete(u.chats, chat)
	}
	u.dirty, u.stale = true, true
}

func (u *unread) save() {
	u.mu.Lock()
	defer u.mu.Unlock()
	if !u.dirty {
		return
	}
	keys := make([]string, 0, len(u.chats))
	for k := range u.chats {
		keys = append(keys, k)
	}
	data, err := json.Marshal(keys)
	if err != nil {
		return
	}
	err = fsutil.WriteAtomic(u.path, u.tmp, 0o600, func(w *bufio.Writer) error {
		_, err := w.Write(data)
		return err
	})
	u.dirty = err != nil
}

// count is how many unread chats aren't quiet (muted or archived).
func (u *unread) count(quiet func(chat string) bool) int {
	u.mu.Lock()
	defer u.mu.Unlock()
	if !u.stale && time.Since(u.countedAt) < recount {
		return u.counted
	}
	n := 0
	for chat := range u.chats {
		if !quiet(chat) {
			n++
		}
	}
	u.counted, u.countedAt, u.stale = n, time.Now(), false
	return n
}

// Unread is how many chats hold messages you haven't read, leaving out the
// ones muted or archived on the phone.
func (a *Archiver) Unread(ctx context.Context) int {
	return a.unread.count(func(chat string) bool {
		jid, err := types.ParseJID(chat)
		return err == nil && a.wa.ChatQuiet(ctx, jid)
	})
}

// Standing is how the account's sync stands, in a word: "connected",
// "connecting", "unlinked" (WhatsApp removed the link: `wacli auth`) or
// "stopped" (it won't reconnect by itself: `wacli doctor` says why).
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

// read notes that the chat was read (or marked unread) on one of your
// devices.
func (a *Archiver) read(ctx context.Context, chat types.JID, isRead bool) {
	if chat.IsEmpty() || skipChat(chat) {
		return
	}
	a.unread.set(a.chatKey(ctx, chat).String(), !isRead)
}
