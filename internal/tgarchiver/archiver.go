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
//   - the Screener, marking a chat read and blocking, each only when the
//     owner asks (screen.go);
//   - deleting a chat, here and on Telegram when the owner asks, and here
//     when Telegram says it was deleted on another device (deletechat.go);
//   - status.json for `tgcli doctor` (status.go);
//   - what `tgcli watch` prints (watch.go).
//
// Every write is safe to repeat: internal/tg delivers a batch of events
// again when a handler fails or the process dies.
//
// Never done here: marking anything read because it was saved (MarkRead is
// the owner's own command), and fetching self-destructing media (internal/tg
// refuses both as well).
package tgarchiver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/draft"
	"github.com/ferdousbhai/messages-for-omarchy/internal/screen"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tg"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
)

// Conn is what the archiver asks of the account's connection; *tg.Client
// is one.
type Conn interface {
	Self() (tg.Self, bool)
	Peer(id tg.PeerID) (tg.Peer, bool)
	// Dialogs lists the chat list; complete says it was all of it.
	Dialogs(ctx context.Context, yield func(tg.Dialog) error) (complete bool, err error)
	History(ctx context.Context, peer tg.PeerID, beforeID, limit int) (tg.Page, error)
	Messages(ctx context.Context, peer tg.PeerID, ids []int) (tg.Found, error)
	DownloadFile(ctx context.Context, ref tg.FileRef, path string) error
	// HasDialog: whether Telegram still has the chat on the list.
	HasDialog(ctx context.Context, chat tg.PeerID) (bool, error)
	// Asked for by the owner, never done because something was saved. A
	// maxID of 0 reads nothing and only takes the mark away.
	MarkRead(ctx context.Context, peer tg.PeerID, maxID int, unmark bool) error
	Block(ctx context.Context, user tg.PeerID) error
	SetArchived(ctx context.Context, chat tg.PeerID, archived bool) error
	DeleteChat(ctx context.Context, chat tg.PeerID) (left bool, err error)
	ReportSpam(ctx context.Context, chat tg.PeerID) (reported bool, err error)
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

	// PagePause is the rest between two pages of history (default 1s).
	PagePause time.Duration
	// FlushEvery is how long a change to a saved message (its file having
	// arrived, a reaction, an edit) may wait to be written with the others
	// of its chat (default 3s; longer by itself for a large chat).
	FlushEvery time.Duration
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

	hist     *history
	media    *mediaQueue
	cache    *mediaCache
	unread   *unread
	screen   *screen.List // chats waiting for a yes or a no, and the refused ones
	drafts   *draft.Store // the chats' drafts, as Telegram has them and with a file here
	migrated *migrations  // the basic groups that became a supergroup
	status   *statusTracker
	watch    *watch.Hub
	changes  *changes                      // changes to saved messages not yet in result.json (mu)
	expiry   *expiries                     // messages with an auto-delete timer
	flight   *flight                       // the history being fetched right now, if any (mu)
	made     map[tgexport.PeerID]time.Time // when each chat was made in this run (mu)

	added        atomic.Int64 // messages saved that were not there before
	lastActivity atomic.Int64 // unix nanoseconds

	skipped sync.Map // tg.PeerID → true: a chat left out, said once

	tombs     tombstones // the chats deleted in this run (deletechat.go)
	redrafted draftTimes // when each chat's draft changed in this run (drafts.go)
	suspected suspects   // chats Telegram may no longer have, for Work to ask about

	stop     context.CancelFunc
	reporter sync.WaitGroup
	barWake  chan struct{}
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
	if opts.FlushEvery <= 0 {
		opts.FlushEvery = 3 * time.Second
	}
	a := &Archiver{opts: opts, store: opts.Store, conn: opts.Conn, logf: opts.Logf, watch: watch.NewHub(), barWake: make(chan struct{}, 1)}
	a.hist = loadHistory(a.metaPath("history.json"), a.tmpDir(), a.logf)
	var err error
	if a.unread, err = loadUnread(a.metaPath("unread.json"), a.tmpDir()); err != nil {
		return nil, err
	}
	a.unread.onChange = a.notifyBar
	a.screen = OpenScreener(a.store.Root())
	a.drafts = OpenDrafts(a.store.Root())
	a.migrated = loadMigrations(a.metaPath("migrated.json"), a.tmpDir(), a.logf)
	a.status = newStatusTracker(a.store.Root())
	if a.expiry, err = loadExpiries(a.metaPath("expiring.json"), a.tmpDir(), a.logf); err != nil {
		return nil, err
	}
	if a.changes, err = loadChanges(a.metaPath("changes.jsonl"), a.tmpDir(), a.store.Location(), a.logf); err != nil {
		return nil, err
	}
	a.cache = loadMediaCache(a.metaPath("media-cache.jsonl"), a.tmpDir(), a.logf)
	if a.media, err = newMediaQueue(a); err != nil {
		return nil, err
	}
	a.cleanPartFiles()
	// What each chat holds now, before any event of this run is saved: the
	// comparison with the chat list pages from there (see Reconcile).
	a.hist.snapshot(a.store)
	// What a stopped run had not written yet, and what went out of time
	// while nothing ran.
	a.Flush()
	a.expire()
	a.touch()
	return a, nil
}

