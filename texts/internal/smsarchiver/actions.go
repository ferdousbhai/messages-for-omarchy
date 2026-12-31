package smsarchiver

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/internal/draft"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/texts/internal/gm"
	"github.com/ferdousbhai/messages-for-omarchy/texts/internal/tool"
)

// What a command asks the phone to do. Each looks the chat up on the phone
// first, so it acts on how the phone has it now.

func (a *Archiver) onPhone(ctx context.Context, key string) (gm.Chat, error) {
	a.mu.Lock()
	st, epoch := a.st.Chats[key], a.st.Epoch
	var here Chat
	if st != nil {
		here = *st
	}
	a.mu.Unlock()
	switch {
	case st == nil:
		return gm.Chat{}, out.NotFound(fmt.Errorf("the phone does not have the chat %q", key))
	case here.Epoch != epoch:
		return gm.Chat{}, errors.New("this chat is from the phone before; the one paired now does not have it")
	}
	c, err := a.o.Conn.Chat(ctx, here.Conv)
	if err != nil {
		return gm.Chat{}, err
	}
	if c.Deleted {
		return gm.Chat{}, out.NotFound(errors.New("the chat was deleted on the phone"))
	}
	return c, nil
}

// Sent is a message that went out.
type Sent struct {
	Chat, Name, ID string
	At             time.Time
	ReplyTo        string
}

// CheckReply says why the message id of a chat can't be answered with a
// quote, or nil.
func CheckReply(ar *archive.Archive, s State, chat, id string) error {
	hint := tool.Text("Nothing was sent; send it without --reply-to, or pick an id from `{tool} messages --chat <chat> --json`")
	c, err := ar.Chat(chat)
	if err != nil {
		return err
	}
	e, ok := c.Get(id)
	st := s.Chats[chat]
	d, err := ReadDetails(ar.Root(), chat)
	if err != nil {
		return err
	}
	_, here := s.phoneID(id)
	switch {
	case !ok:
		return out.WithHint(out.NotFound(fmt.Errorf("no message %q in this chat", id)), hint)
	case e.Deleted != "" || e.System:
		return out.WithHint(out.Usage(errors.New("that line is not a message to answer")), hint)
	case tool.Current == tool.IMessage:
		return out.WithHint(out.Usage(errors.New("an iPhone lets no other computer quote a message")), hint)
	case st == nil || !here || !d[id].RCS:
		return out.WithHint(out.Usage(errors.New("only an RCS message can be quoted; a text message has no quotes")), hint)
	}
	return nil
}

// Send sends a message to a saved chat, or to a number, and waits to hear
// from the phone that it went out. An error draft.WasSent marks came after
// the phone had the message: sending it again could send it twice.
func (a *Archiver) Send(ctx context.Context, to string, saved bool, m gm.Outgoing) (Sent, error) {
	if m.ReplyTo != "" {
		if err := CheckReply(a.ar, a.State(), to, m.ReplyTo); err != nil {
			return Sent{}, err
		}
	}
	a.mu.Lock()
	if st := a.st.Chats[to]; saved && st != nil && st.Epoch != a.st.Epoch && !st.Group {
		if p, ok := (gm.Chat{People: st.People}).Other(); ok {
			to, saved = p.Number, false // the new phone may not have the chat yet
		}
	}
	a.mu.Unlock()
	var c gm.Chat
	var err error
	if saved {
		c, err = a.onPhone(ctx, to)
	} else {
		c, err = a.o.Conn.NewChat(ctx, to)
	}
	if err != nil {
		return Sent{}, notYet(err)
	}
	if c.Spam {
		return Sent{}, errors.New("the chat is in the phone's spam folder: take it out there first")
	}
	if c.ReadOnly {
		return Sent{}, errors.New("nobody can answer this sender")
	}
	a.mu.Lock()
	key := a.adoptLocked(c)
	m.TmpID = gm.NewTmpID()
	res := Sent{Chat: key, Name: chatName(key, c), ReplyTo: m.ReplyTo}
	if info, ok := a.ar.Info(key); ok {
		res.Name = info.Name
	}
	if m.ReplyTo != "" {
		m.ReplyTo, _ = a.st.phoneID(m.ReplyTo)
	}
	how := make(chan sentAs, 1)
	a.sent[m.TmpID] = &sending{how: how, key: key, text: m.Text, file: m.File != "", last: c.LatestID, at: time.Now()}
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.sent, m.TmpID)
		a.mu.Unlock()
	}()
	if err := a.o.Conn.Send(ctx, c, m); errors.Is(err, gm.ErrUncertain) {
		return Sent{}, unsure()
	} else if err != nil {
		return Sent{}, fmt.Errorf("not sent: %w", err)
	}
	t := time.NewTimer(SentWait)
	defer t.Stop()
	select {
	case s := <-how:
		if s.m.State == gm.Failed {
			return Sent{}, fmt.Errorf("not sent: %s", s.m.Why)
		}
		res.ID, res.At = s.id, s.m.At
		return res, nil
	case <-ctx.Done():
	case <-t.C:
	}
	return Sent{}, unsure()
}

