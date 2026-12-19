package archiver

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/internal/wa"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// pendingMedia is an attachment whose entry says "… omitted" until the file
// is downloaded. Kept in .wacli/pending-media.json so restarts resume.
type pendingMedia struct {
	Chat      string    `json:"chat"`    // archive chat JID
	WAChat    string    `json:"wa_chat"` // chat JID as WhatsApp addressed it
	ID        string    `json:"id"`
	MediaID   string    `json:"media_id,omitempty"` // HD child's message ID, when upgrading ID's file
	MediaTS   int64     `json:"media_ts,omitempty"` // HD child's timestamp, for media retry
	Upgrade   bool      `json:"upgrade,omitempty"`  // replaces an already-placed attachment in place
	Sender    string    `json:"sender"`
	FromMe    bool      `json:"from_me"`
	TS        int64     `json:"ts"`
	Name      string    `json:"name"` // file name in the chat folder
	Type      string    `json:"type"`
	Direct    string    `json:"direct_path"`
	Key       []byte    `json:"media_key"`
	SHA256    []byte    `json:"sha256"`
	EncSHA256 []byte    `json:"enc_sha256"`
	Length    uint64    `json:"length"`
	Attempts  int       `json:"attempts"`
	NextTry   time.Time `json:"next_try"`
	Gone      bool      `json:"gone,omitempty"`    // phone no longer has it
	GaveUp    bool      `json:"gave_up,omitempty"` // kept, never tried again: a redelivery mustn't requeue it
}

const upgradeSuffix = "|hd"

func (p pendingMedia) key() string {
	if p.Upgrade {
		return p.Chat + "|" + p.ID + upgradeSuffix
	}
	return p.Chat + "|" + p.ID
}

func (p pendingMedia) retryID() string {
	if p.MediaID != "" {
		return p.MediaID
	}
	return p.ID
}

func (p pendingMedia) retryTS() int64 {
	if p.MediaTS != 0 {
		return p.MediaTS
	}
	return p.TS
}

// giveUp keeps only what blocks a requeue and names the file (for document
// labels): the keys to fetch it are never used again.
func (p *pendingMedia) giveUp() {
	*p = pendingMedia{Chat: p.Chat, ID: p.ID, MediaID: p.MediaID, Upgrade: p.Upgrade, Name: p.Name, Type: p.Type, Gone: p.Gone, GaveUp: true, NextTry: never}
}

type mediaQueue struct {
	a              *Archiver
	path           string
	downloadFile   func(context.Context, string, []byte, []byte, []byte, uint64, string, string) (int64, error)
	sendMediaRetry func(context.Context, *types.MessageInfo, []byte) error
	phoneRetries   chan struct{}

	mu      sync.Mutex
	items   map[string]*pendingMedia
	active  map[string]bool
	wake    chan struct{}
	retries map[string]chan *events.MediaRetry
	dirty   bool
	// placed holds downloads moved into their chat folder whose entry isn't
	// on disk yet; settle writes those chats once and then dequeues them.
	placed     map[string][]string // chat JID → item keys
	placedKeys map[string]bool     // the same keys; due skips them

	diskFullLogged bool
}

func diskFull(err error) bool {
	return errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) || errors.Is(err, syscall.EROFS)
}

const (
	mediaWorkers    = 8
	phoneRetryLimit = 2
)

