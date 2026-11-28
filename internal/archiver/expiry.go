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
	At   int64  `json:"at,omitempty"`   // unix seconds: when the phone removes it
	Kept bool   `json:"kept,omitempty"` // kept in the chat: it stays while this stands
	// Early is when a "keep" arrived for a message not seen yet (At is 0
	// until it comes); remembered for keepEarly.
	Early int64 `json:"early,omitempty"`
	// Gone is when it was removed, or arrived with its time already up. It
	// is remembered for rememberGone so that it can't come back.
	Gone int64 `json:"gone,omitempty"`
	// Line is what the message's line shows (contentSum), recorded with its
	// time: only a line that still shows it is removed (see expire).
	Line string `json:"line,omitempty"`
	// TS and Sig are a removed message's time and its line's signature
	// (archive.Entry.Signature): how an import knows its line again.
	TS  int64  `json:"ts,omitempty"`
	Sig string `json:"sig,omitempty"`
}

// rememberGone is how long a removed message's ID is remembered, so a copy
// arriving later (a redelivery, history, a "deleted for everyone" naming
// it, an import) writes nothing: the longest timer WhatsApp offers, which
// is also far longer than its servers hold messages for a device that is
// offline.
const rememberGone = wa.LongestTimer

// keepEarly is how long a "keep" is remembered for a message that hasn't
// arrived: they come out of order only within one backlog.
const keepEarly = 24 * time.Hour

// clockMargin is how far this computer's clock may be ahead of the time
// WhatsApp's server last gave before nothing is removed on its word. A
// clock wrong by a time zone or a daylight-saving hour is hours off, one
// that lost its battery or was set by mistake is days to years off; a day
// tells them apart, and is the shortest timer WhatsApp offers, so within
// it nothing goes earlier than the shortest-lived message could.
const clockMargin = 24 * time.Hour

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
	gone  map[string]map[int64][]string // chat → removed message's time → signatures
	dirty bool
	// server is the latest time WhatsApp's server stamped on something
	// (unix), kept across runs; seenAt is when this run saw it.
	server, savedServer int64
	seenAt              time.Time
	problems            []string // found while loading
	held                string   // why nothing is being removed now, or ""
}

// expiryFile is the file's content.
type expiryFile struct {
	ServerTime int64       `json:"server_time,omitempty"`
	Messages   []*expiring `json:"messages"`
}

func loadExpiries(root, tmp string, logf func(string, ...any)) (*expiries, error) {
	x := &expiries{path: filepath.Join(root, ".wacli", "expiring.json"), tmp: tmp, logf: logf, items: map[string]*expiring{}, gone: map[string]map[int64][]string{}}
	x.problems = asideProblems(x.path, "the list of disappearing messages was unreadable and was set aside as %s: the messages it listed are not removed when their time is up (delete that file to dismiss this)")
	data, err := os.ReadFile(x.path)
	if errors.Is(err, os.ErrNotExist) {
		return x, nil
	}
	if err != nil {
		return nil, err
	}
	var saved expiryFile
	if err := json.Unmarshal(data, &saved); err != nil {
		// As the download queue does: kept for inspection, and the sync
		// goes on. Which saved messages had a timer can't be told without
		// it, so they stay; `wacli doctor` says so.
		aside, rerr := setAside(x.path)
		if rerr != nil {
			return nil, rerr
		}
		logf("warning: %s unreadable (%v); moved to %s: disappearing messages saved so far are not removed", x.path, err, aside)
		x.problems = asideProblems(x.path, "the list of disappearing messages was unreadable and was set aside as %s: the messages it listed are not removed when their time is up (delete that file to dismiss this)")
		return x, nil
	}
	x.server, x.savedServer = saved.ServerTime, saved.ServerTime
	for _, e := range saved.Messages {
		x.items[e.Chat+"|"+e.ID] = e
		x.indexGoneLocked(e)
	}
	return x, nil
}

// setAside moves an unreadable bookkeeping file out of the way, keeping it.
func setAside(path string) (string, error) {
	aside := fmt.Sprintf("%s.corrupt-%d", path, time.Now().Unix())
	return aside, os.Rename(path, aside)
}

// asideProblems is one problem (format, with the file's path) for each
// copy of path set aside as unreadable: shown by `wacli doctor` until its
// owner deletes the copy.
func asideProblems(path, format string) []string {
	var out []string
	copies, _ := filepath.Glob(path + ".corrupt-*")
	for _, f := range copies {
		out = append(out, fmt.Sprintf(format, f))
	}
	return out
}

func (x *expiries) indexGoneLocked(e *expiring) {
	if e.Gone == 0 || e.Sig == "" {
		return
	}
	if x.gone[e.Chat] == nil {
		x.gone[e.Chat] = map[int64][]string{}
	}
	x.gone[e.Chat][e.TS] = append(x.gone[e.Chat][e.TS], e.Sig)
}

