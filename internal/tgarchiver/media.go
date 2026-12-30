package tgarchiver

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tg"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
)

// pendingMedia is a file whose message says "(File not included…)" until it
// is downloaded. Kept in .tgcli/pending-media.jsonl so restarts resume.
type pendingMedia struct {
	Chat tgexport.PeerID `json:"chat"`
	ID   int64           `json:"id"`
	fetch
	// Path is where the file goes, relative to the chat's folder: chosen
	// once, so a download tried again does not leave a second file. It is
	// promised to this message for as long as the item stands (see
	// newMediaQueue).
	Path     string    `json:"path,omitempty"`
	Attempts int       `json:"attempts,omitempty"`
	NextTry  time.Time `json:"next_try,omitzero"`
	// GaveUp is kept, never tried again: seeing the message again must not
	// queue its file again.
	GaveUp bool `json:"gave_up,omitempty"`
	// refreshedAt records when freshRef last refreshed this item in memory,
	// so subsequent batches skip items already given a fresh reference.
	refreshedAt time.Time
}

func mediaKey(chat tgexport.PeerID, id int64) string { return fmt.Sprintf("%s|%d", chat, id) }

func (p *pendingMedia) key() string { return mediaKey(p.Chat, p.ID) }

// downloads is how many files are fetched at once: the one bound there is,
// which the connection leaves to its caller.
const downloads = 2

// retryAfter is how long a failed download waits for its next try; after
// the last one it is given up.
var retryAfter = []time.Duration{time.Minute, 15 * time.Minute, 2 * time.Hour}

// mediaLine is one line of the queue's file: an item as it now is, or the
// key of one that left. The file is a log, added to and never rewritten
// per change: a first sync queues tens of thousands of files, and writing
// the whole queue for each would be most of what the disk is given to do.
type mediaLine struct {
	Set *pendingMedia `json:"set,omitempty"`
	Del string        `json:"del,omitempty"`
}

type mediaQueue struct {
	a     *Archiver
	path  string
	refMu sync.Mutex // serializes batched file-reference refreshes

	mu          sync.Mutex
	items       map[string]*pendingMedia
	active      map[string]bool
	activeFiles map[fileCacheKey]bool // prevents two workers downloading the same FileID at once
	wake        chan struct{}
	idle        chan struct{} // closed and replaced whenever a download ends
	unsaved     []byte        // lines not yet in the file
	lines       int           // lines in the file
	whole       bool          // the file is to be written anew, not added to

	diskFullLogged bool
}

func newMediaQueue(a *Archiver) (*mediaQueue, error) {
	q := &mediaQueue{
		a: a, path: a.metaPath("pending-media.jsonl"),
		items: map[string]*pendingMedia{}, active: map[string]bool{}, activeFiles: map[fileCacheKey]bool{},
		wake: make(chan struct{}, 1), idle: make(chan struct{}),
	}
	data, err := os.ReadFile(q.path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for len(data) > 0 {
		var line []byte
		line, data, _ = bytes.Cut(data, []byte("\n"))
		var l mediaLine
		if json.Unmarshal(line, &l) != nil {
			continue // a line a crash cut short: what it said is said again
		}
		q.lines++
		if l.Set != nil {
			q.items[l.Set.key()] = l.Set
		} else {
			delete(q.items, l.Del)
		}
	}
	if q.lines > 2*len(q.items)+100 {
		q.whole = true
	}
	// A path chosen for a download that still waits is promised to it: the
	// chat is told, or it would give the name to the next message that
	// wants it (every sticker is "sticker.webp").
	for key, p := range q.items {
		if p.Path == "" {
			continue
		}
		if chat, err := a.store.Chat(p.Chat); err == nil {
			chat.Reserve(p.Path)
		} else if _, known := a.store.Info(p.Chat); !known {
			delete(q.items, key)
			q.whole = true
		}
	}
	q.commit()
	return q, nil
}

func (q *mediaQueue) poke() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// log notes that key changed, to be written by the next commit. Called
// with mu held.
func (q *mediaQueue) log(key string) {
	l := mediaLine{Del: key}
	if p, ok := q.items[key]; ok {
		l = mediaLine{Set: p}
	}
	if data, err := json.Marshal(l); err == nil {
		q.unsaved = append(append(q.unsaved, data...), '\n')
	}
}

// commit puts what changed on disk: appended to the log, or the queue
// written anew when the log has grown to several times it.
func (q *mediaQueue) commit() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.commitLocked()
}

