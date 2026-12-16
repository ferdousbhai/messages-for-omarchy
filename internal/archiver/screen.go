package archiver

import (
	"cmp"
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/internal/bar"
	"github.com/ferdousbhai/messages-for-omarchy/internal/draft"
	"github.com/ferdousbhai/messages-for-omarchy/internal/screen"

	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/types"
)

// The Screener (internal/screen): a chat that someone you don't know begins
// while the sync runs waits for a yes or a no, kept in .wacli/screener.json.
// It is saved like any other chat and only left out of what is unread.
//
// Someone you know is in your phone's address book, or in a chat the phone
// already had: what history brings is never screened, so linking an account
// screens nobody. A group you are added to waits too. Writing in a chat, on
// any of your devices, lets it in.

// OpenScreener is the Screener of the account folder root, for a command
// that reads or changes it beside the sync.
func OpenScreener(root string) *screen.List { return screen.Open(filepath.Join(root, ".wacli")) }

// OpenDrafts is the drafts of the account whose folder is root, for the
// `draft` command.
func OpenDrafts(root string) *draft.Store { return draft.Open(filepath.Join(root, ".wacli")) }

// Screener is the account's Screener, for the commands that change it.
func (a *Archiver) Screener() *screen.List { return a.screen }

// arrived notes the chat a live message from someone else just made.
func (a *Archiver) arrived(ctx context.Context, c *archive.Chat) {
	jid, err := types.ParseJID(c.JID())
	if err != nil {
		return
	}
	if jid.Server != types.GroupServer && a.names.saved(ctx, jid) {
		return
	}
	if err := a.screen.Arrived(c.JID()); err != nil {
		a.logf("warning: screener: %v", err)
	}
}

// phoneHadChat lets a waiting chat in when a history chunk shows the phone
// had it before it was screened: right after linking, a live message can
// come before the chunk that carries its chat, and the chat would otherwise
// wait although the phone already had it. A message older than every one
// saved for the chat is that proof. A refused chat stays refused, and an
// on-demand reply (backfill) is not asked: it only pages back through a chat
// already saved.
func (a *Archiver) phoneHadChat(ctx context.Context, chatID string, msgs []*waHistorySync.HistorySyncMsg) {
	jid, err := types.ParseJID(chatID)
	if err != nil || len(msgs) == 0 {
		return
	}
	key := a.chatKey(ctx, jid).String()
	if a.screen.State(key) != screen.Waiting {
		return
	}
	c, err := a.knownChat(ctx, jid)
	if err != nil {
		return
	}
	first := int64(math.MaxInt64)
	if c != nil {
		for _, r := range c.Rows() {
			if r.TS > 0 {
				first = min(first, r.TS)
			}
		}
	}
	for _, m := range msgs {
		web := m.GetMessage()
		if ts := int64(web.GetMessageTimestamp()); web == nil || ts <= 0 || ts >= first {
			continue
		}
		if err := a.screen.Set(key, screen.In); err != nil {
			a.logf("warning: screener: %v", err)
		}
		return
	}
}

// answered notes that you wrote in the chat.
func (a *Archiver) answered(c *archive.Chat) {
	if err := a.screen.Answered(c.JID()); err != nil {
		a.logf("warning: screener: %v", err)
	}
}

// let reports whether chat is in: neither waiting nor refused.
func (a *Archiver) let(chat string) bool { return a.screen.State(chat) == screen.In }

// WaitingChats is the chats waiting in the Screener by name, the one
// written to last first: for the bar, which shows who wrote and nothing of
// what.
func (a *Archiver) WaitingChats() []Named {
	out := a.named(a.screen.Waiting())
	slices.SortStableFunc(out, func(x, y Named) int { return cmp.Compare(y.At, x.At) })
	return out
}

// Named is a chat by its ID and name, and when it was last written to (unix
// seconds; 0 when that isn't known).
type Named = bar.Named

// NewestMessage is what the chat's newest message says now, for the bar,
// which shows the start of it for an unread chat.
func (a *Archiver) NewestMessage(chat string) (Message, bool) {
	if _, ok := a.ar.Info(chat); !ok {
		return Message{}, false
	}
	c, err := a.ar.Chat(chat)
	if err != nil {
		return Message{}, false
	}
	return LastMessage(c)
}

func (a *Archiver) named(keys []string) []Named {
	out := make([]Named, 0, len(keys))
	for _, key := range keys {
		info, ok := a.ar.Info(key)
		if !ok {
			continue
		}
		at := a.unread.at(key)
		if at == 0 {
			// Not written to while this run watched (unread or waiting since
			// before it started): the time of its newest line, which edits,
			// expiries and name changes leave alone. The file's time only
			// when the chat can't be read.
			at = a.lastWritten(key, info.Folder)
		}
		out = append(out, Named{ID: key, Name: info.Name, At: at})
	}
	return out
}

