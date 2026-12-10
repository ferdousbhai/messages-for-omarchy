package tgarchiver

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/tg"
)

// answers lets a test stand between the archiver and what Telegram says
// when asked about messages by id.
type answers struct {
	*fakeConn
	answer func(peer tg.PeerID, ids []int, real tg.Found) (tg.Found, error)
}

func (c answers) Messages(ctx context.Context, peer tg.PeerID, ids []int) (tg.Found, error) {
	real, err := c.fakeConn.Messages(ctx, peer, ids)
	if err != nil || c.answer == nil {
		return real, err
	}
	return c.answer(peer, ids, real)
}

// saved is a fixture with a chat's messages saved and its history
// complete.
func saved(t *testing.T, peer tg.PeerID, n int, date func(id int) time.Time) *fixture {
	t.Helper()
	f := newFixture(t)
	for id := 1; id <= n; id++ {
		m := text(peer, sam, id, fmt.Sprintf("message %d", id))
		if date != nil {
			m.Date = date(id)
		}
		f.conn.history[peer] = append(f.conn.history[peer], m)
	}
	f.conn.dialogs = []tg.Dialog{{Peer: f.conn.peers[peer], TopMessage: n}}
	if peer == me {
		f.conn.dialogs[0].Peer = tg.Peer{PeerID: me, Kind: tg.KindUser}
	}
	f.settle()
	if got := len(f.ids(peer)); got != n {
		t.Fatalf("saved %d of %d", got, n)
	}
	return f
}

// forget makes Telegram no longer have some messages, with no delete told.
func (f *fixture) forget(peer tg.PeerID, ids ...int) {
	f.conn.mu.Lock()
	defer f.conn.mu.Unlock()
	f.conn.history[peer] = slices.DeleteFunc(f.conn.history[peer], func(m tg.Message) bool { return slices.Contains(ids, m.ID) })
}

// gap tells the archiver that Telegram could not replay the chat, and
// waits for what follows to be done.
func (f *fixture) gap(peer tg.PeerID) {
	f.t.Helper()
	top := 0
	f.conn.mu.Lock()
	for _, m := range f.conn.history[peer] {
		top = max(top, m.ID)
	}
	f.conn.mu.Unlock()
	if peer.Type == tg.PeerChannel {
		f.handle(tg.ChannelGap{Channel: peer, TopMessage: top})
	} else {
		f.handle(tg.AccountGap{})
	}
	f.settle()
}

func (f *fixture) problems() string {
	f.t.Helper()
	f.a.writeStatus()
	st, err := ReadStatus(f.root)
	if err != nil {
		f.t.Fatal(err)
	}
	return strings.Join(st.Problems, "\n")
}

// A delete handled while the comparison's answer is on its way is not
// undone by the answer: nothing of the answer is written as a message.
func TestADeleteDuringTheComparisonIsNotUndone(t *testing.T) {
	f := saved(t, harbor, 3, nil)
	once := false
	f.a.conn = answers{f.conn, func(_ tg.PeerID, _ []int, real tg.Found) (tg.Found, error) {
		if !once {
			once = true
			f.forget(harbor, 2)
			f.handle(tg.DeletedMessages{ChannelID: harbor.ID, IDs: []int{2}})
		}
		return real, nil // still holding message 2
	}}
	f.gap(harbor)
	if got := f.ids(harbor); !slices.Equal(got, []int64{1, 3}) {
		t.Errorf("message 2, deleted during the comparison, is saved again: %v", got)
	}
}