func (q *mediaQueue) commitLocked() {
	if !q.whole && len(q.unsaved) == 0 {
		return
	}
	var err error
	if q.whole || q.lines > 2*len(q.items)+1000 {
		err = fsutil.WriteAtomic(q.path, q.a.tmpDir(), 0o600, func(w *bufio.Writer) error {
			enc := json.NewEncoder(w)
			for _, p := range q.items {
				if err := enc.Encode(mediaLine{Set: p}); err != nil {
					return err
				}
			}
			return nil
		})
		if err == nil {
			q.lines, q.whole = len(q.items), false
		}
	} else {
		var f *os.File
		if f, err = os.OpenFile(q.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600); err == nil {
			_, err = f.Write(q.unsaved)
			if err == nil {
				err = f.Sync()
			}
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			q.lines += bytes.Count(q.unsaved, []byte("\n"))
		}
	}
	if err != nil {
		// Whatever part was written, the whole queue is written next time.
		q.whole = true
		q.a.logf("warning: the download queue was not saved: %v", err)
	}
	q.unsaved = q.unsaved[:0]
}

// sync makes the queue agree with a message just written: f is its file
// still to fetch, nil if it has none (any more). The caller commits.
func (q *mediaQueue) sync(chat tgexport.PeerID, id int64, f *fetch) {
	key := mediaKey(chat, id)
	q.mu.Lock()
	defer q.mu.Unlock()
	old, ok := q.items[key]
	switch {
	case f == nil && ok && !old.GaveUp:
		delete(q.items, key)
	case f == nil:
		return
	case ok && old.FileID == f.FileID:
		if bytes.Equal(old.Ref.FileReference, f.Ref.FileReference) {
			return
		}
		old.Ref = f.Ref // a fresher reference
	default:
		q.items[key] = &pendingMedia{Chat: chat, ID: id, fetch: *f}
		q.poke()
	}
	q.log(key)
}

// forget drops a message's file from the queue: the message is gone. The
// caller commits.
func (q *mediaQueue) forget(chat tgexport.PeerID, id int64) {
	key := mediaKey(chat, id)
	q.mu.Lock()
	if _, ok := q.items[key]; ok {
		delete(q.items, key)
		q.log(key)
	}
	q.mu.Unlock()
	q.a.watch.Release(key) // nobody waits for its file any more
}

// forgetChat drops every file of a chat from the queue, given up on or
// not: the chat is gone. The caller commits.
func (q *mediaQueue) forgetChat(chat tgexport.PeerID) {
	q.mu.Lock()
	var keys []string
	for key, p := range q.items {
		if p.Chat == chat {
			delete(q.items, key)
			q.log(key)
			keys = append(keys, key)
		}
	}
	q.mu.Unlock()
	for _, key := range keys {
		q.a.watch.Release(key) // nobody waits for its file any more
	}
}

func (q *mediaQueue) gaveUp(chat tgexport.PeerID, id, fileID int64) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	p, ok := q.items[mediaKey(chat, id)]
	return ok && p.GaveUp && p.FileID == fileID
}

// len counts the files still to download.
func (q *mediaQueue) len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	n := 0
	for _, p := range q.items {
		if !p.GaveUp {
			n++
		}
	}
	return n
}

// next takes a file that is due, or says when the next one is.
func (q *mediaQueue) next(now time.Time) (*pendingMedia, time.Duration) {
	q.mu.Lock()
	defer q.mu.Unlock()
	wait := 30 * time.Second
	var pick *pendingMedia
	for key, p := range q.items {
		if p.GaveUp || q.active[key] {
			continue
		}
		if p.FileID != 0 && q.activeFiles[fileCacheKey{Chat: p.Chat, Photo: p.Photo, FileID: p.FileID}] {
			continue
		}
		if d := p.NextTry.Sub(now); d > 0 {
			wait = min(wait, d)
			continue
		}
		// The newest first: what was just said matters most.
		if pick == nil || p.File.Date.After(pick.File.Date) {
			pick = p
		}
	}
	if pick == nil {
		return nil, wait
	}
	q.active[pick.key()] = true
	if pick.FileID != 0 {
		q.activeFiles[fileCacheKey{Chat: pick.Chat, Photo: pick.Photo, FileID: pick.FileID}] = true
	}
	copy := *pick
	return &copy, 0
}

