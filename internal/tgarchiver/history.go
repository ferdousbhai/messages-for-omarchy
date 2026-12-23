package tgarchiver

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tg"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
)

// pageSize is how many messages one request for history asks for: the most
// Telegram gives.
const pageSize = 100

// chatHistory is how far a chat's older history has been paged. Kept in
// .tgcli/history.json, so paging goes on where it stopped.
type chatHistory struct {
	// Before: the next page of the walk back to the chat's beginning is the
	// messages older than this id; 0 before the first page, which starts at
	// the newest message.
	Before int `json:"before,omitempty"`
	// Done: the walk reached the beginning.
	Done bool `json:"done,omitempty"`
	// Gaps are newer stretches known to be missing: found when the chat
	// list's newest message is ahead of what is saved, or when Telegram
	// could not replay a channel.
	Gaps []gap `json:"gaps,omitempty"`
	// A comparison of saved messages with what Telegram still has (see
	// recheck.go), when one is under way or wanted.
	recheckState
	// Note is something the owner should know about the chat, for doctor.
	Note string `json:"note,omitempty"`
}

// gap is the messages with Floor < id < Before, still to be paged.
type gap struct {
	Before int `json:"before"`
	Floor  int `json:"floor"`
}

func (h *chatHistory) complete() bool {
	return h.Done && len(h.Gaps) == 0 && (h.Recheck == 0 || h.RecheckQuiet)
}

type history struct {
	path, tmp string
	logf      func(string, ...any)

	mu     sync.Mutex
	chats  map[tgexport.PeerID]*chatHistory
	order  []tgexport.PeerID            // the chat list's: most recent first
	failed map[tgexport.PeerID]*setback // chats whose history could not be read, and when to try again
	walked map[tgexport.PeerID]int      // rounds of its walk fetched in this run
	// recheckFails counts, per chat, comparisons in a row that could not
	// be told.
	recheckFails map[tgexport.PeerID]int
	// floors is each chat's newest saved id as of the start, or of the
	// last account gap: where its missing stretch begins, whatever is saved
	// live before the chat list is compared.
	floors    map[tgexport.PeerID]int64
	reconcile bool // the chat list is to be compared again
	listed    bool // it was compared at least once
	// began: it was compared at least once, in this run or one before.
	// Until then every chat is one Telegram had before tgcli was linked.
	began bool
	dirty bool
	wake  chan struct{}

	// page serializes paging: one chat at a time, one page at a time.
	page sync.Mutex
}

func loadHistory(path, tmp string, logf func(string, ...any)) *history {
	h := &history{
		path: path, tmp: tmp, logf: logf, chats: map[tgexport.PeerID]*chatHistory{},
		failed: map[tgexport.PeerID]*setback{}, walked: map[tgexport.PeerID]int{}, reconcile: true,
		floors: map[tgexport.PeerID]int64{}, recheckFails: map[tgexport.PeerID]int{}, wake: make(chan struct{}, 1),
	}
	data, err := os.ReadFile(path)
	if err == nil {
		chats, began, ok := decodeHistory(data)
		if !ok {
			// Paging starts over; what is saved stays, and is only seen again.
			logf("warning: %s was unreadable; history is paged from the start again", path)
		} else {
			h.chats, h.began = chats, began
		}
	}
	return h
}

// historyFile is history.json: whether the chat list was ever compared, and
// each chat's history.
type historyFile struct {
	Began bool                             `json:"began"`
	Chats map[tgexport.PeerID]*chatHistory `json:"chats"`
}

// decodeHistory reads history.json. A version before began was kept wrote
// the chats alone, keyed by chat id, after the first comparison: then it
// began if any chat is there.
func decodeHistory(data []byte) (chats map[tgexport.PeerID]*chatHistory, began, ok bool) {
	var keys map[string]json.RawMessage
	if json.Unmarshal(data, &keys) != nil {
		return nil, false, false
	}
	if _, current := keys["chats"]; current {
		var f historyFile
		if json.Unmarshal(data, &f) != nil {
			return nil, false, false
		}
		if f.Chats == nil {
			f.Chats = map[tgexport.PeerID]*chatHistory{}
		}
		return f.Chats, f.Began, true
	}
	if json.Unmarshal(data, &chats) != nil {
		return nil, false, false
	}
	if chats == nil {
		chats = map[tgexport.PeerID]*chatHistory{}
	}
	return chats, len(chats) > 0, true
}