func newMediaQueue(a *Archiver) (*mediaQueue, error) {
	q := &mediaQueue{
		a:              a,
		path:           filepath.Join(a.ar.Root(), ".wacli", "pending-media.json"),
		downloadFile:   a.wa.DownloadMediaToFile,
		sendMediaRetry: a.wa.SendMediaRetryReceipt,
		phoneRetries:   make(chan struct{}, phoneRetryLimit),
		items:          map[string]*pendingMedia{},
		active:         map[string]bool{},
		wake:           make(chan struct{}, 1),
		retries:        map[string]chan *events.MediaRetry{},
		placed:         map[string][]string{},
		placedKeys:     map[string]bool{},
	}
	data, err := os.ReadFile(q.path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if len(data) > 0 {
		var list []*pendingMedia
		if err := json.Unmarshal(data, &list); err != nil {
			// Don't let a damaged queue stop sync: keep it for inspection
			// and start empty (those entries stay "omitted").
			aside, rerr := setAside(q.path)
			a.logf("warning: download queue unreadable (%v); moved to %s", err, aside)
			if rerr != nil {
				return nil, rerr
			}
			list = nil
		}
		for _, p := range list {
			if p.Gone && !p.GaveUp {
				p.giveUp() // from versions that kept these
			}
			q.items[p.key()] = p // NextTry kept: a restart doesn't ask the phone again early
		}
	}
	return q, nil
}

func (q *mediaQueue) add(c *archive.Chat, pm wa.ParsedMessage, name string) {
	if pm.ViewOnce {
		return // view-once media is never downloaded: its entry stays "omitted"
	}
	m := pm.Media
	p := &pendingMedia{
		Chat: c.JID(), WAChat: pm.Chat.String(), ID: pm.ID, Sender: pm.SenderJID, FromMe: pm.FromMe,
		TS: pm.Timestamp.Unix(), Name: name, Type: m.Type, Direct: m.DirectPath, Key: m.MediaKey,
		SHA256: m.FileSHA256, EncSHA256: m.FileEncSHA256, Length: m.FileLength,
	}
	q.mu.Lock()
	q.items[p.key()] = p
	q.saveLocked()
	q.mu.Unlock()
	q.poke()
}

func (q *mediaQueue) forget(chat, id string) {
	base := chat + "|" + id
	q.mu.Lock()
	changed := false
	for _, k := range []string{base, base + upgradeSuffix} {
		if _, ok := q.items[k]; ok {
			delete(q.items, k)
			changed = true
		}
	}
	if changed {
		q.saveLocked()
	}
	q.mu.Unlock()
	q.a.mediaDone(chat, id)
}

func (q *mediaQueue) forgetOne(p *pendingMedia) {
	q.mu.Lock()
	if _, ok := q.items[p.key()]; ok {
		delete(q.items, p.key())
		q.saveLocked()
	}
	q.mu.Unlock()
	if !p.Upgrade {
		q.a.mediaDone(p.Chat, p.ID)
	}
}

func samePendingMedia(cur *pendingMedia, mediaID string, sha []byte) bool {
	return cur.MediaID == mediaID || (len(sha) > 0 && bytes.Equal(cur.SHA256, sha))
}

// upgrade swaps a queued download to its HD copy, or queues an in-place
// upgrade when the standard copy is already downloading or on disk.
func (q *mediaQueue) upgrade(c *archive.Chat, parentID string, pm wa.ParsedMessage) {
	if pm.ViewOnce || pm.Media == nil {
		return
	}
	row, e, ok := c.RowEntry(parentID)
	if !ok || e.Deleted != "" || c.NoFile(parentID) {
		return
	}
	if e.Attachment != "" && c.AttachmentMatches(parentID, pm.Media.FileSHA256) {
		return // already holds this HD copy
	}
	chat := c.JID()
	m := pm.Media
	name := e.Attachment
	if name == "" {
		name = q.name(chat, parentID)
	}
	if name == "" {
		name = archive.AttachmentName(c.Position(parentID), m.Type, time.Unix(row.TS, 0).In(q.a.ar.Location()), m.Filename)
	}
	base := chat + "|" + parentID
	q.mu.Lock()
	if cur, ok := q.items[base]; ok && !q.active[base] && !q.placedKeys[base] {
		if samePendingMedia(cur, pm.ID, m.FileSHA256) {
			q.mu.Unlock()
			return
		}
		cur.WAChat, cur.MediaID, cur.MediaTS = pm.Chat.String(), pm.ID, pm.Timestamp.Unix()
		cur.Sender, cur.FromMe = pm.SenderJID, pm.FromMe
		cur.Direct, cur.Key, cur.SHA256, cur.EncSHA256, cur.Length = m.DirectPath, m.MediaKey, m.FileSHA256, m.FileEncSHA256, m.FileLength
		cur.Attempts, cur.NextTry, cur.Gone, cur.GaveUp = 0, time.Time{}, false, false
		q.saveLocked()
		q.mu.Unlock()
		q.poke()
		return
	}
	upKey := base + upgradeSuffix
	if cur, ok := q.items[upKey]; ok && (q.active[upKey] || q.placedKeys[upKey] || cur.GaveUp || samePendingMedia(cur, pm.ID, m.FileSHA256)) {
		q.mu.Unlock()
		return
	}
	q.items[upKey] = &pendingMedia{
		Chat: chat, WAChat: pm.Chat.String(), ID: parentID,
		MediaID: pm.ID, MediaTS: pm.Timestamp.Unix(), Upgrade: true,
		Sender: pm.SenderJID, FromMe: pm.FromMe, TS: row.TS,
		Name: name, Type: m.Type, Direct: m.DirectPath, Key: m.MediaKey,
		SHA256: m.FileSHA256, EncSHA256: m.FileEncSHA256, Length: m.FileLength,
	}
	q.saveLocked()
	q.mu.Unlock()
	q.poke()
}

// forgetChat drops the chat's downloads from the queue, or with ids only
// those messages': the chat, or they, were deleted. A download that
// finishes meanwhile finds no entry to give its file to.
func (q *mediaQueue) forgetChat(chat string, ids map[string]bool) {
	q.mu.Lock()
	var gone []string
	for k, p := range q.items {
		if p.Chat == chat && (ids == nil || ids[p.ID]) {
			delete(q.items, k)
			delete(q.placedKeys, k)
			gone = append(gone, p.ID)
		}
	}
	if keys := q.placed[chat]; keys != nil {
		keys = slices.DeleteFunc(keys, func(k string) bool { _, ok := q.items[k]; return !ok })
		if len(keys) == 0 {
			delete(q.placed, chat)
		} else {
			q.placed[chat] = keys
		}
	}
	if len(gone) > 0 {
		q.saveLocked()
	}
	q.mu.Unlock()
	for _, id := range gone {
		q.a.mediaDone(chat, id)
	}
}

// len counts the attachments still to download.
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

// never is the NextTry of an item given up on.
var never = time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)