func (q *mediaQueue) done(p *pendingMedia) {
	q.mu.Lock()
	delete(q.active, p.key())
	if p.FileID != 0 {
		delete(q.activeFiles, fileCacheKey{Chat: p.Chat, Photo: p.Photo, FileID: p.FileID})
	}
	close(q.idle)
	q.idle = make(chan struct{})
	q.mu.Unlock()
}

// busy reports whether a file is being fetched or is due now.
func (q *mediaQueue) busy(now time.Time) (bool, <-chan struct{}) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for key, p := range q.items {
		if q.active[key] || (!p.GaveUp && !p.NextTry.After(now)) {
			return true, q.idle
		}
	}
	return false, q.idle
}

// PendingMedia counts the files still to download.
func (a *Archiver) PendingMedia() int { return a.media.len() }

// WaitMedia returns once every file that can be fetched right now is on
// disk (one waiting for a later try does not hold it up), or ctx is done.
func (a *Archiver) WaitMedia(ctx context.Context) {
	for {
		busy, changed := a.media.busy(time.Now())
		if !busy {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
		case <-time.After(time.Second):
		}
	}
}

// WaitMediaMessage blocks until the queued file for (chat, id) is no longer
// due to download, or ctx ends. Unlike WaitMedia, unrelated queued downloads
// for other messages do not delay it.
func (a *Archiver) WaitMediaMessage(ctx context.Context, chat tgexport.PeerID, id int64) {
	key := mediaKey(chat, id)
	for {
		a.media.mu.Lock()
		p, ok := a.media.items[key]
		waiting := ok && !p.GaveUp && (a.media.active[key] || !p.NextTry.After(time.Now()))
		ch := a.media.idle
		a.media.mu.Unlock()
		if !waiting {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ch:
		case <-time.After(time.Second):
		}
	}
}

// claim takes a message's queued file out of the workers' hands, if none
// has it: the caller places it and calls done.
func (q *mediaQueue) claim(chat tgexport.PeerID, id int64) (*pendingMedia, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	key := mediaKey(chat, id)
	p, ok := q.items[key]
	if !ok || p.GaveUp || q.active[key] {
		return nil, false
	}
	if p.FileID != 0 && q.activeFiles[fileCacheKey{Chat: p.Chat, Photo: p.Photo, FileID: p.FileID}] {
		return nil, false
	}
	q.active[key] = true
	if p.FileID != 0 {
		q.activeFiles[fileCacheKey{Chat: p.Chat, Photo: p.Photo, FileID: p.FileID}] = true
	}
	copy := *p
	return &copy, true
}

// RecordSent saves a message this account just sent (see Record). A file
// sent from this computer is copied into the chat's folder, not downloaded
// back from Telegram.
func (a *Archiver) RecordSent(m tg.Message, file string) error {
	if err := a.Record(m); err != nil || file == "" {
		return err
	}
	p, ok := a.media.claim(StorePeer(m.Peer), int64(m.ID))
	if !ok {
		return nil // being fetched already, or there is none to fetch
	}
	released := false
	release := func() {
		if !released {
			released = true
			a.media.done(p)
		}
	}
	defer release()
	if p.Photo {
		// Telegram keeps its own, recompressed copy of a photo, and that
		// is what an export holds. Release the claim before poking workers so
		// a woken worker sees it immediately.
		release()
		a.media.poke()
		return nil
	}
	chat, err := a.media.place(p, func(abs string) error { return copyFile(file, abs) })
	if chat == nil {
		return nil
	}
	if err != nil {
		a.logf("%s: the sent file is fetched from Telegram instead: %v", filepath.Base(chat.Dir()), err)
		release()
		a.media.poke()
		return nil
	}
	if err := a.attach(chat, p); err != nil {
		a.logf("%s: attaching the sent file: %v", filepath.Base(chat.Dir()), err)
		release()
		a.media.poke()
	}
	return nil
}