// The comparison takes nothing from Telegram's present view but existence,
// a timer and a file never fetched: what was saved stays as saved, the
// names known then included.
func TestTheComparisonKeepsWhatWasSaved(t *testing.T) {
	f := newFixture(t)
	one, two := text(harbor, noor, 1, "one"), text(harbor, sam, 2, "two")
	f.conn.history[harbor] = []tg.Message{one, two}
	f.conn.dialogs = []tg.Dialog{{Peer: f.conn.peers[harbor], TopMessage: 2}}
	f.settle()
	before := f.result(harbor)
	// Since then: Noor deleted her account, Sam's message was edited (the
	// edit missed), reacted to, and put under a timer.
	gone := f.conn.peers[noor]
	gone.Deleted, gone.FirstName, gone.LastName = true, "", ""
	f.conn.mu.Lock()
	f.conn.peers[noor] = gone
	two.Text, two.EditDate, two.Reactions = "two, edited", time.Now(), []tg.Reaction{{Emoji: "👍", Count: 3}}
	two.TTLPeriod = int(time.Since(two.Date)/time.Second) + 3600
	f.conn.history[harbor] = []tg.Message{one, two}
	f.conn.mu.Unlock()
	f.gap(harbor)
	if len(f.conn.asked) == 0 {
		t.Fatal("nothing was compared")
	}
	if after := f.result(harbor); after != before {
		t.Errorf("the comparison changed result.json:\n%s\nwas:\n%s", after, before)
	}
	if got := f.message(harbor, 1).From.Name; got != "Noor Haddad" {
		t.Errorf("the saved sender name became %q", got)
	}
	// The timer, which the saved copy had no record of, is recorded.
	if data := string(mustRead(t, filepath.Join(f.root, ".tgcli", "expiring.json"))); !strings.Contains(data, `"id":2`) {
		t.Errorf("the timer was not recorded: %s", data)
	}
}

// Only Telegram's explicit "no such message" removes a saved message. An
// answer that leaves ids out, gives nothing, gives another chat's message,
// or fails says nothing: nothing is removed, it is asked again, and after
// repeated failures the chat is left as it is, with a note for doctor.
func TestOnlyAnExplicitAnswerRemoves(t *testing.T) {
	oldFirst, oldLook := firstSetback, idleLook
	firstSetback, idleLook = time.Millisecond, time.Millisecond
	defer func() { firstSetback, idleLook = oldFirst, oldLook }()
	for name, answer := range map[string]func(peer tg.PeerID, ids []int, real tg.Found) (tg.Found, error){
		"an empty answer": func(tg.PeerID, []int, tg.Found) (tg.Found, error) { return tg.Found{}, nil },
		"ids left out": func(_ tg.PeerID, _ []int, real tg.Found) (tg.Found, error) {
			real.Messages = real.Messages[:1]
			return real, nil
		},
		"ids not accounted for": func(_ tg.PeerID, ids []int, _ tg.Found) (tg.Found, error) {
			return tg.Found{Unknown: ids}, nil
		},
		"another chat's ids said gone": func(_ tg.PeerID, ids []int, _ tg.Found) (tg.Found, error) {
			f := tg.Found{}
			for _, id := range ids {
				f.Gone = append(f.Gone, id+1000)
			}
			return f, nil
		},
		"the channel was left, or made private": func(tg.PeerID, []int, tg.Found) (tg.Found, error) {
			return tg.Found{}, errors.New("rpc error: CHANNEL_PRIVATE")
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := saved(t, harbor, 3, nil)
			f.forget(harbor, 2) // one really is gone, too
			f.a.conn = answers{f.conn, answer}
			f.conn.asked = nil
			f.handle(tg.ChannelGap{Channel: harbor, TopMessage: 3})
			stop := f.work()
			waitFor(t, "the comparison to be given up", func() bool { return strings.Contains(f.problems(), "could not be compared") })
			stop()
			if got := f.ids(harbor); len(got) != 3 {
				t.Fatalf("removed on no evidence: %v left", got)
			}
			f.conn.mu.Lock()
			tries := len(f.conn.asked)
			f.conn.mu.Unlock()
			if tries != recheckTries {
				t.Errorf("asked %d times, want %d", tries, recheckTries)
			}
			if p := f.problems(); !strings.Contains(p, "Harbor Lights: could not be compared with Telegram") || !strings.Contains(p, "nothing was removed") {
				t.Errorf("doctor is told %q", p)
			}
			if f.a.HistoryLeft() != 0 {
				t.Error("a comparison given up keeps the chat incomplete")
			}
			// With a proper answer later, the one that is gone goes, and
			// the note with it.
			f.a.conn = f.conn
			f.handle(tg.ChannelGap{Channel: harbor, TopMessage: 3})
			stop = f.work()
			waitFor(t, "the message that is gone to go", func() bool { return len(f.ids(harbor)) == 2 })
			stop()
			if got := f.ids(harbor); !slices.Equal(got, []int64{1, 3}) {
				t.Errorf("after a proper answer: %v", got)
			}
			if p := f.problems(); p != "" {
				t.Errorf("the note stayed: %q", p)
			}
		})
	}
}