// listedNow reports whether the chat list was compared in this run.
func (h *history) listedNow() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.listed
}

// hasBegun reports whether the chat list was ever compared: from then on a
// chat new to the folders is new on Telegram too.
func (h *history) hasBegun() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.began
}

func (h *history) poke() {
	select {
	case h.wake <- struct{}{}:
	default:
	}
}

func (h *history) save() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.dirty {
		h.saveLocked()
	}
}

func (h *history) saveLocked() {
	data, err := json.Marshal(historyFile{Began: h.began, Chats: h.chats})
	if err == nil {
		err = fsutil.WriteFile(h.path, h.tmp, 0o600, data)
	}
	if h.dirty = err != nil; err != nil {
		h.logf("warning: how far history got was not saved: %v", err)
	}
}

func (h *history) getLocked(peer tgexport.PeerID) *chatHistory {
	c, ok := h.chats[peer]
	if !ok {
		c = &chatHistory{}
		c.FullChecked = time.Now().Unix() // new: nothing to compare yet
		h.chats[peer] = c
	}
	return c
}

// forget drops a chat that is gone. A round of its history under way finds
// it gone when it is over, and writes nothing for it (see pageRound).
func (h *history) forget(peer tgexport.PeerID) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.chats, peer)
	delete(h.failed, peer)
	delete(h.walked, peer)
	delete(h.recheckFails, peer)
	delete(h.floors, peer)
	h.order = slices.DeleteFunc(slices.Clone(h.order), func(p tgexport.PeerID) bool { return p == peer })
	h.saveLocked()
}

// notes lists what the owner should know about chats, sorted.
func (h *history) notes() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []string
	for _, c := range h.chats {
		if c.Note != "" {
			out = append(out, c.Note)
		}
	}
	slices.Sort(out)
	return out
}

func (h *history) wantReconcile() {
	h.mu.Lock()
	h.reconcile = true
	h.mu.Unlock()
	h.poke()
}

// addGap notes that the messages between floor and before are missing. A
// chat whose walk has not begun needs no note: it starts at the newest.
func (h *history) addGap(peer tgexport.PeerID, before, floor int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	c := h.getLocked(peer)
	if (!c.Done && c.Before == 0) || before <= floor+1 {
		return
	}
	for i := range c.Gaps {
		if c.Gaps[i].Floor == floor {
			c.Gaps[i].Before = max(c.Gaps[i].Before, before)
			h.saveLocked()
			return
		}
	}
	c.Gaps = append(c.Gaps, gap{Before: before, Floor: floor})
	h.saveLocked()
	h.poke()
}

// roundPages is how many pages of one chat's walk are fetched before the
// other chats get their turn: a group with years of history does not keep
// the smaller chats waiting for theirs.
const roundPages = 10

// setback is a chat whose history could not be read: tried again after
// wait, which doubles up to maxSetback. Under `sync --follow` a process
// lives for months; a chat set aside until the next start would stay so.
type setback struct {
	until time.Time
	wait  time.Duration
}

var (
	firstSetback = time.Minute
	maxSetback   = 3 * time.Hour
)

// setBack notes a failure for peer and returns how long it is set aside.
func (h *history) setBack(peer tgexport.PeerID) time.Duration {
	h.mu.Lock()
	defer h.mu.Unlock()
	sb := h.failed[peer]
	if sb == nil {
		sb = &setback{wait: firstSetback}
		h.failed[peer] = sb
	} else {
		sb.wait = min(sb.wait*2, maxSetback)
	}
	sb.until = time.Now().Add(sb.wait)
	return sb.wait
}