func (q *mediaQueue) poke() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// saveLocked marks the queue for saving; the saver writes it at most every
// couple of seconds (the queue can hold thousands of items).
func (q *mediaQueue) saveLocked() { q.dirty = true }

// flush writes the queue if it changed. On failure it stays marked, so the
// next flush tries again.
func (q *mediaQueue) flush() {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.dirty {
		return
	}
	if err := q.writeLocked(); err != nil {
		q.a.logf("warning: saving the download queue: %v", err)
		return
	}
	q.dirty = false
}

func (q *mediaQueue) writeLocked() error {
	list := make([]*pendingMedia, 0, len(q.items))
	for _, p := range q.items {
		list = append(list, p)
	}
	return fsutil.WriteAtomic(q.path, q.a.ar.TmpDir(), 0o600, func(w *bufio.Writer) error {
		return json.NewEncoder(w).Encode(list)
	})
}

func (q *mediaQueue) run(ctx context.Context) {
	var wg sync.WaitGroup
	jobs := make(chan *pendingMedia)
	for range mediaWorkers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for p := range jobs {
				q.download(ctx, p)
				q.mu.Lock()
				delete(q.active, p.key())
				q.mu.Unlock()
				q.poke()
			}
		}()
	}
	save := time.NewTicker(time.Second)
	defer save.Stop()
	check := time.NewTicker(30 * time.Second)
	defer check.Stop()
	defer q.flush()
	defer q.settle()
	defer wg.Wait()
	defer close(jobs)
	for {
		for _, p := range q.due() {
			// A backlog takes a while to hand out; keep writing finished
			// downloads and the queue meanwhile.
			for sent := false; !sent; {
				select {
				case jobs <- p:
					sent = true
				case <-save.C:
					q.settle()
					q.flush()
				case <-ctx.Done():
					return
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-save.C:
			q.settle()
			q.flush()
		case <-q.wake:
		case <-check.C:
		}
	}
}

// tmpDir holds downloads in progress; opening the archive clears it.
func (q *mediaQueue) tmpDir() string { return filepath.Join(q.a.ar.TmpDir(), "media") }

// settle writes the chats that received files and only then takes those
// files off the queue, so a crash can't leave an entry "omitted" with
// nothing left to fetch it.
func (q *mediaQueue) settle() {
	q.mu.Lock()
	placed := q.placed
	q.placed = map[string][]string{}
	q.mu.Unlock()
	settled := false
	for jid, keys := range placed {
		c, err := q.a.ar.Chat(jid)
		if err == nil {
			err = c.Flush()
		} else if _, saved := q.a.ar.Info(jid); !saved {
			err = nil // deleted meanwhile, with its files: nothing to write
		}
		q.mu.Lock()
		if err != nil {
			q.placed[jid] = append(q.placed[jid], keys...) // try again next time
		} else {
			settled = true
			for _, k := range keys {
				delete(q.items, k)
				delete(q.placedKeys, k)
				if base, isUp := strings.CutSuffix(k, upgradeSuffix); isUp {
					delete(q.items, base)
				}
			}
			q.saveLocked()
		}
		q.mu.Unlock()
		if err != nil {
			q.a.logf("warning: %v", err)
			continue
		}
		for _, k := range keys {
			if _, id, ok := strings.Cut(k, "|"); ok {
				q.a.mediaDone(jid, strings.TrimSuffix(id, upgradeSuffix))
			}
		}
	}
	if settled {
		q.poke() // an HD upgrade may have been waiting for its parent to settle
	}
}

func (q *mediaQueue) due() []*pendingMedia {
	if !q.a.wa.IsConnected() {
		return nil
	}
	return q.take(time.Now())
}

// take marks and returns the items ready to download at now: not running,
// not already placed and waiting for their chat to be written, not backing off.
func (q *mediaQueue) take(now time.Time) []*pendingMedia {
	q.mu.Lock()
	defer q.mu.Unlock()
	var out []*pendingMedia
	for k, p := range q.items {
		if q.active[k] || q.placedKeys[k] || now.Before(p.NextTry) {
			continue
		}
		if p.Upgrade {
			base := p.Chat + "|" + p.ID
			if q.active[base] || q.placedKeys[base] {
				continue // wait for the standard copy to finish placing and settling first
			}
		} else if up, ok := q.items[k+upgradeSuffix]; ok && !up.GaveUp {
			continue // prefer the queued HD upgrade over retrying the standard copy
		}
		q.active[k] = true
		cp := *p
		out = append(out, &cp)
	}
	return out
}

// keys returns the queued items' keys.
func (q *mediaQueue) keys() map[string]bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make(map[string]bool, len(q.items))
	for k := range q.items {
		out[k] = true
	}
	return out
}