// lastWritten is when the chat's newest line was written (unix seconds), or
// its file's time when the chat can't be read; 0 when neither is known.
func (a *Archiver) lastWritten(key, folder string) int64 {
	// The bar asks every second, for every unread chat this run did not see
	// written to: read the index's end again only once the index changed
	// (another inode, size or time, as every rewrite or append makes it).
	var id indexID
	indexed := false
	if st, err := os.Stat(a.ar.IndexPath(key)); err == nil {
		id, indexed = indexIDOf(st), true
		a.writtenMu.Lock()
		had, ok := a.written[key]
		a.writtenMu.Unlock()
		if ok && had.id == id {
			return had.at
		}
	}
	at := a.lastWrittenNow(key, folder)
	if indexed && at > 0 {
		a.writtenMu.Lock()
		if a.written == nil {
			a.written = map[string]writtenAt{}
		}
		a.written[key] = writtenAt{id: id, at: at}
		a.writtenMu.Unlock()
	}
	return at
}

// indexID tells one version of a chat's index from the next.
type indexID struct {
	ino   uint64
	size  int64
	mtime int64
}

type writtenAt struct {
	id indexID
	at int64
}

func indexIDOf(st os.FileInfo) indexID {
	id := indexID{size: st.Size(), mtime: st.ModTime().UnixNano()}
	if s, ok := st.Sys().(*syscall.Stat_t); ok {
		id.ino = s.Ino
	}
	return id
}

func (a *Archiver) lastWrittenNow(key, folder string) int64 {
	if at := a.ar.LastSent(key); at > 0 {
		return at
	}
	if c, err := a.ar.Chat(key); err == nil {
		var at int64
		for _, r := range c.Rows() {
			at = max(at, r.TS)
		}
		if at > 0 {
			return at
		}
	}
	if st, err := os.Stat(filepath.Join(a.ar.Root(), folder, archive.ChatFile)); err == nil {
		return st.ModTime().Unix()
	}
	return 0
}

// markReadMost is how many of a chat's newest messages a MarkRead names at
// most: the ones after your own last message are the ones you can not have
// read yet, and a chat you never wrote in has no such end.
const markReadMost = 200

// ErrUnknownChat is MarkRead's and Block's answer for a chat that isn't
// saved.
var ErrUnknownChat = errors.New("no such chat")

// MarkRead tells WhatsApp you have read the chat, as opening it on a phone
// does: the others see their messages read (where your receipts are on),
// your other devices stop showing it unread, and it stops being unread
// here. It names the messages after your own last one.
func (a *Archiver) MarkRead(ctx context.Context, chat string) (int, error) {
	jid, err := types.ParseJID(chat)
	if err != nil {
		return 0, err
	}
	if _, ok := a.ar.Info(chat); !ok {
		return 0, ErrUnknownChat
	}
	c, err := a.ar.Chat(chat)
	if err != nil {
		return 0, err
	}
	rows := c.Rows()
	// One receipt per sender, each naming that sender's messages: the
	// newest first, so the order senders are told in is the chat's.
	var senders []string
	bySender := map[string][]types.MessageID{}
	n := 0
	for i := len(rows) - 1; i >= 0 && n < markReadMost; i-- {
		r := rows[i]
		if r.FromMe {
			break
		}
		if r.Sender == "" || r.ID == "" {
			continue // a system line
		}
		if _, ok := bySender[r.Sender]; !ok {
			senders = append(senders, r.Sender)
		}
		bySender[r.Sender] = append(bySender[r.Sender], types.MessageID(r.ID))
		n++
	}
	now := a.now()
	for _, s := range senders {
		sender, err := types.ParseJID(s)
		if err != nil {
			continue
		}
		if err := a.markRead(ctx, bySender[s], now, jid, sender); err != nil {
			return 0, err
		}
	}
	a.unread.set(chat, false, time.Time{})
	return n, nil
}

// Block has WhatsApp block the person a one-to-one chat is with. A group
// has nobody to block.
func (a *Archiver) Block(ctx context.Context, chat string) error {
	jid, err := types.ParseJID(chat)
	if err != nil {
		return err
	}
	if _, ok := a.ar.Info(chat); !ok {
		return ErrUnknownChat
	}
	if jid.Server == types.GroupServer {
		return errors.New("a group can't be blocked on WhatsApp; `screener refuse` hides it here")
	}
	return a.block(ctx, jid)
}

// SetArchived moves the chat into WhatsApp's archive, or out of it: on the
// phone and every other device, as archiving it there does. Nothing in the
// chat's folder changes; an archived chat stops counting as unread here, as
// one archived on the phone does. WhatsApp wants the chat's newest message
// named, so the newest one saved is.
func (a *Archiver) SetArchived(ctx context.Context, chat string, archived bool) error {
	jid, err := types.ParseJID(chat)
	if err != nil {
		return err
	}
	if _, ok := a.ar.Info(chat); !ok {
		return ErrUnknownChat
	}
	c, err := a.ar.Chat(chat)
	if err != nil {
		return err
	}
	if err := a.setArchived(ctx, jid, archived, lastMessage(c)); err != nil {
		return err
	}
	a.saveArchivedWith(ctx, chat, archived)
	return nil
}
