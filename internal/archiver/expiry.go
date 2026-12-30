package archiver

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/internal/chatfile"
	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
	"github.com/ferdousbhai/messages-for-omarchy/internal/wa"
	"go.mau.fi/whatsmeow/types"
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
	// time and whenever wacli changes the line: it tells the message from
	// others of the same second (see removable).
	Line string `json:"line,omitempty"`
	// From is the sender's name as its line was written.
	From string `json:"from,omitempty"`
	// TS and Sig are a removed message's time and its line's signature
	// (archive.Entry.Signature): how an import knows its line again.
	TS  int64  `json:"ts,omitempty"`
	Sig string `json:"sig,omitempty"`
}

// live reports a disappearing message still in its folder: its time is
// known and it was not removed.
func (e *expiring) live() bool { return e.Gone == 0 && e.At != 0 }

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
	mono                func() time.Time // the clock that can't be set (a test's otherwise)
	problems            []string         // found while loading
	held                string           // why nothing is being removed now, or ""
	stuck               map[string]bool  // due, but not safely told from a neighbour (see removable)
}

// expiryFile is the file's content.
type expiryFile struct {
	ServerTime int64       `json:"server_time,omitempty"`
	Messages   []*expiring `json:"messages"`
}

// expiriesAside is what `wacli doctor` says of a list set aside.
const expiriesAside = "the list of disappearing messages was unreadable and was set aside as %s: the messages it listed are not removed when their time is up (delete that file to dismiss this)"

func loadExpiries(root, tmp string, logf func(string, ...any)) (*expiries, error) {
	x := &expiries{path: filepath.Join(root, ".wacli", "expiring.json"), tmp: tmp, logf: logf, items: map[string]*expiring{}, gone: map[string]map[int64][]string{}, mono: time.Now, stuck: map[string]bool{}}
	x.problems = asideProblems(x.path, expiriesAside)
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
		x.problems = asideProblems(x.path, expiriesAside)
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
	return ok && e.live()
}

// any reports whether a disappearing message was seen in the chat, there now
// or gone within rememberGone.
func (x *expiries) any(chat string) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	for _, e := range x.items {
		if e.Chat == chat {
			return true
		}
	}
	return false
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

// from records the sender's name a disappearing message's line is written
// with.
func (x *expiries) from(chat, id, name string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if e, ok := x.items[chat+"|"+id]; ok && e.live() && e.From != name {
		e.From, x.dirty = name, true
	}
}

// line records what a disappearing message's line shows, or shows now that
// it was edited or deleted for everyone.
func (x *expiries) line(chat, id, sum string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if e, ok := x.items[chat+"|"+id]; ok && e.live() && e.Line != sum {
		e.Line, x.dirty = sum, true
	}
}

