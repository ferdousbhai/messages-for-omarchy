package tgarchiver

import (
	"bufio"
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
}

// gap is the messages with Floor < id < Before, still to be paged.
type gap struct {
	Before int `json:"before"`
	Floor  int `json:"floor"`
}

func (h *chatHistory) complete() bool { return h.Done && len(h.Gaps) == 0 }

type history struct {
	path, tmp string
	logf      func(string, ...any)

	mu        sync.Mutex
	chats     map[tgexport.PeerID]*chatHistory
	order     []tgexport.PeerID        // the chat list's: most recent first
	failed    map[tgexport.PeerID]bool // not paged again in this run
	walked    map[tgexport.PeerID]int  // pages of its walk fetched in this run
	reconcile bool                     // the chat list is to be compared again
	listed    bool                     // it was compared at least once
	dirty     bool
	wake      chan struct{}

	// page serializes paging: one chat at a time, one page at a time.
	page sync.Mutex
}

func loadHistory(path, tmp string, logf func(string, ...any)) *history {
	h := &history{
		path: path, tmp: tmp, logf: logf, chats: map[tgexport.PeerID]*chatHistory{},
		failed: map[tgexport.PeerID]bool{}, walked: map[tgexport.PeerID]int{}, reconcile: true, wake: make(chan struct{}, 1),
	}
	data, err := os.ReadFile(path)
	if err == nil && json.Unmarshal(data, &h.chats) != nil {
		// Paging starts over; what is saved stays, and is only seen again.
		logf("warning: %s was unreadable; history is paged from the start again", path)
		h.chats = map[tgexport.PeerID]*chatHistory{}
	}
	return h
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
	data, err := json.Marshal(h.chats)
	if err == nil {
		err = fsutil.WriteAtomic(h.path, h.tmp, 0o600, func(w *bufio.Writer) error {
			_, err := w.Write(data)
			return err
		})
	}
	if h.dirty = err != nil; err != nil {
		h.logf("warning: how far history got was not saved: %v", err)
	}
}

