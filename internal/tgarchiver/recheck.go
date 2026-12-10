package tgarchiver

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"math"
	"path/filepath"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/tg"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
)

// Comparing what is saved with what Telegram still has is the one place
// where this tool removes saved messages without Telegram having told it
// to, message by message. It happens after Telegram could not replay what
// was missed (deletes may have been among it), and for everything now and
// then. So it is cautious by construction:
//
//   - Evidence. A message is taken for deleted only when Telegram answers
//     the question about its id with an explicit "no such message"
//     (tg.Found.Gone). An id the answer leaves out, gives as another chat's,
//     or an answer of an unknown kind (tg.Found.Unknown), a count that does
//     not add up, or an error (a channel left or made private, a restricted
//     peer) is "not known": nothing is removed, the batch is asked again
//     later, and after recheckTries failures the pass is given up with a
//     note for doctor.
//   - Nothing else is taken from the answer but a timer the saved copy has
//     no record of and a file that was never fetched. What is saved stays
//     as saved: its text, and the names known when it was saved.
//   - Nothing is removed until the pass is over, and then only if it is a
//     few: at most recheckFew messages or one in recheckShare of those
//     asked about, whichever is more, and never every message asked about. More than
//     that means the chat was cleared or deleted in Telegram, or something
//     is wrong; the saved copy is kept as it is and doctor says so.
//   - Bounded. After a gap only the messages of the recheckWindow before
//     the chat's newest saved one are asked about; everything, at most
//     once per fullEvery per chat, when there is nothing else to do. A
//     pass under way is never begun again; one request of recheckSize ids
//     at a time, at history's pace.

const (
	recheckSize   = 100                 // ids per request
	recheckWindow = 30 * 24 * time.Hour // how far back a pass after a gap goes
	fullEvery     = 30 * 24 * time.Hour // how often everything is compared
	fullSpread    = 7 * 24 * time.Hour  // over which the chats' turns are spread
	recheckFew    = 50                  // a pass may remove this many messages,
	recheckShare  = 10                  // or one in this many of the chat's
	recheckTries  = 5                   // failures before a pass is given up
)

// recheckState is a chat's comparison, in history.json.
type recheckState struct {
	// Recheck: the saved messages with an id lower than this are still to
	// be asked about; 0 when no pass is under way.
	Recheck int `json:"recheck,omitempty"`
	// RecheckFloor: the pass ends at ids not above this (0: the beginning).
	RecheckFloor int `json:"recheck_floor,omitempty"`
	// RecheckQuiet: a pass of everything, done when there is nothing else
	// to do; the chat's history counts as complete meanwhile.
	RecheckQuiet bool `json:"recheck_quiet,omitempty"`
	// RecheckGone are the ids Telegram said are gone, so far in this pass;
	// RecheckAsked is how many were asked about, RecheckOf how many
	// messages the chat held when the pass began.
	RecheckGone  []int64 `json:"recheck_gone,omitempty"`
	RecheckAsked int     `json:"recheck_asked,omitempty"`
	RecheckOf    int     `json:"recheck_of,omitempty"`
	// RecheckAgain: a gap came while a pass was under way; the recent
	// messages are compared once more when it is over.
	RecheckAgain bool `json:"recheck_again,omitempty"`
	// FullChecked is when everything was last compared (unix seconds), or
	// when the chat was first saved.
	FullChecked int64 `json:"full_checked,omitempty"`
}

// fullDue reports whether the chat's turn for a comparison of everything
// has come: fullEvery after the last, plus a part of fullSpread that is the
// chat's own, so that the chats of an account do not all come at once.
func (c *chatHistory) fullDue(peer tgexport.PeerID, now time.Time) bool {
	h := fnv.New32a()
	h.Write([]byte(peer))
	own := time.Duration(h.Sum32()%1000) * fullSpread / 1000
	return now.Sub(time.Unix(c.FullChecked, 0)) > fullEvery+own
}

// begin starts a pass over the saved ids in (floor, below), unless one is
// under way: that one is never begun again (it would not end while gaps
// keep coming), and the recent messages are compared once more after it.
func (h *history) beginRecheck(peer tgexport.PeerID, below, floor, of int, quiet bool) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	c := h.getLocked(peer)
	switch {
	case below <= floor+1:
		return false
	case c.Recheck > 0 && c.RecheckQuiet && !quiet:
		// A gap does not wait for the comparison of everything, which has
		// the lowest turn: that one gives way, and comes again in its time.
	case c.Recheck > 0:
		if !quiet && !c.RecheckAgain {
			c.RecheckAgain = true
			h.saveLocked()
		}
		return false
	}
	c.recheckState = recheckState{Recheck: below, RecheckFloor: floor, RecheckOf: of, RecheckQuiet: quiet, FullChecked: c.FullChecked}
	h.saveLocked()
	h.poke()
	return true
}

