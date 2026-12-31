package sigarchiver

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/bar"
	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
	"github.com/ferdousbhai/messages-for-omarchy/internal/lock"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/backuppb"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sig"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigexport"
)

func writeJSON(path string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return fsutil.WriteFile(path, "", 0o600, data)
}

// ---- the spool: events that arrive before the account's file exists ----

type spooled struct {
	Message *sig.Message     `json:"message,omitempty"`
	Read    *sig.Read        `json:"read,omitempty"`
	Delete  *sig.DeleteForMe `json:"delete,omitempty"`
	// A group accepted on another device, which a group's message in
	// the spool before it may have made wait.
	Accepted *sig.GroupAccepted `json:"group_accepted,omitempty"`
}

func (a *Archiver) spoolPath() string { return a.store.MetaPath("spool.jsonl") }

// maxSpool is how large a spool may grow. Past it, events are refused and
// stay with Signal, which delivers them again.
var maxSpool int64 = 64 << 20

// forSpool is an event as a spool may hold it. What the sender made
// disappear is never written to disk, in a spool either: of a message with
// a disappearing timer only its chat, sender, time and timer are kept (they
// set the chat's timer and its unread state), and nothing at all if it is a
// reaction, an edit or a delete; a view-once message loses its media.
func forSpool(ev sig.Event) (spooled, bool) {
	switch e := ev.(type) {
	case *sig.Message:
		// bare is the message without anything its sender wrote or sent.
		bare := &sig.Message{
			Chat: e.Chat, SenderACI: e.SenderACI, Timestamp: e.Timestamp, ServerTimestamp: e.ServerTimestamp, ReceivedAt: e.ReceivedAt,
			GroupRevision: e.GroupRevision, ExpireTimer: e.ExpireTimer, ExpireTimerVersion: e.ExpireTimerVersion,
		}
		switch {
		case e.ExpireTimer > 0 && (e.TimerChange || e.GroupChange != nil):
			// Something that happened, in a chat whose messages disappear:
			// that it happened is kept, a text that came along is not.
			bare.TimerChange, bare.GroupChange = e.TimerChange, e.GroupChange
			return spooled{Message: bare}, true
		case e.ExpireTimer > 0:
			switch {
			case e.EditTarget != 0 || e.StoryReply:
				return spooled{}, false // new content for a chat whose content is not kept
			case targeted(e):
				// A reaction, a vote or a delete may be about a message from
				// before the timer, which the file has: it is kept, as it
				// holds nothing its sender wrote but who and which.
				bare.Reaction, bare.DeleteTarget, bare.AdminDelete, bare.PollVote, bare.PollEnd = e.Reaction, e.DeleteTarget, e.AdminDelete, e.PollVote, e.PollEnd
				return spooled{Message: bare}, true
			case !visible(e):
				return spooled{}, false
			}
			bare.Withheld = true
			return spooled{Message: bare}, true
		case e.ViewOnce:
			if targeted(e) || e.StoryReply {
				return spooled{}, false
			}
			bare.ViewOnce = true
			return spooled{Message: bare}, true
		}
		return spooled{Message: e}, true
	case *sig.Read:
		return spooled{Read: e}, true
	case *sig.DeleteForMe:
		return spooled{Delete: e}, true
	case *sig.GroupAccepted:
		return spooled{Accepted: e}, true
	}
	return spooled{}, false // names come again with the next contact list
}