func (h *history) recovered(peer tgexport.PeerID) {
	h.mu.Lock()
	delete(h.failed, peer)
	h.mu.Unlock()
}

// snapshot notes every chat's newest saved id.
func (h *history) snapshot(store *tgexport.Store) {
	floors := map[tgexport.PeerID]int64{}
	for _, info := range store.Chats() {
		if chat, err := store.Chat(info.Peer); err == nil {
			_, last, _ := chat.Bounds()
			floors[info.Peer] = last
		}
	}
	h.mu.Lock()
	h.floors = floors
	h.mu.Unlock()
}

// floor is where peer's missing stretch begins: its newest saved id as
// last noted (used once), else as it is now.
func (h *history) floor(peer tgexport.PeerID, now int64) int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	if f, ok := h.floors[peer]; ok {
		delete(h.floors, peer)
		return min(f, now)
	}
	return now
}

// job is what to do next for a chat's history.
type job int

const (
	pageGap      job = iota // page a newer stretch known to be missing
	recheck                 // compare saved messages with what Telegram has
	pageWalk                // page back toward the chat's beginning
	recheckQuiet            // the same comparison, of everything, now and then
)

// next is what to do now: a chat with a gap first (what is missing there
// is newer), then one whose saved messages are to be compared after a gap,
// then, by the chat list's order, the chat whose walk back has had the
// fewest rounds in this run, and with nothing else to do the comparison of
// everything that each chat gets now and then. A chat set back waits its
// time.
func (h *history) next(now time.Time) (tgexport.PeerID, job, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	var walk, check, quiet tgexport.PeerID
	for _, peer := range h.order {
		c, ok := h.chats[peer]
		if sb := h.failed[peer]; !ok || sb != nil && now.Before(sb.until) {
			continue
		}
		if len(c.Gaps) > 0 {
			return peer, pageGap, true
		}
		switch {
		case c.Recheck > 0 && !c.RecheckQuiet && check == "":
			check = peer
		case quiet == "" && (c.Recheck > 0 && c.RecheckQuiet || c.Recheck == 0 && c.Done && c.fullDue(peer, now)):
			quiet = peer
		}
		if !c.Done && (walk == "" || h.walked[peer] < h.walked[walk]) {
			walk = peer
		}
	}
	if check != "" {
		return check, recheck, true
	}
	if walk != "" {
		h.walked[walk]++
		return walk, pageWalk, true
	}
	return quiet, recheckQuiet, quiet != ""
}

// left counts the chats whose history is not all saved yet.
func (h *history) left() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, peer := range h.order {
		if c, ok := h.chats[peer]; ok && !c.complete() && h.failed[peer] == nil {
			n++
		}
	}
	return n
}

// HistoryLeft counts the chats whose history is not all saved yet, as of
// the last look at the chat list.
func (a *Archiver) HistoryLeft() int { return a.hist.left() }

// HistoryComplete reads, for the account folder root, which chats have all
// their history saved: for commands that only look.
func HistoryComplete(root string) map[tgexport.PeerID]bool {
	out := map[tgexport.PeerID]bool{}
	data, err := os.ReadFile(filepath.Join(root, metaDir, "history.json"))
	if err != nil {
		return out
	}
	chats, _, ok := decodeHistory(data)
	if !ok {
		return out
	}
	for peer, c := range chats {
		out[peer] = c.complete()
	}
	return out
}

// Listed reports whether the chat list has been compared since the start.
func (a *Archiver) Listed() bool {
	a.hist.mu.Lock()
	defer a.hist.mu.Unlock()
	return a.hist.listed && !a.hist.reconcile
}

// Incomplete lists the chats whose history is not all saved yet, most
// recent first.
func (a *Archiver) Incomplete() []tgexport.PeerID {
	h := a.hist
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []tgexport.PeerID
	for _, peer := range h.order {
		if c, ok := h.chats[peer]; ok && !c.complete() {
			out = append(out, peer)
		}
	}
	return out
}

