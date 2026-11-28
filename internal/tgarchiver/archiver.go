// Package tgarchiver saves one Telegram account's chats: it turns the events
// and query results of internal/tg into writes to an internal/tgexport
// store, so each chat's folder stays what Telegram Desktop's JSON export of
// that chat would be.
//
// What it does, and where:
//
//   - new messages, edits, changed reactions, deletions, renames (this file);
//   - a message as the export writes it (convert.go);
//   - files, through a queue that survives restarts (media.go);
//   - older history, paged gently in the background, and the comparison
//     with the chat list on every start (history.go);
//   - which chats are unread, for the bar (unread.go);
//   - status.json for `tgcli doctor` (status.go);
//   - what `tgcli watch` prints (watch.go).
//
// Every write is safe to repeat: internal/tg delivers a batch of events
// again when a handler fails or the process dies.
//
// Never done here: marking anything read, and fetching self-destructing
// media (internal/tg refuses both as well).
package tgarchiver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/tg"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
)

// Conn is what the archiver asks of the account's connection; *tg.Client
// is one.
type Conn interface {
	Self() (tg.Self, bool)
	Peer(id tg.PeerID) (tg.Peer, bool)
	Dialogs(ctx context.Context, yield func(tg.Dialog) error) error
	History(ctx context.Context, peer tg.PeerID, beforeID, limit int) (tg.Page, error)
	Messages(ctx context.Context, peer tg.PeerID, ids []int) (tg.Page, error)
	DownloadFile(ctx context.Context, ref tg.FileRef, path string) error
}

// Options configures an Archiver.
type Options struct {
	Store *tgexport.Store
	Conn  Conn
	// IncludeChannels also saves public supergroups and broadcast channels.
	// Turned off again, their folders stay as they are and get nothing new.
	IncludeChannels bool
	// MaxFileBytes is the largest file downloaded; 0 for no limit.
	MaxFileBytes int64
	Logf         func(format string, args ...any)

	// PagePause is the rest between two pages of history (default 1s);
	// Downloads is how many files are fetched at once (default 2).
	PagePause time.Duration
	Downloads int
}

// Archiver saves one account.
type Archiver struct {
	opts  Options
	store *tgexport.Store
	conn  Conn
	logf  func(format string, args ...any)

	// mu serializes every read-change-write of a message: live events come
	// one at a time, but history pages, finished downloads and sent
	// messages arrive beside them.
	mu sync.Mutex

	hist   *history
	media  *mediaQueue
	unread *unread
	status *statusTracker
	watch  *watch.Hub

	added        atomic.Int64 // messages saved that were not there before
	lastActivity atomic.Int64 // unix nanoseconds

	skipped sync.Map // tg.PeerID → true: a chat left out, said once

	stop     context.CancelFunc
	reporter sync.WaitGroup
}

// New opens the account's bookkeeping beside the store's.
func New(opts Options) (*Archiver, error) {
	if opts.Store == nil || opts.Conn == nil {
		return nil, errors.New("tgarchiver: a store and a connection are required")
	}
	if opts.Logf == nil {
		opts.Logf = func(string, ...any) {}
	}
	if opts.PagePause <= 0 {
		opts.PagePause = time.Second
	}
	if opts.Downloads <= 0 {
		opts.Downloads = 2
	}
	a := &Archiver{opts: opts, store: opts.Store, conn: opts.Conn, logf: opts.Logf, watch: watch.NewHub()}
	a.hist = loadHistory(a.metaPath("history.json"), a.tmpDir(), a.logf)
	a.unread = loadUnread(a.metaPath("unread.json"), a.tmpDir())
	a.status = newStatusTracker(a.store.Root())
	var err error
	if a.media, err = newMediaQueue(a); err != nil {
		return nil, err
	}
	a.touch()
	return a, nil
}