func appendSpool(path string, ev sig.Event) error {
	rec, ok := forSpool(ev)
	if !ok {
		return nil
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	var size int64
	if st, err := os.Stat(path); err == nil {
		size = st.Size()
	}
	if size+int64(len(line)) > maxSpool {
		return fmt.Errorf("%s is full (%d MB): the event stays with Signal for now", filepath.Base(path), maxSpool>>20)
	}
	return fsutil.AppendLog(path, append(line, '\n'))
}

// readSpool returns a spool's events in the order they came.
func readSpool(path string) ([]sig.Event, error) {
	lines, err := fsutil.ReadLog(path)
	if err != nil {
		return nil, err
	}
	var events []sig.Event
	for i, line := range lines {
		var rec spooled
		if err := json.Unmarshal(line, &rec); err != nil {
			return nil, fsutil.Unreadable(path, fmt.Errorf("line %d: %w", i+1, err))
		}
		switch {
		case rec.Message != nil:
			events = append(events, rec.Message)
		case rec.Read != nil:
			events = append(events, rec.Read)
		case rec.Delete != nil:
			events = append(events, rec.Delete)
		case rec.Accepted != nil:
			events = append(events, rec.Accepted)
		default:
			return nil, fsutil.Unreadable(path, fmt.Errorf("line %d holds no event this version knows", i+1))
		}
	}
	return events, nil
}

// spool keeps an event, on disk, until the file it belongs in exists.
func (a *Archiver) spool(ev sig.Event) error { return appendSpool(a.spoolPath(), ev) }

// ioFailure tells a failure of the disk (which passes: try again) from an
// event that cannot be applied (which never will be).
func ioFailure(err error) bool {
	var pe *fs.PathError
	var le *os.LinkError
	var se *os.SyscallError
	var errno syscall.Errno
	return errors.As(err, &pe) || errors.As(err, &le) || errors.As(err, &se) || errors.As(err, &errno) || errors.Is(err, io.ErrShortWrite)
}

// replay applies a spool's events in the order they came, and removes the
// spool. An event that cannot be applied is said and left out: one bad
// event must not hold up every other. A failing disk stops the replay, and
// the spool stays for the next try.
func (a *Archiver) replay(path string) error {
	events, err := readSpool(path)
	if err != nil {
		return err
	}
	for _, ev := range events {
		if err := a.apply(ev); err != nil {
			if ioFailure(err) {
				return err
			}
			a.logf("an event that arrived earlier could not be saved and is left out: %v", err)
		}
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// ---- the retry spool: the account's own messages a failing disk refused ----
//
// Signal delivers a message again when its handler fails, with one
// exception: a message the account sent from another device (signalmeow
// drops the handler's answer for those). So when saving one of those fails
// because the disk does, it is kept here, or in memory if this cannot be
// written either, and saved when writes work again.

func (a *Archiver) retryPath() string { return a.store.MetaPath("retry.jsonl") }

// maxHeld is how many events are held in memory when not even the retry
// spool can be written.
const maxHeld = 1000

// keepForRetry takes an own message whose saving failed.
func (a *Archiver) keepForRetry(ev sig.Event, cause error) {
	if err := appendSpool(a.retryPath(), ev); err == nil {
		a.logf("a message of your own could not be saved (%v); it is kept and saved when the disk allows", cause)
		a.retryDue.Store(true)
		a.wakeRetry()
		return
	}
	if rec, ok := forSpool(ev); ok && len(a.held) < maxHeld { // held as a spool would hold it
		a.held = append(a.held, rec.Message)
		a.heldCount.Store(int64(len(a.held)))
		a.retryDue.Store(true)
		a.wakeRetry()
		a.logf("a message of your own could not be saved (%v), nor kept on disk; it is held in memory and saved when the disk allows", cause)
		return
	}
	a.logf("a message of your own could not be saved and is lost to this folder: %v", cause)
}

// retry saves what keepForRetry kept, if the disk allows now.
func (a *Archiver) retry() {
	if !a.retryDue.Load() || !a.ready.Load() {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.retryNow()
}

// retryNow is retry for a caller that holds a.mu.
func (a *Archiver) retryNow() {
	err := a.replay(a.retryPath())
	a.warn(&a.unretried, "saving your own messages kept in retry.jsonl", err)
	if err != nil {
		return
	}
	for len(a.held) > 0 {
		if err := a.apply(a.held[0]); err != nil {
			if ioFailure(err) {
				return
			}
			a.logf("a message of your own that was held could not be saved and is left out: %v", err)
		}
		a.held = a.held[1:]
		a.heldCount.Store(int64(len(a.held)))
	}
	a.retryDue.Store(false)
}

// ---- what belongs to one session ----

// ResetSession clears, in an account folder, what one link knew of itself,
// so that the next link (or a link made again) starts as a first one does.
// It is called when a session ends (logout) and when a new one is adopted.
// Everything in .sigcli/ is listed here, reset or deliberately kept:
//
//	transfer-since, transfer-failures  reset: the wait for a history belongs to the link that asked for it
//	spool.jsonl, retry.jsonl           reset: events of a session that is over (a new link's history brings what they held)
//	status.json                        reset: why the last sync stopped is no longer true of a new link
//	unread.json                        timer_seen reset: what a chat's timer is must be seen again by the new
//	                                   session before anything is sent; the read state is kept (it is the account's)
//	media-queue.json                   kept: attachments still to fetch are on Signal's servers whoever asks
//	report-tokens.json                 kept: what reports the messages the account received as spam is the account's
//	pending.jsonl                      kept: changes to main.jsonl not folded in yet are part of the file
//	chat-ids                           kept: the chat ids given out, which a deleted chat's no longer shows, are the file's
//	account                            kept: which account the folder is
//	screener.json (and its .lock)      kept: who waits in the Screener and who was refused is the account's
//	tmp/                               emptied whenever the folder is opened
//
// (In the store, the account's folder holds session.db, self.json and the
// keys-cleared mark: a new link replaces that folder whole.)
func ResetSession(root string) error {
	meta := filepath.Join(root, sigexport.MetaDir)
	for _, name := range []string{"transfer-since", "transfer-failures", "spool.jsonl", "retry.jsonl", "status.json"} {
		if err := os.Remove(filepath.Join(meta, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	u, err := loadUnread(filepath.Join(meta, "unread.json"))
	if err != nil {
		return err
	}
	for _, c := range u.chats {
		if c.TimerSeen {
			c.TimerSeen, u.dirty = false, true
		}
	}
	return u.save()
}

// ---- unread chats ----

// chatRead is what the account's own devices say of a chat: the newest
// message from someone else, and how far the account has read.
type chatRead struct {
	LastIn uint64 `json:"last_in,omitempty"` // sent time of the newest incoming message
	ReadTo uint64 `json:"read_to,omitempty"` // read up to this sent time, on some device
	// TimerSeen: Signal has shown this chat's disappearing-message setting
	// (in a transferred history, or with a message in the chat), so a
	// message can be sent with the right one.
	TimerSeen bool `json:"timer_seen,omitempty"`
}

// unread is the read state of the chats: what the bar widget lights up
// for. It follows the account's own devices (their read syncs, and the
// account's own messages, which read a chat); sigcli marks a chat read only
// when `sigcli mark-read` is run (MarkRead). Kept in .sigcli/unread.json,
// which is written within seconds of a change: `sigcli chats` reads it
// beside the sync.
type unread struct {
	mu       sync.Mutex
	path     string
	chats    map[uint64]*chatRead
	dirty    bool
	dirtyCh  chan struct{}
	onChange func()
}

func loadUnread(path string) (*unread, error) {
	u := &unread{path: path, chats: map[uint64]*chatRead{}, dirtyCh: make(chan struct{}, 1)}
	if err := fsutil.ReadJSON(path, &u.chats); err != nil {
		return nil, err
	}
	// A deleted conversation was once read up to the end of time, so that
	// nobody writing to it again made it unread. Such a mark (any more than
	// a day ahead) is brought back to now.
	now := uint64(time.Now().UnixMilli())
	for _, c := range u.chats {
		if c != nil && c.ReadTo > now+uint64(24*time.Hour/time.Millisecond) {
			c.ReadTo = now
			u.markDirty()
		}
	}
	return u, nil
}

func (u *unread) markDirty() {
	u.dirty = true
	select {
	case u.dirtyCh <- struct{}{}:
	default:
	}
	if u.onChange != nil {
		u.onChange()
	}
}

func (u *unread) chat(id uint64) *chatRead {
	c, ok := u.chats[id]
	if !ok {
		c = &chatRead{}
		u.chats[id] = c
	}
	return c
}

func (u *unread) incoming(chat, sent uint64) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if c := u.chat(chat); sent > c.LastIn {
		c.LastIn = sent
		u.markDirty()
	}
}

func (u *unread) read(chat, sent uint64) {
	if chat == 0 {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if c := u.chat(chat); sent > c.ReadTo {
		c.ReadTo = sent
		u.markDirty()
	}
}

// forget drops what is known of a chat that is gone.
func (u *unread) forget(chat uint64) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if _, ok := u.chats[chat]; ok {
		delete(u.chats, chat)
		u.markDirty()
	}
}

func (u *unread) timerSeen(chat uint64) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if c := u.chat(chat); !c.TimerSeen {
		c.TimerSeen = true
		u.markDirty()
	}
}

// seed takes a transferred message's own flag.
func (u *unread) seed(chat, sent uint64, read bool) {
	if read {
		u.read(chat, sent)
	} else {
		u.incoming(chat, sent)
	}
}

func (u *unread) save() error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if !u.dirty {
		return nil
	}
	err := writeJSON(u.path, u.chats)
	u.dirty = err != nil
	return err
}

// isUnread reports whether a chat holds messages the account has not read
// on any of its devices, or is marked unread.
func isUnread(c *backuppb.Chat, r *chatRead) bool {
	return (r != nil && r.LastIn > r.ReadTo) || c.GetMarkedUnread()
}

// unreadChats is the chats that hold messages the account has not read on
// any of its devices (or are marked unread), leaving out the muted, the
// archived, and the ones the Screener holds back or refused: the one
// written to last first.
func (a *Archiver) unreadChats() []sigexport.ChatStat {
	now := uint64(time.Now().UnixMilli())
	held := a.screened()
	a.unread.mu.Lock()
	defer a.unread.mu.Unlock()
	var out []sigexport.ChatStat
	for _, st := range a.store.Chats() {
		c := st.Chat
		if c.Archived || c.GetMuteUntilMs() > now || held[chatKey(c.Id)] {
			continue
		}
		if isUnread(c, a.unread.chats[c.Id]) {
			out = append(out, st)
		}
	}
	// The newest message from someone else, as the read state has it; a
	// chat only marked unread may have none, and comes after. Chats come
	// by id, which settles the rest.
	sort.SliceStable(out, func(i, j int) bool { return a.unread.lastIn(out[i].Chat.Id) > a.unread.lastIn(out[j].Chat.Id) })
	return out
}

// lastIn is the sent time of the newest message from someone else in chat,
// as the read state has it (0 for none). The caller holds u.mu.
func (u *unread) lastIn(chat uint64) uint64 {
	if r, ok := u.chats[chat]; ok {
		return r.LastIn
	}
	return 0
}

// Named is a chat by name, and when it was last written to (unix seconds;
// 0 when that isn't known).
type Named = bar.Named

// NewestMessage is what the chat's newest saved message says now, for the
// bar, which shows the start of it for an unread chat. A chat whose newest
// message from someone else is not stored (a disappearing one) has none to
// show: what is saved before it is not what made the chat unread.
func (a *Archiver) NewestMessage(id string) (watch.Message, bool) {
	chat, err := strconv.ParseUint(id, 10, 64)
	if err != nil {
		return watch.Message{}, false
	}
	var last uint64 // when the chat's newest saved message was sent, as the index has it
	if st, ok := a.store.ChatStat(chat); ok {
		a.unread.mu.Lock()
		unsaved := a.unread.lastIn(chat) > st.Last
		a.unread.mu.Unlock()
		if unsaved || st.Items == 0 {
			return watch.Message{}, false
		}
		last = st.Last
	}
	// Read only this chat's newest line from the store, and keep the result
	// for a few seconds so repeated bar ticks do not re-read it while the
	// chat's newest time in the index is unchanged.
	a.newestMu.Lock()
	defer a.newestMu.Unlock()
	if a.newest == nil {
		a.newest = map[uint64]watch.Message{}
		a.newestLast = map[uint64]uint64{}
	}
	if time.Since(a.newestAt) > 5*time.Second {
		clear(a.newest)
		clear(a.newestLast)
		a.newestAt = time.Now()
	}
	m, ok := a.newest[chat]
	if !ok || last != a.newestLast[chat] {
		if it, found, err := a.store.LastItem(chat); err == nil && found && it.DateSent >= last {
			m, ok = Describe(a.store, it), true
			a.newest[chat], a.newestLast[chat] = m, last
			if a.newestAt.IsZero() {
				a.newestAt = time.Now()
			}
		} else {
			delete(a.newest, chat)
			delete(a.newestLast, chat)
			ok = false
		}
	}
	if !ok {
		return watch.Message{}, false
	}
	return m, true
}

// named is chats by name, for the bar. A chat was last written to when its newest saved message was sent,
// or when a message that is not stored (a disappearing one) came after it.
func (a *Archiver) named(chats []sigexport.ChatStat) []Named {
	out := make([]Named, 0, len(chats))
	a.unread.mu.Lock()
	defer a.unread.mu.Unlock()
	for _, st := range chats {
		if r, ok := a.store.Recipient(st.Chat.RecipientId); ok {
			out = append(out, Named{ID: chatKey(st.Chat.Id), Name: Name(r), At: int64(max(st.Last, a.unread.lastIn(st.Chat.Id)) / 1000)})
		}
	}
	return out
}

// UnreadBoth is how many chats are unread and those chats by name, the one
// written to last first, from one look at the chats: the bar asks for both
// every second.
func (a *Archiver) UnreadBoth() (int, []Named) {
	chats := a.unreadChats()
	return len(chats), a.named(chats)
}

// QuietChats is the chats that are muted or archived: unread, the bar does
// not count them, and `sigcli chats` says so of each.
func QuietChats(store *sigexport.Store, now time.Time) map[uint64]bool {
	out := map[uint64]bool{}
	for _, st := range store.Chats() {
		if st.Chat.Archived || st.Chat.GetMuteUntilMs() > uint64(now.UnixMilli()) {
			out[st.Chat.Id] = true
		}
	}
	return out
}

// UnreadSet returns the live unread chat set directly from the running
// archiver's memory.
func (a *Archiver) UnreadSet() map[uint64]bool {
	a.unread.mu.Lock()
	defer a.unread.mu.Unlock()
	out := map[uint64]bool{}
	for _, st := range a.store.Chats() {
		if isUnread(st.Chat, a.unread.chats[st.Chat.Id]) {
			out[st.Chat.Id] = true
		}
	}
	return out
}

// UnreadSaved is the chats that were unread when the sync last saved its
// read state (within seconds of a change while it runs, and as it stops),
// muted ones too: for a command that reads the account's folder beside the
// sync.
func UnreadSaved(store *sigexport.Store) (map[uint64]bool, error) {
	u, err := loadUnread(store.MetaPath("unread.json"))
	if err != nil {
		return nil, err
	}
	out := map[uint64]bool{}
	for _, st := range store.Chats() {
		if isUnread(st.Chat, u.chats[st.Chat.Id]) {
			out[st.Chat.Id] = true
		}
	}
	return out, nil
}

// ---- status.json ----

// Status is .sigcli/status.json, written by a running sync so that `sigcli
// doctor` can see what it is doing.
type Status struct {
	PID           int       `json:"pid"`
	PIDNamespace  string    `json:"pid_namespace,omitempty"`
	StartedAt     time.Time `json:"started_at"`
	UpdatedAt     time.Time `json:"updated_at"`
	Connected     bool      `json:"connected"`
	LastConnected time.Time `json:"last_connected,omitzero"`
	LastSaved     time.Time `json:"last_saved,omitzero"`
	LoggedOut     bool      `json:"logged_out,omitempty"`
	LoggedOutAt   time.Time `json:"logged_out_at,omitzero"`
	Halted        string    `json:"halted,omitempty"` // why the sync stopped, other than unlinking
	HaltedAt      time.Time `json:"halted_at,omitzero"`
	History       string    `json:"history,omitempty"`        // what is happening with the transferred history, while it is
	HistoryFailed string    `json:"history_failed,omitempty"` // why the history was not transferred, if it was asked for and was not
	HistoryDone   string    `json:"history_done,omitempty"`   // how the question of a history transfer ended
	Spooled       int       `json:"spooled"`                  // events waiting for the account's file
	Retrying      int       `json:"retrying"`                 // own messages waiting for the disk
	NewMessages   int64     `json:"new_messages"`
	Stopped       bool      `json:"stopped,omitempty"`
	PendingMedia  int       `json:"pending_media"`
	PendingFolds  int       `json:"pending_changes"` // lines of main.jsonl with a change still queued
}

func countLines(path string) int {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	buf := make([]byte, 32<<10)
	nl := []byte{'\n'}
	total := 0
	for {
		n, err := f.Read(buf)
		if n > 0 {
			total += bytes.Count(buf[:n], nl)
		}
		if err != nil {
			break
		}
	}
	return total
}

func statusPath(root string) string { return filepath.Join(root, sigexport.MetaDir, "status.json") }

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
		s.LoggedOut, s.LoggedOutAt, s.Halted, s.HaltedAt, s.LastSaved = old.LoggedOut, old.LoggedOutAt, old.Halted, old.HaltedAt, old.LastSaved
		s.HistoryFailed, s.HistoryDone = old.HistoryFailed, old.HistoryDone
	}
	return &statusTracker{s: s}
}

func (t *statusTracker) set(f func(s *Status)) {
	t.mu.Lock()
	f(&t.s)
	t.mu.Unlock()
}

func (a *Archiver) connected(on bool) {
	a.status.set(func(s *Status) {
		s.Connected = on
		if on {
			s.LastConnected = time.Now()
			s.LoggedOut, s.LoggedOutAt, s.Halted, s.HaltedAt = false, time.Time{}, "", time.Time{}
		}
	})
	a.writeStatus()
	a.notifyBar()
}

// MarkLoggedOut records that Signal no longer accepts this device: `sigcli
// auth` links it again.
func (a *Archiver) MarkLoggedOut() {
	a.status.set(func(s *Status) {
		if !s.LoggedOut {
			s.LoggedOutAt = time.Now()
		}
		s.Connected, s.LoggedOut = false, true
	})
	a.writeStatus()
	a.notifyBar()
}

// Halt records that the sync stopped for a reason a restart would not fix.
func (a *Archiver) Halt(reason string) {
	a.status.set(func(s *Status) { s.Connected, s.Halted, s.HaltedAt = false, reason, time.Now() })
	a.logf("stopping: %s", reason)
	a.writeStatus()
	a.notifyBar()
}

// Standing is how the account's sync stands, in a word: "connected",
// "connecting", "unlinked" or "stopped".
func (a *Archiver) Standing() string {
	a.status.mu.Lock()
	defer a.status.mu.Unlock()
	switch s := a.status.s; {
	case s.LoggedOut:
		return "unlinked"
	case s.Halted != "":
		return "stopped"
	case s.Connected:
		return "connected"
	}
	return "connecting"
}

func (a *Archiver) writeStatus() {
	t := a.status
	t.mu.Lock()
	defer t.mu.Unlock()
	t.s.UpdatedAt = time.Now()
	if n := a.added.Load(); n > t.s.NewMessages {
		t.s.LastSaved = time.Unix(0, a.lastActivity.Load())
	}
	t.s.NewMessages, t.s.PendingMedia, t.s.PendingFolds = a.added.Load(), a.media.len(), a.store.Pending()
	t.s.Spooled, t.s.Retrying = countLines(a.spoolPath()), countLines(a.retryPath())+int(a.heldCount.Load())
	data, err := json.MarshalIndent(t.s, "", "  ")
	if err != nil {
		return
	}
	_ = fsutil.WriteFile(statusPath(a.store.Root()), "", 0o600, data)
}

// How often the status is written, and how soon a change to what is unread
// is on disk: that is read beside the sync too (`sigcli chats`, an app
// listing the chats).
var statusEvery, unreadSoon = 30 * time.Second, 2 * time.Second

// saveState writes down what is kept in memory. What a failing disk refuses
// is tried again the next time, and said once.
func (a *Archiver) saveState() {
	a.warn(&a.unsaved, "saving what is kept of the chats", errors.Join(a.media.save(), a.unread.save(), a.tokens.save(), a.keys.save()))
}

// warn logs err, once until it works again.
func (a *Archiver) warn(failing *bool, doing string, err error) {
	was := *failing
	*failing = err != nil
	if err != nil && !was {
		a.logf("warning: %s: %v", doing, err)
	}
}

func (a *Archiver) reportStatus(ctx context.Context) {
	every := time.NewTicker(statusEvery)
	defer every.Stop()
	var soonT *time.Timer
	var soonC <-chan time.Time
	defer func() {
		if soonT != nil {
			soonT.Stop()
		}
	}()
	armSoon := func() {
		if soonC != nil {
			return
		}
		if soonT == nil {
			soonT = time.NewTimer(unreadSoon)
		} else {
			soonT.Reset(unreadSoon)
		}
		soonC = soonT.C
	}
	a.writeStatus()
	for {
		select {
		case <-ctx.Done():
			a.status.set(func(s *Status) { s.Connected, s.Stopped = false, true })
			a.writeStatus()
			return
		case <-a.unread.dirtyCh:
			armSoon()
		case <-a.tokens.dirtyCh:
			armSoon()
		case <-soonC:
			soonC = nil
			a.unread.save()
			a.tokens.save()
		case <-every.C:
			a.saveState()
			a.writeStatus()
		}
	}
}

// ---- attachments ----

// job is one attachment to fetch for a message.
type job struct {
	Author   uint64         `json:"author"`
	Sent     uint64         `json:"sent"`
	Att      sig.Attachment `json:"att"`
	Tries    int            `json:"tries,omitempty"`
	NotUntil time.Time      `json:"not_until,omitzero"`
}

type mediaKey struct {
	author uint64
	sent   uint64
	key    string
}

func jobKey(j job) mediaKey { return mediaKey{j.Author, j.Sent, string(j.Att.Key)} }

// mediaQueue is the attachments still to fetch, kept in
// .sigcli/media-queue.json so a restart carries on.
type mediaQueue struct {
	mu       sync.Mutex
	path     string
	jobs     []job
	byKey    map[mediaKey]struct{}
	inFlight map[mediaKey]job
	dirty    bool
	poke     chan struct{}
}

func loadMediaQueue(path string) (*mediaQueue, error) {
	q := &mediaQueue{
		path:     path,
		byKey:    map[mediaKey]struct{}{},
		inFlight: map[mediaKey]job{},
		poke:     make(chan struct{}, 1),
	}
	if err := fsutil.ReadJSON(path, &q.jobs); err != nil {
		return nil, err
	}
	for _, j := range q.jobs {
		q.byKey[jobKey(j)] = struct{}{}
	}
	return q, nil
}

func (q *mediaQueue) add(j job) {
	q.mu.Lock()
	defer q.mu.Unlock()
	k := jobKey(j)
	if _, dup := q.byKey[k]; dup {
		return
	}
	if _, flying := q.inFlight[k]; flying {
		return
	}
	q.byKey[k] = struct{}{}
	q.jobs, q.dirty = append(q.jobs, j), true
}

// drop forgets a message's attachments: it was deleted.
func (q *mediaQueue) drop(author, sent uint64) {
	q.mu.Lock()
	defer q.mu.Unlock()
	kept := q.jobs[:0]
	for _, j := range q.jobs {
		if j.Author != author || j.Sent != sent {
			kept = append(kept, j)
		} else {
			delete(q.byKey, jobKey(j))
		}
	}
	q.dirty = q.dirty || len(kept) != len(q.jobs)
	q.jobs = kept
}

func (q *mediaQueue) len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.jobs) + len(q.inFlight)
}