// notYet is an error from before anything was sent, however unsure the
// request itself was left.
func notYet(err error) error {
	if errors.Is(err, gm.ErrUncertain) {
		return fmt.Errorf("not sent: %w", gm.ErrNotConnected)
	}
	return err
}

func unsure() error {
	return draft.Sent(&out.Error{
		Code: "sent", Kind: "other", Exit: out.ExitError,
		Err:  errors.New("the phone has the message and has not said that it went out: it may still send it"),
		Hint: tool.Text("Do not send it again before looking at the chat: {tool} messages --chat <chat>"),
	})
}

// CheckReact says why message id can't be reacted to, or nil, and the emoji
// you have on it now.
func CheckReact(ar *archive.Archive, s State, chat, id string) (had string, err error) {
	hint := tool.Text("Nothing was changed; Try: {tool} messages --chat <chat> --json")
	c, err := ar.Chat(chat)
	if err != nil {
		return "", err
	}
	e, ok := c.Get(id)
	all, err := ReadDetails(ar.Root(), chat)
	if err != nil {
		return "", err
	}
	d := all[id]
	_, here := s.phoneID(id)
	switch {
	case !ok:
		return "", out.WithHint(out.NotFound(fmt.Errorf("no message %q in this chat", id)), hint)
	case e.Deleted != "" || e.System:
		return "", out.WithHint(out.Usage(errors.New("that line is not a message to react to")), hint)
	case !here || !d.RCS || strings.Contains(id, "."):
		return "", out.WithHint(out.Usage(errors.New("only an RCS message takes reactions; on a text message one would go out as a message of its own")), hint)
	}
	for _, r := range d.Reactions {
		if r.Mine {
			had = r.Emoji
		}
	}
	return had, nil
}

// React puts emoji on a message, or with "" takes yours away.
func (a *Archiver) React(ctx context.Context, key, id, emoji string) error {
	had, err := CheckReact(a.ar, a.State(), key, id)
	if err != nil || had == emoji {
		return err
	}
	c, err := a.onPhone(ctx, key)
	if err != nil {
		return err
	}
	a.mu.Lock()
	phone, _ := a.st.phoneID(id)
	a.mu.Unlock()
	return a.o.Conn.React(ctx, c, phone, emoji, had) // the phone sends the message as it is then
}

// MarkRead marks a chat read on the phone.
func (a *Archiver) MarkRead(ctx context.Context, key string) error {
	c, err := a.onPhone(ctx, key)
	if err != nil {
		return err
	}
	if err := a.o.Conn.MarkRead(ctx, c.ID, c.LatestID); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if st := a.st.Chats[key]; st != nil {
		st.Unread = false
	}
	a.writeStateLocked()
	a.changed()
	return nil
}

// DeleteChat deletes a chat on the phone, leaving an RCS group first, and
// then its saved copy. One the phone before had is deleted here alone.
func (a *Archiver) DeleteChat(ctx context.Context, key string) (left bool, err error) {
	a.mu.Lock()
	st := a.st.Chats[key]
	old := st == nil || st.Epoch != a.st.Epoch
	a.mu.Unlock()
	if !old {
		c, err := a.onPhone(ctx, key)
		if err != nil {
			return false, err
		}
		if c.Group && c.RCS {
			if err := a.o.Conn.Leave(ctx, c); err != nil {
				return false, fmt.Errorf("leaving the group: %w", err)
			}
			left = true
		}
		if err := a.o.Conn.DeleteChat(ctx, c); err != nil {
			return left, err
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.dropLocked(key)
	return left, nil
}

// Block blocks who a chat is with, on the phone.
func (a *Archiver) Block(ctx context.Context, key string) error {
	c, err := a.onPhone(ctx, key)
	if err != nil {
		return err
	}
	if c.Group {
		return out.Usage(errors.New("a group has nobody to block"))
	}
	return a.o.Conn.Block(ctx, c, false)
}

// ReportSpam tells Google the chat is spam, blocks who it is with and
// deletes it.
func (a *Archiver) ReportSpam(ctx context.Context, key string) (blocked, left bool, err error) {
	c, err := a.onPhone(ctx, key)
	if err != nil {
		return false, false, err
	}
	if err := a.o.Conn.Block(ctx, c, true); err != nil {
		return false, false, err
	}
	left, err = a.DeleteChat(ctx, key)
	return !c.Group, left, err
}