// Reconcile compares the chat list with what is saved: it makes the folder
// of every chat that is saved, follows renames, sets which chats are unread,
// and notes a gap wherever a chat's newest message is ahead of the folder.
// A list read whole also removes the saved chats it does not have that hold
// no message or that the account left (see deletechat.go).
// A chat that began while nothing ran is put before the Screener as one that
// arrives live is (see screen.go); the first comparison ever screens nobody.
// That covers whatever no event told: a channel Telegram could not replay
// while a handler failed, a state file lost, a long time away.
func (a *Archiver) Reconcile(ctx context.Context) error {
	h := a.hist
	h.mu.Lock()
	h.reconcile = false
	began := h.began
	h.mu.Unlock()
	var order []tgexport.PeerID
	states := map[tgexport.PeerID]chatRead{}
	listed := map[tgexport.PeerID]bool{}
	listing, drafted := time.Now(), a.cloudDrafts()
	// Not a chat deleted while the list was read.
	since := func(peer tgexport.PeerID) bool { return a.deletedSince(peer, listing) }
	complete, err := a.conn.Dialogs(ctx, func(d tg.Dialog) error {
		listed[StorePeer(d.Peer.PeerID)] = true
		chat, made, ok, err := a.ensure(d.Peer, since)
		if err != nil || !ok {
			return err
		}
		peer := chat.Peer()
		// Its draft as Telegram has it, also when that is none: one that
		// was sent or dropped on the phone while nothing ran is none here.
		// Not one that changed while the list was read: that is newer.
		if d.Draft != "" || drafted[peer] {
			a.draftSeen(d.Peer.PeerID, d.Draft, d.DraftReplyTo, d.DraftDate, listing, func() bool { return a.redrafted.since(peer, listing) })
		}
		if made && began {
			// New to the folders after the first comparison: it began while
			// nothing ran.
			a.decideNew(peer, d.Peer, d.Last)
		}
		a.renamed(d.Peer)
		order = append(order, peer)
		state := chatRead{
			Unread: d.UnreadCount > 0, Mark: d.UnreadMark, ReadMax: d.ReadInboxMaxID,
			MuteUntil: unixOrZero(d.MuteUntil), Archived: d.Archived,
		}
		if d.Last != nil {
			state.Last = unixOrZero(d.Last.Date)
		}
		states[peer] = state
		// From what was saved at the start (or when Telegram said it could
		// not replay), not from what is saved now: a message that arrived
		// live in between would hide the stretch before it.
		_, last, _ := chat.Bounds()
		if floor := h.floor(peer, last); d.TopMessage > int(floor) {
			h.addGap(peer, d.TopMessage+1, int(floor))
		}
		return nil
	})
	if err != nil {
		h.wantReconcile()
		return err
	}
	// Exclude any chat deleted while Dialogs was in flight so seeding cannot
	// resurrect it in unread.json or history.json.
	kept := order[:0]
	for _, peer := range order {
		if since(peer) {
			delete(states, peer)
			continue
		}
		kept = append(kept, peer)
	}
	order = kept
	was := a.unread.listed()
	a.unread.seed(states, listing)
	h.mu.Lock()
	for _, peer := range order {
		if !since(peer) {
			h.getLocked(peer)
		}
	}
	h.order, h.listed, h.began = order, true, true
	h.saveLocked()
	h.mu.Unlock()
	if complete {
		a.dropUnlisted(listed, was, listing)
	}
	a.touch()
	return nil
}

func unixOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