// A comparison never empties a chat, and never removes many messages at
// once: a chat cleared or deleted on the phone keeps its saved folder.
func TestTheComparisonRemovesOnlyAFew(t *testing.T) {
	check := func(name string, peer tg.PeerID, n int, gone []int, wantLeft int, wantNote bool) {
		t.Run(name, func(t *testing.T) {
			f := saved(t, peer, n, nil)
			before := f.result(peer)
			f.forget(peer, gone...)
			f.gap(peer)
			if got := len(f.ids(peer)); got != wantLeft {
				t.Errorf("%d of %d messages left, want %d", got, n, wantLeft)
			}
			p := f.problems()
			if wantNote != strings.Contains(p, "the saved copy is kept as it is") {
				t.Errorf("doctor is told %q", p)
			}
			if wantNote && f.result(peer) != before {
				t.Error("result.json changed although nothing was to be removed")
			}
			if f.a.HistoryLeft() != 0 {
				t.Error("the chat stays incomplete")
			}
		})
	}
	seq := func(from, to int) []int {
		var out []int
		for id := from; id <= to; id++ {
			out = append(out, id)
		}
		return out
	}
	check("one of three", harbor, 3, []int{2}, 2, false)
	check("all three: the chat was deleted", harbor, 3, seq(1, 3), 3, true)
	check("a private chat deleted on the phone", sam, 40, seq(1, 40), 40, true)
	check("Saved Messages, one deleted", me, 5, []int{3}, 4, false)
	check("a basic group, a few deleted", crew, 120, seq(10, 19), 110, false)
}

