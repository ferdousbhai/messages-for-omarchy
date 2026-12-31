package archiver

import (
	"context"
	"encoding/json"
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
	mu       sync.Mutex
	path     string
	tmp      string
	dirty    bool          // changed since the last save
	dirtyCh  chan struct{} // signaled when dirty becomes true
	onChange func()        // optional hook when unread state changes
	// order is the unread chats, by chat key, and which of them someone
	// wrote to last: the higher, the later.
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

	// quiet is the unread chats that are not loud, and archived the saved
	// chats in the phone's archive, as last written down.
	quiet, archived savedList
}

// savedList is a list of chat keys as it was last written to its file.
type savedList struct {
	last  []string
	saved bool
}

// write writes keys to l's file at path, when they are not what it holds.
func (u *unread) write(l *savedList, path string, keys []string) {
	u.mu.Lock()
	same := l.saved && slices.Equal(keys, l.last)
	u.mu.Unlock()
	if same || writeKeys(path, u.tmp, keys) != nil {
		return
	}
	u.mu.Lock()
	l.last, l.saved = keys, true
	u.mu.Unlock()
}

func writeKeys(path, tmp string, keys []string) error {
	data, err := json.Marshal(keys)
	if err != nil {
		return err
	}
	return fsutil.WriteFile(path, tmp, 0o600, data)
}

// savedKeys is the set of chat keys a file holds.
func savedKeys(path string) (map[string]bool, error) {
	var keys []string
	if err := fsutil.ReadJSON(path, &keys); err != nil {
		return nil, err
	}
	return keySet(keys), nil
}

func keySet(keys []string) map[string]bool {
	out := map[string]bool{}
	for _, k := range keys {
		out[k] = true
	}
	return out
}

// recount is how long a count is kept while the set doesn't change.
const recount = 30 * time.Second

func unreadPath(root string) string { return filepath.Join(root, ".wacli", "unread.json") }

func loadUnread(root, tmp string) (*unread, error) {
	u := &unread{
		path: unreadPath(root), tmp: tmp,
		dirtyCh: make(chan struct{}, 1),
		order:   map[string]uint64{}, when: map[string]int64{}, stale: true,
	}
	var keys []string
	if err := fsutil.ReadJSON(u.path, &keys); err != nil {
		return nil, err
	}
	for _, k := range keys {
		u.last++
		u.order[k] = u.last
	}
	return u, nil
}

// set puts chat among the unread ones, as the one written to last (at at),
// or takes it out.
func (u *unread) set(chat string, on bool, at time.Time) {
	u.mu.Lock()
	defer u.mu.Unlock()
	prev, was := u.order[chat]
	moved := false
	if on {
		if !was || prev != u.last {
			u.last++
			u.order[chat] = u.last
			moved = true
		}
		if !at.IsZero() {
			u.when[chat] = at.Unix()
		}
	} else {
		delete(u.order, chat)
		delete(u.when, chat)
	}
	changed := false
	if was != on {
		u.dirty, u.stale, changed = true, true, true
	} else if moved {
		u.dirty, changed = true, true
	}
	if changed {
		select {
		case u.dirtyCh <- struct{}{}:
		default:
		}
		if u.onChange != nil {
			u.onChange()
		}
	}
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
	keys := make([]string, 0, len(u.order))
	for k := range u.order {
		keys = append(keys, k)
	}
	u.sortLatestFirst(keys)
	slices.Reverse(keys)
	u.dirty = writeKeys(u.path, u.tmp, keys) != nil
}

// list is the unread chats that aren't quiet (muted or archived), the one
// written to last first.
func (u *unread) list(quiet func(chat string) bool) []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.stale || time.Since(u.countedAt) >= recount {
		u.loud = make([]string, 0, len(u.order))
		for chat := range u.order {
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
	quiet := make([]string, 0, len(u.order))
	for chat := range u.order {
		if !slices.Contains(loud, chat) {
			quiet = append(quiet, chat)
		}
	}
	u.mu.Unlock()
	slices.Sort(quiet)
	u.write(&u.quiet, path, quiet)
}

// QuietSaved is the unread chats that were muted or archived on the phone
// when the sync last looked: the bar does not count them, and a command
// that reads the account's folder beside the sync says so of each.
func QuietSaved(root string) (map[string]bool, error) {
	return savedKeys(quietPath(root))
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
	a.unread.write(&a.unread.archived, archivedPath(a.ar.Root()), archived)
}

// ArchivedSaved is the saved chats that were in the archive on the phone
// when the sync last wrote them down (every half minute while it runs, and
// when `wacli archive` moves one).
func ArchivedSaved(root string) (map[string]bool, error) {
	return savedKeys(archivedPath(root))
}

// UnreadSaved is the chats that were unread when the sync last saved the
// set (every half minute while it runs, and as it stops), muted ones too:
// for a command that reads the account's folder beside the sync.
func UnreadSaved(root string) (map[string]bool, error) {
	return savedKeys(unreadPath(root))
}

// SavedReadState is UnreadSaved, QuietSaved and ArchivedSaved together.
func SavedReadState(root string) (unread, quiet, archived map[string]bool, err error) {
	if unread, err = UnreadSaved(root); err != nil {
		return nil, nil, nil, err
	}
	if quiet, err = QuietSaved(root); err != nil {
		return nil, nil, nil, err
	}
	archived, err = ArchivedSaved(root)
	return unread, quiet, archived, err
}

// ReadState returns the live unread, quiet (unread and muted/archived), and
// archived chat sets from the running archiver without waiting for disk flushes.
func (a *Archiver) ReadState(ctx context.Context) (unread, quiet, archived map[string]bool, err error) {
	loud := keySet(a.unread.list(a.quiet(ctx)))
	a.unread.mu.Lock()
	unread = make(map[string]bool, len(a.unread.order))
	quiet = map[string]bool{}
	for chat := range a.unread.order {
		unread[chat] = true
		if !loud[chat] {
			quiet[chat] = true
		}
	}
	var archSaved bool
	var archKeys []string
	if a.unread.archived.saved {
		archSaved = true
		archKeys = slices.Clone(a.unread.archived.last)
	}
	a.unread.mu.Unlock()
	if archSaved {
		return unread, quiet, keySet(archKeys), nil
	}
	archived, err = ArchivedSaved(a.ar.Root())
	return unread, quiet, archived, err
}