// pageRound fetches up to maxPages pages of a chat's history, of its newest
// gap if it has one, else of the walk back to its beginning, and saves them
// together: older messages rewrite result.json, and a round costs one
// rewrite, not one per page. It reports how many messages were new, how
// many pages were fetched and whether the chat has more to page.
func (a *Archiver) pageRound(ctx context.Context, peer tgexport.PeerID, maxPages int) (added, pages int, more bool, err error) {
	h := a.hist
	h.page.Lock()
	defer h.page.Unlock()
	tgPeer, ok := TGPeer(peer)
	if !ok {
		return 0, 0, false, errors.New("not a chat id: " + string(peer))
	}
	if _, saved := a.store.Info(peer); !saved {
		return 0, 0, false, nil // deleted: it has no history to page
	}
	h.mu.Lock()
	c := *h.getLocked(peer)
	c.Gaps = slices.Clone(c.Gaps)
	h.mu.Unlock()
	inGap := len(c.Gaps) > 0
	before, floor := c.Before, 0
	if inGap {
		before, floor = c.Gaps[0].Before, c.Gaps[0].Floor
	} else if c.Done {
		return 0, 0, false, nil
	}
	// From here until the pages are saved, a message deleted is noted, and
	// is not saved from a page fetched before its delete.
	defer a.takeOff(peer)()
	var (
		msgs  []tg.Message
		peers []tg.Peer
		end   bool
	)
	for pages < maxPages && !end {
		if pages > 0 {
			if a.rest(ctx, a.opts.PagePause); ctx.Err() != nil {
				break
			}
		}
		page, perr := a.conn.History(ctx, tgPeer, before, pageSize)
		if perr != nil {
			if pages == 0 {
				return 0, 0, true, perr
			}
			break // what came is saved; the rest is asked for again
		}
		pages++
		a.touch()
		oldest := 0
		for _, m := range page.Messages {
			if oldest == 0 || m.ID < oldest {
				oldest = m.ID
			}
			if m.ID > floor && m.Peer == tgPeer {
				msgs = append(msgs, m)
			}
		}
		peers = append(peers, page.Peers...)
		end = len(page.Messages) == 0 || (before != 0 && oldest >= before) || (inGap && oldest <= floor+1)
		if !end {
			before = oldest
		}
	}
	if len(msgs) > 0 {
		chat, err := a.store.Chat(peer)
		if err != nil {
			return 0, pages, true, err
		}
		if added, err = a.put(chat, msgs, a.names(peers), fromHistory); err != nil {
			return 0, pages, true, err
		}
	}
	// The cursor moves only once the pages are on disk: stopped before
	// that, the same pages are asked for again. A chat deleted meanwhile
	// has none.
	h.mu.Lock()
	defer h.mu.Unlock()
	cur, ok := h.chats[peer]
	if !ok {
		return added, pages, false, nil
	}
	switch {
	case inGap:
		if i := slices.Index(cur.Gaps, c.Gaps[0]); i >= 0 {
			if end {
				cur.Gaps = slices.Delete(cur.Gaps, i, i+1)
			} else {
				cur.Gaps[i].Before = before
			}
		}
	case end:
		cur.Done = true
	default:
		cur.Before = before
	}
	h.saveLocked()
	return added, pages, !cur.Done || len(cur.Gaps) > 0, nil
}

// Work is what runs beside the event handler while the account is
// connected: downloads, the comparison with the chat list, and the paging
// of older history, one round of one chat at a time. It returns when ctx
// is done.
func (a *Archiver) Work(ctx context.Context) error {
	a.connected(true)
	defer a.connected(false)
	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Go(func() { a.Fetch(ctx) })
	h := a.hist
	// Each connection begins with the chat list: whatever a failed handler
	// or a lost connection left untold shows there.
	h.wantReconcile()
	retry := time.Second
	for ctx.Err() == nil {
		a.askGone(ctx)
		h.mu.Lock()
		reconcile := h.reconcile
		h.mu.Unlock()
		if reconcile {
			if err := a.Reconcile(ctx); err != nil && ctx.Err() == nil {
				a.logf("the chat list could not be read (%v); trying again in %s", err, retry)
				a.rest(ctx, retry)
				retry = min(retry*2, 5*time.Minute)
				continue
			}
			retry = time.Second
			continue
		}
		peer, what, ok := h.next(time.Now())
		if !ok {
			select {
			case <-ctx.Done():
			case <-h.wake:
			case <-time.After(idleLook):
			}
			continue
		}
		var err error
		if what == recheck || what == recheckQuiet {
			err = a.recheckOnce(ctx, peer)
		} else {
			_, _, _, err = a.pageRound(ctx, peer, roundPages)
		}
		if _, saved := a.store.Info(peer); !saved {
			h.forget(peer) // deleted meanwhile: nothing of it is tried again
			continue
		}
		if (what == recheck || what == recheckQuiet) && err != nil && ctx.Err() == nil && a.recheckFailed(peer, err) {
			err = nil // given up: the chat is not held back for it
		}
		switch {
		case ctx.Err() != nil:
		case err != nil:
			a.pageFailed(ctx, peer, err)
		default:
			h.recovered(peer)
		}
		a.rest(ctx, a.opts.PagePause)
	}
	return nil
}

