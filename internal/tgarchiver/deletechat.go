package tgarchiver

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/screen"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tg"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
)

// Deleting a chat (AGENTS.md, "Deleting a chat and reporting spam"): the
// owner's `delete-chat` and `report-spam` delete it on Telegram for every
// device and then here; a chat deleted on another device is deleted here
// too, on Telegram's word alone:
//
//   - its own delete events leave a saved chat with nothing, and Telegram,
//     asked about that chat, answers that it has no such dialog any more
//     (a chat cleared but kept, as "Clear history" does, is still one);
//   - Telegram says the account left a group or channel that was on its
//     chat list (left, not removed or banned, which say "forbidden"), and
//     answers that it has no such dialog, or a complete chat list no
//     longer has it;
//   - a complete chat list, read without error, does not have a saved chat
//     that holds no message (see Reconcile).
//
// A chat is never removed because something is missing: a chat with saved
// messages that the list leaves out (an upgraded group, a list cut short)
// stays, and so does one Telegram will not answer about. Saved Messages is
// never removed.
//
// Deleted, a chat leaves nothing here: its folder, what is unread of it,
// its Screener entry, its draft, the files it waited for, its history's
// bookkeeping; `watch` says "gone" of it. What Telegram says of it after
// (its own echo of the delete) makes nothing again; a later message begins
// it anew.

// tombstone is a chat deleted in this run.
type tombstone struct {
	at  time.Time // when
	top int64     // its newest saved message id then
}

// tombstones are the chats deleted in this run.
type tombstones struct {
	mu    sync.Mutex
	chats map[tgexport.PeerID]tombstone
}

func (t *tombstones) put(peer tgexport.PeerID, top int64, at time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.chats == nil {
		t.chats = map[tgexport.PeerID]tombstone{}
	}
	t.chats[peer] = tombstone{at: at, top: top}
}

func (t *tombstones) get(peer tgexport.PeerID) (tombstone, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	s, ok := t.chats[peer]
	return s, ok
}

// echo reports whether m is Telegram still telling of a chat that is not
// saved (any more), which is not made for it: a message a chat deleted in
// this run held, delivered again or edited, or the account's own leaving
// of a group (which a delete-chat run without a sync leaves for the next
// sync to hear of).
func (a *Archiver) echo(m *tg.Message) bool {
	peer := StorePeer(m.Peer)
	if _, saved := a.store.Info(peer); saved {
		return false
	}
	if t, ok := a.tombs.get(peer); ok && int64(m.ID) <= t.top {
		return true
	}
	act := m.Action
	return act != nil && act.Kind == "chat_delete_user" && a.mine(m) && slices.Contains(act.UserIDs, a.selfID())
}

// deletedSince reports whether the chat was deleted in this run at or after
// t: a chat list read from before then may still have it.
func (a *Archiver) deletedSince(peer tgexport.PeerID, t time.Time) bool {
	s, ok := a.tombs.get(peer)
	return ok && !s.at.Before(t)
}

// deletedHere reports whether the chat was deleted in this run and not
// made again since.
func (a *Archiver) deletedHere(peer tgexport.PeerID) bool {
	_, deleted := a.tombs.get(peer)
	return deleted && !a.saved(peer)
}

// ErrOwnChat is the answer to deleting or reporting Saved Messages.
var ErrOwnChat = errors.New("Saved Messages is your own chat and can't be deleted or reported")

// deletable is the saved chat peer names, unless it is Saved Messages.
func (a *Archiver) deletable(peer tgexport.PeerID) (tg.PeerID, error) {
	id, ok := TGPeer(peer)
	info, saved := a.store.Info(peer)
	switch {
	case !ok || !saved:
		return tg.PeerID{}, ErrUnknownChat
	case info.Type == tgexport.ChatSavedMessages, id.Type == tg.PeerUser && id.ID == a.selfID():
		return tg.PeerID{}, ErrOwnChat
	}
	return id, nil
}

// DeleteChat deletes the chat on Telegram for every device of the account,
// as an app's "Delete chat" does (a group or channel is left; left says
// so), and then all of it here. There is no undo.
func (a *Archiver) DeleteChat(ctx context.Context, peer tgexport.PeerID) (left bool, err error) {
	id, err := a.deletable(peer)
	if err != nil {
		return false, err
	}
	return a.deleteChat(ctx, peer, id)
}

func (a *Archiver) deleteChat(ctx context.Context, peer tgexport.PeerID, id tg.PeerID) (left bool, err error) {
	if left, err = a.conn.DeleteChat(ctx, id); err != nil {
		return false, err
	}
	if _, err := a.forget(peer, "", nil); err != nil {
		return left, fmt.Errorf("deleted on Telegram, but not here: %w; run it again to finish", err)
	}
	return left, nil
}

