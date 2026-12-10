package archiver

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// clock sets the time disappearing messages go by, and returns a way to
// move it.
func clock(a *Archiver, unix int64) func(int64) {
	now := time.Unix(unix, 0)
	a.now = func() time.Time { return now }
	return func(to int64) { now = time.Unix(to, 0) }
}

func wrap(m *waE2E.Message) *waE2E.FutureProofMessage {
	return &waE2E.FutureProofMessage{Message: m}
}

// unwrapped is a live message as whatsmeow hands it over: envelopes taken
// off, and said so on the event.
func unwrapped(chat, sender, id string, ts int64, m *waE2E.Message) *events.Message {
	evt := live(chat, sender, id, false, ts, nil)
	evt.RawMessage = m
	return evt.UnwrapRaw()
}

func downloadable(caption string) *waE2E.ImageMessage {
	return &waE2E.ImageMessage{
		Caption: optional(caption), DirectPath: proto.String("/v/x"), MediaKey: make([]byte, 32),
		FileSHA256: make([]byte, 32), FileEncSHA256: make([]byte, 32), FileLength: proto.Uint64(3),
	}
}

func chatFiles(t *testing.T, ar *archive.Archive, jid string) string {
	t.Helper()
	c, err := ar.Chat(jid)
	if err != nil {
		t.Fatal(err)
	}
	list, err := os.ReadDir(c.Dir())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range list {
		names = append(names, f.Name())
	}
	return strings.Join(names, " ")
}

// finishDownload does what a download worker does once it has the file.
func finishDownload(t *testing.T, a *Archiver, ar *archive.Archive, p *pendingMedia) string {
	t.Helper()
	c, _ := ar.Chat(p.Chat)
	src := filepath.Join(t.TempDir(), "dl")
	os.WriteFile(src, []byte("jpg"), 0o600)
	if _, err := c.PlaceAttachment(p.ID, src, p.Name); err != nil {
		t.Fatal(err)
	}
	a.media.mu.Lock()
	a.media.placed[p.Chat] = append(a.media.placed[p.Chat], p.key())
	a.media.placedKeys[p.key()] = true
	a.media.mu.Unlock()
	a.media.settle()
	return src
}

func queuedItem(t *testing.T, a *Archiver, chat, id string) *pendingMedia {
	t.Helper()
	p := a.media.items[chat+"|"+id]
	if p == nil {
		t.Fatalf("%s is not queued", id)
	}
	cp := *p
	return &cp
}

func TestViewOnceMediaIsNeverQueuedDownloadedOrAttached(t *testing.T) {
	video := &waE2E.Message{VideoMessage: &waE2E.VideoMessage{Caption: proto.String("clip"), DirectPath: proto.String("/v/y"), MediaKey: make([]byte, 32)}}
	voice := &waE2E.Message{AudioMessage: &waE2E.AudioMessage{DirectPath: proto.String("/v/z"), MediaKey: make([]byte, 32), PTT: proto.Bool(true)}}
	photo := func() *waE2E.Message { return &waE2E.Message{ImageMessage: downloadable("for your eyes")} }
	flagged := photo()
	flagged.ImageMessage.ViewOnce = proto.Bool(true)
	for _, tc := range []struct {
		name string
		m    *waE2E.Message
		line string
	}{
		{"v1 photo", &waE2E.Message{ViewOnceMessage: wrap(photo())}, "image omitted"},
		{"v2 video", &waE2E.Message{ViewOnceMessageV2: wrap(video)}, "video omitted"},
		{"v2 extension voice note", &waE2E.Message{ViewOnceMessageV2Extension: wrap(voice)}, "audio omitted"},
		{"flag without an envelope", flagged, "image omitted"},
		{"inside an edit", &waE2E.Message{EditedMessage: wrap(&waE2E.Message{ViewOnceMessageV2: wrap(photo())})}, "image omitted"},
	} {
		deliveries := map[string]func(a *Archiver){
			"live": func(a *Archiver) { a.handle(unwrapped(group, dana, "V1", t0, tc.m)) },
			"history": func(a *Archiver) {
				a.handle(history(waHistorySync.HistorySync_RECENT, group, "Maya", web(group, "V1", dana, false, t0, tc.m)))
			},
		}
		for how, deliver := range deliveries {
			t.Run(tc.name+", "+how, func(t *testing.T) {
				want := "‎[2025-10-24, 04:39:33] Dana Putri: ‎" + tc.line
				edited := how == "history" && strings.Contains(tc.name, "edit") // live, whatsmeow takes that envelope off too
				if edited {
					want += " ‎<This message was edited>"
				}
				want += "\r\n"
				a, ar := newTestArchiver(t)
				check := func(when string) {
					t.Helper()
					if got := chatFile(t, ar, group); got != want {
						t.Errorf("%s: _chat.txt %q\nwant %q", when, got, want)
					}
					if got := chatFiles(t, ar, group); got != "_chat.txt" {
						t.Errorf("%s: files %q", when, got)
					}
					if n := len(a.media.items); n != 0 {
						t.Errorf("%s: %d downloads queued", when, n)
					}
				}
				deliver(a)
				check("saved")
				c, _ := ar.Chat(group)
				if !c.NoFile("V1") {
					t.Fatal("not marked view-once")
				}
				// Everything that fills in media later leaves it alone.
				for _, again := range deliveries {
					again(a)
				}
				a.handle(history(waHistorySync.HistorySync_ON_DEMAND, group, "Maya", web(group, "V1", dana, false, t0, tc.m))) // a refetch's or backfill's page
				a.handle(&events.MediaRetry{MessageID: "V1"})
				check("redelivered")

				b, err := New(ar, a.wa, t.Logf) // a restart
				if err != nil {
					t.Fatal(err)
				}
				deliveries["live"](b)
				// The same message as a version that didn't know view-once would deliver it.
				b.handle(live(group, dana, "V1", false, t0, &waE2E.Message{ImageMessage: downloadable("")}))
				if n := len(b.media.items); n != 0 {
					t.Errorf("after a restart: %d downloads queued", n)
				}
				// A download queued by an older version is dropped unfetched.
				stale := &pendingMedia{Chat: group, WAChat: group, ID: "V1", Name: "00000000-PHOTO-2025-10-24-04-39-33.jpg", Type: "image", Direct: "/v/x"}
				b.media.items[stale.key()] = stale
				b.media.download(context.Background(), stale)
				if n := len(b.media.items); n != 0 {
					t.Errorf("stale download kept: %d", n)
				}
				// A phone export that happens to hold a file for the line.
				export := t.TempDir()
				os.WriteFile(filepath.Join(export, "00000004-PHOTO-2025-10-24-04-39-33.jpg"), []byte("jpg"), 0o600)
				in := []archive.Entry{{Time: time.Unix(t0, 0).UTC(), Sender: "Dana Putri", Attachment: "00000004-PHOTO-2025-10-24-04-39-33.jpg", Edited: edited}}
				if res, err := c.Merge(context.Background(), in, export, false); err != nil || res.MediaRestored != 0 || res.Added != 0 {
					t.Errorf("import: %+v %v", res, err)
				}
				a = b
				check("after a restart, a stale download and an import")
			})
		}
	}
}

func TestViewOnceIsPublishedAtOnceWithoutAFile(t *testing.T) {
	a, _ := newTestArchiver(t)
	ch, cancel := a.Subscribe()
	defer cancel()
	a.handle(unwrapped(dana, dana, "V1", t0, &waE2E.Message{ViewOnceMessageV2: wrap(&waE2E.Message{ImageMessage: downloadable("secret")})}))
	if m := next(t, ch); m.ID != "V1" || m.Kind != "media" || m.Media != "" || m.Text != "" {
		t.Errorf("got %+v", m)
	}
}

func TestViewOnceTextIsAnEmptyLineThatStaysEmpty(t *testing.T) {
	a, ar := newTestArchiver(t)
	note := &waE2E.Message{ViewOnceMessageV2: wrap(&waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("read once")}})}
	a.handle(unwrapped(dana, dana, "V1", t0, note))
	a.handle(history(waHistorySync.HistorySync_ON_DEMAND, dana, "Dana", web(dana, "V1", dana, false, t0, note)))
	if got := chatFile(t, ar, dana); got != "[2025-10-24, 04:39:33] Dana Putri:\r\n" {
		t.Errorf("got %q", got)
	}
	if kind := a.checked.kinds[dana]["V1"]; kind != "view once" {
		t.Errorf("recorded as %q: refetch would ask the phone about it", kind)
	}
}

const hour = 3600

// timed is a text sent with a disappearing-messages timer of secs.
func timed(s string, secs uint32) *waE2E.Message {
	return &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String(s), ContextInfo: &waE2E.ContextInfo{Expiration: proto.Uint32(secs)}}}
}

func timedPhoto(caption string, secs uint32) *waE2E.Message {
	img := downloadable(caption)
	img.ContextInfo = &waE2E.ContextInfo{Expiration: proto.Uint32(secs)}
	return &waE2E.Message{EphemeralMessage: wrap(&waE2E.Message{ImageMessage: img})}
}