func (q *mediaQueue) readyCount(now time.Time) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	n := 0
	for _, j := range q.jobs {
		if !j.NotUntil.After(now) {
			n++
		}
	}
	return n
}

func (q *mediaQueue) inFlightFor(author, sent uint64) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, j := range q.inFlight {
		if j.Author == author && j.Sent == sent {
			return true
		}
	}
	return false
}

func (q *mediaQueue) wake() {
	select {
	case q.poke <- struct{}{}:
	default:
	}
}

func (q *mediaQueue) save() error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.dirty {
		return nil
	}
	all := make([]job, 0, len(q.jobs)+len(q.inFlight))
	all = append(all, q.jobs...)
	for _, j := range q.inFlight {
		all = append(all, j)
	}
	err := writeJSON(q.path, all)
	q.dirty = err != nil
	return err
}

// next takes the newest job that may be tried now and marks it in-flight so
// periodic checkpoints never drop jobs being downloaded.
func (q *mediaQueue) next(now time.Time) (job, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	best := -1
	for i, j := range q.jobs {
		if !j.NotUntil.After(now) && (best < 0 || j.Sent > q.jobs[best].Sent) {
			best = i
		}
	}
	if best < 0 {
		return job{}, false
	}
	j := q.jobs[best]
	k := jobKey(j)
	delete(q.byKey, k)
	q.jobs = append(q.jobs[:best], q.jobs[best+1:]...)
	q.inFlight[k] = j
	q.dirty = true
	return j, true
}

