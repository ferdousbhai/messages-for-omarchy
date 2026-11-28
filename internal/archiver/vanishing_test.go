package archiver

import (
	"context"
	"encoding/json"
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
	var list []expiring
	if err := json.Unmarshal(data, &list); err != nil {
		t.Fatal(err)
	}
	out := map[string]expiring{}
	for _, e := range list {
		out[e.ID] = e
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
	if !a.unread.chats[group] {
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
	clock(b, t0+hour+90*24*hour)
	b.expire()
	if !b.expiry.gone(group, "D1") {
		t.Error("forgotten early")
	}
	clock(b, t0+hour+90*24*hour+1)
	b.expire()
	if b.expiry.gone(group, "D1") || len(savedExpiries(t, ar)) != 0 {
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

// A message saved before a crash, whose time never reached the disk, gets
// it from the redelivery.
func TestRedeliveryGivesASavedMessageItsTime(t *testing.T) {
	a, ar := newTestArchiver(t)
	set := clock(a, t0+100)
	c, _, _ := ar.EnsureChat(group, "Maya", "group", "")
	c.Insert(archive.Row{ID: "D1", TS: t0, Sender: dana}, func(int) archive.Entry { return archive.Entry{Sender: "Dana Putri", Text: "saved"} })
	a.handle(unwrapped(group, dana, "D1", t0, timed("saved", hour)))
	set(t0 + hour)
	a.expire()
	if got := chatFile(t, ar, group); got != "" {
		t.Errorf("still there: %q", got)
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
}