func (h *history) getLocked(peer tgexport.PeerID) *chatHistory {
	c, ok := h.chats[peer]
	if !ok {
		c = &chatHistory{}
		h.chats[peer] = c
	}
	return c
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

// next is the chat to page now: one with a gap first (what is missing
// there is newer), then, by the chat list's order, the chat whose walk has
// had the fewest rounds of pages in this run.
func (h *history) next() (tgexport.PeerID, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	var walk tgexport.PeerID
	for _, peer := range h.order {
		c, ok := h.chats[peer]
		if !ok || h.failed[peer] {
			continue
		}
		if len(c.Gaps) > 0 {
			return peer, true
		}
		if !c.Done && (walk == "" || h.walked[peer]/roundPages < h.walked[walk]/roundPages) {
			walk = peer
		}
	}
	if walk != "" {
		h.walked[walk]++
	}
	return walk, walk != ""
}

// left counts the chats whose history is not all saved yet.
func (h *history) left() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, peer := range h.order {
		if c, ok := h.chats[peer]; ok && !c.complete() && !h.failed[peer] {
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
	var chats map[tgexport.PeerID]*chatHistory
	data, err := os.ReadFile(filepath.Join(root, metaDir, "history.json"))
	if err != nil || json.Unmarshal(data, &chats) != nil {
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
// That covers whatever no event told: a channel Telegram could not replay
// while a handler failed, a state file lost, a long time away.
func (a *Archiver) Reconcile(ctx context.Context) error {
	h := a.hist
	h.mu.Lock()
	h.reconcile = false
	h.mu.Unlock()
	var order []tgexport.PeerID
	states := map[tgexport.PeerID]chatRead{}
	err := a.conn.Dialogs(ctx, func(d tg.Dialog) error {
		chat, ok, err := a.chatOf(d.Peer)
		if err != nil || !ok {
			return err
		}
		peer := chat.Peer()
		a.renamed(d.Peer)
		order = append(order, peer)
		states[peer] = chatRead{
			Unread: d.UnreadCount > 0, Mark: d.UnreadMark, ReadMax: d.ReadInboxMaxID,
			MuteUntil: unixOrZero(d.MuteUntil), Archived: d.Archived,
		}
		if _, last, _ := chat.Bounds(); d.TopMessage > int(last) {
			h.addGap(peer, d.TopMessage+1, int(last))
		}
		return nil
	})
	if err != nil {
		h.wantReconcile()
		return err
	}
	a.unread.seed(states)
	h.mu.Lock()
	for _, peer := range order {
		h.getLocked(peer)
	}
	h.order, h.listed = order, true
	h.saveLocked()
	h.mu.Unlock()
	a.touch()
	return nil
}

func unixOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

// pageOnce fetches and saves one page of a chat's history: of its newest
// gap if it has one, else of the walk back to its beginning. It reports how
// many messages were new and whether the chat has more to page.
func (a *Archiver) pageOnce(ctx context.Context, peer tgexport.PeerID) (added int, more bool, err error) {
	h := a.hist
	h.page.Lock()
	defer h.page.Unlock()
	tgPeer, ok := TGPeer(peer)
	if !ok {
		return 0, false, errors.New("not a chat id: " + string(peer))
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
		return 0, false, nil
	}
	page, err := a.conn.History(ctx, tgPeer, before, pageSize)
	if err != nil {
		return 0, true, err
	}
	a.touch()
	oldest := 0
	var msgs []tg.Message
	for _, m := range page.Messages {
		if oldest == 0 || m.ID < oldest {
			oldest = m.ID
		}
		if m.ID > floor && m.Peer == tgPeer {
			msgs = append(msgs, m)
		}
	}
	if len(msgs) > 0 {
		chat, err := a.store.Chat(peer)
		if err != nil {
			return 0, true, err
		}
		if added, err = a.put(chat, msgs, a.names(page.Peers), fromHistory); err != nil {
			return 0, true, err
		}
	}
	// The cursor moves only once the page is on disk: stopped before that,
	// the same page is asked for again.
	h.mu.Lock()
	defer h.mu.Unlock()
	cur := h.getLocked(peer)
	end := len(page.Messages) == 0 || (before != 0 && oldest >= before)
	switch {
	case inGap:
		if i := slices.Index(cur.Gaps, c.Gaps[0]); i >= 0 {
			if end || oldest <= floor+1 {
				cur.Gaps = slices.Delete(cur.Gaps, i, i+1)
			} else {
				cur.Gaps[i].Before = oldest
			}
		}
	case end:
		cur.Done = true
	default:
		cur.Before = oldest
	}
	h.saveLocked()
	return added, !cur.complete(), nil
}

// Work is what runs beside the event handler while the account is
// connected: downloads, the comparison with the chat list, and the paging
// of older history, one page of one chat at a time. It returns when ctx is
// done.
func (a *Archiver) Work(ctx context.Context) error {
	a.connected(true)
	defer a.connected(false)
	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Go(func() { a.Fetch(ctx) })
	h := a.hist
	retry := time.Second
	for ctx.Err() == nil {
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
		peer, ok := h.next()
		if !ok {
			select {
			case <-ctx.Done():
			case <-h.wake:
			}
			continue
		}
		if _, _, err := a.pageOnce(ctx, peer); err != nil && ctx.Err() == nil {
			a.pageFailed(ctx, peer, err)
		}
		a.rest(ctx, a.opts.PagePause)
	}
	return nil
}

// pageFailed waits out what will pass (a flood wait, a lost connection)
// and sets aside, for this run, a chat that cannot be read.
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
		a.logf("%s: its history is left for the next start: %v", info.Folder, err)
		a.hist.mu.Lock()
		a.hist.failed[peer] = true
		a.hist.mu.Unlock()
	}
}

// rest waits for d, counting as activity: a sync that exits when idle does
// not take a wait Telegram asked for as the end of the work.
func (a *Archiver) rest(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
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
		var added int
		added, more, err = a.pageOnce(ctx, peer)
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
		res.Pages++
		res.Added += added
		if more {
			a.rest(ctx, a.opts.PagePause)
			if err = ctx.Err(); err != nil {
				break
			}
		}
	}
	a.hist.mu.Lock()
	res.Done = a.hist.getLocked(peer).complete()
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