func copyFile(from, to string) error {
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	tmp, err := os.CreateTemp(filepath.Dir(to), "."+filepath.Base(to)+".*.part")
	if err != nil {
		return err
	}
	_, err = io.Copy(tmp, src)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), to)
	}
	if err != nil {
		os.Remove(tmp.Name())
	}
	return err
}

// Fetch downloads queued files until ctx is done: the part of Work a
// command needs that only sends or pages on request.
func (a *Archiver) Fetch(ctx context.Context) {
	var wg sync.WaitGroup
	defer wg.Wait()
	for range downloads {
		wg.Go(func() { a.media.work(ctx) })
	}
}

// work downloads queued files until ctx is done. It looks at ctx before
// each file: a download handed a cancelled context fails at once and stays
// due, so a loop that only stopped when the queue was empty never did.
func (q *mediaQueue) work(ctx context.Context) {
	for ctx.Err() == nil {
		p, wait := q.next(time.Now())
		if p == nil {
			select {
			case <-ctx.Done():
				return
			case <-q.wake:
			case <-time.After(wait):
			}
			continue
		}
		q.download(ctx, p)
		q.done(p)
		q.poke() // the other workers look again too
	}
}

// update changes the queued item p is a copy of, if it is still the same
// file's, and reports whether it was. It is on disk when update returns.
func (q *mediaQueue) update(p *pendingMedia, change func(cur *pendingMedia)) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	cur, ok := q.items[p.key()]
	if !ok || cur.FileID != p.FileID || cur.GaveUp {
		return false
	}
	change(cur)
	q.log(p.key())
	q.commitLocked()
	return true
}

// drop takes p out of the queue, if it is still the item queued.
func (q *mediaQueue) drop(p *pendingMedia) {
	q.update(p, func(cur *pendingMedia) { delete(q.items, cur.key()) })
}

// wanted reports whether the queued item p is a copy of still stands.
func (q *mediaQueue) wanted(p *pendingMedia) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	cur, ok := q.items[p.key()]
	return ok && cur.FileID == p.FileID && !cur.GaveUp
}

func diskFull(err error) bool {
	return errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) || errors.Is(err, syscall.EROFS)
}

// place puts p's file where it belongs with get, and reports the chat. The
// path is chosen once and kept, so a file fetched again lands on itself.
func (q *mediaQueue) place(p *pendingMedia, get func(abs string) error) (*tgexport.Chat, error) {
	chat, err := q.a.store.Chat(p.Chat)
	if err != nil {
		if _, known := q.a.store.Info(p.Chat); !known {
			q.drop(p)
			return nil, nil
		}
		return nil, fmt.Errorf("%w: %v", errNoChat, err)
	}
	if p.Path == "" {
		if p.Photo {
			p.Path = chat.PhotoPath(p.File.Date)
		} else {
			p.Path = chat.FilePath(p.File)
		}
		if !q.update(p, func(cur *pendingMedia) { cur.Path = p.Path }) {
			return nil, nil
		}
	}
	abs := filepath.Join(chat.Dir(), filepath.FromSlash(p.Path))
	if err := os.MkdirAll(filepath.Dir(abs), 0o700); err != nil {
		return chat, err
	}
	return chat, get(abs)
}