func (q *mediaQueue) finish(j job, requeue bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	k := jobKey(j)
	delete(q.inFlight, k)
	if requeue {
		if _, dup := q.byKey[k]; !dup {
			q.byKey[k] = struct{}{}
			q.jobs = append(q.jobs, j)
		}
	}
	q.dirty = true
}

// PendingMedia is how many attachments are still to fetch.
func (a *Archiver) PendingMedia() int { return a.media.len() }

// mediaTick is how often the queue is looked at for jobs whose wait is
// over. mediaWorkers bounds concurrent CDN downloads; mediaCheckpointEvery
// checkpoints media-queue.json periodically during large history imports.
var (
	mediaTick            = 15 * time.Second
	mediaWorkers         = 6
	mediaCheckpointEvery = 20
)

func (a *Archiver) mediaLoop(ctx context.Context) {
	t := time.NewTicker(mediaTick)
	defer t.Stop()
	for {
		a.Fetch(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-a.media.poke:
		}
	}
}

// retryAfter is how long a failed fetch waits: longer each time.
func retryAfter(tries int) time.Duration {
	return min(time.Minute<<min(tries, 10), 6*time.Hour)
}

// Fetch fetches every attachment that can be tried now using up to
// mediaWorkers concurrent downloads and periodic queue checkpointing. One that
// is gone from Signal's servers is given up; one that failed otherwise waits
// with jitter and is tried again, for as long as the servers would still have it.
func (a *Archiver) Fetch(ctx context.Context) {
	a.fetching.Lock() // one pass at a time: whoever waits for it waits for all of it
	defer a.fetching.Unlock()
	if ctx.Err() != nil || !a.ready.Load() {
		return
	}
	ready := a.media.readyCount(time.Now())
	if ready == 0 {
		return
	}
	workers := min(max(mediaWorkers, 1), ready)
	var doneCount atomic.Int64
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for ctx.Err() == nil && a.ready.Load() {
				j, ok := a.media.next(time.Now())
				if !ok {
					return
				}
				err := a.fetch(ctx, j)
				switch {
				case err == nil:
					a.media.finish(j, false)
					a.touch()
				case errors.Is(err, sig.ErrGone), errors.Is(err, sig.ErrTooLarge), errors.Is(err, errTooLarge), errors.Is(err, errNoItem):
					a.media.finish(j, false)
					a.logf("attachment of message %d not fetched: %v", j.Sent, err)
				case ctx.Err() != nil:
					a.media.finish(j, true)
				default:
					j.Tries++
					if age := time.Since(time.UnixMilli(int64(j.Sent))); age > transitWindow+5*24*time.Hour {
						a.media.finish(j, false)
						a.logf("attachment of message %d given up: %v", j.Sent, err)
						break
					}
					delay := cli.Jitter(retryAfter(j.Tries))
					j.NotUntil = time.Now().Add(delay)
					a.media.finish(j, true)
					a.logf("attachment of message %d: %v; trying again in %s", j.Sent, err, delay.Round(time.Second))
				}
				if !a.media.inFlightFor(j.Author, j.Sent) {
					a.mediaDone(sigexport.ItemKey{Author: j.Author, Sent: j.Sent})
				}
				if mediaCheckpointEvery > 0 && doneCount.Add(1)%int64(mediaCheckpointEvery) == 0 {
					a.media.save()
				}
			}
		}()
	}
	wg.Wait()
	a.media.save()
}