// Notify returns a channel signaled whenever the account's bar-visible state
// (connection, unread chats, or incoming messages) changes.
func (a *Archiver) Notify() <-chan struct{} { return a.barWake }

func (a *Archiver) notifyBar() {
	select {
	case a.barWake <- struct{}{}:
	default:
	}
}

// cleanPartFiles removes what a download or copy that was killed left in
// the chats' folders: this tool's own temporary files (".<name>.<random>.part"),
// in the media folders of this account's chats, and nothing else.
func (a *Archiver) cleanPartFiles() {
	for _, info := range a.store.Chats() {
		for _, folder := range tgexport.MediaFolders {
			dir := filepath.Join(a.store.Root(), info.Folder, folder)
			entries, err := os.ReadDir(dir)
			if err != nil {
				continue
			}
			for _, e := range entries {
				if name := e.Name(); e.Type().IsRegular() && strings.HasPrefix(name, ".") && strings.HasSuffix(name, ".part") {
					os.Remove(filepath.Join(dir, name))
				}
			}
		}
	}
}

func (a *Archiver) metaPath(name string) string { return filepath.Join(a.store.Root(), metaDir, name) }
func (a *Archiver) tmpDir() string              { return a.metaPath("tmp") }

// metaDir is tgexport's bookkeeping folder, which this package's files
// share.
const metaDir = ".tgcli"

// Start begins reporting status.json, writing batched changes and removing
// messages whose time is up; Close ends it.
func (a *Archiver) Start(ctx context.Context) {
	ctx, a.stop = context.WithCancel(ctx)
	a.reporter.Go(func() { a.reportStatus(ctx) })
	a.reporter.Go(func() { a.keepCurrent(ctx) })
}

// keepCurrent writes the changes that have waited long enough, and removes
// messages whose auto-delete time is up, until ctx is done.
func (a *Archiver) keepCurrent(ctx context.Context) {
	flush := time.NewTicker(max(a.opts.FlushEvery/3, time.Millisecond))
	defer flush.Stop()
	expire := time.NewTicker(expireEvery)
	defer expire.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-flush.C:
			a.flush(time.Now()) // the changes that have waited their time
		case <-expire.C:
			a.expire()
		}
	}
}

// Close writes what is kept in memory and ends every `watch`.
func (a *Archiver) Close() {
	if a.stop != nil {
		a.stop()
		a.reporter.Wait()
	}
	a.expire()
	a.Flush()
	a.watch.Close()
	a.hist.save()
	a.unread.save()
	a.media.commit() // if a write of the queue failed before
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
	return !optional(chatType) || a.opts.IncludeChannels
}

// optional reports whether a chat is of the kinds saved only when asked
// for: public groups and broadcast channels.
func optional(chatType string) bool {
	switch chatType {
	case tgexport.ChatPublicSupergroup, tgexport.ChatPrivateChannel, tgexport.ChatPublicChannel:
		return true
	}
	return false
}

// saved reports whether the chat has a folder that is still being kept
// current: a channel's or public group's, once they are turned off again,
// is left as it is.
func (a *Archiver) saved(peer tgexport.PeerID) bool {
	info, ok := a.store.Info(peer)
	return ok && a.included(info.Type)
}

