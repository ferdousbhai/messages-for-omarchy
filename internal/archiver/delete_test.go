package archiver

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/internal/draft"
	"github.com/ferdousbhai/messages-for-omarchy/internal/screen"
	"github.com/ferdousbhai/messages-for-omarchy/internal/wa"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// whatWasSent is what a test's archiver told WhatsApp, in order.
type whatWasSent struct {
	calls []string
	last  map[string]*wa.LastMessage // chat → the newest message a delete named
}

// fakeWhatsApp has the archiver tell WhatsApp nothing, and note what it
// would have: leaving a group (the account is in it unless notIn names
// it), deleting a chat and blocking someone.
func fakeWhatsApp(a *Archiver, notIn ...string) *whatWasSent {
	w := &whatWasSent{last: map[string]*wa.LastMessage{}}
	a.leaveGroup = func(_ context.Context, jid types.JID) (bool, error) {
		w.calls = append(w.calls, "leave "+jid.String())
		return !slices.Contains(notIn, jid.String()), nil
	}
	a.sendDelete = func(_ context.Context, jid types.JID, last *wa.LastMessage) error {
		w.calls = append(w.calls, "delete "+jid.String())
		w.last[jid.String()] = last
		return nil
	}
	a.block = func(_ context.Context, jid types.JID) error {
		w.calls = append(w.calls, "block "+jid.String())
		return nil
	}
	return w
}

func photo() *waE2E.Message {
	return &waE2E.Message{ImageMessage: &waE2E.ImageMessage{
		DirectPath: proto.String("/v/x"), MediaKey: make([]byte, 32),
		FileSHA256: make([]byte, 32), FileEncSHA256: make([]byte, 32), FileLength: proto.Uint64(10),
	}}
}

// delete-chat on a group: it is left first, then deleted on WhatsApp up to
// its newest message, and then here with everything kept beside it; watch
// says it is gone and the bar no longer has it.
func TestDeleteChatLeavesAGroupAndDeletesEverything(t *testing.T) {
	a, ar := newTestArchiver(t)
	ctx := context.Background()
	a.now = func() time.Time { return time.Unix(t0+100, 0) }
	w := fakeWhatsApp(a)
	// A group someone added you to: it waits in the Screener, unread.
	a.handle(live(group, dana, "G1", false, t0, text("welcome")))
	a.handle(live(group, dana, "G2", false, t0+10, photo()))             // its file still to download
	a.handle(live(group, dana, "G3", false, t0+20, timed("soon", 3600))) // a disappearing message
	a.checked.note(group, "G1", "text")
	if a.screen.State(group) != screen.Waiting || !a.media.queued(group, "G2") || !a.expiry.pending(group, "G3") {
		t.Fatalf("setup: screener %s, queued %v, expiring %v", a.screen.State(group), a.media.queued(group, "G2"), a.expiry.pending(group, "G3"))
	}
	if err := a.screen.Set(group, screen.In); err != nil { // let in: it is unread
		t.Fatal(err)
	}
	if n, _ := a.Unread(ctx); n != 1 {
		t.Fatalf("unread %d", n)
	}
	drafts := OpenDrafts(ar.Root())
	if _, err := drafts.Set(draft.Draft{Chat: group, Name: "Maya", Text: "see you"}); err != nil {
		t.Fatal(err)
	}
	if err := a.screen.Set(group, screen.Out); err != nil { // and then refused
		t.Fatal(err)
	}
	info, _ := ar.Info(group)
	dir := filepath.Join(ar.Root(), info.Folder)
	frames, stop := a.Subscribe()
	defer stop()

	left, err := a.DeleteChat(ctx, group)
	if err != nil || !left {
		t.Fatalf("DeleteChat: %v %v", left, err)
	}
	if want := []string{"leave " + group, "delete " + group}; !slices.Equal(w.calls, want) {
		t.Fatalf("told WhatsApp %v, want %v", w.calls, want)
	}
	if l := w.last[group]; l == nil || l.ID != "G3" || l.At.Unix() != t0+20 || l.FromMe || l.Sender.String() != dana {
		t.Fatalf("newest message named as %+v", l)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the folder is still there: %v", err)
	}
	if _, ok := ar.Info(group); ok {
		t.Error("the chat is still recorded")
	}
	if a.media.queued(group, "G2") || a.PendingMedia() != 0 {
		t.Error("its download is still queued")
	}
	if a.checked.has(group, "G1") {
		t.Error("what refetch knew of its lines is still kept")
	}
	if a.expiry.pending(group, "G3") || !a.expiry.wasRemoved(group, "G3") {
		t.Error("its disappearing message is not recorded as gone")
	}
	if st := a.screen.State(group); st != screen.In || slices.Contains(OpenScreener(ar.Root()).Refused(), group) {
		t.Errorf("screener: %s", st)
	}
	if _, ok, _ := drafts.Get(group); ok {
		t.Error("its draft is still there")
	}
	if must(UnreadSaved(ar.Root()))[group] {
		t.Error("it is still written down as unread")
	}
	if n, chats := a.Unread(ctx); n != 0 || len(chats) != 0 || len(a.WaitingChats()) != 0 {
		t.Errorf("the bar still has it: %d %v %v", n, chats, a.WaitingChats())
	}
	select {
	case m := <-frames:
		if m.Kind != "gone" || m.Thread != group || m.Chat != "Maya" || m.Ref != filepath.Join(dir, archive.ChatFile) || m.Account != "WhatsApp" {
			t.Errorf("watch said %+v", m)
		}
	default:
		t.Error("watch said nothing")
	}

	// WhatsApp says you left, after the chat went: that line alone begins
	// no chat.
	own, _ := types.ParseJID(me)
	gj, _ := types.ParseJID(group)
	a.handle(&events.GroupInfo{JID: gj, Sender: &own, Timestamp: time.Unix(t0+90, 0), Leave: []types.JID{own}})
	if _, ok := ar.Info(group); ok {
		t.Fatal("\"You left\" brought the chat back")
	}
	// A backfill or refetch page asked for before doesn't bring it back.
	a.handle(history(waHistorySync.HistorySync_ON_DEMAND, group, "Maya", web(group, "G0", dana, false, t0-10, text("older"))))
	if _, ok := ar.Info(group); ok {
		t.Fatal("an on-demand page brought the chat back")
	}
	// A message afterwards begins it anew, with nothing of before, and it
	// waits in the Screener.
	a.handle(live(group, dana, "G4", false, t0+200, text("still there?")))
	if got := chatFile(t, ar, group); got != "[2025-10-24, 04:42:53] Dana Putri: still there?\r\n" {
		t.Errorf("_chat.txt %q", got)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("files %v", entries)
	}
	if st := a.screen.State(group); st != screen.Waiting {
		t.Errorf("the chat begun anew: screener %s", st)
	}
}