func savedExpiries(t *testing.T, ar *archive.Archive) map[string]expiring {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(ar.Root(), ".wacli", "expiring.json"))
	if err != nil {
		t.Fatal(err)
	}
	var saved expiryFile
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	out := map[string]expiring{}
	for _, e := range saved.Messages {
		out[e.ID] = *e
	}
	return out
}

func rowIDs(t *testing.T, ar *archive.Archive, jid string) string {
	t.Helper()
	c, err := ar.Chat(jid)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, r := range c.Rows() {
		ids = append(ids, r.ID)
	}
	return strings.Join(ids, " ")
}

func TestDisappearingMessagesAreRemovedWhenTheirTimeIsUp(t *testing.T) {
	a, ar := newTestArchiver(t)
	set := clock(a, t0+100)
	ch, cancel := a.Subscribe()
	defer cancel()

	a.handle(live(group, dana, "M0", false, t0, text("stays")))
	a.handle(unwrapped(group, dana, "D1", t0+10, timed("gone in an hour", hour)))
	a.handle(unwrapped(group, dana, "D2", t0+20, timedPhoto("look", hour)))
	a.handle(live(group, dana, "M3", false, t0+30, &waE2E.Message{ImageMessage: downloadable("keeps")}))
	a.handle(history(waHistorySync.HistorySync_RECENT, group, "Maya", web(group, "D4", dana, false, t0+40, timed("from history", 2*hour))))
	finishDownload(t, a, ar, queuedItem(t, a, group, "D2"))
	finishDownload(t, a, ar, queuedItem(t, a, group, "M3"))
	for range 4 {
		next(t, ch) // M0, D1, D2, M3 as they arrived
	}

	const photo2, photo3 = "00000002-PHOTO-2025-10-24-04-39-53.jpg", "00000003-PHOTO-2025-10-24-04-40-03.jpg"
	const (
		l0 = "[2025-10-24, 04:39:33] Dana Putri: stays\r\n"
		l1 = "[2025-10-24, 04:39:43] Dana Putri: gone in an hour\r\n"
		l2 = "‎[2025-10-24, 04:39:53] Dana Putri: look ‎<attached: " + photo2 + ">\r\n"
		l3 = "‎[2025-10-24, 04:40:03] Dana Putri: keeps ‎<attached: " + photo3 + ">\r\n"
		l4 = "[2025-10-24, 04:40:13] Dana Putri: from history\r\n"
	)
	if got := chatFile(t, ar, group); got != l0+l1+l2+l3+l4 {
		t.Fatalf("saved %q", got)
	}
	// Each one's time is on disk as soon as the message is.
	saved := savedExpiries(t, ar)
	if len(saved) != 3 || saved["D1"].At != t0+10+hour || saved["D2"].At != t0+20+hour || saved["D4"].At != t0+40+2*hour || saved["D1"].Chat != group {
		t.Fatalf("expiring.json %+v", saved)
	}

	set(t0 + 10 + hour - 1)
	a.expire()
	if got := chatFile(t, ar, group); got != l0+l1+l2+l3+l4 {
		t.Fatalf("removed early: %q", got)
	}
	none(t, ch)

	set(t0 + 20 + hour) // D1's and D2's time; D4 has an hour more
	a.expire()
	if got := chatFile(t, ar, group); got != l0+l3+l4 {
		t.Errorf("after an hour %q", got)
	}
	if got := rowIDs(t, ar, group); got != "M0 M3 D4" {
		t.Errorf("index %q", got)
	}
	// D2's file is deleted, not set aside; M3's keeps the name it was given.
	if got := chatFiles(t, ar, group); got != photo3+" _chat.txt" {
		t.Errorf("files %q", got)
	}
	if _, err := os.Stat(filepath.Join(ar.Root(), ".wacli", "deleted")); !os.IsNotExist(err) {
		t.Errorf("set aside: %v", err)
	}
	// `wacli watch` hears of both as deletes.
	c, _ := ar.Chat(group)
	got := map[string]Message{}
	for range 2 {
		m := next(t, ch)
		got[m.ID] = m
	}
	at := int64(t0+20+hour) * 1000
	for _, id := range []string{"D1", "D2"} {
		m, ok := got[id+":delete-1761284393000"]
		if !ok || m.Kind != "delete" || m.Text != "" || m.Media != "" || m.At != at || m.Thread != group || m.Ref != filepath.Join(c.Dir(), "_chat.txt") {
			t.Errorf("%s: published %+v", id, got)
		}
	}
	none(t, ch)
	if got := a.MessagesSince(0); len(got) != 3 {
		t.Errorf("catch-up still lists them: %+v", got)
	}
	// The chat stays unread: nobody read it.
	if a.unread.order[group] == 0 {
		t.Error("removal marked the chat read")
	}
	// A new message lands after the gap, and the files agree on reload.
	a.handle(live(group, dana, "M5", false, t0+2*hour, text("later")))
	next(t, ch)
	fresh, _ := archive.Open(archive.Options{Root: ar.Root(), Location: time.UTC, ReadOnly: true})
	if got := rowIDs(t, fresh, group); got != "M0 M3 D4 M5" || len(fresh.Problems()) != 0 {
		t.Errorf("reloaded index %q, problems %v", got, fresh.Problems())
	}

	set(t0 + 40 + 2*hour)
	a.expire()
	if got := chatFile(t, ar, group); got != l0+l3+"[2025-10-24, 06:39:33] Dana Putri: later\r\n" {
		t.Errorf("after two hours %q", got)
	}
	// D4 came with history and was never news, but a catch-up may have
	// listed it: its removal is told too.
	if m := next(t, ch); m.ID != "D4:delete-1761288013000" || m.Kind != "delete" {
		t.Errorf("published %+v", m)
	}
}

func TestMessageArrivingAfterItsTimeIsNotSaved(t *testing.T) {
	a, ar := newTestArchiver(t)
	clock(a, t0+hour) // long offline: the backlog comes late
	a.handle(history(waHistorySync.HistorySync_RECENT, group, "Maya",
		web(group, "H1", dana, false, t0, timed("history, expired", hour)),
		web(group, "H2", dana, false, t0+1, timedPhoto("history, expired", hour-1)),
		web(group, "H3", dana, false, t0+2, timed("history, a second left", hour-1)),
	))
	a.handle(unwrapped(group, dana, "L1", t0+3, timed("backlog, expired", 60)))
	a.handle(unwrapped(group, dana, "L2", t0+4, &waE2E.Message{EphemeralMessage: wrap(text("backlog, timer unknown"))}))
	want := "[2025-10-24, 04:39:35] Dana Putri: history, a second left\r\n[2025-10-24, 04:39:37] Dana Putri: backlog, timer unknown\r\n"
	if got := chatFile(t, ar, group); got != want {
		t.Errorf("got %q", got)
	}
	if a.PendingMedia() != 0 || chatFiles(t, ar, group) != "_chat.txt" {
		t.Errorf("an expired photo was queued or saved: %d, %s", a.PendingMedia(), chatFiles(t, ar, group))
	}
	// A message whose timer can't be read gets WhatsApp's longest, 90 days.
	if at := savedExpiries(t, ar)["L2"].At; at != t0+4+90*24*hour {
		t.Errorf("unknown timer: goes at %d", at)
	}
	// A chat with nothing but expired messages gets no folder.
	a.handle(unwrapped(dana, dana, "L3", t0, timed("expired, new chat", 60)))
	if _, ok := ar.Info(dana); ok {
		t.Error("a folder was made for an expired message")
	}
	// Deleting one of them for everyone later writes no line either.
	a.handle(live(group, dana, "R1", false, t0+hour, revoke("L1", "")))
	a.handle(history(waHistorySync.HistorySync_RECENT, group, "Maya", &waHistorySync.HistorySyncMsg{Message: &waWeb.WebMessageInfo{
		Key:              &waCommon.MessageKey{RemoteJID: proto.String(group), ID: proto.String("H1"), Participant: proto.String(dana)},
		MessageTimestamp: proto.Uint64(t0), MessageStubType: waWeb.WebMessageInfo_REVOKE.Enum(),
	}}))
	if got := chatFile(t, ar, group); got != want {
		t.Errorf("after deletes: %q", got)
	}
}