// chatMade returns the folder of the chat with this peer, making it on
// first use, and whether it was made just now: the chat is new to the
// folders. ok is false for a chat that is not saved, and for one gone says
// is not to be made (see ensure).
func (a *Archiver) chatMade(id tg.PeerID, n names, gone func(tgexport.PeerID) bool) (c *tgexport.Chat, made, ok bool, err error) {
	p, known := n.get(id)
	if !known {
		if id.Type == tg.PeerChannel {
			// Nothing says whether it is a channel that is left out: the
			// chat list on the next start does, and pages what was missed.
			if _, said := a.skipped.LoadOrStore(id, true); !said {
				a.logf("%s is not saved yet: Telegram has not said what it is", id)
			}
			return nil, false, false, nil
		}
		p = tg.Peer{PeerID: id}
	}
	return a.ensure(p, gone)
}

// ensure is the folder of the chat with p, made if it is not there; ok is
// false for a chat that is not saved, and for one gone says is not to be
// made: a chat deleted here, that what is being saved is older than. gone
// is asked under the lock a delete takes (forget), together with the
// making, so a delete that comes in between is never undone.
func (a *Archiver) ensure(p tg.Peer, gone func(tgexport.PeerID) bool) (c *tgexport.Chat, made, ok bool, err error) {
	typ := chatType(p, a.selfID())
	if !a.included(typ) {
		return nil, false, false, nil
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
	a.mu.Lock()
	defer a.mu.Unlock()
	if gone != nil && gone(StorePeer(p.PeerID)) {
		return nil, false, false, nil
	}
	c, made, err = a.store.EnsureChat(StorePeer(p.PeerID), typ, name, suffix)
	if err != nil {
		return nil, false, false, fmt.Errorf("chat %s: %w", p.PeerID, err)
	}
	if made {
		if a.made == nil {
			a.made = map[tgexport.PeerID]time.Time{}
		}
		a.made[c.Peer()] = time.Now()
	}
	return c, made, true, nil
}

// madeSince reports whether the chat was made in this run at or after t
// (mu held): a chat list read from before then may not have it yet.
func (a *Archiver) madeSince(peer tgexport.PeerID, t time.Time) bool {
	at, ok := a.made[peer]
	return ok && !at.Before(t)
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
	case tg.MessagesUnavailable:
		return a.unavailableBelow(ev)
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
		if ev.Peer.Left && ev.Peer.Type != tg.PeerUser {
			a.suspect(StorePeer(ev.Peer.PeerID), leftIt)
		}
	case tg.DraftChanged:
		a.redrafted.touch(StorePeer(ev.Peer))
		a.draftSeen(ev.Peer, ev.Text, ev.ReplyTo, ev.Date, time.Now(), nil)
	case tg.ConnectionState:
		a.connection(ev)
	case tg.ChannelGap:
		return a.channelGap(ev)
	case tg.AccountGap:
		a.logf("Telegram could not replay what was missed; comparing every chat with its history")
		a.accountGap()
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
	mine  bool   // sent or done by this account: out, or a service message of its own
	// set by put
	existed bool
	kept    bool      // what is saved was left as it is
	changed bool      // its text or edit time differs from what was saved
	edited  time.Time // when it says it was edited
	drop    []string  // files the message no longer has
}

// save writes one message into its chat.
func (a *Archiver) save(m tg.Message, n names, from origin) error {
	chat, made, ok, err := a.chatMade(m.Peer, n, func(tgexport.PeerID) bool { return a.echo(&m) })
	if err != nil || !ok {
		return err
	}
	if made && (from == fromLive || from == fromEdit) && a.hist.hasBegun() {
		// Before the message is saved: the chat never counts as unread
		// first, and a save that fails does not lose that it waits. An
		// edit that makes the folder is decided too: no comparison with
		// the chat list will, the folder being there by then.
		p, _ := n.get(m.Peer)
		a.decideNew(chat.Peer(), p, &m)
	}
	_, err = a.put(chat, []tg.Message{m}, n, from)
	return err
}

// mine reports whether this account sent the message, or did what a
// service message tells of (joined a group, made one).
func (a *Archiver) mine(m *tg.Message) bool {
	return m.Out || m.From == tg.PeerID{Type: tg.PeerUser, ID: a.selfID()}
}

// Record saves a message this account just sent. The connection reports it
// as a new message too when updates are being followed; saving it twice
// changes nothing.
func (a *Archiver) Record(m tg.Message) error {
	return a.save(m, a.names(nil), fromLive)
}

// RecordEdit saves an edit this account just made and flushes it to
// result.json so a reader sees the new text immediately.
func (a *Archiver) RecordEdit(m tg.Message) error {
	if err := a.save(m, a.names(nil), fromEdit); err != nil {
		return err
	}
	a.Flush()
	return nil
}

// Message returns a saved message as it is now (including any waiting
// changes not yet flushed to result.json) alongside its chat info.
func (a *Archiver) Message(peer tgexport.PeerID, id int64) (*tgexport.Message, tgexport.ChatInfo, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	info, ok := a.store.Info(peer)
	if !ok {
		return nil, tgexport.ChatInfo{}, tgexport.ErrNotFound
	}
	chat, err := a.store.Chat(peer)
	if err != nil {
		return nil, tgexport.ChatInfo{}, err
	}
	m, _, err := a.current(chat, id)
	if err != nil {
		return nil, tgexport.ChatInfo{}, err
	}
	return m, info, nil
}

// put saves messages of one chat. New ones are written at once, in their
// place by id; a known one that changed is written with the chat's other
// waiting changes (see changes.go). It returns how many were new.
func (a *Archiver) put(chat *tgexport.Chat, msgs []tg.Message, n names, from origin) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	defer a.media.commit()
	loc := a.store.Location()
	peer := chat.Peer()
	_, last, _ := chat.Bounds()
	now := clockNow()
	var (
		items   []*item
		fresh   []*tgexport.Message // not saved before
		altered []*item             // saved, and different now
		noted   bool
	)
	for i := range msgs {
		m := &msgs[i]
		id := int64(m.ID)
		a.noteMigration(m)
		// Gone for good: deleted while this page was on its way, or out of
		// its auto-delete time. It does not come back.
		if from == fromHistory && a.flight.gone(peer, id) || a.expiry.gone(peer, id) {
			continue
		}
		it := a.convert(m, n)
		it.edited, it.mine = m.EditDate, a.mine(m)
		old, raw, err := a.current(chat, id)
		switch {
		case err == nil:
			it.existed = true
		case !errors.Is(err, tgexport.ErrNotFound):
			return 0, err
		}
		if m.TTLPeriod > 0 {
			at := m.Date.Add(time.Duration(m.TTLPeriod) * time.Second)
			if !at.After(now) && !it.existed {
				a.expiry.drop(peer, id, now)
				noted = true
				continue
			}
			noted = a.expiry.note(peer, id, at.Unix()) || noted
		}
		items = append(items, it)
		if from != fromEdit && old != nil {
			// A message that is saved, seen again: the same new message
			// (a batch delivered twice, a sent message also reported), or
			// in a page of history that overlaps what is saved. What is
			// saved stays as saved, the names known then included; only a
			// file lost from the queue is asked for again.
			it.kept = true
			if it.fetch != nil && awaitsFile(old, it.em) {
				a.media.sync(peer, id, it.fetch)
			}
			// But an edit that was missed is taken from history: the text
			// alone, when Telegram's edit is newer than the saved one.
			if from != fromLive && it.em.Edited.After(old.Edited) {
				old.Text, old.Edited, old.RichMessage = it.em.Text, it.em.Edited, nil
				if err := a.hold(chat, old, nil); err != nil {
					return 0, err
				}
			}
			continue
		}
		if err := a.mergeMedia(chat, old, it); err != nil {
			return 0, err
		}
		if old != nil {
			if it.em.Date.IsZero() {
				it.em.Date = old.Date
			}
			it.changed = old.PlainText() != it.em.PlainText() || !old.Edited.Equal(it.em.Edited)
		}
		switch {
		case !it.existed:
			fresh = append(fresh, it.em)
		case !bytes.Equal(raw, it.em.Encode(loc)):
			altered = append(altered, it)
		}
	}
	if noted {
		// Before the message is: stopped in between, a time is recorded
		// for a message that is not there, never a message without its time.
		a.expiry.flush()
	}
	slices.SortFunc(fresh, func(x, y *tgexport.Message) int { return int(x.ID - y.ID) })
	switch {
	case len(fresh) == 0:
	case fresh[0].ID > last:
		// The usual case: newer than all the chat holds, added at its end.
		if _, err := chat.Change(fresh, nil); err != nil {
			return 0, err
		}
		a.touch()
	default:
		// Older messages rewrite the file: what was waiting goes with them.
		if err := a.flushChat(chat, fresh, nil); err != nil {
			return 0, err
		}
		a.touch()
	}
	for _, it := range altered {
		var after []func()
		if from == fromEdit && it.changed {
			em, at := it.em, it.edited
			after = append(after, func() { a.notifyChange(chat, em, "edit", at) })
		}
		if err := a.hold(chat, it.em, it.drop, after...); err != nil {
			return 0, err
		}
	}
	added, wrote := 0, false
	for _, it := range items {
		if !it.kept {
			a.media.sync(peer, it.em.ID, it.fetch)
		}
		if !it.existed {
			added++
			wrote = wrote || it.mine
		}
		if from == fromLive || from == fromGap {
			if !it.out {
				a.unread.incoming(peer, int(it.em.ID), it.em.Date)
			}
			if !it.existed {
				a.notifyNew(chat, it.em, it.fetch != nil)
			}
		}
	}
	if wrote {
		// Writing in a chat, on any device, lets it in. What history brings
		// says so only of a chat that waits: one refused stays refused.
		a.answered(peer, from == fromLive || from == fromGap)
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
	// Reuse a file already on disk in this chat for the same Telegram media ID,
	// matching Telegram Desktop's _fileCache.
	if it.fetch != nil && it.fetch.FileID != 0 {
		if rel, ok := a.cache.get(chat, it.fetch.Photo, it.fetch.FileID); ok {
			setPath(em, rel)
			it.fetch = nil
		}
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

// dropFile deletes a file messages in ignore no longer have, unless another
// message of the chat (on disk or awaiting flush) points to it too.
func (a *Archiver) dropFile(chat *tgexport.Chat, rel string, ignore ...int64) {
	if isFile(rel) && !chat.ReferencedByOthers(rel, ignore...) && !a.changes.referencesOther(chat.Peer(), rel, ignore...) {
		a.removeFile(chat, rel)
		a.cache.evictPath(chat.Peer(), rel)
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
	ids := make([]int64, len(ev.IDs))
	for i, id := range ev.IDs {
		ids[i] = int64(id)
	}
	if ev.ChannelID != 0 {
		peer := tgexport.ChannelPeer(ev.ChannelID)
		a.inFlight(func(f *flight) { f.delete(peer, ids) })
		if !a.saved(peer) {
			return nil
		}
		chat, err := a.store.Chat(peer)
		if err != nil {
			return err
		}
		return a.removeTold(chat, ids)
	}
	// Private chats and basic groups share one sequence of ids, and
	// Telegram does not say which chat a deleted one was in. One that is
	// in a page of history on its way is in no chat yet.
	a.inFlight(func(f *flight) { f.delete("", ids) })
	byChat := map[tgexport.PeerID][]int64{}
	for _, id := range ids {
		if peer, ok := a.store.FindMessage(id); ok && a.saved(peer) {
			byChat[peer] = append(byChat[peer], id)
		}
	}
	for peer, ids := range byChat {
		chat, err := a.store.Chat(peer)
		if err != nil {
			return err
		}
		if err := a.removeTold(chat, ids); err != nil {
			return err
		}
	}
	return nil
}

// removeTold removes messages Telegram's own delete events name. A chat
// they leave with nothing may have been deleted on another device: Work
// asks Telegram (see deletechat.go).
func (a *Archiver) removeTold(chat *tgexport.Chat, ids []int64) error {
	had := chat.Len()
	if err := a.remove(chat, ids); err != nil {
		return err
	}
	if had > 0 && chat.Len() == 0 {
		a.suspect(chat.Peer(), emptied)
	}
	return nil
}

// unavailableBelow removes a channel's messages up to an id: Telegram says
// they are no longer there for the account.
func (a *Archiver) unavailableBelow(ev tg.MessagesUnavailable) error {
	peer := StorePeer(ev.Channel)
	a.inFlight(func(f *flight) { f.deleteUpTo(peer, int64(ev.AvailableMinID)) })
	if !a.saved(peer) {
		return nil
	}
	chat, err := a.store.Chat(peer)
	if err != nil {
		return err
	}
	for {
		ids := chat.IDsBelow(int64(ev.AvailableMinID)+1, 1000)
		if len(ids) == 0 {
			return nil
		}
		if err := a.removeTold(chat, ids); err != nil {
			return err
		}
	}
}

// remove takes messages out of a chat, their files first: stopped in
// between, the message is still there to be removed when the delete is
// delivered again. A file another message points to as well stays.
func (a *Archiver) remove(chat *tgexport.Chat, ids []int64) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	defer a.media.commit()
	now := clockNow()
	if a.flight != nil {
		a.flight.delete(chat.Peer(), ids) // and no page on its way brings them back
	}
	var gone []*tgexport.Message
	for _, id := range ids {
		// A download under way finds its message gone and removes its file.
		a.media.forget(chat.Peer(), id)
		m, _, err := a.current(chat, id)
		if err != nil || m == nil {
			continue // not there, or unreadable: removed below all the same
		}
		for _, rel := range files(m) {
			a.dropFile(chat, rel, ids...)
		}
		gone = append(gone, m)
	}
	if err := a.flushChat(chat, nil, ids); err != nil {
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
	m, raw, err := a.current(chat, int64(ev.MessageID))
	if errors.Is(err, tgexport.ErrNotFound) {
		return nil // not saved (yet): history brings it with its reactions
	}
	if err != nil {
		return err
	}
	if m == nil {
		a.logf("%s: message %d cannot be read and is not changed", filepath.Base(chat.Dir()), ev.MessageID)
		return nil
	}
	m.Reactions = convertReactions(ev.Reactions, a.names(ev.Peers))
	if bytes.Equal(raw, m.Encode(a.store.Location())) {
		return nil
	}
	return a.hold(chat, m, nil, func() { a.notifyChange(chat, m, "react", time.Now()) })
}

// RecordReactions saves a message's reactions as Telegram answered a
// reaction of this account's with them, at once.
func (a *Archiver) RecordReactions(ev tg.ReactionsChanged) error {
	if err := a.reactions(ev); err != nil {
		return err
	}
	a.Flush()
	return nil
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
// and leaves the rest to be paged. Telegram tells of such a gap once, so
// what is to be done about it is recorded before anything else: the
// stretch to page, and that the messages saved before may be gone.
func (a *Archiver) channelGap(ev tg.ChannelGap) error {
	// Not of a chat deleted here: the chat list says if it is back.
	n := a.names(ev.Peers)
	chat, made, ok, err := a.chatMade(ev.Channel, n, a.deletedHere)
	if err != nil || !ok {
		return err
	}
	if made && a.hist.hasBegun() {
		// As a new message would be, by the newest Telegram sent: the chat
		// list finds the folder there and decides nothing.
		var newest *tg.Message
		for i := range ev.Messages {
			if m := &ev.Messages[i]; newest == nil || m.ID > newest.ID {
				newest = m
			}
		}
		p, _ := n.get(ev.Channel)
		a.decideNew(chat.Peer(), p, newest)
	}
	_, last, _ := chat.Bounds()
	before := ev.TopMessage + 1
	for _, m := range ev.Messages {
		before = max(before, m.ID+1)
	}
	a.hist.addGap(chat.Peer(), before, int(last))
	a.recheckRecent(chat)
	_, err = a.put(chat, ev.Messages, n, fromGap)
	return err
}

// accountGap prepares for the comparison with the chat list after updates
// were lost: what each chat holds now is where its missing stretch begins
// (a live message saved before the comparison gets to its chat must not
// hide it), and every message of the chats that share the account's ids
// may have been deleted meanwhile.
func (a *Archiver) accountGap() {
	a.hist.snapshot(a.store)
	for _, info := range a.store.Chats() {
		if info.Peer.OwnSequence() || !a.included(info.Type) {
			continue // a channel has its own gaps, told one by one
		}
		if chat, err := a.store.Chat(info.Peer); err == nil {
			a.recheckRecent(chat)
		}
	}
	a.hist.wantReconcile()
}
