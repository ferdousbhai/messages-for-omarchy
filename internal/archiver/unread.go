package archiver

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"

	"go.mau.fi/whatsmeow/types"
)

// unread is the chats holding a message that arrived while the sync ran and
// that you haven't read yet, on any of your devices: what the bar widget
// lights up for. A message from someone else adds its chat; reading the
// chat anywhere, answering in it, or marking it read takes it out. Kept in
// .wacli/unread.json so a restart doesn't forget, in the order they were
// last written to.
//
// It starts empty at linking: what was unread on the phone before that
// isn't counted.
type unread struct {
	mu    sync.Mutex
	path  string
	tmp   string
	chats map[string]bool // chat key → has unread messages
	dirty bool            // changed since the last save
	// order is which of them someone wrote to last: the higher, the later.
	order map[string]uint64
	last  uint64
	// when is the time of that message (unix seconds): the bar puts every
	// messenger's unread chats in one list by it.
	when map[string]int64

	// loud is the ones that aren't muted or archived: looked up again when
	// the set changed, and now and then (a mute can end).
	loud      []string
	countedAt time.Time
	stale     bool

	// quiet is the unread chats that are not loud, as last written down.
	quiet      []string
	quietSaved bool
	// archived is the saved chats in the phone's archive, as last written down.
	archived      []string
	archivedSaved bool
}

// recount is how long a count is kept while the set doesn't change.
const recount = 30 * time.Second

func loadUnread(root, tmp string) *unread {
	u := &unread{
		path: filepath.Join(root, ".wacli", "unread.json"), tmp: tmp,
		chats: map[string]bool{}, order: map[string]uint64{}, when: map[string]int64{}, stale: true,
	}
	var keys []string
	if data, err := os.ReadFile(u.path); err == nil && json.Unmarshal(data, &keys) == nil {
		for _, k := range keys {
			u.chats[k] = true
			u.last++
			u.order[k] = u.last
		}
	}
	return u
}

// set puts chat among the unread ones, as the one written to last (at at),
// or takes it out.
func (u *unread) set(chat string, on bool, at time.Time) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if on {
		u.last++
		u.order[chat] = u.last
		if !at.IsZero() {
			u.when[chat] = at.Unix()
		}
	} else {
		delete(u.order, chat)
		delete(u.when, chat)
	}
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

// at is when chat was last written to, as far as this run saw: 0 for one
// that was unread already when it started.
func (u *unread) at(chat string) int64 {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.when[chat]
}