func TestExpiriesSurviveARestartAndAreRemovedOnStartAndOnExit(t *testing.T) {
	a, ar := newTestArchiver(t)
	clock(a, t0+100)
	a.handle(unwrapped(dana, dana, "D1", t0, timed("first", hour)))
	a.handle(unwrapped(dana, dana, "D2", t0+10, timed("second", 2*hour)))
	a.handle(live(dana, dana, "M3", false, t0+20, text("stays")))
	// No Close: as after a crash, or the computer going off.

	b, err := New(ar, a.wa, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	set := clock(b, t0+hour+5) // off for an hour
	if !strings.Contains(chatFile(t, ar, dana), "first") {
		t.Fatal("removed before the sync started")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b.Run(ctx) // sync, auth: what is due goes at the start
	want := "[2025-10-24, 04:39:43] Dana Putri: second\r\n[2025-10-24, 04:39:53] Dana Putri: stays\r\n"
	if got := chatFile(t, ar, dana); got != want {
		t.Errorf("after the start %q", got)
	}
	if e := savedExpiries(t, ar)["D1"]; e.Gone != t0+hour+5 {
		t.Errorf("removal not recorded: %+v", e)
	}
	set(t0 + 10 + 2*hour) // comes due while a one-shot sync runs
	b.Close()             // …which removes it before it exits
	if got := chatFile(t, ar, dana); got != "[2025-10-24, 04:39:53] Dana Putri: stays\r\n" {
		t.Errorf("after the exit %q", got)
	}
}

func TestRunningSyncRemovesWhatComesDue(t *testing.T) {
	defer func(d time.Duration) { expireEvery = d }(expireEvery)
	expireEvery = 5 * time.Millisecond
	a, ar := newTestArchiver(t)
	var now atomic.Int64
	now.Store(t0 + 100)
	a.now = func() time.Time { return time.Unix(now.Load(), 0) }
	a.handle(unwrapped(dana, dana, "D1", t0, timed("first", hour)))
	a.handle(live(dana, dana, "M2", false, t0+20, text("stays")))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a.Run(ctx)
	defer a.Close()
	now.Store(t0 + hour)
	for deadline := time.Now().Add(5 * time.Second); strings.Contains(chatFile(t, ar, dana), "first"); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("still there")
		}
	}
}

func TestRemovedMessageDoesNotComeBack(t *testing.T) {
	a, ar := newTestArchiver(t)
	set := clock(a, t0+100)
	msg := timedPhoto("look", hour)
	a.handle(unwrapped(group, dana, "D1", t0, msg))
	a.handle(live(group, dana, "M2", false, t0+20, text("stays")))
	set(t0 + hour)
	a.expire()
	want := "[2025-10-24, 04:39:53] Dana Putri: stays\r\n"

	b, _ := New(ar, a.wa, t.Logf) // also after a restart
	for _, arc := range []*Archiver{a, b} {
		clock(arc, t0+hour+10)
		arc.handle(unwrapped(group, dana, "D1", t0, msg))                                                                        // redelivered
		arc.handle(history(waHistorySync.HistorySync_RECENT, group, "Maya", web(group, "D1", dana, false, t0, msg)))             // in a later history sync
		arc.handle(live(group, dana, "D1", false, t0, text("look")))                                                             // a copy that lost its timer
		arc.handle(history(waHistorySync.HistorySync_ON_DEMAND, group, "Maya", web(group, "D1", dana, false, t0, text("look")))) // a backfill page
		arc.handle(live(group, dana, "R1", false, t0+hour+5, revoke("D1", "")))                                                  // deleted for everyone afterwards
		if got := chatFile(t, ar, group); got != want {
			t.Errorf("came back: %q", got)
		}
		if n := len(arc.media.items); n != 0 || chatFiles(t, ar, group) != "_chat.txt" {
			t.Errorf("its photo was queued or saved again: %d, %s", n, chatFiles(t, ar, group))
		}
	}
	// Remembered for 90 days after the removal, then forgotten.
	b.expiry.saw(time.Unix(t0+hour+90*24*hour, 0)) // the server agrees it is that late
	clock(b, t0+hour+90*24*hour)
	b.expire()
	if !b.expiry.wasRemoved(group, "D1") {
		t.Error("forgotten early")
	}
	clock(b, t0+hour+90*24*hour+1)
	b.expire()
	if b.expiry.wasRemoved(group, "D1") || len(savedExpiries(t, ar)) != 0 {
		t.Errorf("remembered for ever: %+v", savedExpiries(t, ar))
	}
}

func TestDownloadInFlightWhenItsMessageExpiresIsDiscarded(t *testing.T) {
	a, ar := newTestArchiver(t)
	set := clock(a, t0+100)
	a.handle(live(group, dana, "M0", false, t0-10, text("stays")))
	a.handle(unwrapped(group, dana, "D1", t0, timedPhoto("look", hour)))
	p := a.media.take(time.Unix(t0+100, 0))[0] // a worker took it and is downloading
	set(t0 + hour)
	a.expire()
	if n := len(a.media.items); n != 0 {
		t.Errorf("still queued: %d", n)
	}
	src := finishDownload(t, a, ar, p) // the worker comes back with the file
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Error("the downloaded file was kept")
	}
	a.media.failed(p, os.ErrDeadlineExceeded, false) // or with an error: nothing to retry
	if got := chatFiles(t, ar, group); got != "_chat.txt" || len(a.media.items) != 0 {
		t.Errorf("files %q, queued %d", got, len(a.media.items))
	}
	if got := chatFile(t, ar, group); got != "[2025-10-24, 04:39:23] Dana Putri: stays\r\n" {
		t.Errorf("got %q", got)
	}
}

func TestKeptMessageStaysUntilUnkept(t *testing.T) {
	keep := func(id string, kind waE2E.KeepType) *waE2E.Message {
		return &waE2E.Message{KeepInChatMessage: &waE2E.KeepInChatMessage{Key: &waCommon.MessageKey{ID: proto.String(id)}, KeepType: kind.Enum()}}
	}
	a, ar := newTestArchiver(t)
	set := clock(a, t0+100)
	a.handle(unwrapped(group, dana, "D1", t0, timed("kept live", hour)))
	a.handle(unwrapped(group, dana, "D2", t0+1, timed("not kept", hour)))
	a.handle(live(group, me, "K1", true, t0+50, keep("D1", waE2E.KeepType_KEEP_FOR_ALL)))
	set(t0 + 2*hour)
	// History tells of one kept on the phone, past its timer already.
	kept := web(group, "D3", dana, false, t0+2, timed("kept in history", hour))
	kept.Message.KeepInChat = &waWeb.KeepInChat{KeepType: waE2E.KeepType_KEEP_FOR_ALL.Enum()}
	a.handle(history(waHistorySync.HistorySync_RECENT, group, "Maya", kept))
	a.expire()
	want := "[2025-10-24, 04:39:33] Dana Putri: kept live\r\n[2025-10-24, 04:39:35] Dana Putri: kept in history\r\n"
	if got := chatFile(t, ar, group); got != want {
		t.Errorf("kept: %q", got)
	}
	b, _ := New(ar, a.wa, t.Logf) // kept across a restart too
	clock(b, t0+3*hour)
	b.expire()
	if got := chatFile(t, ar, group); got != want {
		t.Errorf("kept, after a restart: %q", got)
	}
	b.handle(live(group, dana, "K2", false, t0+3*hour, keep("D1", waE2E.KeepType_UNDO_KEEP_FOR_ALL)))
	b.expire()
	if got := chatFile(t, ar, group); got != "[2025-10-24, 04:39:35] Dana Putri: kept in history\r\n" {
		t.Errorf("unkept: %q", got)
	}
}

// A disappearing message deleted for everyone reads "deleted" until its
// time, as on the phone; its photo is deleted at once, not set aside.
func TestDisappearingMessageDeletedForEveryoneKeepsNoFile(t *testing.T) {
	a, ar := newTestArchiver(t)
	set := clock(a, t0+100)
	a.handle(unwrapped(group, dana, "D1", t0, timedPhoto("look", hour)))
	a.handle(unwrapped(group, dana, "D2", t0+1, timedPhoto("downloading", hour)))
	finishDownload(t, a, ar, queuedItem(t, a, group, "D1"))
	late := queuedItem(t, a, group, "D2")
	a.handle(live(group, dana, "R1", false, t0+200, revoke("D1", "")))
	a.handle(live(group, dana, "R2", false, t0+201, revoke("D2", "")))
	src := filepath.Join(t.TempDir(), "dl") // D2's download finishes after the delete
	os.WriteFile(src, []byte("jpg"), 0o600)
	c, _ := ar.Chat(group)
	if _, err := c.PlaceAttachment(late.ID, src, late.Name); err != nil {
		t.Fatal(err)
	}
	want := "[2025-10-24, 04:39:33] Dana Putri: ‎This message was deleted.\r\n[2025-10-24, 04:39:34] Dana Putri: ‎This message was deleted.\r\n"
	if got := chatFile(t, ar, group); got != want {
		t.Errorf("got %q", got)
	}
	if _, err := os.Stat(filepath.Join(ar.Root(), ".wacli", "deleted")); !os.IsNotExist(err) || chatFiles(t, ar, group) != "_chat.txt" {
		t.Errorf("its photo was kept: %v, %s", err, chatFiles(t, ar, group))
	}
	set(t0 + 1 + hour)
	a.expire()
	if got := chatFile(t, ar, group); got != "" {
		t.Errorf("after its time %q", got)
	}
}

// A live edit carries its own time, not the message's: the message still
// goes when it was going to.
func TestEditDoesNotPostponeADisappearingMessage(t *testing.T) {
	a, ar := newTestArchiver(t)
	set := clock(a, t0+100)
	a.handle(unwrapped(group, dana, "D1", t0, timed("frist", hour)))
	a.handle(live(group, dana, "E1", false, t0+hour-60, edit("D1", timed("first", hour))))
	if got := chatFile(t, ar, group); got != "[2025-10-24, 04:39:33] Dana Putri: first ‎<This message was edited>\r\n" {
		t.Fatalf("edited %q", got)
	}
	set(t0 + hour)
	a.expire()
	if got := chatFile(t, ar, group); got != "" {
		t.Errorf("still there: %q", got)
	}
}