func (q *mediaQueue) download(ctx context.Context, p *pendingMedia) {
	a := q.a
	// Another message in the same chat may have downloaded this Telegram
	// file while p was waiting in the queue.
	if p.FileID != 0 {
		if chat, err := a.store.Chat(p.Chat); err == nil {
			if rel, ok := a.cache.get(chat, p.Photo, p.FileID); ok {
				p.Path = rel
				if err := a.attach(chat, p); err == nil {
					return
				} else if diskFull(err) || errors.Is(err, errNotRecorded) {
					q.update(p, func(cur *pendingMedia) { cur.NextTry = time.Now().Add(recordAgainAfter) })
					return
				}
			}
		}
	}
	chat, err := q.place(p, func(abs string) error {
		err := a.conn.DownloadFile(ctx, p.Ref, abs)
		if errors.Is(err, tg.ErrFileReferenceExpired) {
			// References last some hours: the message has a fresh one.
			if ref, ok := a.freshRef(ctx, p); ok {
				p.Ref = ref
				err = a.conn.DownloadFile(ctx, p.Ref, abs)
			}
		}
		return err
	})
	if chat == nil && err == nil {
		return
	}
	if chat != nil && chat.Gone() {
		// Deleted while its file was on its way (and taken out of the
		// queue): what the download made of its folder goes too.
		removeStray(chat, p.Path)
		return
	}
	if err == nil {
		err = a.attach(chat, p)
	}
	var flood *tg.FloodWaitError
	switch {
	case err == nil:
	case ctx.Err() != nil:
	case errors.Is(err, tg.ErrNotConnected):
		q.update(p, func(cur *pendingMedia) { cur.NextTry = time.Now().Add(10 * time.Second) })
	case errors.As(err, &flood):
		q.update(p, func(cur *pendingMedia) { cur.NextTry = time.Now().Add(flood.Wait + time.Second) })
	case diskFull(err) || errors.Is(err, errNotRecorded) || errors.Is(err, errNoChat):
		// Nothing wrong with the file: the computer cannot take it now.
		q.mu.Lock()
		if !q.diskFullLogged {
			q.diskFullLogged = true
			a.logf("downloads are waiting: %v", err)
		}
		q.mu.Unlock()
		q.update(p, func(cur *pendingMedia) { cur.NextTry = time.Now().Add(recordAgainAfter) })
	default:
		final := errors.Is(err, tg.ErrNoFile)
		gaveUp := false
		q.update(p, func(cur *pendingMedia) {
			cur.Attempts++
			if final || cur.Attempts > len(retryAfter) {
				gaveUp = true
				*cur = pendingMedia{Chat: cur.Chat, ID: cur.ID, fetch: fetch{FileID: cur.FileID}, GaveUp: true}
				return
			}
			cur.NextTry = time.Now().Add(retryAfter[cur.Attempts-1])
		})
		if gaveUp {
			a.logf("%s: gave up on the file of message %d: %v", filepath.Base(chat.Dir()), p.ID, err)
			a.unavailable(chat, p.ID)
		}
	}
}

// errNotRecorded: a file is in place, but that its message points to it
// could not be recorded.
var errNotRecorded = errors.New("the file is there, but its message could not be changed")

// errNoChat: the file's chat is known and cannot be read now (a damaged
// result.json). The file waits for it as for room on the disk; it is not
// given up, which is for a file that cannot be had.
var errNoChat = errors.New("the chat's folder cannot be read")

// recordAgainAfter is how long a file that could not be recorded, or that
// the disk had no room for, waits for its next try (a variable for tests).
var recordAgainAfter = 5 * time.Minute

// freshRefSize matches recheckSize: the largest message batch Telegram answers
// in one messages.getMessages / channels.getMessages call.
const (
	freshRefSize = 100
	freshRefTTL  = 5 * time.Minute
)

func freshMediaRef(m tg.Message, fileID int64) (tg.FileRef, bool) {
	if m.Media == nil || m.Media.SelfDestruct {
		return tg.FileRef{}, false
	}
	if ph := m.Media.Photo; ph != nil && ph.ID == fileID && !ph.File.IsZero() {
		return ph.File, true
	}
	if d := m.Media.Document; d != nil && d.ID == fileID && !d.File.IsZero() {
		return d.File, true
	}
	return tg.FileRef{}, false
}

