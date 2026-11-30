package sigarchiver

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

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
	return fsutil.WriteAtomic(path, "", 0o600, func(w *bufio.Writer) error {
		_, err := w.Write(data)
		return err
	})
}

// ---- the spool: events that arrive before the account's file exists ----

type spooled struct {
	Message *sig.Message     `json:"message,omitempty"`
	Read    *sig.Read        `json:"read,omitempty"`
	Delete  *sig.DeleteForMe `json:"delete,omitempty"`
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
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(append(line, '\n')); err != nil {
		return err
	}
	return f.Sync()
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
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, line := range bytes.Split(data, []byte("\n")) {
		var rec spooled
		if len(line) == 0 || json.Unmarshal(line, &rec) != nil {
			continue
		}
		var ev sig.Event
		switch {
		case rec.Message != nil:
			ev = rec.Message
		case rec.Read != nil:
			ev = rec.Read
		case rec.Delete != nil:
			ev = rec.Delete
		default:
			continue
		}
		if err := a.apply(ev); err != nil {
			if ioFailure(err) {
				return err
			}
			a.logf("an event that arrived earlier could not be saved and is left out: %v", err)
		}
	}
	return os.Remove(path)
}

// replaySpool applies what arrived before the file existed. A message the
// transferred history already holds is not written twice.
func (a *Archiver) replaySpool() error { return a.replay(a.spoolPath()) }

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
		return
	}
	if rec, ok := forSpool(ev); ok && len(a.held) < maxHeld { // held as a spool would hold it
		a.held = append(a.held, rec.Message)
		a.heldCount.Store(int64(len(a.held)))
		a.retryDue.Store(true)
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
	if err := a.replay(a.retryPath()); err != nil {
		return
	}
	for len(a.held) > 0 {
		if err := a.apply(a.held[0]); err != nil && ioFailure(err) {
			return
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
//	pending.jsonl                      kept: changes to main.jsonl not folded in yet are part of the file
//	account                            kept: which account the folder is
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
	u := loadUnread(filepath.Join(meta, "unread.json"))
	for _, c := range u.chats {
		if c.TimerSeen {
			c.TimerSeen, u.dirty = false, true
		}
	}
	u.save()
	if u.dirty {
		return errors.New("could not rewrite unread.json")
	}
	return nil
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
// account's own messages, which read a chat); sigcli never marks anything
// read. Kept in .sigcli/unread.json.
type unread struct {
	mu    sync.Mutex
	path  string
	chats map[uint64]*chatRead
	dirty bool
}

func loadUnread(path string) *unread {
	u := &unread{path: path, chats: map[uint64]*chatRead{}}
	if data, err := os.ReadFile(path); err == nil && json.Unmarshal(data, &u.chats) != nil {
		u.chats = map[uint64]*chatRead{}
	}
	return u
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
		c.LastIn, u.dirty = sent, true
	}
}

func (u *unread) read(chat, sent uint64) {
	if chat == 0 {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if c := u.chat(chat); sent > c.ReadTo {
		c.ReadTo, u.dirty = sent, true
	}
}

func (u *unread) timerSeen(chat uint64) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if c := u.chat(chat); !c.TimerSeen {
		c.TimerSeen, u.dirty = true, true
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

func (u *unread) save() {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.dirty {
		u.dirty = writeJSON(u.path, u.chats) != nil
	}
}

// Unread is how many chats hold messages the account has not read on any
// of its devices (or are marked unread), leaving out the muted and the
// archived.
func (a *Archiver) Unread() int { return len(a.unreadChats()) }

// unreadChats is those chats, the one written to last first.
func (a *Archiver) unreadChats() []*backuppb.Chat {
	now := uint64(time.Now().UnixMilli())
	a.unread.mu.Lock()
	defer a.unread.mu.Unlock()
	var out []*backuppb.Chat
	for _, st := range a.store.Chats() {
		c := st.Chat
		if c.Archived || c.GetMuteUntilMs() > now {
			continue
		}
		if r, ok := a.unread.chats[c.Id]; (ok && r.LastIn > r.ReadTo) || c.MarkedUnread {
			out = append(out, c)
		}
	}
	// The newest message from someone else, as the read state has it; a
	// chat only marked unread may have none, and comes after. Chats come
	// by id, which settles the rest.
	lastIn := func(c *backuppb.Chat) uint64 {
		if r, ok := a.unread.chats[c.Id]; ok {
			return r.LastIn
		}
		return 0
	}
	sort.SliceStable(out, func(i, j int) bool { return lastIn(out[i]) > lastIn(out[j]) })
	return out
}

// UnreadChats is those chats by name, the one written to last first: for
// the bar, which shows who wrote and nothing of what.
func (a *Archiver) UnreadChats() []string {
	chats := a.unreadChats()
	names := make([]string, 0, len(chats))
	for _, c := range chats {
		if r, ok := a.store.Recipient(c.RecipientId); ok {
			names = append(names, Name(r))
		}
	}
	return names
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
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	return bytes.Count(data, []byte("\n"))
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
}

// Halt records that the sync stopped for a reason a restart would not fix.
func (a *Archiver) Halt(reason string) {
	a.status.set(func(s *Status) { s.Connected, s.Halted, s.HaltedAt = false, reason, time.Now() })
	a.logf("stopping: %s", reason)
	a.writeStatus()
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
	_ = fsutil.WriteAtomic(statusPath(a.store.Root()), "", 0o600, func(w *bufio.Writer) error {
		_, err := w.Write(data)
		return err
	})
}

func (a *Archiver) reportStatus(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		a.writeStatus()
		select {
		case <-ctx.Done():
			a.status.set(func(s *Status) { s.Connected, s.Stopped = false, true })
			a.writeStatus()
			return
		case <-t.C:
			a.unread.save()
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

// mediaQueue is the attachments still to fetch, kept in
// .sigcli/media-queue.json so a restart carries on.
type mediaQueue struct {
	mu    sync.Mutex
	path  string
	jobs  []job
	dirty bool
	poke  chan struct{}
}

func loadMediaQueue(path string) *mediaQueue {
	q := &mediaQueue{path: path, poke: make(chan struct{}, 1)}
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &q.jobs)
	}
	return q
}

func (q *mediaQueue) add(j job) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, have := range q.jobs {
		if have.Author == j.Author && have.Sent == j.Sent && bytes.Equal(have.Att.Key, j.Att.Key) {
			return
		}
	}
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
		}
	}
	q.dirty = q.dirty || len(kept) != len(q.jobs)
	q.jobs = kept
}

func (q *mediaQueue) len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.jobs)
}