// A message already in its folder keeps what it has, a time or none,
// whatever arrives later under its ID.
func TestMessageAlreadySavedNeverGainsATimer(t *testing.T) {
	const year = 365 * 24 * hour
	a, ar := newTestArchiver(t)
	set := clock(a, t0+100)
	a.handle(live(group, dana, "OLD1", false, t0, &waE2E.Message{ImageMessage: downloadable("wedding photo")}))
	finishDownload(t, a, ar, queuedItem(t, a, group, "OLD1"))
	a.handle(live(group, dana, "P1", false, t0+5, text("saved by an earlier wacli")))
	a.handle(unwrapped(group, dana, "D1", t0+6, timed("a week", 7*24*hour)))
	before, files := chatFile(t, ar, group), chatFiles(t, ar, group)

	set(t0 + year)
	a.handle(live(group, dana, "now", false, t0+year, text("a year on"))) // the server's time agrees
	// The sender reuses the ID of their own old photo on a message with a
	// one-second timer; history gives a timer to a message saved without
	// one; an edit of it comes in a disappearing envelope; and a message
	// with a week's timer comes again with a second's.
	a.handle(unwrapped(group, dana, "OLD1", t0+year, timed("x", 1)))
	a.handle(unwrapped(group, dana, "OLD1", t0, timedPhoto("wedding photo", 1)))
	a.handle(history(waHistorySync.HistorySync_RECENT, group, "Maya", web(group, "P1", dana, false, t0+5, timed("saved by an earlier wacli", hour))))
	a.handle(history(waHistorySync.HistorySync_ON_DEMAND, group, "Maya", web(group, "P1", dana, false, t0+5,
		&waE2E.Message{EphemeralMessage: wrap(&waE2E.Message{EditedMessage: wrap(timed("saved by an earlier wacli", 1))})})))
	a.handle(unwrapped(group, dana, "D1", t0+6, timed("a week", 1)))
	saved := savedExpiries(t, ar)
	if len(saved) != 1 || saved["D1"].At != t0+6+7*24*hour {
		t.Errorf("recorded times: %+v", saved)
	}
	set(t0 + year + 40)
	a.expire()
	b, _ := New(ar, a.wa, t.Logf) // and nothing was left for a restart to act on
	clock(b, t0+year+80)
	b.expire()
	want := strings.Replace(before, "[2025-10-24, 04:39:39] Dana Putri: a week\r\n", "", 1) + "[2026-10-24, 04:39:33] Dana Putri: a year on\r\n"
	want = strings.Replace(want, "earlier wacli\r\n", "earlier wacli ‎<This message was edited>\r\n", 1)
	if got := chatFile(t, ar, group); got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	if got := chatFiles(t, ar, group); got != files {
		t.Errorf("files %q, were %q", got, files)
	}
}

// The time a message goes at is on disk before the message is: if it can't
// be saved the message isn't written, so none is ever in a folder without
// it (and none depends on a redelivery to get it).
func TestTimeIsOnDiskBeforeItsMessage(t *testing.T) {
	a, ar := newTestArchiver(t)
	clock(a, t0+100)
	a.handle(live(group, dana, "M0", false, t0-5, text("stays")))
	real := a.expiry.path
	a.expiry.path = filepath.Join(ar.Root(), ".wacli", "missing", "expiring.json") // can't be written
	a.handle(unwrapped(group, dana, "D1", t0, timed("live", hour)))
	a.handle(history(waHistorySync.HistorySync_RECENT, group, "Maya", web(group, "D2", dana, false, t0+1, timed("history", hour))))
	a.handle(live(group, dana, "M3", false, t0+2, text("flushes the held chat"))) // any write of the chat waits for it too
	if got := chatFile(t, ar, group); got != "[2025-10-24, 04:39:28] Dana Putri: stays\r\n" {
		t.Fatalf("written without their times on disk: %q", got)
	}
	a.expiry.path = real
	a.handle(live(group, dana, "M4", false, t0+3, text("next write")))
	saved := savedExpiries(t, ar)
	if got := chatFile(t, ar, group); strings.Count(got, "\r\n") != 5 || saved["D1"].At != t0+hour || saved["D2"].At != t0+1+hour {
		t.Errorf("once writable: %q, times %+v", got, saved)
	}
}

// A history chunk's times are saved before any of its chats is written,
// also when another writer flushes a held chat in the middle of it.
func TestHistoryTimesAreSavedBeforeAMidBatchFlush(t *testing.T) {
	a, ar := newTestArchiver(t)
	clock(a, t0+100)
	a.handle(live(group, dana, "M0", false, t0-5, text("stays")))
	c, _ := ar.Chat(group)
	c.HoldOlder() // as archiveHistory holds it
	b := &batch{held: map[string]*archive.Chat{group: c}, added: map[string]int{}}
	a.archiveWeb(context.Background(), b, group, "Maya", web(group, "D1", dana, false, t0-10, timed("history", hour)).Message)
	if _, err := os.Stat(a.expiry.path); !os.IsNotExist(err) {
		t.Fatal("expected nothing saved yet: the chunk saves once")
	}
	c.Flush() // a live message, a finished download
	if !strings.Contains(chatFile(t, ar, group), "history") || savedExpiries(t, ar)["D1"].At != t0-10+hour {
		t.Errorf("the entry is on disk without its time: %+v", savedExpiries(t, ar))
	}
	c.Release()
}

// Reviewer's case: a crash inside the removal, with an ordinary message of
// the same second next to the removed one. The retry after the restart
// must not take the neighbour.
func TestCrashInsideARemovalDoesNotCostTheNeighbour(t *testing.T) {
	a, ar := newTestArchiver(t)
	set := clock(a, t0+100)
	a.handle(live(group, dana, "M1", false, t0, text("ordinary, same second, before")))
	a.handle(unwrapped(group, dana, "D1", t0, timed("disappearing", hour)))
	a.handle(live(group, dana, "M2", false, t0, text("ordinary, same second")))
	a.handle(live(group, dana, "M3", false, t0+9, text("later")))
	c, _ := ar.Chat(group)
	index := filepath.Join(ar.Root(), ".wacli", "index", group+".tsv")
	chat := filepath.Join(c.Dir(), "_chat.txt")
	chat0, _ := os.ReadFile(chat)
	index0, _ := os.ReadFile(index)
	expiring0, _ := os.ReadFile(a.expiry.path)
	set(t0 + hour + 1)
	a.expire()
	chat1, _ := os.ReadFile(chat)
	want := "[2025-10-24, 04:39:33] Dana Putri: ordinary, same second, before\r\n[2025-10-24, 04:39:33] Dana Putri: ordinary, same second\r\n[2025-10-24, 04:39:42] Dana Putri: later\r\n"
	if string(chat1) != want {
		t.Fatalf("removed: %q", chat1)
	}
	lines := strings.SplitAfter(string(chat0), "\r\n")
	journal := &archive.Removal{ID: "D1", Line: fmt.Sprintf("%x", sha256.Sum256([]byte(strings.TrimSuffix(lines[1], "\r\n"))))}
	for name, chatNow := range map[string][]byte{"nothing written": chat0, "_chat.txt written, index not": chat1} {
		t.Run(name, func(t *testing.T) {
			// As the crash left it: the removal recorded, the index and the
			// list of times untouched.
			os.WriteFile(chat, chatNow, 0o600)
			os.WriteFile(index, index0, 0o600)
			os.WriteFile(a.expiry.path, expiring0, 0o600)
			crashed, _ := archive.Open(archive.Options{Root: ar.Root(), Location: time.UTC, ReadOnly: true})
			if info, _ := crashed.Info(group); info.Removing != nil {
				t.Fatal("a finished removal left its record")
			}
			setRemoving(t, ar.Root(), group, journal)
			ar2, err := archive.Open(archive.Options{Root: ar.Root(), Location: time.UTC})
			if err != nil {
				t.Fatal(err)
			}
			b, err := New(ar2, a.wa, t.Logf)
			if err != nil {
				t.Fatal(err)
			}
			clock(b, t0+hour+1)
			b.expire()
			if got := chatFile(t, ar2, group); got != want {
				t.Errorf("got %q", got)
			}
			if got := rowIDs(t, ar2, group); got != "M1 M2 M3" {
				t.Errorf("rows %q", got)
			}
			if !b.expiry.wasRemoved(group, "D1") || len(ar2.Problems()) != 0 {
				t.Errorf("D1 not settled, or problems: %v", ar2.Problems())
			}
		})
	}
}

