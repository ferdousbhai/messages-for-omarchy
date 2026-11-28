package tgarchiver

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tg"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
)

// pendingMedia is a file whose message says "(File not included…)" until it
// is downloaded. Kept in .tgcli/pending-media.json so restarts resume.
type pendingMedia struct {
	Chat tgexport.PeerID `json:"chat"`
	ID   int64           `json:"id"`
	fetch
	// Path is where the file goes, relative to the chat's folder: chosen
	// once, so a download tried again does not leave a second file.
	Path     string    `json:"path,omitempty"`
	Attempts int       `json:"attempts,omitempty"`
	NextTry  time.Time `json:"next_try,omitzero"`
	// GaveUp is kept, never tried again: seeing the message again must not
	// queue its file again.
	GaveUp bool `json:"gave_up,omitempty"`
}

func mediaKey(chat tgexport.PeerID, id int64) string { return fmt.Sprintf("%s|%d", chat, id) }

func (p *pendingMedia) key() string { return mediaKey(p.Chat, p.ID) }

// retryAfter is how long a failed download waits for its next try; after
// the last one it is given up.
var retryAfter = []time.Duration{time.Minute, 15 * time.Minute, 2 * time.Hour}

type mediaQueue struct {
	a    *Archiver
	path string

	mu     sync.Mutex
	items  map[string]*pendingMedia
	active map[string]bool
	wake   chan struct{}
	idle   chan struct{} // closed and replaced whenever a download ends
	dirty  bool

	diskFullLogged bool
}

func newMediaQueue(a *Archiver) (*mediaQueue, error) {
	q := &mediaQueue{
		a: a, path: a.metaPath("pending-media.json"),
		items: map[string]*pendingMedia{}, active: map[string]bool{},
		wake: make(chan struct{}, 1), idle: make(chan struct{}),
	}
	data, err := os.ReadFile(q.path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if len(data) > 0 {
		var list []*pendingMedia
		if err := json.Unmarshal(data, &list); err != nil {
			// A damaged queue must not stop the sync: it is kept to look
			// at, and those files stay "not included".
			aside := fmt.Sprintf("%s.corrupt-%d", q.path, time.Now().Unix())
			a.logf("warning: download queue unreadable (%v); moved to %s", err, aside)
			if err := os.Rename(q.path, aside); err != nil {
				return nil, err
			}
			list = nil
		}
		for _, p := range list {
			q.items[p.key()] = p
		}
	}
	return q, nil
}

func (q *mediaQueue) poke() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// sync makes the queue agree with a message just written: f is its file
// still to fetch, nil if it has none (any more).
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
		old.Ref = f.Ref // a fresher reference
	default:
		q.items[key] = &pendingMedia{Chat: chat, ID: id, fetch: *f}
		q.poke()
	}
	q.saveLocked()
}

// forget drops a message's file from the queue: the message is gone.
func (q *mediaQueue) forget(chat tgexport.PeerID, id int64) {
	q.mu.Lock()
	if _, ok := q.items[mediaKey(chat, id)]; ok {
		delete(q.items, mediaKey(chat, id))
		q.saveLocked()
	}
	q.mu.Unlock()
	q.a.mediaDone(chat, id)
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

func (q *mediaQueue) save() {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.dirty {
		q.saveLocked()
	}
}

func (q *mediaQueue) saveLocked() {
	list := make([]*pendingMedia, 0, len(q.items))
	for _, p := range q.items {
		list = append(list, p)
	}
	data, err := json.Marshal(list)
	if err == nil {
		err = fsutil.WriteAtomic(q.path, q.a.tmpDir(), 0o600, func(w *bufio.Writer) error {
			_, err := w.Write(data)
			return err
		})
	}
	if q.dirty = err != nil; err != nil {
		q.a.logf("warning: the download queue was not saved: %v", err)
	}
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
	copy := *pick
	return &copy, 0
}

func (q *mediaQueue) done(key string) {
	q.mu.Lock()
	delete(q.active, key)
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
	q.active[key] = true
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
	defer a.media.done(p.key())
	if p.Photo {
		// Telegram keeps its own, recompressed copy of a photo, and that
		// is what an export holds.
		a.media.poke()
		return nil
	}
	chat, err := a.media.place(p, func(abs string) error { return copyFile(file, abs) })
	if chat == nil {
		return nil
	}
	if err != nil {
		a.logf("%s: the sent file is fetched from Telegram instead: %v", filepath.Base(chat.Dir()), err)
		return nil
	}
	a.attach(chat, p)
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
	for range a.opts.Downloads {
		wg.Go(func() { a.media.work(ctx) })
	}
}

// work downloads queued files until ctx is done.
func (q *mediaQueue) work(ctx context.Context) {
	for {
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
		q.done(p.key())
		q.poke() // the other workers look again too
	}
}

// update changes the queued item p is a copy of, if it is still the same
// file's, and reports whether it was.
func (q *mediaQueue) update(p *pendingMedia, change func(cur *pendingMedia)) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	cur, ok := q.items[p.key()]
	if !ok || cur.FileID != p.FileID || cur.GaveUp {
		return false
	}
	change(cur)
	q.saveLocked()
	return true
}

