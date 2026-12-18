package archiver

import (
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
)

// Message is one archived message, or a change to one, as `wacli watch`
// prints it (the form every tool's watch shares). Its files are on disk
// when it is published.
type Message = watch.Message

// mediaWait is how long a new media message waits for its download before
// it is published without the file.
var mediaWait = time.Minute

// Subscribe returns live changes from now on, until cancel. The channel is
// closed if the subscriber falls too far behind (or the archiver closes).
func (a *Archiver) Subscribe() (<-chan Message, func()) { return a.watch.Subscribe() }

// notify publishes a live change (b nil) once it is on disk: change is ""
// for a new message, "edit" or "delete". A new message whose attachment is
// still downloading waits for the file (see mediaDone), up to mediaWait.
func (a *Archiver) notify(b *batch, c *archive.Chat, id, change string, at time.Time) {
	if b != nil {
		return
	}
	a.notifyBar()
	if !a.watch.Watched() {
		return
	}
	if change == "" && a.media.queued(c.JID(), id) {
		key := c.JID() + "|" + id
		jid := c.JID()
		a.watch.Hold(key, mediaWait, func() { a.mediaDone(jid, id) })
		if !a.media.queued(jid, id) {
			a.mediaDone(jid, id) // its download finished meanwhile
		}
		return
	}
	m, ok := messageFor(c, id)
	if !ok {
		return
	}
	switch change {
	case "edit", "delete":
		m = asChange(m, change, at)
	case "":
		if m.Kind == "delete" || m.Kind == "" {
			return
		}
	}
	a.watch.Send(m)
}

// asChange turns the message m into the change ("edit" or "delete") made
// to it at the given time.
func asChange(m Message, change string, at time.Time) Message {
	m.ID += ":" + change + "-" + strconv.FormatInt(at.UnixMilli(), 10)
	m.Kind, m.At = change, at.UnixMilli()
	if change == "edit" {
		m.Edited = true
	}
	if change == "delete" {
		m.Text, m.Media, m.Edited = "", "", false
	}
	return m
}

// mediaDone publishes a new media message that waited for its download,
// once the file is in place or the download stopped trying for now.
func (a *Archiver) mediaDone(chat, id string) {
	if !a.watch.Release(chat + "|" + id) {
		return
	}
	c, err := a.ar.Chat(chat)
	if err != nil {
		return
	}
	if m, ok := messageFor(c, id); ok && m.Kind != "delete" && m.Kind != "" {
		a.watch.Send(m)
	}
}

// messageFor describes the archived message id as it is now. Kind is ""
// for an empty line (an album header, a kind iOS can't show).
func messageFor(c *archive.Chat, id string) (Message, bool) {
	row, e, ok := c.RowEntry(id)
	if !ok {
		return Message{}, false
	}
	dir := c.Dir()
	return buildMessage(dir, filepath.Base(filepath.Dir(dir)), c.JID(), c.Name(), row, e), true
}

func buildMessage(dir, account, jid, name string, row archive.Row, e archive.Entry) Message {
	m := Message{
		Account: account,
		ID:      row.ID, Thread: jid, Chat: name, At: row.TS * 1000,
		From: e.Sender, FromMe: row.FromMe, Text: e.Text, Edited: e.Edited,
		Ref: filepath.Join(dir, archive.ChatFile),
	}
	switch {
	case e.Deleted != "":
		m.Kind, m.Text, m.Edited = "delete", "", false
	case e.Attachment != "":
		m.Kind, m.Media = "media", filepath.Join(dir, e.Attachment)
	case e.Omitted != "":
		m.Kind = "media"
	case e.System:
		m.Kind = "system"
	case e.Text != "":
		m.Kind = "text"
	}
	return m
}