// Nothing is removed on the word of a clock far ahead of the time
// WhatsApp's server last gave: not at a sweep, not at a restart, not on
// arrival.
func TestClockFarAheadOfTheServerRemovesNothing(t *testing.T) {
	a, ar := newTestArchiver(t)
	set := clock(a, t0+100)
	a.handle(unwrapped(dana, dana, "D1", t0, timed("an hour", hour))) // the server's time: t0
	want := "[2025-10-24, 04:39:33] Dana Putri: an hour\r\n"
	set(t0 + 30*24*hour) // the clock jumped a month ahead
	a.expire()
	if got := chatFile(t, ar, dana); got != want {
		t.Fatalf("removed on the word of a wrong clock: %q", got)
	}
	a.writeStatus()
	if st, _ := ReadStatus(ar.Root()); len(st.Problems) != 1 || !strings.Contains(st.Problems[0], "more than a day ahead") {
		t.Errorf("doctor isn't told: %v", st.Problems)
	}
	// A message that looks expired by that clock is saved, not dropped.
	a.handle(history(waHistorySync.HistorySync_RECENT, dana, "Dana", web(dana, "D2", dana, false, t0+50, timed("another", hour))))
	want += "[2025-10-24, 04:40:23] Dana Putri: another\r\n"
	if got := chatFile(t, ar, dana); got != want {
		t.Errorf("dropped on arrival: %q", got)
	}
	a.Close() // what the server said is kept for the next run

	b, _ := New(ar, a.wa, t.Logf)
	set = clock(b, t0+30*24*hour)
	b.expire()
	if got := chatFile(t, ar, dana); got != want {
		t.Fatalf("removed after a restart with the wrong clock: %q", got)
	}
	// Within the margin it goes on as ever…
	set(t0 + 23*hour)
	b.expire()
	if got := chatFile(t, ar, dana); got != "" {
		t.Errorf("a clock less than a day ahead stopped the removal: %q", got)
	}
	// …and a computer that really was off for a month removes what is due
	// as soon as the server confirms the time.
	c, _ := New(ar, a.wa, t.Logf)
	clock(c, t0+100)
	c.handle(unwrapped(dana, dana, "D3", t0+60, timed("third", hour)))
	clock(c, t0+30*24*hour)
	c.expire()
	if !strings.Contains(chatFile(t, ar, dana), "third") {
		t.Fatal("removed before the server confirmed")
	}
	c.handle(&events.Receipt{MessageSource: types.MessageSource{Chat: mustJID(group), Sender: mustJID(dana)}, Timestamp: time.Unix(t0+30*24*hour-5, 0), Type: types.ReceiptTypeDelivered})
	c.expire()
	c.writeStatus()
	if st, _ := ReadStatus(ar.Root()); chatFile(t, ar, dana) != "" || len(st.Problems) != 0 {
		t.Errorf("after the server confirmed: %q, problems %v", chatFile(t, ar, dana), st.Problems)
	}
}

// A "keep" can arrive before the message it names (a backlog out of
// order): the message is kept when it comes.
func TestKeepArrivingBeforeItsMessage(t *testing.T) {
	keep := func(id string, kind waE2E.KeepType) *waE2E.Message {
		return &waE2E.Message{KeepInChatMessage: &waE2E.KeepInChatMessage{Key: &waCommon.MessageKey{ID: proto.String(id)}, KeepType: kind.Enum()}}
	}
	a, ar := newTestArchiver(t)
	set := clock(a, t0+100)
	a.handle(live(group, me, "K1", true, t0+50, keep("D1", waE2E.KeepType_KEEP_FOR_ALL)))
	a.handle(live(group, me, "K2", true, t0+51, keep("D2", waE2E.KeepType_KEEP_FOR_ALL)))
	a.handle(live(group, me, "K3", true, t0+52, keep("D2", waE2E.KeepType_UNDO_KEEP_FOR_ALL)))
	a.handle(live(group, me, "K4", true, t0+53, keep("never", waE2E.KeepType_KEEP_FOR_ALL)))
	b, _ := New(ar, a.wa, t.Logf) // remembered across a restart
	set = clock(b, t0+100)
	b.handle(unwrapped(group, dana, "D1", t0, timed("kept", hour)))
	b.handle(unwrapped(group, dana, "D2", t0+1, timed("kept, then not", hour)))
	set(t0 + 2*hour)
	b.expire()
	if got := chatFile(t, ar, group); got != "[2025-10-24, 04:39:33] Dana Putri: kept\r\n" {
		t.Errorf("got %q", got)
	}
	// A keep whose message never comes is forgotten after a day.
	b.handle(live(group, dana, "tick", false, t0+26*hour, text("a day on")))
	set(t0 + 26*hour)
	b.expire()
	if _, ok := savedExpiries(t, ar)["never"]; ok {
		t.Error("an early keep is remembered for ever")
	}
}

// History tells when the phone itself removes a message; wacli never
// removes it earlier than that.
func TestHistoryExpiryIsNeverEarlierThanThePhones(t *testing.T) {
	a, ar := newTestArchiver(t)
	clock(a, t0+100)
	started := web(dana, "S1", dana, false, t0, timed("timer started when read", hour))
	started.Message.EphemeralStartTimestamp = proto.Uint64(t0 + 600)
	explicit := web(dana, "X1", dana, false, t0+1, timed("the phone says when", hour))
	explicit.Message.EphemeralExpirationTimestamp = proto.Uint64((t0 + 3*hour) * 1000) // in milliseconds
	earlier := web(dana, "E1", dana, false, t0+2, timed("a start before it was sent", hour))
	earlier.Message.EphemeralStartTimestamp = proto.Uint64(t0 - 600)
	earlier.Message.EphemeralExpirationTimestamp = proto.Uint64(t0 + 60)
	a.handle(history(waHistorySync.HistorySync_RECENT, dana, "Dana", earlier, explicit, started))
	saved := savedExpiries(t, ar)
	if saved["S1"].At != t0+600+hour || saved["X1"].At != t0+3*hour || saved["E1"].At != t0+2+hour {
		t.Errorf("times: %+v", saved)
	}
}

// Orders stay on the phone whatever the chat's timer: they get none.
func TestOrdersAreExemptFromTheTimer(t *testing.T) {
	a, ar := newTestArchiver(t)
	set := clock(a, t0+100)
	order := &waE2E.Message{OrderMessage: &waE2E.OrderMessage{Message: proto.String("2 items"), ContextInfo: &waE2E.ContextInfo{Expiration: proto.Uint32(hour)}}}
	a.handle(unwrapped(dana, dana, "O1", t0, &waE2E.Message{EphemeralMessage: wrap(order)}))
	a.handle(unwrapped(dana, dana, "D2", t0+1, timed("ordinary", hour)))
	set(t0 + 2*hour)
	a.expire()
	if _, ok := savedExpiries(t, ar)["O1"]; ok {
		t.Error("an order was given a time")
	}
	c, _ := ar.Chat(dana)
	if !c.Has("O1") || c.Has("D2") {
		t.Errorf("order kept: %v, ordinary kept: %v", c.Has("O1"), c.Has("D2"))
	}
}

// An import doesn't bring back a message removed when its time was up, and
// adds the rest as exported.
func TestImportLeavesOutMessagesRemovedAtTheirTime(t *testing.T) {
	a, ar := newTestArchiver(t)
	set := clock(a, t0+100)
	a.handle(live(dana, dana, "M1", false, t0, text("stays")))
	a.handle(unwrapped(dana, dana, "D1", t0+10, timed("gone in an hour", hour)))
	a.handle(unwrapped(dana, dana, "D2", t0+20, timedPhoto("look", hour)))
	set(t0 + 2*hour)
	a.expire()
	b, _ := New(ar, a.wa, t.Logf) // also after a restart
	clock(b, t0+2*hour)
	export := t.TempDir()
	os.WriteFile(filepath.Join(export, "00000002-PHOTO-2025-10-24-04-39-53.jpg"), []byte("jpg"), 0o600)
	at := func(ts int64) time.Time { return time.Unix(ts, 0).UTC() }
	in := []archive.Entry{
		{Time: at(t0), Sender: "Dana Putri", Text: "stays"},
		{Time: at(t0 + 11), Sender: "Dana Putri", Text: "gone in an hour"}, // a second off, as exports can be
		{Time: at(t0 + 20), Sender: "Dana Putri", Text: "look", Attachment: "00000002-PHOTO-2025-10-24-04-39-53.jpg"},
		{Time: at(t0 + 20), Sender: "Dana Putri", Text: "one the phone still had"},
	}
	c, _ := ar.Chat(dana)
	res, err := c.Merge(context.Background(), in, export, false)
	if err != nil || res != (archive.MergeResult{Matched: 1, Added: 1, Removed: 2}) {
		t.Fatalf("Merge: %+v %v", res, err)
	}
	want := "[2025-10-24, 04:39:33] Dana Putri: stays\r\n[2025-10-24, 04:39:53] Dana Putri: one the phone still had\r\n"
	if got := chatFile(t, ar, dana); got != want || chatFiles(t, ar, dana) != "_chat.txt" {
		t.Errorf("got %q, files %s", got, chatFiles(t, ar, dana))
	}
}

