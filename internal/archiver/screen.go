package archiver

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/internal/screen"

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

func openScreener(root string) *screen.List { return screen.Open(filepath.Join(root, ".wacli")) }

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
	keys := a.screen.Waiting()
	a.unread.latestFirst(keys)
	return a.named(keys)
}

// Named is a chat by its ID and name, and when it was last written to (unix
// seconds; 0 when that isn't known).
type Named struct {
	ID   string
	Name string
	At   int64
}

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
	last := LastMessage(c)
	if len(last) == 0 {
		return Message{}, false
	}
	return last[0], true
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
			// Unread since before this run: its file was last written then.
			if st, err := os.Stat(filepath.Join(a.ar.Root(), info.Folder, archive.ChatFile)); err == nil {
				at = st.ModTime().Unix()
			}
		}
		out = append(out, Named{ID: key, Name: info.Name, At: at})
	}
	return out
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