// note records when a disappearing message goes, as it is first saved. The
// first record stands; one a "keep" came early for gets its time.
func (x *expiries) note(chat, id string, at int64, kept bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	e, ok := x.items[chat+"|"+id]
	switch {
	case !ok:
		x.items[chat+"|"+id] = &expiring{Chat: chat, ID: id, At: at, Kept: kept}
	case e.Gone == 0 && e.At == 0:
		e.At, e.Early = at, 0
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
	return ok && e.Gone == 0 && e.At != 0
}

// wasRemoved reports a message removed when its time was up.
func (x *expiries) wasRemoved(chat, id string) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	e, ok := x.items[chat+"|"+id]
	return ok && e.Gone != 0
}

// keep marks a disappearing message kept in the chat, or no longer kept.
// With early, a keep for a message not recorded is remembered for when it
// arrives (keepEarly); without, only a recorded message changes.
func (x *expiries) keep(chat, id string, on, early bool, now time.Time) {
	x.mu.Lock()
	defer x.mu.Unlock()
	e, ok := x.items[chat+"|"+id]
	switch {
	case !ok && on && early:
		x.items[chat+"|"+id] = &expiring{Chat: chat, ID: id, Kept: true, Early: now.Unix()}
	case !ok || e.Gone != 0 || e.Kept == on:
		return
	case e.At == 0: // an early keep, undone before its message came
		delete(x.items, chat+"|"+id)
	default:
		e.Kept = on
	}
	x.dirty = true
}

// line records what a disappearing message's line shows, or shows now that
// it was edited or deleted for everyone.
func (x *expiries) line(chat, id, sum string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if e, ok := x.items[chat+"|"+id]; ok && e.Gone == 0 && e.At != 0 && e.Line != sum {
		e.Line, x.dirty = sum, true
	}
}

// contentSum is what an entry shows, whoever's name it carries now: a
// contact renamed since doesn't make it another message.
func contentSum(e archive.Entry) string {
	e.Sender = ""
	return e.Signature()
}

// sign notes a message's time and its line's signature just before it is
// removed.
func (x *expiries) sign(chat, id string, ts int64, sig string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if e, ok := x.items[chat+"|"+id]; ok && e.Gone == 0 {
		e.TS, e.Sig, x.dirty = ts, sig, true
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
	e.Gone, e.Kept, e.Early, x.dirty = now.Unix(), false, 0, true
	x.indexGoneLocked(e)
}

// removedLine reports whether e, a line of a phone export of chat, is a
// message removed when its time was up: same moment (within the two
// seconds an export's times can differ), same sender and content.
func (x *expiries) removedLine(chat string, e archive.Entry) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	times := x.gone[chat]
	if len(times) == 0 {
		return false
	}
	sig := e.Signature()
	for ts := e.Time.Unix() - 2; ts <= e.Time.Unix()+2; ts++ {
		for _, s := range times[ts] {
			if s == sig {
				return true
			}
		}
	}
	return false
}

// due lists the messages whose time is up at now, and forgets the ones gone
// for longer than rememberGone and early keeps older than keepEarly.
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
				if sigs := x.gone[e.Chat]; e.Sig != "" && sigs != nil {
					delete(sigs, e.TS)
				}
			}
		case e.At == 0:
			if now.Sub(time.Unix(e.Early, 0)) > keepEarly {
				delete(x.items, k)
				x.dirty = true
			}
		case !e.Kept && e.At <= now.Unix():
			out = append(out, *e)
		}
	}
	return out
}

// saw notes a time WhatsApp's server stamped on something just received:
// what this computer's clock is checked against (plausible).
func (x *expiries) saw(server time.Time) {
	if server.IsZero() {
		return
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if server.After(x.serverNowLocked()) {
		x.server, x.seenAt = server.Unix(), time.Now()
	}
}

// serverNowLocked is the server's time as far as known: what it last gave,
// plus the time that has passed since by the clock that can't be set.
func (x *expiries) serverNowLocked() time.Time {
	t := time.Unix(x.server, 0)
	if !x.seenAt.IsZero() {
		t = t.Add(time.Since(x.seenAt)) // monotonic
	}
	return t
}

// plausible reports whether now, this computer's clock, may be trusted to
// remove messages by: it is not more than clockMargin ahead of the server's
// time as far as known. A clock set forward (or a computer woken with a
// wrong one) would otherwise remove every disappearing message at once,
// for good. With nothing known of the server's time there is nothing to
// check against, and nothing recorded to remove either. After a long time
// off, the first message or receipt of the run settles it.
func (x *expiries) plausible(now time.Time) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.server == 0 || now.Sub(x.serverNowLocked()) <= clockMargin
}

// hold notes why nothing is removed for now ("" ends it), and reports
// whether that changed.
func (x *expiries) hold(why string) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	changed := (x.held == "") != (why == "")
	x.held = why
	return changed
}

// troubles is what `wacli doctor` should show.
func (x *expiries) troubles() []string {
	x.mu.Lock()
	defer x.mu.Unlock()
	out := append([]string(nil), x.problems...)
	if x.held != "" {
		out = append(out, x.held)
	}
	return out
}