func (a *Archiver) metaPath(name string) string { return filepath.Join(a.store.Root(), metaDir, name) }
func (a *Archiver) tmpDir() string              { return a.metaPath("tmp") }

// metaDir is tgexport's bookkeeping folder, which this package's files
// share.
const metaDir = ".tgcli"

// Start begins reporting status.json; Close ends it.
func (a *Archiver) Start(ctx context.Context) {
	ctx, a.stop = context.WithCancel(ctx)
	a.reporter.Go(func() { a.reportStatus(ctx) })
}

// Close saves what is kept in memory and ends every `watch`.
func (a *Archiver) Close() {
	if a.stop != nil {
		a.stop()
		a.reporter.Wait()
	}
	a.watch.Close()
	a.hist.save()
	a.unread.save()
	a.media.save()
}

func (a *Archiver) touch() { a.lastActivity.Store(time.Now().UnixNano()) }

// Idle is how long nothing has been saved, paged or downloaded.
func (a *Archiver) Idle() time.Duration {
	return time.Since(time.Unix(0, a.lastActivity.Load()))
}

// Added counts the messages saved that were not there before.
func (a *Archiver) Added() int64 { return a.added.Load() }

// selfID is the signed-in account's user id.
func (a *Archiver) selfID() int64 {
	self, _ := a.conn.Self()
	return self.ID
}

// StorePeer is a peer as the export and the store name it: "user123",
// "chat123" or "channel123".
func StorePeer(p tg.PeerID) tgexport.PeerID {
	switch p.Type {
	case tg.PeerUser:
		return tgexport.UserPeer(p.ID)
	case tg.PeerChat:
		return tgexport.GroupPeer(p.ID)
	case tg.PeerChannel:
		return tgexport.ChannelPeer(p.ID)
	}
	return ""
}

// TGPeer is a store's chat id ("user123", "chat123", "channel123") as the
// connection names the peer.
func TGPeer(p tgexport.PeerID) (tg.PeerID, bool) {
	for prefix, typ := range map[string]tg.PeerType{"user": tg.PeerUser, "chat": tg.PeerChat, "channel": tg.PeerChannel} {
		if rest, ok := strings.CutPrefix(string(p), prefix); ok {
			id, err := strconv.ParseInt(rest, 10, 64)
			if err == nil && id > 0 {
				return tg.PeerID{Type: typ, ID: id}, true
			}
		}
	}
	return tg.PeerID{}, false
}

// names finds the peers an event or page mentions: those it brought along
// first, then everyone the connection has seen.
type names struct {
	seen map[tg.PeerID]tg.Peer
	conn Conn
}

func (a *Archiver) names(peers []tg.Peer) names {
	n := names{seen: make(map[tg.PeerID]tg.Peer, len(peers)), conn: a.conn}
	for _, p := range peers {
		n.seen[p.PeerID] = p
	}
	return n
}

func (n names) get(id tg.PeerID) (tg.Peer, bool) {
	if p, ok := n.seen[id]; ok && (!p.Min || p.Name() != "") {
		return p, true
	}
	return n.conn.Peer(id)
}

// Users with a chat type of their own in an export.
const (
	repliesUser      = 1271266957
	verificationUser = 489000
)

// chatType is the "type" an export gives the chat with peer p.
func chatType(p tg.Peer, selfID int64) string {
	switch p.Type {
	case tg.PeerUser:
		switch {
		case p.ID == selfID:
			return tgexport.ChatSavedMessages
		case p.ID == repliesUser:
			return tgexport.ChatReplies
		case p.ID == verificationUser:
			return tgexport.ChatVerificationCodes
		case p.Kind == tg.KindBot:
			return tgexport.ChatBot
		}
		return tgexport.ChatPersonal
	case tg.PeerChat:
		return tgexport.ChatPrivateGroup
	}
	broadcast := p.Kind == tg.KindChannel
	switch {
	case broadcast && p.Public:
		return tgexport.ChatPublicChannel
	case broadcast:
		return tgexport.ChatPrivateChannel
	case p.Public:
		return tgexport.ChatPublicSupergroup
	}
	return tgexport.ChatPrivateSupergroup
}

