package tgarchiver

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ferdousbhai/messages-for-omarchy/internal/screen"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tg"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
)

// The Screener (internal/screen): a chat that someone you don't know begins
// waits for a yes or a no, kept in .tgcli/screener.json. It is saved like any
// other chat and only left out of what is unread.
//
// Someone you know is one of your Telegram contacts, or in a chat Telegram
// already had when the account was linked: what the first comparison with
// the chat list brings, and what history brings, is never screened, so
// linking an account screens nobody. A group or channel you are added to
// waits too. Writing in a chat, on any of your devices, lets it in.
//
// A chat is put before the Screener when it is new to the folders and its
// first message is someone else's: as it arrives (save), or, for one that
// began while nothing ran, when the chat list shows it (listedNew). Which of
// the two sees such a chat first depends on what Telegram answers first at a
// start, so both decide the same way.

// OpenScreener is the Screener of the account folder root: the sync's, and
// the commands' that read or change it beside a sync.
func OpenScreener(root string) *screen.List { return screen.Open(filepath.Join(root, metaDir)) }

// Screener is the account's Screener.
func (a *Archiver) Screener() *screen.List { return a.screen }

// Telegram's own account, which sends login codes and service notices.
const telegramUser = 777000

// known reports whether the chat with p is with someone the account knows
// without having written to them: a contact, the account itself, Telegram,
// or a bot (which can write only to someone who started it or let it). A
// group or channel is nobody: what matters there is who brought you in.
func (a *Archiver) known(p tg.Peer) bool {
	if p.Type != tg.PeerUser {
		return false
	}
	switch p.ID {
	case a.selfID(), telegramUser, repliesUser, verificationUser:
		return true
	}
	return p.Contact || p.Kind == tg.KindBot
}

// arrived notes that someone else began the chat with p, which is new to
// the folders.
func (a *Archiver) arrived(peer tgexport.PeerID, p tg.Peer) {
	if p.IsZero() {
		// Telegram sent no record of them: nobody the account knows.
		p.PeerID, _ = TGPeer(peer)
	}
	if a.known(p) {
		return
	}
	if err := a.screen.Arrived(string(peer)); err != nil {
		a.logf("warning: screener: %v", err)
	}
}

// listedNew looks at a chat the chat list brought that is new to the
// folders, after the first comparison: it began while nothing ran.
func (a *Archiver) listedNew(peer tgexport.PeerID, d tg.Dialog) {
	a.decideNew(peer, d.Peer, d.Last)
}

// decideNew puts a chat that is new to the folders before the Screener,
// last being its newest message as far as is known: it waits if that is
// someone else's. A supergroup that was a saved basic group is that group,
// and is decided as it was.
func (a *Archiver) decideNew(peer tgexport.PeerID, p tg.Peer, last *tg.Message) {
	if last == nil || a.mine(last) {
		return
	}
	a.noteMigration(last)
	if old, ok := a.migrated.of(peer); ok {
		if _, saved := a.store.Info(old); saved {
			if state := a.screen.State(string(old)); state != screen.In {
				if err := a.screen.Set(string(peer), state); err != nil {
					a.logf("warning: screener: %v", err)
				}
			}
			return
		}
	}
	info, _ := a.store.Info(peer)
	if !a.mayScreen(info.Type) {
		return
	}
	a.arrived(peer, p)
}

// mayScreen reports whether a new chat of this type may wait. Public groups
// and channels wait only once this run compared the chat list: turning them
// on brings every one of them, by the chat list or by a post that arrives
// before it is read, and none of those is new on Telegram.
func (a *Archiver) mayScreen(chatType string) bool {
	switch chatType {
	case tgexport.ChatPublicSupergroup, tgexport.ChatPrivateChannel, tgexport.ChatPublicChannel:
		return a.hist.listedNow()
	}
	return true
}

// answered notes that you wrote in the chat. live is a message as it was
// sent, which is a yes also to a chat refused before; one that history
// brought was written before any no, and only ends a wait.
func (a *Archiver) answered(peer tgexport.PeerID, live bool) {
	if !live && a.screen.State(string(peer)) != screen.Waiting {
		return
	}
	if err := a.screen.Answered(string(peer)); err != nil {
		a.logf("warning: screener: %v", err)
	}
}

// let reports whether the chat is in: neither waiting nor refused.
func (a *Archiver) let(peer tgexport.PeerID) bool {
	return a.screen.State(string(peer)) == screen.In
}

// Named is a chat by its ID and name, and when it was last written to (unix
// seconds; 0 when that isn't known).
type Named struct {
	ID   string
	Name string
	At   int64
}

// NewestMessage is what the chat's newest message says now, for the bar,
// which shows the start of it for an unread chat. Nothing is asked of
// Telegram for it.
func (a *Archiver) NewestMessage(id string) (watch.Message, bool) {
	peer := tgexport.PeerID(id)
	if _, ok := a.store.Info(peer); !ok {
		return watch.Message{}, false
	}
	chat, err := a.store.Chat(peer)
	if err != nil {
		return watch.Message{}, false
	}
	return LastMessage(a.store, a.selfID(), chat)
}