// A group the account is no longer in is not left again, and nobody is
// told it left.
func TestDeleteChatOfAGroupAlreadyLeft(t *testing.T) {
	a, ar := newTestArchiver(t)
	w := fakeWhatsApp(a, group)
	a.handle(history(waHistorySync.HistorySync_RECENT, group, "Maya", web(group, "H1", dana, false, t0, text("old"))))
	left, err := a.DeleteChat(context.Background(), group)
	if err != nil || left {
		t.Fatalf("DeleteChat: %v %v", left, err)
	}
	if _, ok := ar.Info(group); ok || !slices.Equal(w.calls, []string{"leave " + group, "delete " + group}) {
		t.Fatalf("calls %v", w.calls)
	}
}

// Leaving a group can deliver GroupInfo{Leave} (a synthetic "wacli:leave:..."
// system line) before deleteSaved runs: it must not prevent full deletion or
// be sent to WhatsApp as a real message ID.
func TestDeleteChatOfAGroupWithSyntheticLeaveLineDeletesWholeChat(t *testing.T) {
	a, ar := newTestArchiver(t)
	w := fakeWhatsApp(a)
	own, _ := types.ParseJID(me)
	gj, _ := types.ParseJID(group)
	origLeave := a.leaveGroup
	a.leaveGroup = func(ctx context.Context, jid types.JID) (bool, error) {
		left, err := origLeave(ctx, jid)
		a.handle(&events.GroupInfo{JID: gj, Sender: &own, Timestamp: time.Unix(t0+30, 0), Leave: []types.JID{own}})
		return left, err
	}
	a.handle(live(group, dana, "G1", false, t0, text("hi")))
	// Also append a synthetic subject line before DeleteChat to verify lastMessage skips it.
	a.handle(&events.GroupInfo{JID: gj, Sender: &own, Timestamp: time.Unix(t0+10, 0), Name: &types.GroupName{Name: "Renamed"}})
	if left, err := a.DeleteChat(context.Background(), group); err != nil || !left {
		t.Fatalf("DeleteChat: left=%v err=%v", left, err)
	}
	if l := w.last[group]; l == nil || l.ID != "G1" {
		t.Fatalf("sent synthetic ID to WhatsApp: %+v", l)
	}
	if _, ok := ar.Info(group); ok {
		t.Fatal("zombie group folder survived DeleteChat after You left system line")
	}
}