func (q *mediaQueue) wake() {
	select {
	case q.poke <- struct{}{}:
	default:
	}
}

func (q *mediaQueue) save() {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.dirty {
		q.dirty = writeJSON(q.path, q.jobs) != nil
	}
}

// next takes the newest job that may be tried now.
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
	q.jobs, q.dirty = append(q.jobs[:best], q.jobs[best+1:]...), true
	return j, true
}

// PendingMedia is how many attachments are still to fetch.
func (a *Archiver) PendingMedia() int { return a.media.len() }

// mediaTick is how often the queue is looked at for jobs whose wait is
// over.
var mediaTick = 15 * time.Second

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

// Fetch fetches every attachment that can be tried now. One that is gone
// from Signal's servers is given up; one that failed otherwise waits and is
// tried again, for as long as the servers would still have it.
func (a *Archiver) Fetch(ctx context.Context) {
	a.fetching.Lock() // one at a time: whoever waits for it then waits for all of it
	defer a.fetching.Unlock()
	for ctx.Err() == nil && a.ready.Load() {
		j, ok := a.media.next(time.Now())
		if !ok {
			break
		}
		err := a.fetch(ctx, j)
		switch {
		case err == nil:
			a.touch()
		case errors.Is(err, sig.ErrGone), errors.Is(err, errTooLarge), errors.Is(err, errNoItem):
			a.logf("attachment of message %d not fetched: %v", j.Sent, err)
		case ctx.Err() != nil:
			a.media.add(j)
		default:
			j.Tries++
			if age := time.Since(time.UnixMilli(int64(j.Sent))); age > transitWindow+5*24*time.Hour {
				a.logf("attachment of message %d given up: %v", j.Sent, err)
				break
			}
			j.NotUntil = time.Now().Add(retryAfter(j.Tries))
			a.logf("attachment of message %d: %v; trying again in %s", j.Sent, err, retryAfter(j.Tries))
			a.media.add(j)
		}
		a.mediaDone(sigexport.ItemKey{Author: j.Author, Sent: j.Sent})
	}
	a.media.save()
}

var (
	errTooLarge = errors.New("larger than the size limit (SIGCLI_MAX_FILE_MB)")
	errNoItem   = errors.New("its message is no longer in the file")
)

// fetch downloads one attachment into files/, under the hash of its
// content, and records that hash in the message's frame: from then on the
// frame names the file.
func (a *Archiver) fetch(ctx context.Context, j job) error {
	k := sigexport.ItemKey{Author: j.Author, Sent: j.Sent}
	if !a.store.Has(k) {
		return errNoItem
	}
	if a.opts.MaxFileBytes > 0 && int64(j.Att.Size) > a.opts.MaxFileBytes {
		return errTooLarge
	}
	hash := j.Att.PlaintextHash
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
		// The size a sender declares is only a claim: the limit is on
		// what actually came.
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
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	named, err := a.nameFile(k, j.Att.Key, hash)
	if err == nil && !named {
		// The message was deleted while its file was on the way: the file
		// belongs to nothing now, and goes (unless another message has it).
		err = a.dropMedia([][]byte{hash})
		if err == nil {
			err = errNoItem
		}
	}
	return err
}