// recheckRecent has the chat's recent messages compared with Telegram: the
// ones of recheckWindow before its newest. What a gap hid is far more
// likely there than years back, and a large group is not asked about from
// its first message each time the computer slept.
func (a *Archiver) recheckRecent(chat *tgexport.Chat) {
	if st, ok := recent(chat); ok {
		a.hist.beginRecheck(chat.Peer(), st.Recheck, st.RecheckFloor, st.RecheckOf, false)
	}
}

// recent is a pass over the chat's recent messages, if it has any.
func recent(chat *tgexport.Chat) (recheckState, bool) {
	_, last, ok := chat.Bounds()
	if !ok {
		return recheckState{}, false
	}
	floor := int64(0)
	if newest, err := chat.Message(last); err == nil {
		floor = idBefore(chat, newest.Date.Add(-recheckWindow))
	}
	return recheckState{Recheck: int(last) + 1, RecheckFloor: int(floor), RecheckOf: chat.Len()}, floor < last
}

// recheckAll has every message of the chat compared.
func (a *Archiver) recheckAll(chat *tgexport.Chat, quiet bool) bool {
	_, last, ok := chat.Bounds()
	return ok && a.hist.beginRecheck(chat.Peer(), int(last)+1, 0, chat.Len(), quiet)
}