// included reports whether a chat of this type is saved: private chats,
// bots, basic groups and private supergroups always; public supergroups and
// broadcast channels only when asked for.
func (a *Archiver) included(chatType string) bool {
	switch chatType {
	case tgexport.ChatPublicSupergroup, tgexport.ChatPrivateChannel, tgexport.ChatPublicChannel:
		return a.opts.IncludeChannels
	}
	return true
}

// saved reports whether the chat has a folder that is still being kept
// current: a channel's or public group's, once they are turned off again,
// is left as it is.
func (a *Archiver) saved(peer tgexport.PeerID) bool {
	info, ok := a.store.Info(peer)
	return ok && a.included(info.Type)
}

// chatFor returns the folder of the chat with this peer, making it on first
// use; ok is false for a chat that is not saved.
func (a *Archiver) chatFor(id tg.PeerID, n names) (*tgexport.Chat, bool, error) {
	p, known := n.get(id)
	if !known {
		if id.Type == tg.PeerChannel {
			// Nothing says whether it is a channel that is left out: the
			// chat list on the next start does, and pages what was missed.
			if _, said := a.skipped.LoadOrStore(id, true); !said {
				a.logf("%s is not saved yet: Telegram has not said what it is", id)
			}
			return nil, false, nil
		}
		p = tg.Peer{PeerID: id}
	}
	return a.chatOf(p)
}

func (a *Archiver) chatOf(p tg.Peer) (*tgexport.Chat, bool, error) {
	typ := chatType(p, a.selfID())
	if !a.included(typ) {
		return nil, false, nil
	}
	name, suffix := p.Name(), p.Username
	if typ == tgexport.ChatSavedMessages {
		name = "Saved Messages"
	}
	if suffix == "" && p.Phone != "" {
		suffix = "+" + p.Phone
	}
	if suffix == "" {
		suffix = string(StorePeer(p.PeerID))
	}
	c, _, err := a.store.EnsureChat(StorePeer(p.PeerID), typ, name, suffix)
	if err != nil {
		return nil, false, fmt.Errorf("chat %s: %w", p.PeerID, err)
	}
	return c, true, nil
}

// Handle is the connection's event handler (tg.Handler). An error it
// returns stops the connection's run, and the batch the event came in is
// delivered again: only failures to write are returned.
func (a *Archiver) Handle(ctx context.Context, ev tg.Event) error {
	switch ev := ev.(type) {
	case tg.NewMessage:
		return a.save(ev.Message, a.names(ev.Peers), fromLive)
	case tg.EditedMessage:
		return a.save(ev.Message, a.names(ev.Peers), fromEdit)
	case tg.DeletedMessages:
		return a.deleted(ev)
	case tg.ReactionsChanged:
		return a.reactions(ev)
	case tg.ReadInbox:
		a.unread.read(StorePeer(ev.Peer), ev.MaxID, ev.StillUnread)
	case tg.DialogUnreadMark:
		a.unread.mark(StorePeer(ev.Peer), ev.Unread)
	case tg.NotifySettingsChanged:
		a.unread.mute(StorePeer(ev.Peer), ev.MuteUntil)
	case tg.FolderChanged:
		a.unread.archive(StorePeer(ev.Peer), ev.Archived)
	case tg.PeerChanged:
		a.renamed(ev.Peer)
	case tg.ConnectionState:
		a.connection(ev)
	case tg.ChannelGap:
		return a.channelGap(ev)
	case tg.AccountGap:
		a.logf("Telegram could not replay what was missed; comparing every chat with its history")
		a.hist.wantReconcile()
	}
	return nil
}

// origin is where a message being saved comes from.
type origin int