// After a gap only the recent messages are asked about, not a large chat
// from its first message; a gap that comes while that is under way does
// not begin it again; and everything is compared now and then, when there
// is nothing else to do.
func TestTheComparisonIsBounded(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	f := saved(t, harbor, 1000, func(id int) time.Time {
		if id <= 750 {
			return now.Add(-2 * 365 * 24 * time.Hour).Add(time.Duration(id) * time.Minute) // years ago
		}
		return now.Add(-20 * 24 * time.Hour).Add(time.Duration(id) * time.Minute) // this month
	})
	f.forget(harbor, 5, 990) // an old one and a recent one, deleted unseen
	f.conn.asked = nil
	// The gap, and another before the first batch was asked.
	f.handle(tg.ChannelGap{Channel: harbor, TopMessage: 1000}, tg.ChannelGap{Channel: harbor, TopMessage: 1000})
	st := f.a.hist.chats[StorePeer(harbor)].recheckState
	if st.Recheck != 1001 || st.RecheckFloor != 750 || !st.RecheckAgain {
		t.Fatalf("after two gaps: %+v", st)
	}
	if err := f.a.recheckOnce(context.Background(), StorePeer(harbor)); err != nil {
		t.Fatal(err)
	}
	f.handle(tg.ChannelGap{Channel: harbor, TopMessage: 1000}) // a third, mid-way
	if got := f.a.hist.chats[StorePeer(harbor)].Recheck; got != 901 {
		t.Fatalf("a gap mid-way moved the cursor to %d", got)
	}
	f.settle()
	// 250 recent messages: three requests, and three more for the gap that
	// came meanwhile. Not ten each.
	want := []string{"channel:301:100", "channel:301:100", "channel:301:50", "channel:301:100", "channel:301:100", "channel:301:49"}
	if !slices.Equal(f.conn.asked, want) {
		t.Errorf("asked %v, want %v", f.conn.asked, want)
	}
	got := f.ids(harbor)
	if slices.Contains(got, 990) || !slices.Contains(got, 5) || len(got) != 999 {
		t.Fatalf("after the comparison of recent messages: %d left", len(got))
	}

	// Its turn for everything has not come: nothing more is asked.
	f.conn.asked = nil
	f.restart()
	f.settle()
	if len(f.conn.asked) != 0 {
		t.Fatalf("everything was compared before its time: %v", f.conn.asked)
	}
	// A month and more later it has, and while it is done the chat counts
	// as complete: nothing waits for it.
	f.a.hist.chats[StorePeer(harbor)].FullChecked = now.Add(-fullEvery - fullSpread - time.Hour).Unix()
	oldLook := idleLook
	idleLook = time.Millisecond
	defer func() { idleLook = oldLook }()
	stop := f.work()
	waitFor(t, "the comparison of everything", func() bool {
		f.conn.mu.Lock()
		defer f.conn.mu.Unlock()
		return len(f.conn.asked) == 10
	})
	if f.a.HistoryLeft() != 0 {
		t.Error("the comparison of everything holds the chat incomplete")
	}
	waitFor(t, "the old message to go", func() bool { return len(f.ids(harbor)) == 998 })
	stop()
	if since := time.Since(time.Unix(f.a.hist.chats[StorePeer(harbor)].FullChecked, 0)); since > time.Minute {
		t.Errorf("its next turn was not set: last compared %s ago", since)
	}
}

// The log of waiting changes is written anew when it has grown well past
// what is waiting: with one chat or another always having a change
// waiting, it never starts over by itself.
func TestTheChangesLogIsCompacted(t *testing.T) {
	oldOver := compactOver
	compactOver = 8
	defer func() { compactOver = oldOver }()
	f := newFixture(t, func(o *Options) { o.FlushEvery = time.Hour })
	f.handle(newMsg(text(sam, sam, 1, "a")), newMsg(text(crew, sam, 3, "c")))
	log := filepath.Join(f.root, ".tgcli", "changes.jsonl")
	f.handle(tg.ReactionsChanged{Peer: sam, MessageID: 1, Reactions: []tg.Reaction{{Emoji: "⏳", Count: 1}}}) // waits throughout
	most := 0
	for i := 1; i <= 40; i++ {
		f.handle(tg.ReactionsChanged{Peer: crew, MessageID: 3, Reactions: []tg.Reaction{{Emoji: "👍", Count: i}}})
		f.a.mu.Lock()
		err := f.a.flushChat(f.chat(crew), nil, nil)
		f.a.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		most = max(most, strings.Count(string(mustRead(t, log)), "\n"))
	}
	if most > compactOver+8 {
		t.Errorf("the log grew to %d lines for one waiting change", most)
	}
	// What waits is still recorded, and written by the next start.
	f.open() // as after a crash
	if m := f.message(sam, 1); len(m.Reactions) != 1 || m.Reactions[0].Emoji != "⏳" {
		t.Errorf("the waiting change was lost: %+v", m.Reactions)
	}
	if m := f.message(crew, 3); len(m.Reactions) != 1 || m.Reactions[0].Count != 40 {
		t.Errorf("the other chat: %+v", m.Reactions)
	}
}

