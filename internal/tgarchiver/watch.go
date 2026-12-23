package tgarchiver

import (
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
)

// mediaWait is how long a new message with a file waits for its download
// before it is published without the file.
var mediaWait = time.Minute

// Subscribe returns live changes from now on, until cancel: what `tgcli
// watch` prints. The channel is closed if the subscriber falls too far
// behind (or the archiver closes).
func (a *Archiver) Subscribe() (<-chan watch.Message, func()) { return a.watch.Subscribe() }

// notifyNew publishes a new message once it is on disk. One whose file is
// still downloading waits for it (see mediaDone), up to mediaWait.
func (a *Archiver) notifyNew(chat *tgexport.Chat, m *tgexport.Message, downloading bool) {
	a.notifyBar()
	if !a.watch.Watched() {
		return
	}
	if downloading {
		peer, id := chat.Peer(), m.ID
		a.watch.Hold(mediaKey(peer, id), mediaWait, func() { a.mediaDone(peer, id) })
		return
	}
	a.watch.Send(a.describe(chat, m))
}

// notifyChange publishes an edit, new reactions or a delete, which gets an
// id of its own.
func (a *Archiver) notifyChange(chat *tgexport.Chat, m *tgexport.Message, change string, at time.Time) {
	a.notifyBar()
	if !a.watch.Watched() {
		return
	}
	if at.IsZero() {
		at = time.Now()
	}
	w := a.describe(chat, m)
	w.ID += ":" + change + "-" + strconv.FormatInt(at.UnixMilli(), 10)
	w.Kind, w.At = change, at.UnixMilli()
	if change == "edit" {
		w.Edited = true
	}
	if change == "delete" {
		w.Text, w.Media, w.Edited, w.Quote = "", "", false, nil
	}
	a.watch.Send(w)
}

// mediaDone publishes a new message that waited for its file, once the
// file is in place or the download stopped trying for now.
func (a *Archiver) mediaDone(peer tgexport.PeerID, id int64) {
	if !a.watch.Release(mediaKey(peer, id)) {
		return
	}
	chat, err := a.store.Chat(peer)
	if err != nil {
		return
	}
	if m, err := chat.Message(id); err == nil {
		a.watch.Send(a.describe(chat, m))
	}
}

// describe is a saved message as `watch` prints it.
func (a *Archiver) describe(chat *tgexport.Chat, m *tgexport.Message) watch.Message {
	return describe(a.store, a.selfID(), chat, m)
}

// chatName is the name a chat is shown by: Saved Messages has none of its
// own in an export.
func chatName(info tgexport.ChatInfo) string {
	if info.Type == tgexport.ChatSavedMessages {
		return "Saved Messages"
	}
	return info.Name
}

// author is who a saved message is from: its sender, or for a service
// message whoever did what it says.
func author(m *tgexport.Message) *tgexport.Peer {
	if m.From != nil {
		return m.From
	}
	return m.Actor
}

// describe is a message of a chat in store, the folder of the account with
// user id self, as `watch` prints it.
func describe(store *tgexport.Store, self int64, chat *tgexport.Chat, m *tgexport.Message) watch.Message {
	dir := chat.Dir()
	info, _ := store.Info(chat.Peer())
	name := chatName(info)
	w := watch.Message{
		Account: filepath.Base(store.Root()),
		ID:      strconv.FormatInt(m.ID, 10), Thread: string(chat.Peer()), Chat: name,
		At: m.Date.UnixMilli(), Text: m.PlainText(), Edited: !m.Edited.IsZero(), Ref: filepath.Join(dir, tgexport.ResultFile),
	}
	if from := author(m); from != nil {
		w.From, w.FromMe = from.Name, from.ID == string(tgexport.UserPeer(self))
	}
	w.Reactions = reactions(m, string(tgexport.UserPeer(self)))
	if m.ReplyToMessageID != 0 && m.ReplyToPeerID == "" && m.Type == tgexport.TypeMessage && m.Actor == nil {
		q := &watch.Quote{ID: strconv.FormatInt(m.ReplyToMessageID, 10)}
		if quoted, err := chat.Message(m.ReplyToMessageID); err == nil && quoted != nil {
			if from := author(quoted); from != nil {
				q.From, q.FromMe = from.Name, from.ID == string(tgexport.UserPeer(self))
			}
			q.Text = quoted.PlainText()
			q.File = quoteFile(quoted)
		}
		w.Quote = q
	}
	file := ""
	switch {
	case m.Photo != nil:
		file = m.Photo.Path
	case m.File != nil:
		file = m.File.Path
	case m.Contact != nil:
		file = m.Contact.VCard
	}
	switch {
	case m.Type == tgexport.TypeService || m.Actor != nil:
		w.Kind, w.Text = "system", m.Action
		if v, ok := m.ActionField("information_text"); ok {
			w.Text, _ = v.Str()
		}
	case file != "":
		w.Kind = "media"
		if isFile(file) {
			w.Media = filepath.Join(dir, filepath.FromSlash(file))
		}
	case w.Text != "":
		w.Kind = "text"
	default:
		w.Kind = "system" // a location, a poll, a game: no text of its own
	}
	return w
}