func (a *Archiver) named(peers []tgexport.PeerID) []Named {
	out := make([]Named, 0, len(peers))
	for _, peer := range peers {
		info, ok := a.store.Info(peer)
		if !ok {
			continue
		}
		at := a.unread.last(peer)
		if at == 0 {
			// Nothing told when: its file was last written then.
			if st, err := os.Stat(filepath.Join(a.store.Root(), info.Folder, tgexport.ResultFile)); err == nil {
				at = st.ModTime().Unix()
			}
		}
		out = append(out, Named{ID: string(peer), Name: info.Name, At: at})
	}
	return out
}

// WaitingChats is the chats waiting in the Screener by name, the one
// written to last first: for the bar, which shows who wrote and nothing of
// what.
func (a *Archiver) WaitingChats() []Named {
	ids := a.screen.Waiting()
	peers := make([]tgexport.PeerID, len(ids))
	for i, id := range ids {
		peers[i] = tgexport.PeerID(id)
	}
	slices.SortStableFunc(peers, func(x, y tgexport.PeerID) int {
		if lx, ly := a.unread.last(x), a.unread.last(y); lx != ly {
			if lx > ly {
				return -1
			}
			return 1
		}
		return strings.Compare(string(x), string(y))
	})
	return a.named(peers)
}

// markReadMost is how many of a chat's newest messages MarkRead counts at
// most. Telegram is told of all of them whatever their number.
const markReadMost = 200

// ErrUnknownChat is MarkRead's and Block's answer for a chat that isn't
// saved.
var ErrUnknownChat = errors.New("no such chat")

// MarkRead tells Telegram you have read the chat, as opening it in an app
// does: the others see their messages read, your other devices stop showing
// it unread, and it stops being unread here. It reads up to the newest
// message that is saved, so nothing that arrives meanwhile is marked unseen,
// and returns how many messages of others that is since Telegram last knew
// the chat read (markReadMost at most).
//
// This is the owner's command. Nothing else here marks anything read.
func (a *Archiver) MarkRead(ctx context.Context, peer tgexport.PeerID) (int, error) {
	id, ok := TGPeer(peer)
	if _, saved := a.store.Info(peer); !ok || !saved {
		return 0, ErrUnknownChat
	}
	chat, err := a.store.Chat(peer)
	if err != nil {
		return 0, err
	}
	readMax, marked := a.unread.readState(peer)
	_, newest, ok := chat.Bounds()
	if !ok {
		// Nothing is saved, so nothing was read; but a manual "mark as
		// unread" is taken away, as the command promises.
		if !marked {
			return 0, nil
		}
		if err := a.conn.MarkRead(ctx, id, 0, true); err != nil {
			return 0, err
		}
		a.unread.mark(peer, false)
		return 0, nil
	}
	n := 0
	for _, mid := range chat.IDsBelow(newest+1, markReadMost) {
		if mid <= int64(readMax) {
			break
		}
		m, err := chat.Message(mid)
		if err != nil {
			continue
		}
		if a.fromSelf(m) {
			break // what came before your own message you have seen
		}
		n++
	}
	if err := a.conn.MarkRead(ctx, id, int(newest), marked); err != nil {
		return 0, err
	}
	a.unread.read(peer, int(newest), 0)
	return n, nil
}

// fromSelf reports whether a saved message is the account's own.
func (a *Archiver) fromSelf(m *tgexport.Message) bool {
	from := m.From
	if from == nil {
		from = m.Actor
	}
	return from != nil && from.ID == string(tgexport.UserPeer(a.selfID()))
}

// Block has Telegram block the person a private chat is with. A group or
// channel has nobody to block.
func (a *Archiver) Block(ctx context.Context, peer tgexport.PeerID) error {
	id, ok := TGPeer(peer)
	if _, saved := a.store.Info(peer); !ok || !saved {
		return ErrUnknownChat
	}
	switch {
	case id.Type != tg.PeerUser:
		return errors.New("a group or channel can't be blocked on Telegram; `screener refuse` hides it here")
	case id.ID == a.selfID():
		return errors.New("Saved Messages is your own chat and can't be blocked")
	}
	return a.conn.Block(ctx, id)
}

// SetArchived moves the chat into Telegram's archive, or out of it: on the
// phone and every other device, as archiving it there does. Nothing in the
// chat's folder changes; an archived chat stops counting as unread here, as
// one archived in an app does.
func (a *Archiver) SetArchived(ctx context.Context, peer tgexport.PeerID, archived bool) error {
	id, ok := TGPeer(peer)
	if _, saved := a.store.Info(peer); !ok || !saved {
		return ErrUnknownChat
	}
	if err := a.conn.SetArchived(ctx, id, archived); err != nil {
		return err
	}
	a.unread.archive(peer, archived)
	return nil
}