// Spam is what ReportSpam did.
type Spam struct {
	Reported bool // Telegram took the report
	Blocked  bool // the person (or bot) of a one-to-one chat was blocked
	Left     bool // the group or channel was left
}

// ReportSpam tells Telegram the chat is spam (see tg.Client.ReportSpam),
// blocks the person or bot a one-to-one chat is with, and deletes the chat
// as DeleteChat does. A report Telegram did not take still blocks and
// deletes (Reported is false); one that could not be asked at all (no
// connection) does nothing.
func (a *Archiver) ReportSpam(ctx context.Context, peer tgexport.PeerID) (Spam, error) {
	id, err := a.deletable(peer)
	if err != nil {
		return Spam{}, err
	}
	var s Spam
	if s.Reported, err = a.conn.ReportSpam(ctx, id); err != nil {
		return Spam{}, err
	}
	if id.Type == tg.PeerUser {
		if err := a.conn.Block(ctx, id); err != nil {
			return s, err
		}
		s.Blocked = true
	}
	s.Left, err = a.deleteChat(ctx, peer, id)
	return s, err
}

// forget removes a chat from everything here: its folder first (see
// tgexport.Store.DeleteChat), then every record of it. keep, if given, is
// asked with the chat under the lock every write takes, and keeps it: what
// a chat deleted on another device is removed for must still hold then.
// why, if given, is logged. It reports whether the chat was removed.
func (a *Archiver) forget(peer tgexport.PeerID, why string, keep func(*tgexport.Chat) bool) (bool, error) {
	info, ok := a.store.Info(peer)
	if !ok {
		return false, nil
	}
	ref := filepath.Join(a.store.Root(), info.Folder, tgexport.ResultFile)
	a.mu.Lock()
	var top int64
	chat, err := a.store.Chat(peer)
	switch {
	case err == nil:
		_, top, _ = chat.Bounds()
		if keep != nil && keep(chat) {
			a.mu.Unlock()
			return false, nil
		}
	case keep != nil:
		a.mu.Unlock()
		return false, nil // not readable: nothing is known of it
	}
	if err := a.store.DeleteChat(peer); err != nil {
		a.mu.Unlock()
		return false, err
	}
	now := time.Now()
	a.tombs.put(peer, top, now)
	a.media.forgetChat(peer)
	a.media.commit()
	a.cache.forgetChat(peer)
	if cc, waiting := a.changes.chats[peer]; waiting {
		for id := range cc.msgs {
			a.watch.Release(mediaKey(peer, id)) // nobody waits for its file any more
		}
		if err := a.changes.written(peer, a.store.Location()); err != nil {
			a.logf("warning: %s: %v", a.changes.path, err)
		}
	}
	a.expiry.forgetChat(peer)
	a.expiry.flush()
	a.mu.Unlock()

	a.hist.forget(peer)
	a.unread.forget(peer)
	a.unread.save()
	if err := a.screen.Set(string(peer), screen.In); err != nil {
		a.logf("warning: screener: %v", err)
	}
	if _, err := a.drafts.Delete(string(peer)); err != nil {
		a.logf("warning: the draft of %s was not taken away: %v", info.Folder, err)
	}
	a.touch()
	a.watch.Send(watch.Gone(filepath.Base(a.store.Root()), string(peer), chatName(info), ref, now))
	if why != "" {
		a.logf("%s: %s; its folder is removed", info.Folder, why)
	}
	return true, nil
}

// removeStray removes a file a download put in a chat deleted meanwhile,
// and the folders it made for it if nothing else is in them.
func removeStray(chat *tgexport.Chat, rel string) {
	if !isFile(rel) || !filepath.IsLocal(filepath.FromSlash(rel)) {
		return
	}
	dir := chat.Dir()
	path := filepath.Join(dir, filepath.FromSlash(rel))
	os.Remove(path)
	for d := filepath.Dir(path); d != filepath.Dir(dir); d = filepath.Dir(d) {
		if os.Remove(d) != nil {
			return // not empty: something else is there
		}
	}
}

// Why a chat may be gone from Telegram, for Work to ask.
type vanish int

const (
	emptied vanish = iota + 1 // Telegram's deletes left nothing of it
	leftIt                    // Telegram says the account left it
)

func (v vanish) String() string {
	if v == leftIt {
		return "you left it on another device and Telegram no longer lists it"
	}
	return "it was deleted on Telegram"
}

// suspects are the chats Work asks Telegram about.
type suspects struct {
	mu    sync.Mutex
	chats map[tgexport.PeerID]vanish
	after time.Time // not asked before then: Telegram asked for a wait, or there was no connection
}