func TestUnreadableExpiryListDoesNotStopSync(t *testing.T) {
	a, ar := newTestArchiver(t)
	path := filepath.Join(ar.Root(), ".wacli", "expiring.json")
	os.WriteFile(path, []byte("{broken"), 0o600)
	b, err := New(ar, a.wa, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	clock(b, t0+100)
	b.handle(unwrapped(dana, dana, "D1", t0, timed("first", hour)))
	if len(savedExpiries(t, ar)) != 1 {
		t.Error("not recording again")
	}
	if kept, _ := filepath.Glob(path + ".corrupt-*"); len(kept) != 1 {
		t.Errorf("the unreadable list was not kept aside: %v", kept)
	}
	// `wacli doctor` says so, for as long as the copy is there.
	c, _ := New(ar, a.wa, t.Logf)
	c.writeStatus()
	if st, _ := ReadStatus(ar.Root()); len(st.Problems) != 1 || !strings.Contains(st.Problems[0], "set aside as") {
		t.Errorf("problems %v", st.Problems)
	}
}

// setRemoving puts a removal's record into chats.json, as a crash inside
// the removal leaves it.
func setRemoving(t *testing.T, root, chat string, r *archive.Removal) {
	t.Helper()
	path := filepath.Join(root, ".wacli", "chats.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var meta map[string]map[string]any
	if err := json.Unmarshal(data, &meta); err != nil {
		t.Fatal(err)
	}
	meta[chat]["removing"] = r
	if data, err = json.Marshal(meta); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// Reviewer's case as written: the index and _chat.txt out of step with no
// record of why (any crash between two writes, a line deleted by hand), so
// that loading pairs the disappearing message's ID with the ordinary
// message of the same second. Its time comes; the neighbour stays.
func TestLineThatIsNotTheMessagesIsNotRemoved(t *testing.T) {
	a, ar := newTestArchiver(t)
	clock(a, t0+100)
	a.handle(unwrapped(group, dana, "D1", t0, timed("disappearing", hour)))
	a.handle(live(group, dana, "M2", false, t0, text("ordinary, same second")))
	a.handle(live(group, dana, "M3", false, t0+9, text("later")))
	c, _ := ar.Chat(group)
	path := filepath.Join(c.Dir(), "_chat.txt")
	data, _ := os.ReadFile(path)
	lines := strings.SplitAfter(string(data), "\r\n")
	os.WriteFile(path, []byte(strings.Join(lines[1:], "")), 0o600)
	ar2, _ := archive.Open(archive.Options{Root: ar.Root(), Location: time.UTC})
	b, _ := New(ar2, a.wa, t.Logf)
	clock(b, t0+hour+1)
	if got := rowIDs(t, ar2, group); got != "D1 M3" {
		t.Fatalf("expected the swap this test is about, rows %q", got)
	}
	b.expire()
	b.expire()
	if got := chatFile(t, ar2, group); got != strings.Join(lines[1:], "") {
		t.Errorf("got %q", got)
	}
	// Its time is not forgotten (that would keep the content for good,
	// unseen): it stays due, and `wacli doctor` says so, also after a restart.
	for _, arc := range []*Archiver{b, func() *Archiver { n, _ := New(ar2, a.wa, t.Logf); clock(n, t0+hour+1); n.expire(); return n }()} {
		if tr := arc.expiry.troubles(); !arc.expiry.pending(group, "D1") || len(tr) != 1 || !strings.Contains(tr[0], "1 disappearing messages reached their time but were not removed") {
			t.Errorf("pending %v, troubles %v", arc.expiry.pending(group, "D1"), tr)
		}
	}
	// Edits and deletes of a disappearing message keep it removable.
	b.handle(unwrapped(group, dana, "D5", t0+20, timed("frist", hour)))
	b.handle(live(group, dana, "E5", false, t0+30, edit("D5", timed("first", hour))))
	b.handle(unwrapped(group, dana, "D6", t0+21, timed("deleted", hour)))
	b.handle(live(group, dana, "R6", false, t0+31, revoke("D6", "")))
	clock(b, t0+2*hour)
	b.expire()
	if got := chatFile(t, ar2, group); got != strings.Join(lines[1:], "") {
		t.Errorf("after an edit and a delete: %q", got)
	}
}

// A disappearing message of every kind, through every state its line
// passes between being saved and its time, is removed, and the ordinary
// message of the same second beside it is not.
func TestEveryKindInEveryStateIsRemovedAtItsTime(t *testing.T) {
	expires := func() *waE2E.ContextInfo { return &waE2E.ContextInfo{Expiration: proto.Uint32(hour)} }
	media := func() (string, []byte, []byte, []byte, *uint64) {
		return "/v/x", make([]byte, 32), make([]byte, 32), make([]byte, 32), proto.Uint64(3)
	}
	doc := func(caption string) *waE2E.Message {
		d := &waE2E.DocumentMessage{FileName: proto.String("report.pdf"), PageCount: proto.Uint32(3), Caption: optional(caption), ContextInfo: expires()}
		var path string
		path, d.MediaKey, d.FileSHA256, d.FileEncSHA256, d.FileLength = media()
		d.DirectPath = &path
		return &waE2E.Message{DocumentMessage: d}
	}
	photo := func(caption string) *waE2E.Message {
		i := downloadable(caption)
		i.ContextInfo = expires()
		return &waE2E.Message{ImageMessage: i}
	}
	kinds := map[string]func(text string) *waE2E.Message{
		"text":  func(s string) *waE2E.Message { return timed("hello"+s, hour) },
		"photo": photo, "photo without caption": func(string) *waE2E.Message { return photo("") },
		"document": doc, "document without caption": func(string) *waE2E.Message { return doc("") },
		"video": func(s string) *waE2E.Message {
			return &waE2E.Message{VideoMessage: &waE2E.VideoMessage{Caption: optional(s), DirectPath: proto.String("/v/v"), MediaKey: make([]byte, 32), ContextInfo: expires()}}
		},
		"voice note": func(string) *waE2E.Message {
			return &waE2E.Message{AudioMessage: &waE2E.AudioMessage{DirectPath: proto.String("/v/a"), MediaKey: make([]byte, 32), ContextInfo: expires()}}
		},
		"sticker": func(string) *waE2E.Message {
			return &waE2E.Message{StickerMessage: &waE2E.StickerMessage{DirectPath: proto.String("/v/s"), MediaKey: make([]byte, 32), ContextInfo: expires()}}
		},
		"contact": func(string) *waE2E.Message {
			return &waE2E.Message{ContactMessage: &waE2E.ContactMessage{DisplayName: proto.String("Kim Lee"), Vcard: proto.String("BEGIN:VCARD\nFN:Kim Lee\nEND:VCARD"), ContextInfo: expires()}}
		},
		"poll": func(s string) *waE2E.Message {
			return &waE2E.Message{PollCreationMessage: &waE2E.PollCreationMessage{Name: proto.String("Lunch?" + s), Options: []*waE2E.PollCreationMessage_Option{{OptionName: proto.String("Yes")}}, ContextInfo: expires()}}
		},
		"location": func(string) *waE2E.Message {
			return &waE2E.Message{LocationMessage: &waE2E.LocationMessage{DegreesLatitude: proto.Float64(1.5), DegreesLongitude: proto.Float64(2.5), ContextInfo: expires()}}
		},
		"album": func(string) *waE2E.Message {
			return &waE2E.Message{AlbumMessage: &waE2E.AlbumMessage{ExpectedImageCount: proto.Uint32(2), ContextInfo: expires()}}
		},
		"mention": func(s string) *waE2E.Message {
			return &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("hi @6281111111111" + s), ContextInfo: &waE2E.ContextInfo{Expiration: proto.Uint32(hour), MentionedJID: []string{dana}}}}
		},
		"a kind wacli can't show": func(string) *waE2E.Message {
			return &waE2E.Message{EventMessage: &waE2E.EventMessage{Name: proto.String("party"), ContextInfo: expires()}}
		},
	}
	type state struct {
		name string
		do   func(t *testing.T, a *Archiver, ar *archive.Archive, make func(string) *waE2E.Message)
	}
	states := []state{
		{"as saved", func(*testing.T, *Archiver, *archive.Archive, func(string) *waE2E.Message) {}},
		{"file downloaded", func(t *testing.T, a *Archiver, ar *archive.Archive, _ func(string) *waE2E.Message) {
			if p := a.media.items[group+"|D1"]; p != nil {
				cp := *p
				finishDownload(t, a, ar, &cp)
			}
		}},
		{"edited", func(_ *testing.T, a *Archiver, _ *archive.Archive, make func(string) *waE2E.Message) {
			a.handle(live(group, dana, "E1", false, t0+50, edit("D1", make(" (edited)"))))
		}},
		{"edited, then downloaded", func(t *testing.T, a *Archiver, ar *archive.Archive, make func(string) *waE2E.Message) {
			a.handle(live(group, dana, "E1", false, t0+50, edit("D1", make(" (edited)"))))
			if p := a.media.items[group+"|D1"]; p != nil {
				cp := *p
				finishDownload(t, a, ar, &cp)
			}
		}},
		{"deleted for everyone", func(_ *testing.T, a *Archiver, _ *archive.Archive, _ func(string) *waE2E.Message) {
			a.handle(live(group, dana, "R1", false, t0+50, revoke("D1", "")))
		}},
		{"delivered again, live and in history", func(_ *testing.T, a *Archiver, _ *archive.Archive, make func(string) *waE2E.Message) {
			a.handle(unwrapped(group, dana, "D1", t0, make("")))
			a.handle(history(waHistorySync.HistorySync_ON_DEMAND, group, "Maya", web(group, "D1", dana, false, t0, make(""))))
		}},
		{"after a restart", func(*testing.T, *Archiver, *archive.Archive, func(string) *waE2E.Message) {}},
	}
	hasMedia := map[string]bool{
		"photo": true, "photo without caption": true,
		"document": true, "document without caption": true,
		"video": true, "voice note": true, "sticker": true,
	}
	for kind, make := range kinds {
		for _, st := range states {
			if (st.name == "file downloaded" || st.name == "edited, then downloaded") && !hasMedia[kind] {
				continue
			}
			for _, how := range []string{"live", "history"} {
				t.Run(kind+"/"+st.name+"/"+how, func(t *testing.T) {
					t.Parallel()
					a, ar := newTestArchiver(t)
					clock(a, t0+100)
					a.handle(live(group, dana, "N0", false, t0, text("ordinary, same second")))
					if how == "live" {
						a.handle(unwrapped(group, dana, "D1", t0, make("")))
					} else {
						a.handle(history(waHistorySync.HistorySync_RECENT, group, "Maya", web(group, "D1", dana, false, t0, make(""))))
					}
					c, _ := ar.Chat(group)
					if !c.Has("D1") || !a.expiry.pending(group, "D1") {
						t.Fatal("not saved with its time")
					}
					st.do(t, a, ar, make)
					if st.name == "after a restart" {
						a, _ = New(ar, a.wa, t.Logf)
					}
					clock(a, t0+2*hour)
					a.expire()
					if c.Has("D1") || !c.Has("N0") || len(a.expiry.troubles()) != 0 {
						t.Errorf("D1 still there: %v; neighbour there: %v; troubles %v\n%q", c.Has("D1"), c.Has("N0"), a.expiry.troubles(), chatFile(t, ar, group))
					}
					if got := chatFiles(t, ar, group); got != "_chat.txt" {
						t.Errorf("files %q", got)
					}
				})
			}
		}
	}
}

// An empty line (a kind an earlier parse couldn't show) filled in by a
// later delivery is still removed.
func TestFilledEmptyLineIsStillRemoved(t *testing.T) {
	a, ar := newTestArchiver(t)
	clock(a, t0+100)
	a.handle(live(group, dana, "N0", false, t0, text("ordinary, same second")))
	unknown := &waE2E.Message{EventMessage: &waE2E.EventMessage{Name: proto.String("party"), ContextInfo: &waE2E.ContextInfo{Expiration: proto.Uint32(hour)}}}
	a.handle(unwrapped(group, dana, "D1", t0, unknown))
	a.handle(history(waHistorySync.HistorySync_ON_DEMAND, group, "Maya", web(group, "D1", dana, false, t0, timed("now readable", hour)))) // a refetch's page
	if !strings.Contains(chatFile(t, ar, group), "now readable") {
		t.Fatal("not filled")
	}
	clock(a, t0+2*hour)
	a.expire()
	if got := chatFile(t, ar, group); got != "[2025-10-24, 04:39:33] Dana Putri: ordinary, same second\r\n" || len(a.expiry.troubles()) != 0 {
		t.Errorf("got %q, troubles %v", got, a.expiry.troubles())
	}
}

// Two messages of the same second that show the same can't be told apart
// after a repair: neither is removed on a guess, and doctor says so.
func TestIdenticalNeighbourOfTheSameSecondBlocksTheRemoval(t *testing.T) {
	a, ar := newTestArchiver(t)
	clock(a, t0+100)
	a.handle(unwrapped(group, dana, "D1", t0, timed("ok", hour)))
	a.handle(live(group, dana, "M2", false, t0, text("ok")))
	a.handle(live(group, dana, "M3", false, t0, text("ok?")))
	clock(a, t0+2*hour)
	a.expire()
	a.expire()
	if got := rowIDs(t, ar, group); got != "D1 M2 M3" {
		t.Errorf("rows %q", got)
	}
	if tr := a.expiry.troubles(); len(tr) != 1 || !a.expiry.pending(group, "D1") {
		t.Errorf("troubles %v", tr)
	}
	// Once the twin is gone (deleted, here), it goes.
	a.handle(live(group, dana, "R2", false, t0+2*hour, revoke("M2", "")))
	a.expire()
	if got := rowIDs(t, ar, group); got != "M2 M3" || len(a.expiry.troubles()) != 0 {
		t.Errorf("rows %q, troubles %v", got, a.expiry.troubles())
	}
}

// A sync that ran all along knows the time when it restarts, however long
// ago the last message or receipt was (the reviewer's quiet account).
func TestQuietAccountStillRemovesAfterARestart(t *testing.T) {
	a, ar := newTestArchiver(t)
	started := time.Now()
	var ran time.Duration // how long the process has run, by the clock that can't be set
	a.expiry.mono = func() time.Time { return started.Add(ran) }
	set := clock(a, t0+100)
	a.handle(unwrapped(dana, dana, "D1", t0, timed("a day", 24*hour)))
	a.handle(unwrapped(dana, dana, "D2", t0+31*hour-100, timed("another day", 24*hour))) // arrives later; nothing after it
	a.handle(live(dana, dana, "M3", false, t0+100, text("stays")))
	ran = 31 * time.Hour
	set(t0 + 100 + 31*hour)
	a.expire() // still running, no traffic for over a day
	if got := chatFile(t, ar, dana); strings.Contains(got, ": a day\r\n") || !strings.Contains(got, "another day") || len(a.expiry.troubles()) != 0 {
		t.Fatalf("a quiet running sync stopped removing: %q", got)
	}
	ran = 54 * time.Hour
	a.Close() // a reboot, an upgrade

	b, _ := New(ar, a.wa, t.Logf)
	clock(b, t0+100+56*hour) // two hours later
	b.expire()
	if got := chatFile(t, ar, dana); got != "[2025-10-24, 04:41:13] Dana Putri: stays\r\n" || len(b.expiry.troubles()) != 0 {
		t.Errorf("after the restart: %q, troubles %v", got, b.expiry.troubles())
	}
}

// After time switched off, the server's time learnt when connecting lets
// removals go on at once; a reading that could be a week off is not taken.
func TestServerTimeAtConnectEndsTheWait(t *testing.T) {
	a, ar := newTestArchiver(t)
	clock(a, t0+100)
	a.handle(unwrapped(dana, dana, "D1", t0, timed("an hour", hour)))
	a.handle(unwrapped(dana, dana, "D2", t0+1, timed("a week", 7*24*hour)))
	a.Close()
	want := chatFile(t, ar, dana)

	connect := func(now int64, skew time.Duration) *Archiver {
		b, _ := New(ar, a.wa, t.Logf)
		clock(b, now)
		b.serverSkew = func() (time.Duration, bool) { return skew, true }
		b.expire()
		if chatFile(t, ar, dana) != want {
			t.Fatal("removed before anything confirmed the time")
		}
		b.handle(&events.Connected{})
		b.expire()
		return b
	}
	// A month on by this computer's clock, which the server seems to agree
	// with: but so it would if the clock were weeks ahead. Not taken.
	connect(t0+30*24*hour, 0)
	if chatFile(t, ar, dana) != want {
		t.Fatal("a reading known only up to whole weeks was believed across a month")
	}
	// The clock two days ahead of the server: nothing goes.
	if b := connect(t0+3*24*hour, -2*24*time.Hour); chatFile(t, ar, dana) != want || len(b.expiry.troubles()) != 1 {
		t.Fatalf("removed by a clock two days ahead; troubles %v", b.expiry.troubles())
	}
	// Three days off and the server agrees: what is due goes, at once.
	b := connect(t0+3*24*hour, 2*time.Second)
	if got := chatFile(t, ar, dana); got != "[2025-10-24, 04:39:34] Dana Putri: a week\r\n" || len(b.expiry.troubles()) != 0 {
		t.Errorf("after connecting: %q, troubles %v", got, b.expiry.troubles())
	}
}

// Forgetting a removed message forgets its signature only, not that of
// another message removed in the same second.
func TestForgettingOneRemovedMessageKeepsTheOthersOfItsSecond(t *testing.T) {
	a, _ := newTestArchiver(t)
	x := a.expiry
	first, second := archive.Entry{Time: time.Unix(t0, 0), Sender: "Dana", Text: "one"}, archive.Entry{Time: time.Unix(t0, 0), Sender: "Dana", Text: "two"}
	for id, e := range map[string]archive.Entry{"A": first, "B": second} {
		x.note(dana, id, t0+hour, false)
		x.sign(dana, id, t0, e.Signature())
	}
	x.drop(dana, "A", time.Unix(t0+hour, 0))
	x.drop(dana, "B", time.Unix(t0+2*hour, 0)) // removed an hour later: forgotten an hour later
	x.due(time.Unix(t0+hour, 0).Add(rememberGone + time.Minute))
	if x.removedLine(dana, first) || !x.removedLine(dana, second) {
		t.Errorf("first known: %v, second known: %v", x.removedLine(dana, first), x.removedLine(dana, second))
	}
	x.due(time.Unix(t0+2*hour, 0).Add(rememberGone + time.Minute))
	if x.removedLine(dana, second) || len(x.gone[dana]) != 0 {
		t.Errorf("second still known: %v", x.gone)
	}
}

// Disappearing messages that look alike within one second all go: the
// photos of an album, the same word from two people.
func TestLookAlikesOfOneSecondAreAllRemoved(t *testing.T) {
	const maya = "6282222222222@s.whatsapp.net"
	a, ar := newTestArchiver(t)
	clock(a, t0+100)
	a.handle(live(group, dana, "M0", false, t0-5, text("stays")))
	for _, id := range []string{"P1", "P2", "P3"} { // an album: no captions, one second
		a.handle(unwrapped(group, dana, id, t0, timedPhoto("", hour)))
		finishDownload(t, a, ar, queuedItem(t, a, group, id))
	}
	a.handle(unwrapped(group, dana, "T1", t0+1, timed("ok", hour)))
	a.handle(unwrapped(group, maya, "T2", t0+1, timed("ok", hour)))
	a.handle(unwrapped(group, dana, "T3", t0+1, timed("ok", hour)))
	if got := chatFiles(t, ar, group); strings.Count(got, "PHOTO") != 3 {
		t.Fatalf("files %q", got)
	}
	clock(a, t0+2*hour)
	a.expire()
	if got := rowIDs(t, ar, group); got != "M0" || len(a.expiry.troubles()) != 0 {
		t.Errorf("rows %q, troubles %v", got, a.expiry.troubles())
	}
	if got := chatFiles(t, ar, group); got != "_chat.txt" {
		t.Errorf("files %q", got)
	}
}

// What blocks a removal is a look-alike that stays: an ordinary message,
// or a kept one, from the same sender. Another sender's is told apart by
// its row.
func TestOnlyALookAlikeThatStaysBlocksARemoval(t *testing.T) {
	const maya = "6282222222222@s.whatsapp.net"
	keep := func(id string, kind waE2E.KeepType) *waE2E.Message {
		return &waE2E.Message{KeepInChatMessage: &waE2E.KeepInChatMessage{Key: &waCommon.MessageKey{ID: proto.String(id)}, KeepType: kind.Enum()}}
	}
	a, ar := newTestArchiver(t)
	clock(a, t0+100)
	// Second one: a timed "ok" beside another sender's ordinary "ok".
	a.handle(unwrapped(group, dana, "A1", t0, timed("ok", hour)))
	a.handle(live(group, maya, "A2", false, t0, text("ok")))
	// Second two: a timed "yes" beside the same sender's ordinary "yes".
	a.handle(unwrapped(group, dana, "B1", t0+1, timed("yes", hour)))
	a.handle(live(group, dana, "B2", false, t0+1, text("yes")))
	// Second three: two timed "no" from one sender, one of them kept.
	a.handle(unwrapped(group, dana, "C1", t0+2, timed("no", hour)))
	a.handle(unwrapped(group, dana, "C2", t0+2, timed("no", hour)))
	a.handle(live(group, me, "K1", true, t0+50, keep("C2", waE2E.KeepType_KEEP_FOR_ALL)))
	clock(a, t0+2*hour)
	a.expire()
	a.expire()
	if got := rowIDs(t, ar, group); got != "A2 B1 B2 C1 C2" {
		t.Errorf("rows %q", got)
	}
	tr := a.expiry.troubles()
	if len(tr) != 1 || !strings.HasPrefix(tr[0], "2 disappearing messages reached their time but were not removed") || !a.expiry.pending(group, "B1") || !a.expiry.pending(group, "C1") {
		t.Errorf("troubles %v", tr)
	}
	// Un-kept, the pair goes together.
	a.handle(live(group, dana, "K2", false, t0+2*hour, keep("C2", waE2E.KeepType_UNDO_KEEP_FOR_ALL)))
	a.expire()
	if got := rowIDs(t, ar, group); got != "A2 B1 B2" {
		t.Errorf("after the un-keep: rows %q", got)
	}
	if tr := a.expiry.troubles(); len(tr) != 1 || !strings.HasPrefix(tr[0], "1 disappearing messages") {
		t.Errorf("troubles %v", tr)
	}
}

// The reviewer's cases: a history flush crashed after the index and before
// _chat.txt, so the disappearing message's row was left without its line
// and, on load, took an ordinary line of the same second that was there
// already (whose own row was dropped). Nothing may be removed by that ID:
// the ordinary line stays, and doctor says a message wasn't removed.
func TestOrphanRowNeverCostsTheLineItWasPairedWith(t *testing.T) {
	for _, tc := range []struct{ name, chat, ordinary, vanishing, otext, dtext string }{
		{"group, other sender, same text", group, kim, dana, "ok", "ok"},
		{"group, same sender, same text", group, dana, dana, "ok", "ok"},
		{"group, other sender, other text", group, kim, dana, "ok", "no"},
		{"direct, other sender, same text", dana, dana, me, "ok", "ok"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, ar := newTestArchiver(t)
			clock(a, t0+100)
			a.handle(live(tc.chat, tc.ordinary, "O1", tc.ordinary == me, t0, text(tc.otext)))
			a.handle(live(tc.chat, dana, "M9", false, t0+9, text("later")))
			a.handle(history(waHistorySync.HistorySync_RECENT, tc.chat, "Maya", web(tc.chat, "D1", tc.vanishing, tc.vanishing == me, t0, timed(tc.dtext, hour))))
			c, _ := ar.Chat(tc.chat)
			if got := rowIDs(t, ar, tc.chat); got != "D1 O1 M9" {
				t.Fatalf("rows %q", got)
			}
			path := filepath.Join(c.Dir(), "_chat.txt")
			data, _ := os.ReadFile(path)
			want := strings.Join(strings.SplitAfter(string(data), "\r\n")[1:], "")
			os.WriteFile(path, []byte(want), 0o600) // D1's line never reached the disk

			for range 2 { // and again after another restart, when the files agree
				ar2, err := archive.Open(archive.Options{Root: ar.Root(), Location: time.UTC})
				if err != nil {
					t.Fatal(err)
				}
				b, _ := New(ar2, a.wa, t.Logf)
				clock(b, t0+hour+1)
				if got := rowIDs(t, ar2, tc.chat); got != "D1 M9" {
					t.Fatalf("expected D1's row on the ordinary line, rows %q", got)
				}
				b.expire()
				b.expire()
				if got := chatFile(t, ar2, tc.chat); got != want {
					t.Errorf("got %q\nwant %q", got, want)
				}
				if tr := b.expiry.troubles(); len(tr) != 1 || !strings.HasPrefix(tr[0], "1 disappearing messages reached their time but were not removed") || !b.expiry.pending(tc.chat, "D1") {
					t.Errorf("troubles %v", tr)
				}
			}
		})
	}
}