func diskFull(err error) bool {
	return errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) || errors.Is(err, syscall.EROFS)
}

// place puts p's file where it belongs with get, and reports the chat. The
// path is chosen once and kept, so a file fetched again lands on itself.
func (q *mediaQueue) place(p *pendingMedia, get func(abs string) error) (*tgexport.Chat, error) {
	chat, err := q.a.store.Chat(p.Chat)
	if err != nil {
		q.update(p, func(cur *pendingMedia) { delete(q.items, cur.key()) })
		return nil, nil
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
	chat, err := q.place(p, func(abs string) error {
		err := a.conn.DownloadFile(ctx, p.Ref, abs)
		if errors.Is(err, tg.ErrFileReferenceExpired) {
			// References last some hours: the message has a fresh one.
			if ref, ok := a.freshRef(ctx, p); ok {
				p.Ref = ref
				q.update(p, func(cur *pendingMedia) { cur.Ref = ref })
				err = a.conn.DownloadFile(ctx, p.Ref, abs)
			}
		}
		return err
	})
	if chat == nil {
		return
	}
	var flood *tg.FloodWaitError
	switch {
	case err == nil:
		a.attach(chat, p)
	case ctx.Err() != nil:
	case errors.Is(err, tg.ErrNotConnected):
		q.update(p, func(cur *pendingMedia) { cur.NextTry = time.Now().Add(10 * time.Second) })
	case errors.As(err, &flood):
		q.update(p, func(cur *pendingMedia) { cur.NextTry = time.Now().Add(flood.Wait + time.Second) })
	case diskFull(err):
		q.mu.Lock()
		if !q.diskFullLogged {
			q.diskFullLogged = true
			a.logf("downloads are waiting: %v", err)
		}
		q.mu.Unlock()
		q.update(p, func(cur *pendingMedia) { cur.NextTry = time.Now().Add(5 * time.Minute) })
	default:
		final := errors.Is(err, tg.ErrNoFile) || errors.Is(err, tg.ErrSelfDestructing)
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

// freshRef fetches the message again for a file reference that works.
func (a *Archiver) freshRef(ctx context.Context, p *pendingMedia) (tg.FileRef, bool) {
	peer, ok := TGPeer(p.Chat)
	if !ok {
		return tg.FileRef{}, false
	}
	page, err := a.conn.Messages(ctx, peer, []int{int(p.ID)})
	if err != nil {
		return tg.FileRef{}, false
	}
	for _, m := range page.Messages {
		if m.ID != int(p.ID) || m.Media == nil || m.Media.SelfDestruct {
			continue
		}
		if ph := m.Media.Photo; ph != nil && ph.ID == p.FileID && !ph.File.IsZero() {
			return ph.File, true
		}
		if d := m.Media.Document; d != nil && d.ID == p.FileID && !d.File.IsZero() {
			return d.File, true
		}
	}
	return tg.FileRef{}, false
}

// attach points the message at its downloaded file. A message deleted or
// changed meanwhile has no use for the file, which is removed.
func (a *Archiver) attach(chat *tgexport.Chat, p *pendingMedia) {
	a.mu.Lock()
	wanted := a.media.update(p, func(cur *pendingMedia) { delete(a.media.items, cur.key()) })
	var m *tgexport.Message
	var err error
	if wanted {
		if m, err = chat.Message(p.ID); err == nil && (m.Photo != nil) == p.Photo && (m.Photo != nil || m.File != nil) {
			setPath(m, p.Path)
			err = chat.Replace(m)
		} else if err == nil {
			err = tgexport.ErrNotFound
		}
	}
	a.mu.Unlock()
	if !wanted || err != nil {
		a.removeFile(chat, p.Path)
		if err != nil && !errors.Is(err, tgexport.ErrNotFound) {
			a.logf("%s: the file of message %d is not recorded: %v", filepath.Base(chat.Dir()), p.ID, err)
		}
	}
	a.touch()
	a.mediaDone(p.Chat, p.ID)
}

// unavailable records that a message's file could not be had.
func (a *Archiver) unavailable(chat *tgexport.Chat, id int64) {
	a.mu.Lock()
	if m, err := chat.Message(id); err == nil && (m.Photo != nil || m.File != nil) {
		setPath(m, tgexport.FileUnavailable)
		if err := chat.Replace(m); err != nil {
			a.logf("%s: message %d: %v", filepath.Base(chat.Dir()), id, err)
		}
	}
	a.mu.Unlock()
	a.mediaDone(chat.Peer(), id)
}