var (
	errTooLarge = errors.New("larger than the size limit (SIGCLI_MAX_FILE_MB)")
	errNoItem   = errors.New("its message is no longer in the file")
)

// fetch downloads one attachment into files/, under the hash of its
// content, and records that hash in the message's frame: from then on the
// frame names the file. The size a message declares is only a claim, but one
// it is held to: past the limit nothing is fetched, and Download takes no
// more than that size needs. So the files on their way are never larger
// together than mediaWorkers times the limit (and Signal's padding).
func (a *Archiver) fetch(ctx context.Context, j job) error {
	k := sigexport.ItemKey{Author: j.Author, Sent: j.Sent}
	if !a.store.Has(k) {
		return errNoItem
	}
	if a.opts.MaxFileBytes > 0 && int64(j.Att.Size) > a.opts.MaxFileBytes {
		return errTooLarge
	}
	hash := j.Att.PlaintextHash
	downloaded := false
	if _, have := a.store.MediaFile(hash); !have {
		dir, err := a.store.TempDir()
		if err != nil {
			return err
		}
		tmp, err := os.CreateTemp(dir, "dl-*")
		if err != nil {
			return err
		}
		defer os.Remove(tmp.Name())
		defer tmp.Close()
		if err := a.conn.Download(ctx, j.Att, tmp); err != nil {
			return err
		}
		// Download keeps to the size declared; this, to the limit.
		if st, err := tmp.Stat(); err == nil && a.opts.MaxFileBytes > 0 && st.Size() > a.opts.MaxFileBytes {
			return errTooLarge
		}
		if _, err := tmp.Seek(0, io.SeekStart); err != nil {
			return err
		}
		h := sha256.New()
		if _, err := io.Copy(h, tmp); err != nil {
			return err
		}
		sum := h.Sum(nil)
		if len(hash) == 32 && !bytes.Equal(hash, sum) {
			return fmt.Errorf("the file fetched is not the one the message names")
		}
		hash = sum
		if err := tmp.Sync(); err != nil {
			return err
		}
		if _, err := a.store.PutMedia(tmp.Name(), hash, sigexport.Extension(j.Att.FileName, j.Att.ContentType)); err != nil {
			return err
		}
		downloaded = true
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	chatID, named, err := a.nameFile(k, j.Att, hash)
	if err == nil && !named {
		// The message was deleted while its file was on the way: the file
		// belongs to nothing now, and goes (unless another message has it).
		err = a.dropMedia([][]byte{hash})
		if err == nil {
			err = errNoItem
		}
	}
	if err == nil && named && downloaded && chatID != 0 {
		_ = a.store.SyncMirrorChat(chatID)
	}
	return err
}

// nameFile records, in a message's frame, the content hash of the file
// that was fetched for attachment att. libsignal >= v0.107 strips locator
// keys from main.jsonl, so we match by encryptedDigest or transit CDN key
// when the saved frame has no inline key.
func (a *Archiver) nameFile(k sigexport.ItemKey, att sig.Attachment, hash []byte) (chatID uint64, named bool, err error) {
	_, err = a.store.UpdateItem(k, func(it *backuppb.ChatItem) (*backuppb.ChatItem, error) {
		chatID = it.ChatId
		for _, x := range append([]*backuppb.ChatItem{it}, it.Revisions...) {
			for _, p := range pointers(x) {
				loc := p.fp.GetLocatorInfo()
				if !matchesAttachment(loc, att) {
					continue
				}
				named = true
				loc.IntegrityCheck = &backuppb.FilePointer_LocatorInfo_PlaintextHash{PlaintextHash: hash}
				if p.att != nil {
					p.att.WasDownloaded = true
				}
			}
		}
		if !named {
			return nil, sigexport.ErrUnchanged
		}
		return it, nil
	})
	return chatID, named, err
}

func matchesAttachment(loc *backuppb.FilePointer_LocatorInfo, att sig.Attachment) bool {
	if loc == nil {
		return false
	}
	if len(loc.Key) > 0 && len(att.Key) > 0 {
		return bytes.Equal(loc.Key, att.Key)
	}
	if d := loc.GetEncryptedDigest(); len(d) > 0 && len(att.Digest) > 0 {
		return bytes.Equal(d, att.Digest)
	}
	return att.CDNKey != "" && loc.GetTransitCdnKey() == att.CDNKey && loc.GetTransitCdnNumber() == att.CDNNumber
}

// ---- sending ----

// RecordSent saves a message this device sent, as Signal's other devices
// will have it. A file that was sent is copied into files/.
func (a *Archiver) RecordSent(to sig.Chat, out sig.Outgoing, sent sig.Sent) error {
	m := &sig.Message{
		Chat: to, SenderACI: a.self.ACI, Timestamp: sent.Timestamp, ReceivedAt: sent.Timestamp,
		Body: out.Text, Quote: out.Quote, ExpireTimer: out.ExpireTimer, ExpireTimerVersion: out.ExpireTimerVersion,
	}
	if at := sent.Attachment; at != nil && out.ExpireTimer == 0 {
		if err := a.keepSentFile(out.File, at); err != nil {
			a.logf("the sent file was not copied into the folder: %v", err)
			at.PlaintextHash = nil // fetched like any other, then
		}
	}
	if sent.Attachment != nil {
		m.Attachments = []sig.Attachment{*sent.Attachment}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.ready.Load() {
		return a.spool(m)
	}
	return a.save(m, false)
}

// RecordEdit saves an edit this device sent and folds it into main.jsonl so
// readers see the updated text immediately.
func (a *Archiver) RecordEdit(to sig.Chat, targetSent uint64, text string, sent sig.Sent) error {
	return a.recordOwn(&sig.Message{
		Chat: to, SenderACI: a.self.ACI, Timestamp: sent.Timestamp, ReceivedAt: sent.Timestamp,
		EditTarget: targetSent, Body: text, ExpireTimer: sent.ExpireTimer,
	})
}

// RecordReaction saves the account's reaction as sent: emoji on the
// message target names, in place of any other of the account's there, or
// with remove none.
func (a *Archiver) RecordReaction(to sig.Chat, target sig.Target, emoji string, remove bool, sent sig.Sent) error {
	return a.recordOwn(&sig.Message{
		Chat: to, SenderACI: a.self.ACI, Timestamp: sent.Timestamp, ReceivedAt: sent.Timestamp,
		Reaction: &sig.Reaction{Emoji: emoji, Remove: remove, Target: target},
	})
}

// recordOwn saves a change this device sent, as Signal would have told it.
func (a *Archiver) recordOwn(m *sig.Message) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.ready.Load() {
		return a.spool(m)
	}
	if err := a.save(m, false); err != nil {
		return err
	}
	return a.store.Flush(false)
}

// TimerOn reports whether disappearing messages are currently enabled for chat.
func (a *Archiver) TimerOn(chat uint64) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.timerOn(chat)
}