// The account's own chat, and what wacli never saves, are refused before
// WhatsApp is asked anything; so is a chat that isn't saved.
func TestDeleteChatRefusesYourOwnChat(t *testing.T) {
	a, ar := newTestArchiver(t)
	ctx := context.Background()
	w := fakeWhatsApp(a)
	a.handle(live(me, me, "S1", true, t0, text("note to self")))
	if _, ok := ar.Info(me); !ok {
		t.Fatal("setup: no chat with yourself")
	}
	for _, chat := range []string{me, "status@broadcast", "120363000000000003@newsletter"} {
		if _, err := a.DeleteChat(ctx, chat); err == nil {
			t.Errorf("%s was deleted", chat)
		}
		if _, _, err := a.ReportSpam(ctx, chat); err == nil {
			t.Errorf("%s was reported", chat)
		}
	}
	if _, err := a.DeleteChat(ctx, "6289999999999@s.whatsapp.net"); !errors.Is(err, ErrUnknownChat) {
		t.Errorf("an unsaved chat: %v", err)
	}
	if len(w.calls) != 0 {
		t.Fatalf("WhatsApp was told %v", w.calls)
	}
	if _, ok := ar.Info(me); !ok {
		t.Fatal("your own chat was deleted")
	}
}

// What WhatsApp doesn't take changes nothing here.
func TestDeleteChatKeepsTheChatWhenWhatsAppRefuses(t *testing.T) {
	a, ar := newTestArchiver(t)
	ctx := context.Background()
	fakeWhatsApp(a)
	a.sendDelete = func(context.Context, types.JID, *wa.LastMessage) error { return errors.New("no answer") }
	a.handle(live(dana, dana, "D1", false, t0, text("hi")))
	a.handle(live(group, dana, "G1", false, t0, text("hi")))
	if _, err := a.DeleteChat(ctx, dana); err == nil {
		t.Fatal("no error")
	}
	if left, err := a.DeleteChat(ctx, group); err == nil || !left || !strings.Contains(err.Error(), "left the group") {
		t.Fatalf("group: %v %v", left, err)
	}
	if _, ok := ar.Info(dana); !ok {
		t.Error("Dana's chat went")
	}
	if _, ok := ar.Info(group); !ok {
		t.Error("the group went")
	}
}

// A message that comes in while WhatsApp is asked stays: the delete went
// no further than the newest message it named.
func TestDeleteChatKeepsAMessageThatCameMeanwhile(t *testing.T) {
	a, ar := newTestArchiver(t)
	w := fakeWhatsApp(a)
	send := a.sendDelete
	a.sendDelete = func(ctx context.Context, jid types.JID, last *wa.LastMessage) error {
		a.handle(live(dana, dana, "D2", false, t0+30, text("one more thing")))
		return send(ctx, jid, last)
	}
	a.handle(live(dana, dana, "D1", false, t0, text("hi")))
	if _, err := a.DeleteChat(context.Background(), dana); err != nil {
		t.Fatal(err)
	}
	if l := w.last[dana]; l == nil || l.ID != "D1" {
		t.Fatalf("named %+v", l)
	}
	if got := chatFile(t, ar, dana); got != "[2025-10-24, 04:40:03] Dana Putri: one more thing\r\n" {
		t.Errorf("_chat.txt %q", got)
	}
}

// report-spam blocks the person a one-to-one chat is with and deletes it;
// a group is left and deleted, and nobody is blocked. A block that fails
// deletes nothing.
func TestReportSpamBlocksAPersonAndDeletes(t *testing.T) {
	a, ar := newTestArchiver(t)
	ctx := context.Background()
	w := fakeWhatsApp(a)
	a.handle(live(stranger, stranger, "S1", false, t0, text("cheap watches")))
	a.handle(live(group, dana, "G1", false, t0, text("join my channel")))

	blocked, left, err := a.ReportSpam(ctx, stranger)
	if err != nil || !blocked || left {
		t.Fatalf("one-to-one: %v %v %v", blocked, left, err)
	}
	if want := []string{"block " + stranger, "delete " + stranger}; !slices.Equal(w.calls, want) {
		t.Fatalf("told WhatsApp %v, want %v", w.calls, want)
	}
	if _, ok := ar.Info(stranger); ok {
		t.Error("the chat is still saved")
	}
	w.calls = nil
	blocked, left, err = a.ReportSpam(ctx, group)
	if err != nil || blocked || !left {
		t.Fatalf("group: %v %v %v", blocked, left, err)
	}
	if want := []string{"leave " + group, "delete " + group}; !slices.Equal(w.calls, want) {
		t.Fatalf("told WhatsApp %v, want %v", w.calls, want)
	}

	a.handle(live(dana, dana, "D1", false, t0, text("hello")))
	a.block = func(context.Context, types.JID) error { return errors.New("no answer") }
	w.calls = nil
	if blocked, _, err := a.ReportSpam(ctx, dana); err == nil || blocked {
		t.Fatalf("a failed block: %v %v", blocked, err)
	}
	if _, ok := ar.Info(dana); !ok || len(w.calls) != 0 {
		t.Fatalf("deleted after a failed block: %v", w.calls)
	}
}