const (
	fromLive    origin = iota // a new message, as it arrives
	fromEdit                  // a message that changed
	fromGap                   // the newest messages of a stretch Telegram could not replay
	fromHistory               // a page of older messages
)

// item is a message on its way to disk.
type item struct {
	em    *tgexport.Message
	fetch *fetch // its file, if one is to be downloaded
	vcard string // a shared contact's card, to be written beside it
	out   bool   // sent by this account
	// set by put
	existed bool
	kept    bool     // what is saved was left as it is
	changed bool     // its text or edit time differs from what was saved
	drop    []string // files the message no longer has
}

// save writes one message into its chat.
func (a *Archiver) save(m tg.Message, n names, from origin) error {
	chat, ok, err := a.chatFor(m.Peer, n)
	if err != nil || !ok {
		return err
	}
	_, err = a.put(chat, []tg.Message{m}, n, from)
	return err
}

// Record saves a message this account just sent. The connection reports it
// as a new message too when updates are being followed; saving it twice
// changes nothing.
func (a *Archiver) Record(m tg.Message) error {
	return a.save(m, a.names(nil), fromLive)
}

// put writes messages of one chat: new ones are added in their place by
// id, known ones replaced when they changed. It returns how many were new.
func (a *Archiver) put(chat *tgexport.Chat, msgs []tg.Message, n names, from origin) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	loc := a.store.Location()
	peer := chat.Peer()
	var (
		items []*item
		write []*tgexport.Message
	)
	for i := range msgs {
		it := a.convert(&msgs[i], n)
		raw, err := chat.Raw(it.em.ID)
		switch {
		case err == nil:
			it.existed = true
		case !errors.Is(err, tgexport.ErrNotFound):
			return 0, err
		}
		var old *tgexport.Message
		if it.existed {
			// One this package cannot read is replaced whole.
			old, _ = tgexport.DecodeMessage(raw, loc)
		}
		items = append(items, it)
		if from == fromLive && old != nil {
			// The same new message again (a batch delivered twice, a sent
			// message also reported): what is saved is that or newer, an
			// edit or a file since. Only a file lost from the queue is
			// asked for again.
			it.kept = true
			if it.fetch != nil && awaitsFile(old, it.em) {
				a.media.sync(peer, it.em.ID, it.fetch)
			}
			continue
		}
		if err := a.mergeMedia(chat, old, it); err != nil {
			return 0, err
		}
		if old != nil {
			it.changed = old.PlainText() != it.em.PlainText() || !old.Edited.Equal(it.em.Edited)
		}
		if !it.existed || !bytes.Equal(raw, it.em.Encode(loc)) {
			write = append(write, it.em)
		}
	}
	if len(write) > 0 {
		if err := chat.Insert(write...); err != nil {
			return 0, err
		}
		a.touch()
	}
	added := 0
	for i, it := range items {
		if !it.kept {
			for _, rel := range it.drop {
				a.removeFile(chat, rel)
			}
			a.media.sync(peer, it.em.ID, it.fetch)
		}
		if !it.existed {
			added++
		}
		switch {
		case from == fromLive || from == fromGap:
			if !it.out {
				a.unread.incoming(peer, int(it.em.ID))
			}
			if !it.existed {
				a.notifyNew(chat, it.em, it.fetch != nil)
			}
		case from == fromEdit && it.existed && it.changed:
			a.notifyChange(chat, it.em, "edit", msgs[i].EditDate)
		}
	}
	a.added.Add(int64(added))
	return added, nil
}

// awaitsFile reports whether the saved message old still waits for the
// file that m, the same message, has.
func awaitsFile(old, m *tgexport.Message) bool {
	switch {
	case old.Photo != nil && m.Photo != nil:
		return old.Photo.Path == tgexport.FileNotIncluded && old.Photo.FileSize == m.Photo.FileSize
	case old.File != nil && m.File != nil:
		return old.File.Path == tgexport.FileNotIncluded && old.File.Size == m.File.Size
	}
	return false
}