// flush writes the list if it changed; a failure leaves it marked, so the
// next flush tries again. It runs before every write of a chat's files
// (archive.SetBeforeWrite), which fails with it: an entry never reaches
// the disk before the time it goes at.
func (x *expiries) flush() error { return x.save(false) }

// save is flush, also (with all) when only the server's time moved on,
// which isn't worth a write of its own for every message.
func (x *expiries) save(all bool) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	if !x.dirty && !(all && x.server != x.savedServer) {
		return nil
	}
	saved := expiryFile{ServerTime: x.server, Messages: make([]*expiring, 0, len(x.items))}
	for _, e := range x.items {
		saved.Messages = append(saved.Messages, e)
	}
	err := fsutil.WriteAtomic(x.path, x.tmp, 0o600, func(w *bufio.Writer) error {
		return json.NewEncoder(w).Encode(saved)
	})
	if err != nil {
		x.logf("warning: saving %s: %v", x.path, err)
		return err
	}
	x.dirty, x.savedServer = false, x.server
	return nil
}

// vanishing settles what a message's timer means for it, before anything is
// written. It reports false for a message that must not be archived: one
// removed when its time was up (it doesn't come back, as itself or as
// "deleted"), or one that arrives with its time already up.
//
// A time is recorded only for a message about to enter its folder. One
// already there keeps what it has, a time or none, whatever arrives later
// under its ID: anyone can send a message again with a timer on it, and
// history can give a timer to a message saved before wacli recorded them.
// The time is on disk before the entry (flush runs before every chat
// write), so no message is ever saved without the time it came with.
//
// WhatsApp counts the timer from when the message was sent, so it goes at
// its timestamp plus its timer, or later if the phone says so (history).
// A live edit or delete carries its own time, not the message's. c is nil
// for a chat not archived yet.
func (a *Archiver) vanishing(ctx context.Context, b *batch, c *archive.Chat, pm wa.ParsedMessage) bool {
	chat := a.chatKey(ctx, pm.Chat).String()
	if a.expiry.wasRemoved(chat, pm.ID) {
		return false
	}
	if c != nil && c.Has(pm.ID) {
		if pm.Kept {
			a.expiry.keep(chat, pm.ID, true, false, a.now())
		}
		return true
	}
	if pm.Timer <= 0 || b == nil && (pm.Edited || pm.Revoked) {
		return true
	}
	at := pm.Timestamp.Add(pm.Timer)
	if pm.Expires.After(at) {
		at = pm.Expires
	}
	now := a.now()
	if !pm.Kept && !at.After(now) && a.expiry.plausible(now) {
		a.expiry.drop(chat, pm.ID, now)
		if b == nil {
			_ = a.expiry.flush()
		}
		return false
	}
	a.expiry.note(chat, pm.ID, at.Unix(), pm.Kept)
	return true
}

// keepInChat applies a "keep in chat" change to a disappearing message:
// WhatsApp keeps a kept message past its timer, until that is undone.
func (a *Archiver) keepInChat(ctx context.Context, pm wa.ParsedMessage) {
	if pm.Chat.IsEmpty() || skipChat(pm.Chat) {
		return
	}
	a.expiry.keep(a.chatKey(ctx, pm.Chat).String(), pm.KeepID, pm.Keep, true, a.now())
	_ = a.expiry.flush()
}

// expire removes the disappearing messages whose time is up: the line
// leaves _chat.txt, the row its index, the file the folder, and a download
// still running finds no entry to give its file to. A removal that fails is
// tried again the next time. Nothing is removed while this computer's
// clock can't be trusted (plausible).
func (a *Archiver) expire() {
	now := a.now()
	if !a.expiry.plausible(now) {
		why := fmt.Sprintf("disappearing messages are not being removed: this computer's clock (%s) is more than a day ahead of the last time WhatsApp gave; they go again once a message or receipt confirms the time, or the clock is set right",
			now.Format("2006-01-02 15:04"))
		if a.expiry.hold(why) {
			a.logf("%s", why)
		}
		return
	}
	a.expiry.hold("")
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
		if e, ok := c.Get(x.ID); ok {
			if x.Line != "" && contentSum(e) != x.Line {
				// The line under this ID isn't the message's any more: after
				// a crash or a hand edit, loading pairs lines and IDs by
				// their times, and two of the same second can swap. Removing
				// is for good, so the line stays.
				a.logf("warning: a disappearing message in %s reached its time, but the line saved under its ID shows something else (the files were repaired or edited by hand); nothing was removed", c.Name())
				a.expiry.drop(x.Chat, x.ID, now)
				continue
			}
			if row, ok := c.Row(x.ID); ok {
				a.expiry.sign(x.Chat, x.ID, row.TS, e.Signature())
			}
		}
		gone, err := c.Remove(x.ID) // saves the list first (flush)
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
	_ = a.expiry.save(true)
	a.timers.flush()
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
