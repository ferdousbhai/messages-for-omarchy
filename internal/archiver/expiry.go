package archiver

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
	"github.com/ferdousbhai/messages-for-omarchy/internal/wa"
)

// expiring is a message sent with a disappearing-messages timer: it is in
// its chat folder only until At, as it is on the phone only until then.
type expiring struct {
	Chat string `json:"chat"` // archive chat JID
	ID   string `json:"id"`
	At   int64  `json:"at"`             // unix seconds: when it was sent plus its timer
	Kept bool   `json:"kept,omitempty"` // kept in the chat: it stays while this stands
	// Gone is when it was removed, or arrived with its time already up. It
	// is remembered for rememberGone so that it can't come back.
	Gone int64 `json:"gone,omitempty"`
}

// rememberGone is how long a removed message's ID is remembered, so a copy
// arriving later (a redelivery, history, a "deleted for everyone" naming
// it) writes nothing: the longest timer WhatsApp offers, which is also far
// longer than its servers hold messages for a device that is offline.
const rememberGone = wa.LongestTimer

// expireEvery is how often a running sync removes what is due (a variable
// for tests).
var expireEvery = 30 * time.Second

// expiries is .wacli/expiring.json: the disappearing messages in the chat
// folders and when each goes, kept on disk so that a restart, a crash or
// the computer being off loses none.
type expiries struct {
	path, tmp string
	logf      func(string, ...any)

	mu    sync.Mutex
	items map[string]*expiring
	dirty bool
}

func loadExpiries(root, tmp string, logf func(string, ...any)) (*expiries, error) {
	x := &expiries{path: filepath.Join(root, ".wacli", "expiring.json"), tmp: tmp, logf: logf, items: map[string]*expiring{}}
	data, err := os.ReadFile(x.path)
	if errors.Is(err, os.ErrNotExist) {
		return x, nil
	}
	if err != nil {
		return nil, err
	}
	var list []*expiring
	if err := json.Unmarshal(data, &list); err != nil {
		// As the download queue does: kept for inspection, and the sync
		// goes on. The messages it listed stay until they arrive again.
		aside := fmt.Sprintf("%s.corrupt-%d", x.path, time.Now().Unix())
		logf("warning: %s unreadable (%v); moved to %s: disappearing messages saved so far are not removed", x.path, err, aside)
		if err := os.Rename(x.path, aside); err != nil {
			return nil, err
		}
		return x, nil
	}
	for _, e := range list {
		x.items[e.Chat+"|"+e.ID] = e
	}
	return x, nil
}

// note records when a disappearing message goes. The first record stands
// (a redelivery tells nothing new), except that one kept in the chat since
// is marked so.
func (x *expiries) note(chat, id string, at int64, kept bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	e, ok := x.items[chat+"|"+id]
	switch {
	case !ok:
		x.items[chat+"|"+id] = &expiring{Chat: chat, ID: id, At: at, Kept: kept}
	case e.Gone == 0 && kept && !e.Kept:
		e.Kept = true
	default:
		return
	}
	x.dirty = true
}

// pending reports a disappearing message still in its folder.
func (x *expiries) pending(chat, id string) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	e, ok := x.items[chat+"|"+id]
	return ok && e.Gone == 0
}

// gone reports a message removed when its time was up.
func (x *expiries) gone(chat, id string) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	e, ok := x.items[chat+"|"+id]
	return ok && e.Gone != 0
}

// keep marks a disappearing message kept in the chat, or no longer kept.
func (x *expiries) keep(chat, id string, on bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if e, ok := x.items[chat+"|"+id]; ok && e.Gone == 0 && e.Kept != on {
		e.Kept, x.dirty = on, true
	}
}

// drop records that the message is gone from its folder, or never entered.
func (x *expiries) drop(chat, id string, now time.Time) {
	x.mu.Lock()
	defer x.mu.Unlock()
	e, ok := x.items[chat+"|"+id]
	if !ok {
		e = &expiring{Chat: chat, ID: id}
		x.items[chat+"|"+id] = e
	}
	e.Gone, e.Kept, x.dirty = now.Unix(), false, true
}