// A change read back from the log is to a message the chat holds: it does
// not put back one that was deleted since (the note that its chat's changes
// were written can be lost to a crash).
func TestAReplayedChangeDoesNotBringBackADeletedMessage(t *testing.T) {
	f := newFixture(t, func(o *Options) { o.FlushEvery = time.Hour })
	f.handle(newMsg(text(sam, sam, 1, "stays")), newMsg(text(sam, sam, 2, "secret")))
	f.handle(tg.ReactionsChanged{Peer: sam, MessageID: 2, Reactions: []tg.Reaction{{Emoji: "👍", Count: 1}}},
		tg.ReactionsChanged{Peer: sam, MessageID: 1, Reactions: []tg.Reaction{{Emoji: "👍", Count: 1}}})
	log := filepath.Join(f.root, ".tgcli", "changes.jsonl")
	kept := mustRead(t, log) // the log as it was before the delete
	f.handle(tg.DeletedMessages{IDs: []int{2}})
	if err := os.WriteFile(log, kept, 0o600); err != nil { // the delete's note never reached the disk
		t.Fatal(err)
	}
	f.open()
	if got := f.ids(sam); !slices.Equal(got, []int64{1}) || strings.Contains(f.result(sam), "secret") {
		t.Errorf("the deleted message is back: %v", got)
	}
	if m := f.message(sam, 1); len(m.Reactions) != 1 {
		t.Errorf("the change to the message that stayed was lost: %+v", m.Reactions)
	}
}

// Failures count only in a row, and what passes by itself does not count
// at all: a long comparison is not given up for a month over a few
// scattered hiccups, flood waits or a lost connection.
func TestScatteredFailuresDoNotEndTheComparison(t *testing.T) {
	oldFirst, oldLook := firstSetback, idleLook
	firstSetback, idleLook = time.Millisecond, time.Millisecond
	defer func() { firstSetback, idleLook = oldFirst, oldLook }()
	f := saved(t, harbor, 400, nil)
	f.forget(harbor, 7)
	calls := 0
	f.a.conn = answers{f.conn, func(_ tg.PeerID, ids []int, real tg.Found) (tg.Found, error) {
		calls++
		switch {
		case calls <= 2*recheckTries && calls%2 == 1:
			return tg.Found{}, &tg.FloodWaitError{Method: "channels.getMessages", Wait: -time.Second}
		case calls <= 2*recheckTries:
			return tg.Found{}, fmt.Errorf("get messages: %w", context.DeadlineExceeded)
		case calls%2 == 1:
			return tg.Found{Unknown: ids}, nil // every other batch cannot be told
		}
		return real, nil
	}}
	f.handle(tg.ChannelGap{Channel: harbor, TopMessage: 400})
	stop := f.work()
	waitFor(t, "the comparison to end", func() bool { return len(f.ids(harbor)) == 399 })
	stop()
	if calls < 2*recheckTries+2*4 {
		t.Errorf("only %d requests: the failures were not met", calls)
	}
	if p := f.problems(); p != "" {
		t.Errorf("the comparison was given up: %q", p)
	}
}

// After a gap only the recent messages are asked about, and it is of those
// that a pass may remove a few: not a tenth of the whole chat.
func TestTheAllowanceIsOfWhatWasAsked(t *testing.T) {
	// Boundary table on allowance() directly (instant).
	for _, tc := range []struct {
		asked, gone int
		allowed     bool
	}{
		{200, 50, true},
		{200, 51, false},
		{600, 60, true},
		{600, 61, false},
		{3, 3, false},
		{3, 2, true},
		{1, 1, false},
	} {
		got := tc.gone <= allowance(tc.asked) && tc.gone < tc.asked
		if got != tc.allowed {
			t.Errorf("asked=%d gone=%d: allowed=%v, want %v (allowance=%d)", tc.asked, tc.gone, got, tc.allowed, allowance(tc.asked))
		}
	}
	// End-to-end check: a chat with far more older messages than recent ones
	// applies the allowance to what was asked (recent), not the whole chat.
	now := time.Now().Truncate(time.Second)
	for _, tc := range []struct {
		name         string
		recent, gone int
		removed      bool
	}{
		{"all 3 recent asked of 200 saved", 3, 3, false},
		{"2 of 3 recent asked of 200 saved", 3, 2, true},
		{"51 of 60 recent asked of 200 saved", 60, 51, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const total = 200
			f := saved(t, harbor, total, func(id int) time.Time {
				if id <= total-tc.recent {
					return now.Add(-2 * 365 * 24 * time.Hour).Add(time.Duration(id) * time.Minute)
				}
				return now.Add(-10 * 24 * time.Hour).Add(time.Duration(id) * time.Minute)
			})
			var gone []int
			for i := 0; i < tc.gone; i++ {
				gone = append(gone, total-i)
			}
			f.forget(harbor, gone...)
			f.conn.dialogs[0].TopMessage = total - tc.gone
			f.handle(tg.ChannelGap{Channel: harbor, TopMessage: total - tc.gone})
			f.settle()
			left := len(f.ids(harbor))
			if tc.removed != (left == total-tc.gone) || !tc.removed && left != total {
				t.Errorf("%d of %d left", left, total)
			}
			if note := strings.Contains(f.problems(), "kept as it is"); note == tc.removed {
				t.Errorf("doctor: %q", f.problems())
			}
		})
	}
}