// idBefore is the highest id of the chat's messages sent before t (0 if
// none was): ids and dates rise together, near enough.
func idBefore(chat *tgexport.Chat, t time.Time) int64 {
	ids := chat.IDsBelow(math.MaxInt64, chat.Len()) // highest first
	lo, hi := 0, len(ids)
	for lo < hi {
		mid := (lo + hi) / 2
		m, err := chat.Message(ids[mid])
		if err != nil || !m.Date.Before(t) {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	if lo == len(ids) {
		return 0
	}
	return ids[lo]
}

// errNotKnown: an answer that does not say, for every id asked about,
// whether the message is there.
var errNotKnown = errors.New("Telegram's answer does not account for every message asked about")

// recheckOnce asks about the next batch of a chat's pass, newest first, or
// begins the chat's comparison of everything if it is due; and ends the
// pass when it has reached its floor.
func (a *Archiver) recheckOnce(ctx context.Context, peer tgexport.PeerID) error {
	h := a.hist
	h.page.Lock()
	defer h.page.Unlock()
	chat, err := a.store.Chat(peer)
	if err != nil {
		return err
	}
	h.mu.Lock()
	st := h.getLocked(peer).recheckState
	h.mu.Unlock()
	if st.Recheck == 0 {
		if !a.recheckAll(chat, true) { // an empty chat: its turn is over
			a.endRecheck(chat, nil, 0, true)
		}
		return nil
	}
	tgPeer, ok := TGPeer(peer)
	var ids []int64
	for _, id := range chat.IDsBelow(int64(st.Recheck), recheckSize) {
		if id > int64(st.RecheckFloor) {
			ids = append(ids, id)
		}
	}
	if !ok || len(ids) == 0 {
		return a.endRecheck(chat, st.RecheckGone, st.RecheckAsked, st.RecheckFloor == 0)
	}
	ask := make([]int, len(ids))
	for i, id := range ids {
		ask[i] = int(id)
	}
	found, err := a.conn.Messages(ctx, tgPeer, ask)
	if err != nil {
		return err
	}
	a.touch()
	if len(found.Unknown) > 0 || len(found.Messages)+len(found.Gone) != len(ids) {
		return fmt.Errorf("%w (%d asked, %d there, %d gone, %d not told)", errNotKnown, len(ids), len(found.Messages), len(found.Gone), len(found.Unknown))
	}
	asked := map[int]bool{}
	for _, id := range ask {
		asked[id] = true
	}
	for _, id := range found.Gone {
		if !asked[id] {
			return fmt.Errorf("%w (an id not asked about)", errNotKnown)
		}
	}
	a.refresh(chat, found.Messages, a.names(found.Peers))

	h.mu.Lock()
	cur, ok := h.chats[peer]
	if !ok || cur.Recheck != st.Recheck { // deleted meanwhile, or begun anew
		h.mu.Unlock()
		return nil
	}
	for _, id := range found.Gone {
		cur.RecheckGone = append(cur.RecheckGone, int64(id))
	}
	cur.RecheckAsked += len(ids)
	cur.Recheck = int(ids[len(ids)-1])
	delete(h.recheckFails, peer) // a batch that could be told: the failures were not in a row
	gone, askedSoFar := cur.RecheckGone, cur.RecheckAsked
	// Past what a pass may remove, there is no use in asking on.
	over := len(gone) > allowance(cur.RecheckOf)
	h.saveLocked()
	h.mu.Unlock()
	if over || len(ids) < recheckSize {
		return a.endRecheck(chat, gone, askedSoFar, st.RecheckFloor == 0 && !over)
	}
	return nil
}

// allowance is how many messages a pass that asked about so many may
// remove. (While a pass is under way the count is the chat's, which no pass
// asks about more than: past that there is no use in asking on.)
func allowance(asked int) int { return max(recheckFew, asked/recheckShare) }

// refresh takes from Telegram's present view of saved messages the two
// things the saved copy may lack: when a message under an auto-delete timer
// goes, and a file that was never fetched. The saved message itself is not
// touched.
func (a *Archiver) refresh(chat *tgexport.Chat, msgs []tg.Message, n names) {
	a.mu.Lock()
	defer a.mu.Unlock()
	defer a.media.commit()
	peer := chat.Peer()
	noted := false
	for i := range msgs {
		m := &msgs[i]
		id := int64(m.ID)
		cur, _, err := a.current(chat, id)
		if err != nil || cur == nil {
			continue
		}
		if m.TTLPeriod > 0 {
			noted = a.expiry.note(peer, id, m.Date.Add(time.Duration(m.TTLPeriod)*time.Second).Unix()) || noted
		}
		if it := a.convert(m, n); it.fetch != nil && awaitsFile(cur, it.em) {
			a.media.sync(peer, id, it.fetch)
		}
	}
	if noted {
		a.expiry.flush()
	}
}

// endRecheck ends a chat's pass: the messages Telegram said are gone are
// removed if they are few; if they are many, or all that were asked about,
// the chat is left as it is and doctor is told.
func (a *Archiver) endRecheck(chat *tgexport.Chat, gone []int64, asked int, full bool) error {
	h := a.hist
	peer := chat.Peer()
	folder := filepath.Base(chat.Dir())
	h.mu.Lock()
	cur, ok := h.chats[peer]
	of := 0
	if ok {
		of = cur.RecheckOf
	}
	h.mu.Unlock()
	if !ok || chat.Gone() {
		return nil // deleted meanwhile
	}
	note := ""
	switch {
	case len(gone) == 0:
	case len(gone) > allowance(min(of, asked)) || len(gone) == asked:
		note = fmt.Sprintf("%s: %d of the %d messages asked about are no longer in Telegram (the chat was cleared or deleted there, or a great many messages were deleted at once); the saved copy is kept as it is. To have the folder hold only what Telegram still has, stop the sync, delete the chat's folder and start the sync again", folder, len(gone), asked)
		a.logf("%s", note)
	default:
		if err := a.remove(chat, gone); err != nil {
			a.logf("%s: %v; its messages are compared again later", folder, err)
			return err
		}
		a.logf("%s: %d messages are no longer in Telegram and were removed", folder, len(gone))
	}
	next, again := recent(chat) // for a gap that came while this pass was under way
	h.mu.Lock()
	defer h.mu.Unlock()
	if cur, ok = h.chats[peer]; !ok {
		return nil
	}
	again = again && cur.RecheckAgain
	checked := cur.FullChecked
	if full {
		checked = time.Now().Unix()
	}
	cur.recheckState = recheckState{FullChecked: checked}
	if again {
		next.FullChecked = checked
		cur.recheckState = next
	}
	cur.Note = note
	delete(h.recheckFails, peer)
	h.saveLocked()
	return nil
}

// recheckFailed counts a batch that could not be told; after recheckTries
// in a row the pass is given up, with nothing removed, and doctor is told.
func (a *Archiver) recheckFailed(peer tgexport.PeerID, err error) (gaveUp bool) {
	h := a.hist
	h.mu.Lock()
	defer h.mu.Unlock()
	// What passes by itself is waited out, not counted: a flood wait, a
	// connection lost, the work being stopped.
	var flood *tg.FloodWaitError
	if errors.As(err, &flood) || errors.Is(err, tg.ErrNotConnected) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	h.recheckFails[peer]++
	if h.recheckFails[peer] < recheckTries {
		return false
	}
	info, _ := a.store.Info(peer)
	cur, ok := h.chats[peer]
	if !ok {
		return true // deleted meanwhile
	}
	cur.recheckState = recheckState{FullChecked: time.Now().Unix()} // its next turn comes in its time
	cur.Note = fmt.Sprintf("%s: could not be compared with Telegram (%v); nothing was removed, and it is tried again in about a month", info.Folder, err)
	delete(h.recheckFails, peer)
	h.saveLocked()
	a.logf("%s", cur.Note)
	return true
}