// isFile reports whether a "photo", "file" or "contact_vcard" names a file
// in the chat's folder, not one of the export's placeholders.
func isFile(path string) bool {
	switch path {
	case "", tgexport.FileUnavailable, tgexport.FileTooLarge, tgexport.FileNotIncluded:
		return false
	}
	return true
}

// mergeMedia settles a message's file against what is saved: a file that
// is already there stays (the same photo or document, seen again), one the
// message no longer has is dropped, and a contact's card is written.
func (a *Archiver) mergeMedia(chat *tgexport.Chat, old *tgexport.Message, it *item) error {
	em := it.em
	if old != nil {
		if p := old.Photo; p != nil && isFile(p.Path) {
			if q := em.Photo; q != nil && q.FileSize == p.FileSize && q.Width == p.Width && q.Height == p.Height {
				q.Path, it.fetch = p.Path, nil
			} else {
				it.drop = append(it.drop, p.Path)
			}
		}
		if f := old.File; f != nil {
			same := em.File != nil && em.File.Size == f.Size && em.File.Name == f.Name && em.File.MimeType == f.MimeType
			if isFile(f.Path) {
				if same {
					em.File.Path, it.fetch = f.Path, nil
				} else {
					it.drop = append(it.drop, f.Path)
				}
			}
			if t := f.Thumbnail; t != nil && isFile(t.Path) {
				if same {
					em.File.Thumbnail = t
				} else {
					it.drop = append(it.drop, t.Path)
				}
			}
		}
		if c := old.Contact; c != nil && isFile(c.VCard) {
			if em.Contact != nil && it.vcard != "" && c.VCardSize == int64(len(it.vcard)) {
				em.Contact.VCard, em.Contact.VCardSize, it.vcard = c.VCard, c.VCardSize, ""
			} else {
				it.drop = append(it.drop, c.VCard)
			}
		}
	}
	if it.vcard != "" && em.Contact != nil {
		rel := chat.ContactPath()
		abs := filepath.Join(chat.Dir(), filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(abs), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(abs, []byte(it.vcard), 0o600); err != nil {
			return err
		}
		em.Contact.VCard, em.Contact.VCardSize = rel, int64(len(it.vcard))
	}
	// A file given up on is not asked for again each time the message is
	// seen.
	if it.fetch != nil && a.media.gaveUp(chat.Peer(), em.ID, it.fetch.FileID) {
		it.fetch = nil
		setPath(em, tgexport.FileUnavailable)
	}
	return nil
}

// setPath sets where the message's photo or file is.
func setPath(m *tgexport.Message, path string) {
	switch {
	case m.Photo != nil:
		m.Photo.Path = path
	case m.File != nil:
		m.File.Path = path
	}
}

// removeFile deletes a file of the chat's folder by its relative path.
func (a *Archiver) removeFile(chat *tgexport.Chat, rel string) {
	if !isFile(rel) || !filepath.IsLocal(filepath.FromSlash(rel)) {
		return
	}
	if err := os.Remove(filepath.Join(chat.Dir(), filepath.FromSlash(rel))); err != nil && !errors.Is(err, os.ErrNotExist) {
		a.logf("%s: %v", filepath.Base(chat.Dir()), err)
	}
}

// files lists the files a saved message points to.
func files(m *tgexport.Message) []string {
	var out []string
	if m.Photo != nil {
		out = append(out, m.Photo.Path)
	}
	if m.File != nil {
		out = append(out, m.File.Path)
		if m.File.Thumbnail != nil {
			out = append(out, m.File.Thumbnail.Path)
		}
	}
	if m.Contact != nil {
		out = append(out, m.Contact.VCard)
	}
	return out
}

// deleted removes messages the way a delete in Telegram does: they leave
// result.json, and their files leave the folder. Nothing is kept aside:
// what the sender made disappear is not held on to.
func (a *Archiver) deleted(ev tg.DeletedMessages) error {
	byChat := map[tgexport.PeerID][]int64{}
	for _, id := range ev.IDs {
		peer := tgexport.ChannelPeer(ev.ChannelID)
		if ev.ChannelID == 0 {
			// Private chats and basic groups share one sequence of ids,
			// and Telegram does not say which chat a deleted one was in.
			found, ok, err := a.store.FindMessage(int64(id))
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			peer = found
		}
		if !a.saved(peer) {
			continue
		}
		byChat[peer] = append(byChat[peer], int64(id))
	}
	for peer, ids := range byChat {
		chat, err := a.store.Chat(peer)
		if err != nil {
			return err
		}
		if err := a.remove(chat, ids); err != nil {
			return err
		}
	}
	return nil
}

func (a *Archiver) remove(chat *tgexport.Chat, ids []int64) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	var gone []*tgexport.Message
	for _, id := range ids {
		// A download under way finds its message gone and removes its file.
		a.media.forget(chat.Peer(), id)
		m, err := chat.Message(id)
		if errors.Is(err, tgexport.ErrNotFound) {
			continue
		}
		if err != nil {
			continue // unreadable: removed below all the same
		}
		// The files first: stopped in between, the message is still there
		// to be removed when the delete is delivered again.
		for _, rel := range files(m) {
			a.removeFile(chat, rel)
		}
		gone = append(gone, m)
	}
	if _, err := chat.Remove(ids...); err != nil {
		return err
	}
	if len(gone) > 0 {
		a.touch()
	}
	for _, m := range gone {
		a.notifyChange(chat, m, "delete", now)
	}
	return nil
}