// A line under another sender's name is never removed, but a contact
// renamed since the line was written doesn't keep a message: its line
// carries the name it was written with, or the new one once refreshed.
func TestSenderNameIsCheckedButARenameDoesNotKeepAMessage(t *testing.T) {
	const maya = "6282222222222@s.whatsapp.net" // not in the contacts: known by profile name
	for _, refreshed := range []bool{false, true} {
		a, ar := newTestArchiver(t)
		clock(a, t0+100)
		first := unwrapped(group, maya, "D1", t0, timed("ok", hour))
		if !refreshed {
			first.Info.PushName = "Maya"
		}
		a.handle(first)
		a.handle(live(group, dana, "M2", false, t0+5, text("stays")))
		before := chatFile(t, ar, group)
		if refreshed {
			// Written under her number; her name arrives and the line is
			// rewritten with it.
			a.names.notePush(maya, "Maya")
			a.RefreshNames(context.Background(), true)
			if got := chatFile(t, ar, group); got == before || !strings.HasPrefix(got, "[2025-10-24, 04:39:33] ~\u202fMaya: ok\r\n") {
				t.Fatalf("not renamed: %q", got)
			}
		} else {
			// Written under her profile name, which she then changed: the
			// line keeps the old one.
			if !strings.HasPrefix(before, "[2025-10-24, 04:39:33] ~\u202fMaya: ok\r\n") {
				t.Fatalf("saved %q", before)
			}
			a.names.notePush(maya, "Maya R.")
		}
		clock(a, t0+2*hour)
		a.expire()
		if got := rowIDs(t, ar, group); got != "M2" || len(a.expiry.troubles()) != 0 {
			t.Errorf("refreshed=%v: rows %q, troubles %v", refreshed, got, a.expiry.troubles())
		}
	}
	// Under a name that is neither: not removed.
	a, ar := newTestArchiver(t)
	clock(a, t0+100)
	a.handle(unwrapped(group, dana, "D1", t0, timed("ok", hour)))
	c, _ := ar.Chat(group)
	c.RenameSenders(func(archive.Row, string) (string, bool) { return "Kim", true }) // as a repair pairing it with Kim's line would leave it
	clock(a, t0+2*hour)
	a.expire()
	if !c.Has("D1") || len(a.expiry.troubles()) != 1 {
		t.Errorf("removed a line under another sender's name; troubles %v", a.expiry.troubles())
	}
}