// again puts chats back to be asked about after wait.
func (s *suspects) again(chats map[tgexport.PeerID]vanish, wait time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.chats == nil {
		s.chats = map[tgexport.PeerID]vanish{}
	}
	for peer, why := range chats {
		if _, newer := s.chats[peer]; !newer {
			s.chats[peer] = why
		}
	}
	s.after = time.Now().Add(wait)
}

// suspect notes that Telegram said something of a saved chat that it does
// when the chat was deleted: Work asks whether it still has the chat. One
// left that was not on the chat list as last known (left long ago, kept
// here since) is not asked about.
func (a *Archiver) suspect(peer tgexport.PeerID, why vanish) {
	info, ok := a.store.Info(peer)
	if !ok || info.Type == tgexport.ChatSavedMessages || !a.included(info.Type) {
		return
	}
	if why == leftIt && !a.unread.listed()[peer] {
		return
	}
	a.suspected.mu.Lock()
	if a.suspected.chats == nil {
		a.suspected.chats = map[tgexport.PeerID]vanish{}
	}
	a.suspected.chats[peer] = why
	a.suspected.mu.Unlock()
	a.hist.poke()
}

// stillSo reports whether what made the chat a suspect still holds.
func (a *Archiver) stillSo(chat *tgexport.Chat, why vanish) bool {
	if why == leftIt {
		return a.left(chat.Peer())
	}
	return chat.Len() == 0
}

// left reports whether Telegram's record of a group or channel says the
// account left it.
func (a *Archiver) left(peer tgexport.PeerID) bool {
	id, ok := TGPeer(peer)
	if !ok || id.Type == tg.PeerUser {
		return false
	}
	p, ok := a.conn.Peer(id)
	return ok && p.Left
}

// askGone asks Telegram about each suspect, and removes the chats it no
// longer has. One it would not answer about stays; one it could not be
// asked about now (no connection, a wait) is asked again later.
func (a *Archiver) askGone(ctx context.Context) {
	a.suspected.mu.Lock()
	if time.Now().Before(a.suspected.after) {
		a.suspected.mu.Unlock()
		return
	}
	list := a.suspected.chats
	a.suspected.chats = nil
	a.suspected.mu.Unlock()
	for peer, why := range list {
		delete(list, peer)
		id, ok := TGPeer(peer)
		chat, err := a.store.Chat(peer)
		if !ok || err != nil || !a.stillSo(chat, why) {
			continue
		}
		has, err := a.conn.HasDialog(ctx, id)
		var flood *tg.FloodWaitError
		switch {
		case err != nil && (ctx.Err() != nil || errors.Is(err, tg.ErrNotConnected) || errors.As(err, &flood)):
			// It, and those not asked about yet, wait: what Telegram asked
			// for, or a moment for the connection.
			list[peer] = why
			wait := 10 * time.Second
			if flood != nil {
				wait = flood.Wait + time.Second
			}
			a.suspected.again(list, wait)
			return
		case err != nil:
			a.logf("%s: Telegram did not say whether it still has the chat (%v), so its folder is kept", filepath.Base(chat.Dir()), err)
		case !has:
			if _, err := a.forget(peer, why.String(), func(c *tgexport.Chat) bool { return !a.stillSo(c, why) }); err != nil {
				a.logf("%s: %s, but its folder could not be removed: %v", filepath.Base(chat.Dir()), why, err)
			}
		}
	}
}

// dropUnlisted removes the saved chats that the chat list, read whole,
// does not have, of those that hold no message (Telegram has no such chat
// for the account any more, and there is nothing of it here to keep) and
// of the groups and channels the account left that the list had before
// (was). Any other chat with messages stays, listed or not, and so does one
// made since the list began to be read (listing), which it may not have
// yet: a chat a first message makes is made before the message is saved.
func (a *Archiver) dropUnlisted(listed, was map[tgexport.PeerID]bool, listing time.Time) {
	for _, info := range a.store.Chats() {
		if listed[info.Peer] || !a.included(info.Type) || info.Type == tgexport.ChatSavedMessages {
			continue
		}
		why, gone := "Telegram's chat list no longer has it, and nothing of it is saved", func(c *tgexport.Chat) bool { return c.Len() == 0 }
		if was[info.Peer] && a.left(info.Peer) {
			why, gone = leftIt.String(), func(c *tgexport.Chat) bool { return a.left(c.Peer()) }
		}
		keep := func(c *tgexport.Chat) bool { return a.madeSince(c.Peer(), listing) || !gone(c) }
		if _, err := a.forget(info.Peer, why, keep); err != nil {
			a.logf("%s: %v", info.Folder, err)
		}
	}
}