// reactions replaces a saved message's reactions.
func (a *Archiver) reactions(ev tg.ReactionsChanged) error {
	peer := StorePeer(ev.Peer)
	if !a.saved(peer) {
		return nil
	}
	chat, err := a.store.Chat(peer)
	if err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	raw, err := chat.Raw(int64(ev.MessageID))
	if errors.Is(err, tgexport.ErrNotFound) {
		return nil // not saved (yet): history brings it with its reactions
	}
	if err != nil {
		return err
	}
	m, err := tgexport.DecodeMessage(raw, a.store.Location())
	if err != nil {
		a.logf("%s: message %d is not changed: %v", filepath.Base(chat.Dir()), ev.MessageID, err)
		return nil
	}
	m.Reactions = convertReactions(ev.Reactions)
	if bytes.Equal(raw, m.Encode(a.store.Location())) {
		return nil
	}
	a.touch()
	return chat.Replace(m)
}

// renamed follows a chat's new name in its result.json. The folder keeps
// its name, so saved paths keep working; the owner may rename it.
func (a *Archiver) renamed(p tg.Peer) {
	peer := StorePeer(p.PeerID)
	info, ok := a.store.Info(peer)
	if !ok || !a.included(info.Type) || info.Type == tgexport.ChatSavedMessages || p.Name() == info.Name || p.Name() == "" {
		return
	}
	chat, err := a.store.Chat(peer)
	if err == nil {
		err = chat.Rename(p.Name())
	}
	if err != nil {
		a.logf("%s: its new name %q is not written: %v", info.Folder, p.Name(), err)
	}
}

// channelGap saves what Telegram sent of a channel it could not replay,
// and leaves the rest to be paged.
func (a *Archiver) channelGap(ev tg.ChannelGap) error {
	n := a.names(ev.Peers)
	chat, ok, err := a.chatFor(ev.Channel, n)
	if err != nil || !ok {
		return err
	}
	_, last, _ := chat.Bounds()
	before := ev.TopMessage + 1
	for _, m := range ev.Messages {
		before = max(before, m.ID+1)
	}
	if _, err := a.put(chat, ev.Messages, n, fromGap); err != nil {
		return err
	}
	a.hist.addGap(chat.Peer(), before, int(last))
	return nil
}