// MessagesSince returns archived messages sent at or after since (unix ms),
// oldest first, as they are now: deleted messages and empty lines are left
// out, and edited ones come once, with their current text.
func (a *Archiver) MessagesSince(since int64) []Message {
	sec := since / 1000
	var out []Message
	for _, info := range a.ar.Chats() {
		st, err := os.Stat(filepath.Join(a.ar.Root(), info.Folder, archive.ChatFile))
		if err != nil || st.ModTime().Unix() < sec {
			continue // not written since then
		}
		c, err := a.ar.Chat(info.JID)
		if err != nil {
			continue
		}
		dir := c.Dir()
		account, jid, name := filepath.Base(filepath.Dir(dir)), c.JID(), c.Name()
		for _, r := range c.Rows() {
			if r.TS < sec {
				continue
			}
			if row, e, ok := c.RowEntry(r.ID); ok {
				if m := buildMessage(dir, account, jid, name, row, e); m.Kind != "delete" && m.Kind != "" {
					out = append(out, m)
				}
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At < out[j].At })
	return out
}

// ChatMessages is every message of a saved chat as it is now, oldest
// first, in the form `watch` prints: what `wacli messages` reads. A message
// deleted for everyone is there as a "delete" with nothing in it, as its
// line in the chat's file is; empty lines are left out.
func ChatMessages(c *archive.Chat) []Message {
	n := c.Len()
	dir := c.Dir()
	account, jid, name := filepath.Base(filepath.Dir(dir)), c.JID(), c.Name()
	out := make([]Message, 0, n)
	for i := 0; i < n; i++ {
		if row, e, ok := c.AtEntry(i); ok {
			if m := buildMessage(dir, account, jid, name, row, e); m.Kind != "" {
				out = append(out, m)
			}
		}
	}
	return out
}

// ChatMessagesPage returns the same page as watch.Page(ChatMessages(c),
// before, limit), walking newest-first so a bounded page of a large chat
// parses and builds only the entries it returns.
func ChatMessagesPage(c *archive.Chat, before int64, limit int) []Message {
	if before <= 0 && limit <= 0 {
		return watch.Page(ChatMessages(c), before, limit)
	}
	n := c.Len()
	capHint := n
	if limit > 0 && limit < capHint {
		capHint = limit
	}
	dir := c.Dir()
	account, jid, name := filepath.Base(filepath.Dir(dir)), c.JID(), c.Name()
	out := make([]Message, 0, capHint)
	started := before <= 0
	for i := n - 1; i >= 0; i-- {
		if !started {
			r, ok := c.At(i)
			if !ok {
				continue
			}
			if r.TS*1000 > before {
				continue
			}
		}
		row, e, ok := c.AtEntry(i)
		if !ok {
			continue
		}
		m := buildMessage(dir, account, jid, name, row, e)
		if m.Kind == "" {
			continue
		}
		if !started {
			if m.At > before {
				continue
			}
			started = true
		}
		out = append(out, m)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	slices.Reverse(out)
	return out
}

// EachNewest calls yield with the messages ChatMessages has, newest first,
// one at a time, until yield returns false: nothing of the chat is copied,
// so a reader that stops early (search, once it has its hits) did only
// that much.
func EachNewest(c *archive.Chat, yield func(Message) bool) {
	dir := c.Dir()
	account, jid, name := filepath.Base(filepath.Dir(dir)), c.JID(), c.Name()
	for i := c.Len() - 1; i >= 0; i-- {
		r, e, ok := c.AtEntry(i)
		if !ok {
			if _, exists := c.At(i); !exists {
				return
			}
			continue
		}
		if m := buildMessage(dir, account, jid, name, r, e); m.Kind != "" && !yield(m) {
			return
		}
	}
}

// LastMessage is the chat's newest message, if it has one: a chat's line in
// a list says who wrote last and what.
func LastMessage(c *archive.Chat) (Message, bool) {
	dir := c.Dir()
	account, jid, name := filepath.Base(filepath.Dir(dir)), c.JID(), c.Name()
	for i := c.Len() - 1; i >= 0; i-- {
		r, e, ok := c.AtEntry(i)
		if !ok {
			continue
		}
		if m := buildMessage(dir, account, jid, name, r, e); m.Kind != "" {
			return m, true
		}
	}
	return Message{}, false
}