// A page of history over messages that are saved (a gap that overlaps
// them, everything paged again after history.json was lost) leaves them as
// saved: the names known then, the files fetched then. Only an edit that
// was missed is taken, and of it the text alone.
func TestHistoryOverSavedMessagesKeepsThem(t *testing.T) {
	f := newFixture(t)
	one := text(harbor, noor, 1, "one")
	two := text(harbor, noor, 2, "two")
	two.Media = document(7002, 4, "report.pdf", "application/pdf", tg.DocFile)
	three := text(harbor, sam, 3, "three")
	f.conn.files[7002] = []byte("AAAA")
	f.conn.history[harbor] = []tg.Message{one, two, three}
	f.conn.dialogs = []tg.Dialog{{Peer: f.conn.peers[harbor], TopMessage: 3}}
	f.settle()
	before := f.result(harbor)
	file := filepath.Join(f.chat(harbor).Dir(), "files", "report.pdf")
	// Since then: Noor deleted her account, the file is named and sized
	// otherwise in Telegram's view, Sam's message was edited (the edit
	// missed) and reacted to.
	gone := f.conn.peers[noor]
	gone.Deleted, gone.FirstName, gone.LastName = true, "", ""
	f.conn.mu.Lock()
	f.conn.peers[noor] = gone
	two.Media = document(7002, 9, "renamed.pdf", "application/pdf", tg.DocFile)
	three.Text, three.EditDate = "three, edited", at(30)
	three.Reactions = []tg.Reaction{{Emoji: "👍", Count: 2}}
	f.conn.history[harbor] = []tg.Message{one, two, three}
	f.conn.pages = nil
	f.conn.mu.Unlock()
	f.a.Close()
	os.Remove(filepath.Join(f.root, ".tgcli", "history.json")) // lost: everything is paged again
	f.open()
	f.settle()
	if len(f.conn.pages) == 0 {
		t.Fatal("nothing was paged again")
	}
	after := f.result(harbor)
	want := strings.Replace(before, `"from": "Sam Lee",`, "\"edited\": \"2025-03-01T09:30:00\",\n   \"edited_unixtime\": \"1740821400\",\n   \"from\": \"Sam Lee\",", 1)
	want = strings.ReplaceAll(want, `"three"`, `"three, edited"`)
	if after != want {
		t.Errorf("result.json after history came over it:\n%s\nwant:\n%s", after, want)
	}
	if !exists(file) || f.a.PendingMedia() != 0 {
		t.Errorf("the saved file: there %v, pending %d", exists(file), f.a.PendingMedia())
	}
	// And a gap's own newest messages, when they are saved already.
	f.handle(tg.ChannelGap{Channel: harbor, TopMessage: 3, Messages: []tg.Message{one, two, three}})
	f.settle()
	if got := f.result(harbor); got != want {
		t.Errorf("result.json after a gap's messages came over it:\n%s", got)
	}
}