// A chat deleted on another device is deleted here up to the time of the
// delete: entirely when nothing came after, else what came after stays. A
// full sync's replay, a chat that isn't saved, and a chat cleared are left
// alone.
func TestAChatDeletedOnAnotherDeviceIsDeletedHere(t *testing.T) {
	deleted := func(chat string, at int64, full bool) *events.DeleteChat {
		jid, _ := types.ParseJID(chat)
		return &events.DeleteChat{JID: jid, Timestamp: time.Unix(at, 0), FromFullSync: full, Action: &waSyncAction.DeleteChatAction{}}
	}
	t.Run("all of it", func(t *testing.T) {
		a, ar := newTestArchiver(t)
		w := fakeWhatsApp(a)
		a.handle(live(dana, dana, "D1", false, t0, text("hi")))
		a.handle(live(dana, me, "D2", true, t0+10, text("hello")))
		frames, stop := a.Subscribe()
		defer stop()
		a.handle(deleted(dana, t0+60, true)) // replayed by a full sync: not acted on
		if _, ok := ar.Info(dana); !ok {
			t.Fatal("a full sync's replay deleted the chat")
		}
		jid, _ := types.ParseJID(dana)
		a.handle(&events.ClearChat{JID: jid, Timestamp: time.Unix(t0+60, 0)})
		if _, ok := ar.Info(dana); !ok {
			t.Fatal("clearing the chat deleted it")
		}
		a.handle(deleted(dana, t0+60, false))
		if _, ok := ar.Info(dana); ok {
			t.Fatal("the chat is still saved")
		}
		if m := <-frames; m.Kind != "gone" || m.Thread != dana {
			t.Errorf("watch said %+v", m)
		}
		if len(w.calls) != 0 {
			t.Errorf("WhatsApp was told %v", w.calls)
		}
		a.handle(deleted(dana, t0+60, false)) // again: nothing to do
		a.handle(live(dana, dana, "D3", false, t0+120, text("are you there?")))
		if got := chatFile(t, ar, dana); got != "[2025-10-24, 04:41:33] Dana Putri: are you there?\r\n" {
			t.Errorf("begun anew: %q", got)
		}
	})
	t.Run("what came after stays", func(t *testing.T) {
		a, ar := newTestArchiver(t)
		a.handle(live(dana, dana, "D1", false, t0, photo()))
		a.handle(live(dana, me, "D2", true, t0+10, text("hello")))
		a.handle(live(dana, dana, "D3", false, t0+120, text("after the delete")))
		frames, stop := a.Subscribe()
		defer stop()
		a.handle(deleted(dana, t0+10, false)) // at the second of D2: it goes too
		if got := chatFile(t, ar, dana); got != "[2025-10-24, 04:41:33] Dana Putri: after the delete\r\n" {
			t.Errorf("_chat.txt %q", got)
		}
		if a.media.queued(dana, "D1") {
			t.Error("the deleted photo is still queued")
		}
		var said []string
		for len(said) < 2 {
			m := <-frames
			said = append(said, m.Kind+" "+strings.SplitN(m.ID, ":", 2)[0])
		}
		if !slices.Equal(said, []string{"delete D1", "delete D2"}) {
			t.Errorf("watch said %v", said)
		}
		c, _ := ar.Chat(dana)
		if got := c.Len(); got != 1 {
			t.Errorf("%d entries", got)
		}
	})
	t.Run("one that isn't saved", func(t *testing.T) {
		a, ar := newTestArchiver(t)
		a.handle(deleted(stranger, t0, false))
		if len(ar.Chats()) != 0 {
			t.Error("a chat was made")
		}
	})
}