func (a *Archiver) keepSentFile(path string, at *sig.Attachment) error {
	if _, have := a.store.MediaFile(at.PlaintextHash); have {
		return nil
	}
	dir, err := a.store.TempDir()
	if err != nil {
		return err
	}
	src, err := os.Open(path)
	if err != nil {
		return err
	}
	defer src.Close()
	tmp, err := os.CreateTemp(dir, "sent-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(tmp, h), src)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if !bytes.Equal(h.Sum(nil), at.PlaintextHash) {
		return errors.New("the file changed while it was being sent")
	}
	_, err = a.store.PutMedia(tmp.Name(), at.PlaintextHash, sigexport.Extension(at.FileName, at.ContentType))
	return err
}

// ChatTimer is a one-to-one chat's disappearing-message timer, which a
// message sent to it must repeat: seconds, and its version. known is false
// when Signal has not shown this chat's setting yet (no history was
// transferred and no message has been seen in the chat since linking):
// sending then would be a guess, and a wrong guess turns the timer off for
// both sides. A group's timer is not answered here: it is asked of
// Signal's servers at the moment of sending.
func (a *Archiver) ChatTimer(to sig.Chat) (seconds, version uint32, known bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	rid, ok := a.byACI[strings.ToLower(to.ACI)]
	if !ok || to.IsGroup() {
		return 0, 0, false
	}
	c, ok := a.store.ChatOf(rid)
	if !ok {
		return 0, 0, false
	}
	a.unread.mu.Lock()
	seen := a.unread.chats[c.Id] != nil && a.unread.chats[c.Id].TimerSeen
	a.unread.mu.Unlock()
	return uint32(c.GetExpirationTimerMs() / 1000), c.ExpireTimerVersion, seen
}