func (u *unread) sortLatestFirst(chats []string) {
	slices.SortFunc(chats, func(a, b string) int {
		if u.order[a] != u.order[b] {
			if u.order[a] > u.order[b] {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	})
}

func (u *unread) save() {
	u.mu.Lock()
	defer u.mu.Unlock()
	if !u.dirty {
		return
	}
	// The one written to last is the last one: that is the order they are
	// read back in.
	keys := make([]string, 0, len(u.chats))
	for k := range u.chats {
		keys = append(keys, k)
	}
	u.sortLatestFirst(keys)
	slices.Reverse(keys)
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

// list is the unread chats that aren't quiet (muted or archived), the one
// written to last first.
func (u *unread) list(quiet func(chat string) bool) []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.stale || time.Since(u.countedAt) >= recount {
		u.loud = make([]string, 0, len(u.chats))
		for chat := range u.chats {
			if !quiet(chat) {
				u.loud = append(u.loud, chat)
			}
		}
		u.countedAt, u.stale = time.Now(), false
	}
	out := slices.Clone(u.loud)
	u.sortLatestFirst(out)
	return out
}

func (a *Archiver) quiet(ctx context.Context) func(chat string) bool {
	return func(chat string) bool {
		jid, err := types.ParseJID(chat)
		return err == nil && a.wa.ChatQuiet(ctx, jid)
	}
}

// loud is the chats holding messages you haven't read, the one written to
// last first, leaving out the ones muted or archived on the phone and the
// ones the Screener holds back or refused.
func (a *Archiver) loud(ctx context.Context) []string {
	keys := a.unread.list(a.quiet(ctx))
	return slices.DeleteFunc(keys, func(chat string) bool { return !a.let(chat) })
}

// Unread is how many chats hold messages you haven't read, leaving out the
// ones muted or archived on the phone and the ones in the Screener, and
// those chats by name, the one written to last first: for the bar, which
// asks every second, so they are worked out once for both.
func (a *Archiver) Unread(ctx context.Context) (int, []Named) {
	loud := a.loud(ctx)
	return len(loud), a.named(loud)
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
	a.unread.set(a.chatKey(ctx, chat).String(), !isRead, time.Time{})
}

// quietPath is where the sync writes down which of the unread chats are
// muted or archived on the phone: only it can ask the session's store.
func quietPath(root string) string { return filepath.Join(root, ".wacli", "unread-quiet.json") }

// saveQuiet writes the unread chats that are quiet, when that changed.
func (a *Archiver) saveQuiet(ctx context.Context) {
	a.unread.saveQuiet(quietPath(a.ar.Root()), a.quiet(ctx))
}

func (u *unread) saveQuiet(path string, isQuiet func(chat string) bool) {
	loud := u.list(isQuiet)
	u.mu.Lock()
	quiet := make([]string, 0, len(u.chats))
	for chat := range u.chats {
		if !slices.Contains(loud, chat) {
			quiet = append(quiet, chat)
		}
	}
	slices.Sort(quiet)
	same := u.quietSaved && slices.Equal(quiet, u.quiet)
	u.mu.Unlock()
	if same {
		return
	}
	data, err := json.Marshal(quiet)
	if err != nil {
		return
	}
	err = fsutil.WriteAtomic(path, u.tmp, 0o600, func(w *bufio.Writer) error {
		_, err := w.Write(data)
		return err
	})
	if err == nil {
		u.mu.Lock()
		u.quiet, u.quietSaved = quiet, true
		u.mu.Unlock()
	}
}

// QuietSaved is the unread chats that were muted or archived on the phone
// when the sync last looked: the bar does not count them, and a command
// that reads the account's folder beside the sync says so of each.
func QuietSaved(root string) map[string]bool {
	out := map[string]bool{}
	var keys []string
	if data, err := os.ReadFile(quietPath(root)); err == nil && json.Unmarshal(data, &keys) == nil {
		for _, k := range keys {
			out[k] = true
		}
	}
	return out
}

// archivedPath is where the sync writes down which of the saved chats are
// in the archive on the phone: only it can ask the session's store.
func archivedPath(root string) string { return filepath.Join(root, ".wacli", "archived.json") }

// saveArchived writes the saved chats that are archived, when that changed.
func (a *Archiver) saveArchived(ctx context.Context) { a.saveArchivedWith(ctx, "", false) }

// saveArchivedWith does it with one chat as `wacli archive` just left it:
// the session's store may hear of that a moment later.
func (a *Archiver) saveArchivedWith(ctx context.Context, moved string, now bool) {
	archived := []string{}
	for _, info := range a.ar.Chats() {
		is := info.JID == moved && now
		if jid, err := types.ParseJID(info.JID); info.JID != moved && err == nil {
			is = a.wa.ChatArchived(ctx, jid)
		}
		if is {
			archived = append(archived, info.JID)
		}
	}
	slices.Sort(archived)
	a.unread.mu.Lock()
	same := a.unread.archivedSaved && slices.Equal(archived, a.unread.archived)
	a.unread.mu.Unlock()
	if same {
		return
	}
	data, err := json.Marshal(archived)
	if err != nil {
		return
	}
	err = fsutil.WriteAtomic(archivedPath(a.ar.Root()), a.unread.tmp, 0o600, func(w *bufio.Writer) error {
		_, err := w.Write(data)
		return err
	})
	if err == nil {
		a.unread.mu.Lock()
		a.unread.archived, a.unread.archivedSaved = archived, true
		a.unread.mu.Unlock()
	}
}

// ArchivedSaved is the saved chats that were in the archive on the phone
// when the sync last wrote them down (every half minute while it runs, and
// when `wacli archive` moves one).
func ArchivedSaved(root string) map[string]bool {
	out := map[string]bool{}
	var keys []string
	if data, err := os.ReadFile(archivedPath(root)); err == nil && json.Unmarshal(data, &keys) == nil {
		for _, k := range keys {
			out[k] = true
		}
	}
	return out
}

// UnreadSaved is the chats that were unread when the sync last saved the
// set (every half minute while it runs, and as it stops), muted ones too:
// for a command that reads the account's folder beside the sync.
func UnreadSaved(root string) map[string]bool {
	return loadUnread(root, "").chats
}