// resign records what message id's line shows now, after wacli changed it
// (an edit, an empty line filled in), if it is a disappearing message.
func (a *Archiver) resign(c *archive.Chat, id string) {
	if !a.expiry.pending(c.JID(), id) {
		return
	}
	if e, ok := c.Get(id); ok {
		a.expiry.line(c.JID(), id, contentSum(e))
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

// forget records the chat's disappearing messages as gone, or with ids
// only those messages: the chat, or they, were deleted, and a copy that
// arrives later writes nothing. A "keep" waiting for one of them goes.
func (x *expiries) forget(chat string, ids map[string]bool, now time.Time) {
	x.mu.Lock()
	defer x.mu.Unlock()
	for k, e := range x.items {
		if e.Chat != chat || ids != nil && !ids[e.ID] || e.Gone != 0 {
			continue
		}
		if e.At == 0 {
			delete(x.items, k)
		} else {
			e.Gone, e.Kept, e.Early = now.Unix(), false, 0
		}
		delete(x.stuck, k)
		x.dirty = true
	}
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
					// Only its own: another message of that second stays known.
					if i := slices.Index(sigs[e.TS], e.Sig); i >= 0 {
						sigs[e.TS] = slices.Delete(sigs[e.TS], i, i+1)
					}
					if len(sigs[e.TS]) == 0 {
						delete(sigs, e.TS)
					}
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
		x.server, x.seenAt = server.Unix(), x.mono()
	}
}

// sawAtConnect takes the server's time as worked out when the connection
// was made (wa.ServerClockSkew), which is known only up to whole weeks: it
// is believed when less than a week has passed since the time last known,
// where only one reading is possible. So a restart needn't wait for a
// message to know the time; after more than a week off it does.
func (x *expiries) sawAtConnect(server time.Time) {
	x.mu.Lock()
	known := x.serverNowLocked()
	ok := x.server != 0 && server.After(known) && server.Sub(known) < 7*24*time.Hour
	x.mu.Unlock()
	if ok {
		x.saw(server)
	}
}

// serverNowLocked is the server's time as far as known: what it last gave,
// plus the time that has passed since by the clock that can't be set.
func (x *expiries) serverNowLocked() time.Time {
	t := time.Unix(x.server, 0)
	if !x.seenAt.IsZero() {
		t = t.Add(x.mono().Sub(x.seenAt)) // monotonic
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
	if n := len(x.stuck); n > 0 {
		out = append(out, fmt.Sprintf("%d disappearing messages reached their time but were not removed: their lines no longer show what was saved, or can't be told from another message of the same second, after the chat's files were repaired (a crash) or edited by hand, and a removal is for good. They are the lines the log names; delete them by hand if they should go", n))
	}
	return out
}

// flush writes the list if it changed; a failure leaves it marked, so the
// next flush tries again. It runs before every write of a chat's files
// (archive.SetBeforeWrite), which fails with it: an entry never reaches
// the disk before the time it goes at.
func (x *expiries) flush() error { return x.save(false) }

// save is flush, also (with all) when only the server's time moved on,
// which isn't worth a write of its own for every message. The time saved is
// the server's as far as known now, what it last gave plus the time passed
// since: a sync that ran all along knows the time when it starts again,
// however long ago the last message was.
func (x *expiries) save(all bool) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	server := x.serverNowLocked().Unix()
	if x.server == 0 {
		server = 0
	}
	if !x.dirty && !(all && server != x.savedServer) {
		return nil
	}
	saved := expiryFile{ServerTime: server, Messages: make([]*expiring, 0, len(x.items))}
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
	x.dirty, x.savedServer = false, server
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
		m, shown := chatfile.Of(c, x.ID)
		row, _ := c.Row(x.ID)
		if e, ok := c.Get(x.ID); ok {
			due := func(id string) bool { return a.expiry.isDue(x.Chat, id, now) }
			jid, _ := types.ParseJID(x.Chat)
			nameNow := a.senderName(context.WithoutCancel(a.ctx), wa.ParsedMessage{Chat: jid, SenderJID: row.Sender, FromMe: row.FromMe})
			if why := removable(x, row, e, c.SameSecond(x.ID), due, nameNow, c.Ambiguous(x.ID)); why != "" {
				// Kept due, and said in `wacli doctor`: forgetting it would
				// leave the message in the folder for good.
				if a.expiry.stick(x.Chat, x.ID, true) {
					a.logf("warning: a disappearing message in %s (%s) reached its time but was not removed: %s", c.Name(), e.Time.Format(a.ar.DateFormat()), why)
				}
				continue
			}
			a.expiry.sign(x.Chat, x.ID, row.TS, e.Signature())
		}
		a.expiry.stick(x.Chat, x.ID, false)
		gone, err := c.Remove(x.ID) // saves the list first (flush)
		if gone {
			removed++
			if shown && m.Kind != "delete" && m.Kind != "" {
				a.watch.Send(chatfile.AsChange(m, "delete", now))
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

// removable says why the line e (row its bookkeeping), saved under a due
// message's ID, can't safely be removed ("" when it can). After a crash or
// a hand edit, loading a chat pairs lines and IDs again by their times, so
// the ID may have passed to another message of the same second. So:
//
//   - a second in which that pairing happened (ambiguous) is not gone by;
//   - the line must carry the sender's name: the one it was written with,
//     or the one the row's sender has now (nameNow), as a line is renamed
//     when a contact is;
//   - what the line shows, recorded when it was saved and at every change
//     wacli makes to it since (contentSum is the same whether its file is
//     there yet or not), must still be what was recorded;
//   - and no other line of that second may be it as well: one could if it
//     shows the same and is from the same sender, and it matters only if
//     that one is to stay. When it is due itself (the photos of an album,
//     sent in one second, all going), either may go first, as both do.
//
// When wacli can't be sure, the line stays and `wacli doctor` says so.
func removable(x expiring, row archive.Row, e archive.Entry, sameSecond []archive.Line, due func(id string) bool, nameNow string, ambiguous bool) string {
	if ambiguous {
		return "the chat's files were once repaired (after a crash, or a hand edit) around the second it was sent in, and its ID may name another message of that second now"
	}
	if x.Line == "" {
		return "" // recorded before lines were
	}
	if sender := archive.CleanName(e.Sender); sender != archive.CleanName(nameNow) && (x.From == "" || sender != archive.CleanName(x.From)) {
		return "the line saved under its ID is under another sender's name (the chat's files were repaired or edited by hand)"
	}
	if contentSum(e) != x.Line {
		return "the line saved under its ID shows something else (the chat's files were repaired or edited by hand)"
	}
	for _, other := range sameSecond {
		if contentSum(other.Entry) == x.Line && sameSender(row, other.Row) && !due(other.Row.ID) {
			return "another message of the same second, one that stays, shows the same, and the two can't be told apart"
		}
	}
	return ""
}

// sameSender reports whether two rows may be one person's: they are unless
// both say who sent them and differ (an imported line's row doesn't say).
func sameSender(a, b archive.Row) bool {
	known := func(r archive.Row) bool { return r.FromMe || r.Sender != "" }
	if !known(a) || !known(b) {
		return true
	}
	return a.FromMe == b.FromMe && (a.FromMe || a.Sender == b.Sender)
}

// isDue reports a disappearing message whose time is up at now and that
// isn't kept: one the sweep removes.
func (x *expiries) isDue(chat, id string, now time.Time) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	e, ok := x.items[chat+"|"+id]
	return ok && e.live() && !e.Kept && e.At <= now.Unix()
}

// stick notes that a due message can't be removed (or can again), and
// reports whether that is news.
func (x *expiries) stick(chat, id string, on bool) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	k := chat + "|" + id
	if x.stuck[k] == on {
		return false
	}
	if on {
		x.stuck[k] = true
	} else {
		delete(x.stuck, k)
	}
	return true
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