// ---- the watch stream ----

// mediaWait is how long a new message with a file waits for its download
// before it is published without the file.
var mediaWait = time.Minute

// Subscribe returns live changes from now on, until cancel: what `sigcli
// watch` prints.
func (a *Archiver) Subscribe() (<-chan watch.Message, func()) { return a.watch.Subscribe() }

func holdKey(k sigexport.ItemKey) string {
	return strconv.FormatUint(k.Author, 10) + ":" + strconv.FormatUint(k.Sent, 10)
}

func (a *Archiver) notifyNew(it *backuppb.ChatItem, downloading bool) {
	a.notifyBar()
	if !a.watch.Watched() {
		return
	}
	if downloading {
		k := sigexport.ItemKey{Author: it.AuthorId, Sent: it.DateSent}
		a.watch.Hold(holdKey(k), mediaWait, func() { a.mediaDone(k) })
		return
	}
	a.watch.Send(Describe(a.store, it))
}

// notifyChange publishes an edit, new reactions or a delete, which gets an
// id of its own.
func (a *Archiver) notifyChange(it *backuppb.ChatItem, change string, at time.Time) {
	a.notifyChangeID(it, fmt.Sprintf("%d-%d", OrigSent(it), it.AuthorId), change, at)
}

func (a *Archiver) notifyChangeID(it *backuppb.ChatItem, id, change string, at time.Time) {
	a.notifyBar()
	if !a.watch.Watched() {
		return
	}
	w := Describe(a.store, it)
	w.ID = id + ":" + change + "-" + strconv.FormatInt(at.UnixMilli(), 10)
	w.Kind, w.At = change, at.UnixMilli()
	if change == "edit" {
		w.Edited = true
	}
	if change == "delete" {
		w.Text, w.Media, w.Edited, w.Quote = "", "", false, nil
	}
	a.watch.Send(w)
}

// mediaDone publishes a new message that waited for its file.
func (a *Archiver) mediaDone(k sigexport.ItemKey) {
	if !a.watch.Release(holdKey(k)) {
		return
	}
	if it, ok, err := a.store.Item(k); err == nil && ok {
		a.watch.Send(Describe(a.store, it))
	}
}

// OrigSent is when the message was first sent (unix ms): for an edited item
// it is the oldest revision's DateSent, so a message keeps a stable id and
// position across edits.
func OrigSent(it *backuppb.ChatItem) uint64 {
	if len(it.Revisions) > 0 {
		return it.Revisions[0].DateSent
	}
	return it.DateSent
}