// nameFile records, in a message's frame, the content hash of the file
// that was fetched for the attachment with this key.
func (a *Archiver) nameFile(k sigexport.ItemKey, key, hash []byte) (named bool, err error) {
	_, err = a.store.UpdateItem(k, func(it *backuppb.ChatItem) (*backuppb.ChatItem, error) {
		for _, x := range append([]*backuppb.ChatItem{it}, it.Revisions...) {
			for _, p := range pointers(x) {
				loc := p.fp.GetLocatorInfo()
				if loc == nil || !bytes.Equal(loc.Key, key) {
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
	return named, err
}

// WaitMedia returns once no attachment can be fetched right now, or ctx
// ends.
func (a *Archiver) WaitMedia(ctx context.Context) {
	a.Fetch(ctx)
}

// ---- sending ----

// RecordSent saves a message this device sent, as Signal's other devices
// will have it. A file that was sent is copied into files/.
func (a *Archiver) RecordSent(to sig.Chat, out sig.Outgoing, sent sig.Sent) error {
	m := &sig.Message{
		Chat: to, SenderACI: a.self.ACI, Timestamp: sent.Timestamp, ReceivedAt: sent.Timestamp,
		Body: out.Text, ExpireTimer: out.ExpireTimer, ExpireTimerVersion: out.ExpireTimerVersion,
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
	if !a.watch.Watched() {
		return
	}
	if downloading {
		k := sigexport.ItemKey{Author: it.AuthorId, Sent: it.DateSent}
		a.watch.Hold(holdKey(k), mediaWait, func() { a.mediaDone(k) })
		return
	}
	a.watch.Send(a.describe(it))
}

// notifyChange publishes an edit or a delete, which gets an id of its own.
func (a *Archiver) notifyChange(it *backuppb.ChatItem, change string, at time.Time) {
	if !a.watch.Watched() {
		return
	}
	w := a.describe(it)
	w.ID += ":" + change + "-" + strconv.FormatInt(at.UnixMilli(), 10)
	w.Kind, w.At = change, at.UnixMilli()
	if change == "delete" {
		w.Text, w.Media = "", ""
	}
	a.watch.Send(w)
}

// mediaDone publishes a new message that waited for its file.
func (a *Archiver) mediaDone(k sigexport.ItemKey) {
	if !a.watch.Release(holdKey(k)) {
		return
	}
	if it, ok, err := a.store.Item(k); err == nil && ok {
		a.watch.Send(a.describe(it))
	}
}

// describe is a saved message as `watch` prints it. Its id is its sent
// time and its author's recipient id: together what names it in the file.
func (a *Archiver) describe(it *backuppb.ChatItem) watch.Message {
	w := watch.Message{
		Account: base(a.store.Root()), ID: fmt.Sprintf("%d-%d", it.DateSent, it.AuthorId),
		Thread: strconv.FormatUint(it.ChatId, 10), At: int64(it.DateSent), Ref: a.store.MainPath(),
		FromMe: it.AuthorId == a.store.SelfID(),
	}
	if c, ok := a.store.Chat(it.ChatId); ok {
		if r, ok := a.store.Recipient(c.RecipientId); ok {
			w.Chat = Name(r)
		}
	}
	if r, ok := a.store.Recipient(it.AuthorId); ok {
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
	case *backuppb.ChatItem_StickerMessage:
		w.Text, w.Kind = c.StickerMessage.GetSticker().GetEmoji(), "media"
	case *backuppb.ChatItem_ContactMessage, *backuppb.ChatItem_ViewOnceMessage:
		w.Kind = "media"
	case *backuppb.ChatItem_Poll:
		w.Text, w.Kind = c.Poll.Question, "text"
	}
	for _, p := range pointers(it) {
		if path, ok := a.store.MediaFile(p.fp.GetLocatorInfo().GetPlaintextHash()); ok && p.att != nil {
			w.Media = path
			break
		}
	}
	return w
}

// MessagesSince returns saved messages sent at or after since (unix ms),
// oldest first, as they are now.
func (a *Archiver) MessagesSince(since int64) []watch.Message {
	if err := a.store.Flush(false); err != nil {
		a.logf("folding before a catch-up: %v", err)
	}
	var out []watch.Message
	recent := func(line []byte) bool { return int64(sigexport.LineSent(line)) >= since } // the rest is not even parsed
	_ = a.store.ScanItems(recent, func(it *backuppb.ChatItem) error {
		if int64(it.DateSent) >= since {
			out = append(out, a.describe(it))
		}
		return nil
	})
	sort.SliceStable(out, func(i, j int) bool { return out[i].At < out[j].At })
	return out
}