// due lists the messages whose time is up at now, and forgets the ones gone
// for longer than rememberGone.
func (x *expiries) due(now time.Time) []expiring {
	x.mu.Lock()
	defer x.mu.Unlock()
	var out []expiring
	for k, e := range x.items {
		switch {
		case e.Gone != 0:
			if now.Sub(time.Unix(e.Gone, 0)) > rememberGone {
				delete(x.items, k)
				x.dirty = true
			}
		case !e.Kept && e.At <= now.Unix():
			out = append(out, *e)
		}
	}
	return out
}

// flush writes the list if it changed. On failure it stays marked, so the
// next flush tries again.
func (x *expiries) flush() {
	x.mu.Lock()
	defer x.mu.Unlock()
	if !x.dirty {
		return
	}
	list := make([]*expiring, 0, len(x.items))
	for _, e := range x.items {
		list = append(list, e)
	}
	err := fsutil.WriteAtomic(x.path, x.tmp, 0o600, func(w *bufio.Writer) error {
		return json.NewEncoder(w).Encode(list)
	})
	if err != nil {
		x.logf("warning: saving %s: %v", x.path, err)
		return
	}
	x.dirty = false
}

// vanishing settles what a message's timer means for it, before anything is
// written. It reports false for a message that must not be archived: one
// removed when its time was up (it doesn't come back, as itself or as
// "deleted"), or one that arrives with its time already up.
//
// WhatsApp counts the timer from when the message was sent, so it goes at
// its timestamp plus its timer. A live edit or delete carries its own time,
// not the message's: only history, where each record is the message
// itself, gives a timer for those. c is nil for a chat not archived yet.
func (a *Archiver) vanishing(ctx context.Context, b *batch, c *archive.Chat, pm wa.ParsedMessage) bool {
	chat := a.chatKey(ctx, pm.Chat).String()
	if a.expiry.gone(chat, pm.ID) {
		return false
	}
	if pm.Timer <= 0 || b == nil && (pm.Edited || pm.Revoked) {
		return true
	}
	at := pm.Timestamp.Add(pm.Timer)
	if !pm.Kept && !at.After(a.now()) && (c == nil || !c.Has(pm.ID)) {
		a.expiry.drop(chat, pm.ID, a.now())
		if b == nil {
			a.expiry.flush()
		}
		return false
	}
	// On disk before the entry is (a history chunk saves it once, before
	// its chats): a crash in between leaves a time for a message that isn't
	// there, never a message without its time.
	a.expiry.note(chat, pm.ID, at.Unix(), pm.Kept)
	if b == nil {
		a.expiry.flush()
	}
	return true
}

// keepInChat applies a "keep in chat" change to a disappearing message:
// WhatsApp keeps a kept message past its timer, until that is undone.
func (a *Archiver) keepInChat(ctx context.Context, pm wa.ParsedMessage) {
	if pm.Chat.IsEmpty() || skipChat(pm.Chat) {
		return
	}
	a.expiry.keep(a.chatKey(ctx, pm.Chat).String(), pm.KeepID, pm.Keep)
	a.expiry.flush()
}

// expire removes the disappearing messages whose time is up: the line
// leaves _chat.txt, the row its index, the file the folder, and a download
// still running finds no entry to give its file to. A removal that fails is
// tried again the next time.
func (a *Archiver) expire() {
	now := a.now()
	removed := 0
	for _, x := range a.expiry.due(now) {
		if _, ok := a.ar.Info(x.Chat); !ok {
			a.expiry.drop(x.Chat, x.ID, now) // its chat was never saved
			continue
		}
		c, err := a.ar.Chat(x.Chat)
		if err != nil {
			a.logf("warning: %v", err)
			continue
		}
		m, shown := messageFor(c, x.ID)
		gone, err := c.Remove(x.ID)
		if gone {
			removed++
			if shown && m.Kind != "delete" && m.Kind != "" {
				a.watch.send(asChange(m, "delete", now))
			}
		}
		if err != nil {
			a.logf("warning: removing a disappearing message from %s: %v", c.Name(), err)
			continue
		}
		a.expiry.drop(x.Chat, x.ID, now)
		a.media.forget(x.Chat, x.ID)
	}
	a.expiry.flush()
	if removed > 0 {
		a.media.flush()
		a.logf("%d disappearing messages reached their time and were removed", removed)
	}
}

func (a *Archiver) expireLoop(ctx context.Context) {
	t := time.NewTicker(expireEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			a.expire()
		}
	}
}