// freshRef fetches p's message — batched with up to freshRefSize-1 other
// queued attachments in the same chat — for file references that work.
func (a *Archiver) freshRef(ctx context.Context, p *pendingMedia) (tg.FileRef, bool) {
	peer, ok := TGPeer(p.Chat)
	if !ok {
		return tg.FileRef{}, false
	}
	q := a.media
	q.refMu.Lock()
	defer q.refMu.Unlock()

	now := time.Now()
	type candidate struct {
		id   int
		due  bool
		date time.Time
	}
	var others []candidate
	q.mu.Lock()
	if cur, exists := q.items[p.key()]; exists && cur.FileID == p.FileID && !cur.GaveUp && !bytes.Equal(cur.Ref.FileReference, p.Ref.FileReference) {
		ref := cur.Ref
		q.mu.Unlock()
		return ref, true
	}
	for _, cur := range q.items {
		if cur.Chat != p.Chat || cur.GaveUp || cur.ID == p.ID {
			continue
		}
		if !cur.refreshedAt.IsZero() && now.Sub(cur.refreshedAt) < freshRefTTL {
			continue
		}
		others = append(others, candidate{id: int(cur.ID), due: !cur.NextTry.After(now), date: cur.File.Date})
	}
	q.mu.Unlock()

	slices.SortFunc(others, func(x, y candidate) int {
		if x.due != y.due {
			if x.due {
				return -1
			}
			return 1
		}
		if c := y.date.Compare(x.date); c != 0 {
			return c
		}
		return cmp.Compare(y.id, x.id)
	})
	if len(others) > freshRefSize-1 {
		others = others[:freshRefSize-1]
	}
	ids := make([]int, 1, 1+len(others))
	ids[0] = int(p.ID)
	for _, c := range others {
		ids = append(ids, c.id)
	}

	page, err := a.conn.Messages(ctx, peer, ids)
	if err != nil {
		return tg.FileRef{}, false
	}

	var got tg.FileRef
	found := false
	refreshedAt := time.Now()
	q.mu.Lock()
	changed := false
	for _, m := range page.Messages {
		if m.ID == int(p.ID) {
			if ref, ok := freshMediaRef(m, p.FileID); ok {
				got, found = ref, true
			}
		}
		key := mediaKey(p.Chat, int64(m.ID))
		if cur, exists := q.items[key]; exists && !cur.GaveUp {
			if ref, ok := freshMediaRef(m, cur.FileID); ok {
				cur.refreshedAt = refreshedAt
				if !bytes.Equal(cur.Ref.FileReference, ref.FileReference) {
					cur.Ref = ref
					q.log(key)
					changed = true
				}
			}
		}
	}
	if changed {
		q.commitLocked()
	}
	q.mu.Unlock()
	return got, found
}

// attach points the message at its downloaded file. The change is recorded
// (see changes.go) before the file leaves the queue: if it cannot be, the
// file stays queued and is tried again. A message deleted or changed
// meanwhile has no use for the file, which is removed.
func (a *Archiver) attach(chat *tgexport.Chat, p *pendingMedia) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	peer, id := p.Chat, p.ID
	wanted := a.media.wanted(p)
	var m *tgexport.Message
	if wanted {
		var err error
		if m, _, err = a.current(chat, id); err != nil && !errors.Is(err, tgexport.ErrNotFound) {
			return fmt.Errorf("%w: %v", errNotRecorded, err)
		}
	}
	if m == nil || (m.Photo != nil) != p.Photo || (m.Photo == nil && m.File == nil) {
		if chat.Gone() {
			// Deleted while its file was on its way: what the download
			// made of its folder goes too.
			removeStray(chat, p.Path)
		} else {
			// Unless a message points to it: a queue older than the
			// promise of a path could give two messages one.
			a.dropFile(chat, p.Path, id)
		}
		a.media.drop(p)
		a.watch.Release(mediaKey(peer, id))
		return nil
	}
	setPath(m, p.Path)
	if err := a.hold(chat, m, nil, func() { a.mediaDone(peer, id) }); err != nil {
		return fmt.Errorf("%w: %v", errNotRecorded, err)
	}
	a.media.drop(p)
	a.cache.put(peer, p.Photo, p.FileID, p.Path)
	return nil
}

// unavailable records that a message's file could not be had.
func (a *Archiver) unavailable(chat *tgexport.Chat, id int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	peer := chat.Peer()
	m, _, err := a.current(chat, id)
	if err == nil && m != nil && (m.Photo != nil || m.File != nil) {
		setPath(m, tgexport.FileUnavailable)
		if err := a.hold(chat, m, nil, func() { a.mediaDone(peer, id) }); err != nil {
			a.logf("%s: message %d: %v", filepath.Base(chat.Dir()), id, err)
		}
	}
}