// idleLook is how often, with nothing to page, Work looks whether a chat
// set back is due again.
var idleLook = 30 * time.Second

// pageFailed waits out what will pass (a flood wait, a lost connection)
// and sets a chat that cannot be read aside for a while.
func (a *Archiver) pageFailed(ctx context.Context, peer tgexport.PeerID, err error) {
	var flood *tg.FloodWaitError
	switch {
	case errors.As(err, &flood):
		a.logf("history is waiting %s, as Telegram asked", flood.Wait.Round(time.Second))
		a.rest(ctx, flood.Wait+time.Second)
	case errors.Is(err, tg.ErrNotConnected):
		a.rest(ctx, 5*time.Second)
	default:
		info, _ := a.store.Info(peer)
		a.logf("%s: its history is tried again in %s: %v", info.Folder, a.hist.setBack(peer), err)
	}
}

// rest waits for d, counting as activity: a sync that exits when idle does
// not take a wait Telegram asked for as the end of the work.
func (a *Archiver) rest(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	if d <= 5*time.Second {
		select {
		case <-ctx.Done():
		case <-t.C:
		}
		return
	}
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			return
		case <-tick.C:
			a.touch()
		}
	}
}

// BackfillResult is what paging a chat's older history did.
type BackfillResult struct {
	Chat   string    `json:"chat"`
	Folder string    `json:"folder"`
	Added  int       `json:"added"`
	Pages  int       `json:"pages"`
	Oldest time.Time `json:"oldest"`
	Done   bool      `json:"done"`
}

// Backfill pages a chat's history until it is complete, or for at most
// pages requests (0: no limit).
func (a *Archiver) Backfill(ctx context.Context, peer tgexport.PeerID, pages int) (BackfillResult, error) {
	info, ok := a.store.Info(peer)
	if !ok {
		return BackfillResult{}, errors.New("no saved chat " + string(peer))
	}
	res := BackfillResult{Chat: string(peer), Folder: info.Folder}
	var err error
	for more := true; more && (pages <= 0 || res.Pages < pages); {
		round := roundPages
		if pages > 0 {
			round = min(round, pages-res.Pages)
		}
		var added, fetched int
		added, fetched, more, err = a.pageRound(ctx, peer, round)
		var flood *tg.FloodWaitError
		if errors.As(err, &flood) && ctx.Err() == nil {
			a.logf("waiting %s, as Telegram asked", flood.Wait.Round(time.Second))
			a.rest(ctx, flood.Wait+time.Second)
			err = nil
			continue
		}
		if err != nil {
			break
		}
		res.Pages += fetched
		res.Added += added
		if more {
			a.rest(ctx, a.opts.PagePause)
			if err = ctx.Err(); err != nil {
				break
			}
		}
	}
	a.hist.mu.Lock()
	if cur, ok := a.hist.chats[peer]; ok {
		res.Done = cur.Done && len(cur.Gaps) == 0
	}
	a.hist.mu.Unlock()
	if chat, cerr := a.store.Chat(peer); cerr == nil {
		if first, _, ok := chat.Bounds(); ok {
			if m, merr := chat.Message(first); merr == nil {
				res.Oldest = m.Date
			}
		}
	}
	return res, err
}
