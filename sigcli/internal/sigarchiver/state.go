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
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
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

// spool keeps an event, on disk, until the file it belongs in exists.
func (a *Archiver) spool(ev sig.Event) error {
	var rec spooled
	switch e := ev.(type) {
	case *sig.Message:
		rec.Message = e
	case *sig.Read:
		rec.Read = e
	case *sig.DeleteForMe:
		rec.Delete = e
	default:
		return nil // names come again with the next contact list
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(a.spoolPath(), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(append(line, '\n')); err != nil {
		return err
	}
	return f.Sync()
}

// replaySpool applies the spooled events in the order they came. One the
// transferred history already holds is not written twice.
func (a *Archiver) replaySpool() error {
	data, err := os.ReadFile(a.spoolPath())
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
			return err
		}
	}
	return os.Remove(a.spoolPath())
}

// ---- unread chats ----

// chatRead is what the account's own devices say of a chat: the newest
// message from someone else, and how far the account has read.
type chatRead struct {
	LastIn uint64 `json:"last_in,omitempty"` // sent time of the newest incoming message
	ReadTo uint64 `json:"read_to,omitempty"` // read up to this sent time, on some device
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
func (a *Archiver) Unread() int {
	now := uint64(time.Now().UnixMilli())
	a.unread.mu.Lock()
	defer a.unread.mu.Unlock()
	n := 0
	for _, st := range a.store.Chats() {
		c := st.Chat
		if c.Archived || c.GetMuteUntilMs() > now {
			continue
		}
		if r, ok := a.unread.chats[c.Id]; (ok && r.LastIn > r.ReadTo) || c.MarkedUnread {
			n++
		}
	}
	return n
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
	History       string    `json:"history,omitempty"` // what is happening with the transferred history, while it is
	NewMessages   int64     `json:"new_messages"`
	Stopped       bool      `json:"stopped,omitempty"`
	PendingMedia  int       `json:"pending_media"`
	PendingFolds  int       `json:"pending_changes"` // lines of main.jsonl with a change still queued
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
	return a.nameFile(k, j.Att.Key, hash)
}

// nameFile records, in a message's frame, the content hash of the file
// that was fetched for the attachment with this key.
func (a *Archiver) nameFile(k sigexport.ItemKey, key, hash []byte) error {
	_, err := a.store.UpdateItem(k, func(it *backuppb.ChatItem) (*backuppb.ChatItem, error) {
		for _, x := range append([]*backuppb.ChatItem{it}, it.Revisions...) {
			for _, p := range pointers(x) {
				loc := p.fp.GetLocatorInfo()
				if loc == nil || !bytes.Equal(loc.Key, key) {
					continue
				}
				loc.IntegrityCheck = &backuppb.FilePointer_LocatorInfo_PlaintextHash{PlaintextHash: hash}
				if p.att != nil {
					p.att.WasDownloaded = true
				}
			}
		}
		return it, nil
	})
	return err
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
	return a.message(m)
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

// ChatTimer is a chat's disappearing-message timer, which a message sent
// to it must repeat: seconds, and its version.
func (a *Archiver) ChatTimer(to sig.Chat) (seconds, version uint32) {
	a.mu.Lock()
	defer a.mu.Unlock()
	rid, ok := a.byACI[to.ACI]
	if to.IsGroup() {
		rid, ok = a.byGroup[to.GroupID]
	}
	if !ok {
		return 0, 0
	}
	if to.IsGroup() {
		r, _ := a.store.Recipient(rid)
		return r.GetGroup().GetSnapshot().GetDisappearingMessagesTimer().GetDisappearingMessagesDuration(), 0
	}
	c, ok := a.store.ChatOf(rid)
	if !ok {
		return 0, 0
	}
	return uint32(c.GetExpirationTimerMs() / 1000), c.ExpireTimerVersion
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
	_ = a.store.ScanItems(nil, func(it *backuppb.ChatItem) error {
		if int64(it.DateSent) >= since {
			out = append(out, a.describe(it))
		}
		return nil
	})
	sort.SliceStable(out, func(i, j int) bool { return out[i].At < out[j].At })
	return out
}