// Describe is a saved message as `watch` and `messages` print it. Its id is
// its original sent time and its author's recipient id: together what names
// it in the file. A message deleted for everyone is of kind "delete", with no
// text: the line Signal's export keeps of it.
func Describe(store *sigexport.Store, it *backuppb.ChatItem) watch.Message {
	sent := OrigSent(it)
	w := watch.Message{
		Account: filepath.Base(store.Root()), ID: fmt.Sprintf("%d-%d", sent, it.AuthorId),
		Thread: chatKey(it.ChatId), At: int64(sent), Ref: store.MainPath(),
		FromMe: it.AuthorId == store.SelfID(), Edited: len(it.Revisions) > 0,
	}
	if c, ok := store.Chat(it.ChatId); ok {
		if r, ok := store.Recipient(c.RecipientId); ok {
			w.Chat = Name(r)
		}
	}
	if r, ok := store.Recipient(it.AuthorId); ok {
		w.From = Name(r)
		if w.FromMe {
			w.From = "You"
		}
	}
	w.Kind = "system"
	switch c := it.Item.(type) {
	case *backuppb.ChatItem_StandardMessage:
		w.Text, w.Kind = c.StandardMessage.GetText().GetBody(), "text"
		if len(c.StandardMessage.Attachments) > 0 {
			w.Kind = "media"
		}
		if q := c.StandardMessage.GetQuote(); q != nil {
			w.Quote = describeQuote(store, q)
		}
	case *backuppb.ChatItem_StickerMessage:
		w.Text, w.Kind = c.StickerMessage.GetSticker().GetEmoji(), "media"
	case *backuppb.ChatItem_ContactMessage, *backuppb.ChatItem_ViewOnceMessage:
		w.Kind = "media"
	case *backuppb.ChatItem_Poll:
		w.Text, w.Kind = c.Poll.Question, "text"
	case *backuppb.ChatItem_RemoteDeletedMessage, *backuppb.ChatItem_AdminDeletedMessage:
		w.Kind = "delete"
	}
	if list := Reactions(it); list != nil {
		w.Reactions = tally(store, *list)
	}
	for _, p := range pointers(it) {
		if p.att == nil {
			continue
		}
		if path, ok := store.MediaFile(p.fp.GetLocatorInfo().GetPlaintextHash()); ok {
			w.Media = path
			break
		}
	}
	return w
}

func describeQuote(store *sigexport.Store, q *backuppb.Quote) *watch.Quote {
	wq := &watch.Quote{
		FromMe: q.GetAuthorId() == store.SelfID(),
		Text:   q.GetText().GetBody(),
	}
	if q.GetTargetSentTimestamp() != 0 && q.GetAuthorId() != 0 {
		wq.ID = fmt.Sprintf("%d-%d", q.GetTargetSentTimestamp(), q.GetAuthorId())
	}
	if wq.FromMe {
		wq.From = "You"
	} else if r, ok := store.Recipient(q.GetAuthorId()); ok {
		wq.From = Name(r)
	}
	if len(q.GetAttachments()) > 0 {
		att := q.Attachments[0]
		wq.File = att.GetFileName()
		if wq.File == "" {
			ct := strings.ToLower(att.GetContentType())
			switch {
			case strings.HasPrefix(ct, "image/"):
				wq.File = "Photo"
			case strings.HasPrefix(ct, "video/"):
				wq.File = "Video"
			case strings.HasPrefix(ct, "audio/"):
				wq.File = "Audio"
			default:
				wq.File = "Attachment"
			}
		}
	}
	if q.GetType() == backuppb.Quote_POLL && wq.Text == "" {
		wq.Text = "Poll"
	}
	return wq
}

// tally is an item's reactions as `watch` prints them: one per emoji, in
// the order Signal shows them, with who chose each ("You" for the account).
func tally(store *sigexport.Store, list []*backuppb.Reaction) []watch.Reaction {
	sorted := slices.SortedStableFunc(slices.Values(list), func(x, y *backuppb.Reaction) int { return cmp.Compare(x.SortOrder, y.SortOrder) })
	var out []watch.Reaction
	at := map[string]int{}
	for _, r := range sorted {
		i, ok := at[r.Emoji]
		if !ok {
			i, at[r.Emoji] = len(out), len(out)
			out = append(out, watch.Reaction{Emoji: r.Emoji})
		}
		w := &out[i]
		w.Count++
		switch rec, ok := store.Recipient(r.AuthorId); {
		case r.AuthorId == store.SelfID():
			w.From, w.Mine = append(w.From, "You"), true
		case ok && Name(rec) != "":
			w.From = append(w.From, Name(rec))
		}
	}
	return out
}

// MessagesSince returns saved messages sent at or after since (unix ms),
// oldest first, as they are now.
func (a *Archiver) MessagesSince(since int64) []watch.Message {
	if err := a.store.Flush(false); err != nil {
		a.logf("folding before a catch-up: %v", err)
	}
	var out []watch.Message
	recent := func(line []byte) bool { // the rest is not even parsed
		_, sent, _ := sigexport.LineChatSent(line)
		return int64(sent) >= since
	}
	_ = a.store.ScanItems(recent, func(it *backuppb.ChatItem) error {
		out = append(out, Describe(a.store, it))
		return nil
	})
	sort.SliceStable(out, func(i, j int) bool { return out[i].At < out[j].At })
	return out
}

// inChat picks a chat's lines out of main.jsonl without parsing them, by
// how libsignal's exporter begins them.
func inChat(chat uint64) func(line []byte) bool {
	prefix := []byte(fmt.Sprintf(`{"chatItem":{"chatId":"%d",`, chat))
	return func(line []byte) bool { return bytes.HasPrefix(line, prefix) }
}

// ChatMessages is the messages main.jsonl holds of one chat, oldest first,
// each as `watch` prints a new one.
func ChatMessages(store *sigexport.Store, chat uint64) ([]watch.Message, error) {
	return ChatMessagesPage(store, chat, 0, 0)
}

// ChatMessagesPage returns the same page as watch.Page(ChatMessages(...),
// before, limit), reading only the needed lines from main.jsonl via ReadAt
// using the store's index.
func ChatMessagesPage(store *sigexport.Store, chat uint64, before int64, limit int) ([]watch.Message, error) {
	items, err := store.ChatItemsPage(chat, before, limit)
	if err != nil {
		return nil, err
	}
	out := make([]watch.Message, len(items))
	for i, it := range items {
		out[i] = Describe(store, it)
	}
	return out, nil
}

// LastMessages is the newest message of every chat that has one, by chat
// id: what `sigcli chats` says of each. Reads only each chat's newest line
// using the store's index.
func LastMessages(store *sigexport.Store) (map[uint64]watch.Message, error) {
	items, err := store.LastItems()
	if err != nil {
		return nil, err
	}
	out := make(map[uint64]watch.Message, len(items))
	for chat, it := range items {
		out[chat] = Describe(store, it)
	}
	return out, nil
}