func quoteFile(m *tgexport.Message) string {
	switch {
	case m.File != nil:
		if m.File.Name != "" {
			return m.File.Name
		}
		if isFile(m.File.Path) {
			return filepath.Base(filepath.FromSlash(m.File.Path))
		}
		if m.File.MediaType != "" {
			return m.File.MediaType
		}
		return "File"
	case m.Photo != nil:
		return "Photo"
	case m.Contact != nil:
		return "Contact"
	}
	return ""
}

// reactions is what `watch` says of m's reactions, self being the
// account's "from_id": an emoji, and the paid star as the apps draw it. A
// custom emoji, whose picture is never fetched, has nothing to show.
func reactions(m *tgexport.Message, self string) []watch.Reaction {
	var out []watch.Reaction
	for _, r := range m.Reactions {
		w := watch.Reaction{Emoji: r.Emoji, Count: int(r.Count)}
		switch r.Type {
		case "emoji":
		case "paid":
			w.Emoji = "⭐"
		default:
			continue
		}
		for _, who := range r.Recent {
			if who.From.Name != "" {
				w.From = append(w.From, who.From.Name)
			}
			w.Mine = w.Mine || who.From.ID == self
		}
		out = append(out, w)
	}
	return out
}

// MessagesSince returns saved messages sent at or after since (unix ms),
// oldest first, as they are now: deleted messages are gone, and edited ones
// come once, with their current text.
func (a *Archiver) MessagesSince(since int64) []watch.Message {
	a.Flush() // what is told is what the files hold
	sec := since / 1000
	var out []watch.Message
	for _, info := range a.store.Chats() {
		st, err := os.Stat(filepath.Join(a.store.Root(), info.Folder, tgexport.ResultFile))
		if err != nil || st.ModTime().Unix() < sec {
			continue // not written since then
		}
		chat, err := a.store.Chat(info.Peer)
		if err != nil {
			continue
		}
		var chatOut []watch.Message
		for raw, err := range chat.RawMessagesNewestFirst() {
			if err != nil {
				break
			}
			m, err := tgexport.DecodeMessage(raw, a.store.Location())
			if err != nil {
				continue
			}
			if m.Date.Unix() < sec {
				break
			}
			chatOut = append(chatOut, a.describe(chat, m))
		}
		slices.Reverse(chatOut)
		out = append(out, chatOut...)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At < out[j].At })
	return out
}

// ChatMessages is every message of a saved chat as it is now, oldest first,
// in the form `watch` prints: what `tgcli messages` reads. It needs no
// connection: store is the account's folder and self the account's user id.
// A message deleted in Telegram is not there (its line left the file), and
// an edited one comes once, with its current text. A message that cannot be
// read is left out.
func ChatMessages(store *tgexport.Store, self int64, chat *tgexport.Chat) []watch.Message {
	out := make([]watch.Message, 0, chat.Len())
	for m, err := range chat.Messages() {
		if err == nil {
			out = append(out, describe(store, self, chat, m))
		}
	}
	return out
}

// ChatMessagesPage returns the same page as watch.Page(ChatMessages(...),
// before, limit), reading from the end of result.json so a bounded page of a
// large chat decodes only the messages it returns.
func ChatMessagesPage(store *tgexport.Store, self int64, chat *tgexport.Chat, before int64, limit int) []watch.Message {
	if before <= 0 && limit <= 0 {
		return watch.Page(ChatMessages(store, self, chat), before, limit)
	}
	capHint := chat.Len()
	if limit > 0 && limit < capHint {
		capHint = limit
	}
	out := make([]watch.Message, 0, capHint)
	started := before <= 0
	for raw, err := range chat.RawMessagesNewestFirst() {
		if err != nil {
			break
		}
		if !started {
			if sec, ok := tgexport.RawDateUnix(raw); ok && sec*1000 > before {
				continue
			}
		}
		m, err := tgexport.DecodeMessage(raw, store.Location())
		if err != nil {
			continue
		}
		if !started {
			if m.Date.UnixMilli() > before {
				continue
			}
			started = true
		}
		out = append(out, describe(store, self, chat, m))
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	slices.Reverse(out)
	return out
}

// EachMessage calls yield with every message of a saved chat, newest first
// and one at a time, each as ChatMessages has it, until yield returns
// false: what `tgcli search` reads, without holding a chat in memory and
// without reading on once it has what it wants. A message whose line in
// the file maybe says false of is passed over unread.
func EachMessage(store *tgexport.Store, self int64, chat *tgexport.Chat, maybe func(raw []byte) bool, yield func(watch.Message) bool) {
	for raw, err := range chat.RawMessagesNewestFirst() {
		if err != nil {
			return
		}
		if !maybe(raw) {
			continue
		}
		if m, err := tgexport.DecodeMessage(raw, store.Location()); err == nil && !yield(describe(store, self, chat, m)) {
			return
		}
	}
}

// LastMessage is the chat's newest message, and false for a chat that holds
// none (or whose newest cannot be read): a chat's line in a list says who
// wrote last and what.
func LastMessage(store *tgexport.Store, self int64, chat *tgexport.Chat) (watch.Message, bool) {
	m, ok, err := chat.LastMessage()
	if err != nil || !ok {
		return watch.Message{}, false
	}
	return describe(store, self, chat, m), true
}