// wait returns once none of the given items is still queued (downloaded and
// written, given up, or backing off after a failure), or ctx ends.
func (q *mediaQueue) wait(ctx context.Context, keys map[string]bool) {
	for {
		busy := false
		q.mu.Lock()
		now := time.Now()
		for k := range keys {
			if p, ok := q.items[k]; ok && !now.Before(p.NextTry) {
				busy = true
			}
		}
		q.mu.Unlock()
		if !busy || !q.a.wa.IsConnected() {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func (q *mediaQueue) download(ctx context.Context, p *pendingMedia) {
	c, err := q.a.ar.Chat(p.Chat)
	if err != nil {
		q.forgetOne(p)
		return
	}
	e, ok := c.Get(p.ID)
	if !ok || e.Deleted != "" || c.NoFile(p.ID) {
		// Gone, deleted, or never to have a file (view-once).
		q.forget(p.Chat, p.ID)
		return
	}
	if !p.Upgrade && e.Attachment != "" {
		// Already restored by `wacli import` or placed.
		q.forgetOne(p)
		return
	}
	if p.Upgrade && e.Attachment != "" && c.AttachmentMatches(p.ID, p.SHA256) {
		q.forgetOne(p)
		return
	}
	if p.MediaID != "" {
		// An HD copy, perhaps queued by a version that didn't check whose
		// photo it replaces.
		if row, ok := c.Row(p.ID); !ok || !q.a.sameSender(ctx, row, p.FromMe, p.Sender) {
			q.a.logf("ignored paired media %s for %s in %s: it can't be checked as its sender's", p.MediaID, p.ID, p.WAChat)
			q.forgetOne(p)
			return
		}
	}
	if !archive.Downloadable(p.Type) {
		// Queued by older versions (locations); nothing to download.
		q.dropUndownloadable(c, p)
		return
	}
	// A stalled transfer must not hold a worker forever: allow two minutes
	// plus time for the file at a slow 32 KB/s (and the phone's answer).
	budget := 3*time.Minute + time.Duration(p.Length/(32<<10))*time.Second
	// Download outside the chat folder: a rename may move the folder
	// meanwhile, and PlaceAttachment / ReplaceAttachment puts the file wherever it is then.
	tmp := filepath.Join(q.tmpDir(), fmt.Sprintf("%x.part", sha256.Sum256([]byte(p.key()))))
	askedPhone := p.Direct == ""
	if askedPhone {
		// No server copy to fetch; only the phone can upload it.
		err = q.retryFromPhone(ctx, budget, p, tmp)
	} else {
		dlCtx, cancel := context.WithTimeout(ctx, budget)
		_, err = q.downloadFile(dlCtx, p.Direct, p.EncSHA256, p.SHA256, p.Key, p.Length, p.Type, tmp)
		cancel()
		if err != nil && isExpired(err) {
			askedPhone = true
			err = q.retryFromPhone(ctx, budget, p, tmp)
		}
	}
	if err != nil {
		if q.a.ctx.Err() != nil || !q.a.wa.IsConnected() {
			return // shutting down or offline: not the file's fault; stays queued
		}
		q.failed(p, err, askedPhone)
		q.a.mediaDone(p.Chat, p.ID) // published without the file; it may come later
		return
	}
	var placedNew bool
	if p.Upgrade {
		placedNew, err = c.ReplaceAttachment(p.ID, tmp, p.Name)
	} else {
		_, err = c.PlaceAttachment(p.ID, tmp, p.Name)
		placedNew = true
	}
	if err != nil {
		_ = os.Remove(tmp)
		q.failed(p, err, askedPhone)
		q.a.mediaDone(p.Chat, p.ID)
		return
	}
	if !placedNew {
		q.mu.Lock()
		delete(q.items, p.key())
		q.diskFullLogged = false
		q.saveLocked()
		q.mu.Unlock()
		q.a.touch()
		return
	}
	q.mu.Lock()
	q.placed[p.Chat] = append(q.placed[p.Chat], p.key())
	q.placedKeys[p.key()] = true
	q.diskFullLogged = false // space again: a later full disk is logged anew
	q.mu.Unlock()
	q.a.touch()
}

func (q *mediaQueue) dropUndownloadable(c *archive.Chat, p *pendingMedia) {
	_, err := c.Update(p.ID, func(e *archive.Entry) bool {
		if e.Omitted == "" {
			return false
		}
		text := "Location"
		if e.Text != "" {
			text += ": " + e.Text
		}
		e.MakeSystem(text)
		return true
	})
	if err != nil {
		q.a.logf("warning: %v", err)
	}
	q.a.resign(c, p.ID)
	q.forget(p.Chat, p.ID)
}

// reserve keeps workers away from a download that is about to be satisfied
// from local bytes (placeOwn releases it).
func (q *mediaQueue) reserve(chat, id string) {
	q.mu.Lock()
	q.active[chat+"|"+id] = true
	q.mu.Unlock()
}

// placeOwn puts a file this device sent into its chat folder, in place of
// the download its entry queued, and writes the entry.
func (q *mediaQueue) placeOwn(chat, id string, data []byte) (err error) {
	key := chat + "|" + id
	defer func() {
		q.mu.Lock()
		delete(q.active, key) // reserved by reserve
		q.mu.Unlock()
		if err != nil {
			q.poke() // fall back to downloading it
		}
	}()
	q.mu.Lock()
	p, ok := q.items[key]
	q.mu.Unlock()
	if !ok {
		return nil // not a downloadable attachment
	}
	c, err := q.a.ar.Chat(chat)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(q.a.ar.TmpDir(), "sent-*")
	if err != nil {
		return err
	}
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Close()
	} else {
		tmp.Close()
	}
	if err == nil {
		_, err = c.PlaceAttachment(id, tmp.Name(), p.Name)
	}
	if err == nil {
		err = c.Flush()
	}
	if err != nil {
		os.Remove(tmp.Name())
		return err
	}
	q.forget(chat, id)
	return nil
}

// name is the file name a queued download will get, or "".
func (q *mediaQueue) name(chat, id string) string {
	q.mu.Lock()
	defer q.mu.Unlock()
	if p, ok := q.items[chat+"|"+id]; ok {
		return p.Name
	}
	return ""
}

// queued reports whether a download for this message is queued or running.
func (q *mediaQueue) queued(chat, id string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	_, ok := q.items[chat+"|"+id]
	return ok
}

// retryAfter is the wait before each retry; after the last one wacli gives
// up. Most retries ask the phone, so they are few.
var retryAfter = []time.Duration{15 * time.Minute, 2 * time.Hour}

// failed counts a try, unless the disk is full and the phone wasn't asked
// (each ask shows on the phone, so those stay limited).
func (q *mediaQueue) failed(p *pendingMedia, err error, askedPhone bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	cur, ok := q.items[p.key()]
	if !ok {
		return
	}
	if diskFull(err) && !askedPhone {
		// Not the file's fault: wait for space without using up its tries.
		if !q.diskFullLogged {
			q.a.logf("disk full or read-only (%v); downloads paused", err)
			q.diskFullLogged = true
		}
		cur.NextTry = time.Now().Add(15 * time.Minute)
		q.saveLocked()
		return
	}
	q.diskFullLogged = false
	cur.Attempts++
	switch {
	case p.Gone:
		// The entry stays "… omitted", as in an export without that file.
		q.a.logf("media no longer on the phone, giving up: %s", p.Name)
		cur.giveUp()
	case cur.Attempts > len(retryAfter):
		q.a.logf("media download failed %d times (%v), giving up: %s", cur.Attempts, err, p.Name)
		cur.giveUp()
	default:
		cur.NextTry = time.Now().Add(retryAfter[cur.Attempts-1])
		if cur.Attempts == 1 {
			q.a.logf("media download failed (%v), will retry: %s", err, p.Name)
		}
	}
	q.saveLocked()
}

// retryFromPhone asks the phone to re-upload expired media.
func (q *mediaQueue) retryFromPhone(ctx context.Context, budget time.Duration, p *pendingMedia, target string) error {
	chat, err := types.ParseJID(p.WAChat)
	if err != nil {
		return err
	}
	// Bound concurrent phone retries so a backlog of expired history media
	// cannot flood the phone from all 8 media workers at once.
	select {
	case q.phoneRetries <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	released := false
	release := func() {
		if !released {
			released = true
			<-q.phoneRetries
		}
	}
	defer release()

	retryCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	msgID := p.retryID()
	info := &types.MessageInfo{
		MessageSource: types.MessageSource{Chat: chat, IsFromMe: p.FromMe, IsGroup: chat.Server == types.GroupServer},
		ID:            msgID,
		Timestamp:     time.Unix(p.retryTS(), 0),
	}
	if s, err := types.ParseJID(p.Sender); err == nil {
		info.Sender = s
	}
	ch := make(chan *events.MediaRetry, 1)
	q.mu.Lock()
	q.retries[msgID] = ch
	q.mu.Unlock()
	defer func() {
		q.mu.Lock()
		delete(q.retries, msgID)
		q.mu.Unlock()
	}()
	if err := q.sendMediaRetry(retryCtx, info, p.Key); err != nil {
		return err
	}
	wait := time.NewTimer(60 * time.Second)
	defer wait.Stop()
	select {
	case <-retryCtx.Done():
		return retryCtx.Err()
	case <-wait.C:
		return errors.New("phone did not answer media retry")
	case evt := <-ch:
		release() // phone answered; CDN download does not need the phone slot
		path, code, err := wa.DecryptMediaRetry(evt, p.Key)
		if err != nil {
			return err
		}
		if code == wa.MediaRetryNotFound {
			p.Gone = true
			return errors.New("media no longer on phone")
		}
		if code != wa.MediaRetrySuccess || path == "" {
			return errors.New("phone could not re-upload media")
		}
		_, err = q.a.wa.DownloadRetriedMediaToFile(retryCtx, path, p.SHA256, p.Key, p.Length, p.Type, target)
		return err
	}
}

func (q *mediaQueue) onRetry(evt *events.MediaRetry) {
	q.mu.Lock()
	ch := q.retries[string(evt.MessageID)]
	q.mu.Unlock()
	if ch != nil {
		select {
		case ch <- evt:
		default:
		}
	}
}

func isExpired(err error) bool {
	return errors.Is(err, whatsmeow.ErrMediaDownloadFailedWith403) ||
		errors.Is(err, whatsmeow.ErrMediaDownloadFailedWith404) ||
		errors.Is(err, whatsmeow.ErrMediaDownloadFailedWith410)
}
