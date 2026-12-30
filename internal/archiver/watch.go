package archiver

import (
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/internal/chatfile"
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
	m, ok := chatfile.Of(c, id)
	if !ok {
		return
	}
	switch change {
	case "edit", "delete":
		m = chatfile.AsChange(m, change, at)
	case "":
		if m.Kind == "delete" || m.Kind == "" {
			return
		}
	}
	a.watch.Send(m)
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
	if m, ok := chatfile.Of(c, id); ok && m.Kind != "delete" && m.Kind != "" {
		a.watch.Send(m)
	}
}

// MessagesSince returns archived messages sent at or after since (unix ms),
// oldest first, as they are now: deleted messages and empty lines are left
// out, and edited ones come once, with their current text.
func (a *Archiver) MessagesSince(since int64) []Message { return chatfile.Since(a.ar, since) }
