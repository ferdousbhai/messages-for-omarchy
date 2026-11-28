package archiver

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/wa"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

const kim = "6283333333333@s.whatsapp.net"

func sendTimer(t *testing.T, a *Archiver, chat string) (time.Duration, int64, error) {
	t.Helper()
	return a.SendTimer(context.Background(), mustJID(chat))
}

// A message into a one-to-one chat carries the timer last told there, and
// its timer isn't known before something tells it.
func TestSendTimerOfAOneToOneChatIsTheOneLastToldThere(t *testing.T) {
	a, ar := newTestArchiver(t)
	clock(a, t0+100)
	_, _, err := sendTimer(t, a, dana)
	if !errors.Is(err, ErrTimerUnknown) || !strings.Contains(err.Error(), "`wacli auth`") || !strings.Contains(err.Error(), "turn disappearing messages on or off") {
		t.Fatalf("never seen: %v", err)
	}
	// Messages without a timer tell nothing: business senders and other
	// clients leave it off in chats that have one.
	a.handle(live(dana, dana, "P0", false, t0-20, text("no timer on this one")))
	a.handle(history(waHistorySync.HistorySync_ON_DEMAND, dana, "Dana", web(dana, "H0", dana, false, t0-50, text("a backfill page"))))
	if _, _, err := sendTimer(t, a, dana); !errors.Is(err, ErrTimerUnknown) {
		t.Fatalf("a message without a timer made it known: %v", err)
	}

	week := &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("hi"), ContextInfo: &waE2E.ContextInfo{
		Expiration: proto.Uint32(7 * 24 * hour), EphemeralSettingTimestamp: proto.Int64(t0 - 1000),
	}}}
	a.handle(unwrapped(dana, dana, "M1", t0, week))
	if d, set, err := sendTimer(t, a, dana); err != nil || d != 7*24*time.Hour || set != t0-1000 {
		t.Fatalf("after a message with a timer: %v %d %v", d, set, err)
	}
	// Nothing but a notice turns it off again: not a plain message after it
	// (the reviewer's case), an older message arriving late, an edit, a
	// delete, a reaction, nor a sparse record in a later history chunk.
	a.handle(live(dana, dana, "M2", false, t0+5, text("plain conversation, no context info")))
	a.handle(liveFrom(dana, "15550000000:5@s.whatsapp.net", "M3", t0+6, text("sent from another linked device")))
	a.handle(unwrapped(dana, dana, "M0", t0-10, timed("an older one, a day's timer", 24*hour)))
	a.handle(live(dana, dana, "E1", false, t0+7, edit("M1", text("hi!"))))
	a.handle(live(dana, dana, "R1", false, t0+8, &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{Text: proto.String("👍")}}))
	for _, kind := range []waHistorySync.HistorySync_HistorySyncType{waHistorySync.HistorySync_RECENT, waHistorySync.HistorySync_FULL, waHistorySync.HistorySync_ON_DEMAND} {
		a.handle(history(kind, dana, "Dana", web(dana, "H9", dana, false, t0-999, text("old"))))
	}
	if d, _, err := sendTimer(t, a, dana); err != nil || d != 7*24*time.Hour {
		t.Fatalf("changed by something that tells nothing: %v %v", d, err)
	}
	b, _ := New(ar, a.wa, t.Logf) // known after a restart
	clock(b, t0+100)
	if d, set, err := sendTimer(t, b, dana); err != nil || d != 7*24*time.Hour || set != t0-1000 {
		t.Fatalf("after a restart: %v %d %v", d, set, err)
	}
	// The notice of a change, from either side: to another timer, and off.
	notice := func(secs uint32, at int64) *waE2E.Message {
		return &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
			Type: waE2E.ProtocolMessage_EPHEMERAL_SETTING.Enum(), EphemeralExpiration: proto.Uint32(secs), EphemeralSettingTimestamp: proto.Int64(at),
		}}
	}
	b.handle(live(dana, dana, "N1", false, t0+30, notice(24*hour, t0+30)))
	if d, set, err := sendTimer(t, b, dana); err != nil || d != 24*time.Hour || set != t0+30 {
		t.Fatalf("after a change notice: %v %d %v", d, set, err)
	}
	b.handle(live(dana, me, "N2", true, t0+40, notice(0, t0+40)))
	if d, _, err := sendTimer(t, b, dana); err != nil || d != 0 {
		t.Fatalf("after the notice turning it off: %v %v", d, err)
	}
	// A later history chunk carrying a timer set since is taken; one set
	// before what is known isn't.
	on := history(waHistorySync.HistorySync_RECENT, dana, "Dana")
	on.Data.Conversations[0].EphemeralExpiration = proto.Uint32(90 * 24 * hour)
	on.Data.Conversations[0].EphemeralSettingTimestamp = proto.Int64(t0 + 20)
	b.handle(on)
	if d, _, _ := sendTimer(t, b, dana); d != 0 {
		t.Fatalf("an older setting from history replaced a newer one: %v", d)
	}
	on.Data.Conversations[0].EphemeralSettingTimestamp = proto.Int64(t0 + 60)
	b.handle(on)
	if d, set, _ := sendTimer(t, b, dana); d != 90*24*time.Hour || set != t0+60 {
		t.Fatalf("a newer setting from history: %v %d", d, set)
	}
	if got := chatFile(t, ar, dana); strings.Count(got, "\r\n") != 7 {
		t.Errorf("a notice was written as a line: %q", got)
	}
}

// What wacli itself sent tells nothing about the chat's timer: it carries
// the timer as wacli knew it and this computer's time, which, set ahead,
// would outrank every change received afterwards.
func TestSentMessageDoesNotSetTheChatsTimer(t *testing.T) {
	a, _ := newTestArchiver(t)
	a.handle(unwrapped(dana, dana, "M1", t0, timed("the chat has a timer", hour))) // long before this computer's "now"
	a.RecordSent(context.Background(), mustJID(dana), "S1", wa.WithTimer(&waE2E.Message{Conversation: proto.String("sent")}, time.Hour, 0), nil)
	off := &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_EPHEMERAL_SETTING.Enum()}}
	a.handle(live(dana, dana, "N1", false, t0+50, off)) // by the server's time, before the send
	if d, _, err := sendTimer(t, a, dana); err != nil || d != 0 {
		t.Errorf("a received change was outranked by what wacli sent: %v %v", d, err)
	}
}

// Linking tells every chat's timer: the phone's record of each chat in the
// history it sends says how it stands.
func TestSendTimerIsKnownFromTheHistoryOfLinking(t *testing.T) {
	a, _ := newTestArchiver(t)
	clock(a, t0+100)
	h := history(waHistorySync.HistorySync_INITIAL_BOOTSTRAP, dana, "Dana", web(dana, "H1", dana, false, t0-3600, text("long ago, before the timer")))
	h.Data.Conversations[0].EphemeralExpiration = proto.Uint32(90 * 24 * hour)
	h.Data.Conversations[0].EphemeralSettingTimestamp = proto.Int64(t0 - 60)
	h.Data.Conversations = append(h.Data.Conversations, &waHistorySync.Conversation{ID: proto.String(kim)}) // no timer, no messages
	a.handle(h)
	if d, set, err := sendTimer(t, a, dana); err != nil || d != 90*24*time.Hour || set != t0-60 {
		t.Errorf("timer on: %v %d %v", d, set, err)
	}
	if d, _, err := sendTimer(t, a, kim); err != nil || d != 0 {
		t.Errorf("timer off: %v %v", d, err)
	}
	// Only that record says "off": the same from a later chunk tells nothing.
	c, _ := newTestArchiver(t)
	for _, kind := range []waHistorySync.HistorySync_HistorySyncType{waHistorySync.HistorySync_RECENT, waHistorySync.HistorySync_FULL, waHistorySync.HistorySync_ON_DEMAND} {
		c.handle(history(kind, kim, "Kim", web(kim, "H1", kim, false, t0, text("x"))))
	}
	if _, _, err := sendTimer(t, c, kim); !errors.Is(err, ErrTimerUnknown) {
		t.Errorf("a chunk that isn't the linking one said off: %v", err)
	}
}

// A group's timer is asked from WhatsApp for every send; no answer, no send.
func TestSendTimerOfAGroupIsAskedFresh(t *testing.T) {
	a, _ := newTestArchiver(t)
	asked := 0
	info := &types.GroupInfo{GroupEphemeral: types.GroupEphemeral{IsEphemeral: true, DisappearingTimer: 7 * 24 * hour}}
	var fail error
	a.groupInfo = func(_ context.Context, jid types.JID) (*types.GroupInfo, error) {
		asked++
		if jid.String() != group {
			t.Errorf("asked about %s", jid)
		}
		return info, fail
	}
	if d, _, err := sendTimer(t, a, group); err != nil || d != 7*24*time.Hour {
		t.Fatalf("got %v %v", d, err)
	}
	info = &types.GroupInfo{} // turned off since
	if d, _, err := sendTimer(t, a, group); err != nil || d != 0 || asked != 2 {
		t.Fatalf("got %v %v after %d questions", d, err, asked)
	}
	fail = wa.ErrNotConnected
	if _, _, err := sendTimer(t, a, group); err == nil || errors.Is(err, ErrTimerUnknown) {
		t.Fatalf("no answer: %v", err)
	}
}

// What wacli sends with the chat's timer is saved with its time and goes
// like any other disappearing message, its file too.
func TestSentMessageCarriesTheTimerAndGoesWhenItsTimeIsUp(t *testing.T) {
	a, ar := newTestArchiver(t)
	a.handle(unwrapped(dana, dana, "M1", time.Now().Unix()-5, timed("the chat has a timer", hour)))
	d, set, err := sendTimer(t, a, dana)
	if err != nil || d != time.Hour {
		t.Fatal(d, err)
	}
	ctx := context.Background()
	a.RecordSent(ctx, mustJID(dana), "S1", wa.WithTimer(&waE2E.Message{Conversation: proto.String("sent by wacli")}, d, set), nil)
	a.RecordSent(ctx, mustJID(dana), "S2", wa.WithTimer(&waE2E.Message{ImageMessage: downloadable("a photo")}, d, set), []byte("jpeg bytes"))
	a.RecordSent(ctx, mustJID(dana), "S3", wa.WithTimer(&waE2E.Message{Conversation: proto.String("unchanged without a timer")}, 0, 0), nil)
	saved := savedExpiries(t, ar)
	now := time.Now().Unix()
	for _, id := range []string{"S1", "S2"} {
		if at := saved[id].At; at < now+hour-5 || at > now+hour+5 {
			t.Errorf("%s goes at %d, sent at %d", id, at, now)
		}
	}
	if _, ok := saved["S3"]; ok || len(saved) != 3 {
		t.Errorf("times: %+v", saved)
	}
	if got := chatFile(t, ar, dana); !strings.Contains(got, "Alex: sent by wacli\r\n") || !strings.Contains(got, "Alex: a photo ‎<attached: ") {
		t.Fatalf("saved %q", got)
	}
	a.now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	a.expiry.saw(a.now())
	a.expire()
	if got := chatFile(t, ar, dana); strings.Count(got, "\r\n") != 1 || !strings.Contains(got, "unchanged without a timer") {
		t.Errorf("after an hour %q", got)
	}
	if got := chatFiles(t, ar, dana); got != "_chat.txt" {
		t.Errorf("files %q", got)
	}
}

func TestUnreadableTimersFileMeansNoTimerIsKnown(t *testing.T) {
	a, ar := newTestArchiver(t)
	a.handle(unwrapped(dana, dana, "M1", t0, timed("hi", hour)))
	if _, _, err := sendTimer(t, a, dana); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(a.timers.path, []byte("{broken"), 0o600)
	b, _ := New(ar, a.wa, t.Logf)
	if _, _, err := sendTimer(t, b, dana); !errors.Is(err, ErrTimerUnknown) {
		t.Errorf("guessed a timer: %v", err)
	}
}

// liveFrom is a live message of your own sent from the device given (":5"
// a linked one; none, the phone).
func liveFrom(chat, device, id string, ts int64, m *waE2E.Message) *events.Message {
	evt := live(chat, me, id, true, ts, m)
	evt.Info.Sender = mustJID(device)
	return evt
}

// A timer wacli knew goes stale when its change never arrives (offline
// longer than WhatsApp keeps notices). What the phone itself sends puts it
// right: the official app always sends with the chat's timer, so a message
// from it without one means "off". Nothing else without a timer does.
func TestOwnPhoneMessageBringsAStaleTimerBackInStep(t *testing.T) {
	a, _ := newTestArchiver(t)
	clock(a, t0+100)
	a.handle(unwrapped(dana, dana, "M1", t0, timed("the chat has a week's timer", 7*24*hour)))
	timer := func() time.Duration {
		t.Helper()
		d, _, err := sendTimer(t, a, dana)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	// Not from the other side, another linked device, wacli itself, or
	// history (which doesn't say which device sent).
	a.handle(live(dana, dana, "M2", false, t0+10, text("theirs, no timer")))
	a.handle(liveFrom(dana, "15550000000:5@s.whatsapp.net", "M3", t0+11, text("from a linked device, no timer")))
	a.RecordSent(context.Background(), mustJID(dana), "S1", text("sent by wacli, no timer"), nil)
	a.handle(history(waHistorySync.HistorySync_RECENT, dana, "Dana", web(dana, "H4", "", true, t0+12, text("mine, in history"))))
	if d := timer(); d != 7*24*time.Hour {
		t.Fatalf("turned off by something that tells nothing: %v", d)
	}
	// Nor by what isn't an ordinary message from the phone: an edit, a
	// delete, a reaction.
	a.handle(liveFrom(dana, me, "E1", t0+13, edit("M3", text("edited"))))
	a.handle(liveFrom(dana, me, "X1", t0+14, &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{Text: proto.String("👍")}}))
	if d := timer(); d != 7*24*time.Hour {
		t.Fatalf("turned off by an edit or a reaction: %v", d)
	}
	a.handle(liveFrom(dana, me, "M5", t0+20, text("from the phone, no timer")))
	if d := timer(); d != 0 {
		t.Fatalf("the phone's own message without a timer left it at %v", d)
	}
	// An older one from the phone arriving late doesn't undo a newer change.
	a.handle(unwrapped(dana, dana, "M6", t0+30, timed("a day's timer now", 24*hour)))
	a.handle(liveFrom(dana, me, "M7", t0+25, text("from the phone, before that")))
	if d := timer(); d != 24*time.Hour {
		t.Fatalf("an older message from the phone won: %v", d)
	}
	// And the phone's own message with a timer sets it.
	m := live(dana, me, "M8", true, t0+40, nil)
	m.RawMessage = timed("from the phone, 90 days", 90*24*hour)
	a.handle(m.UnwrapRaw())
	if d := timer(); d != 90*24*time.Hour {
		t.Fatalf("the phone's own timer not taken: %v", d)
	}
}

// Linking again tells how every chat stands then, also "off" with no time
// of setting, whatever was known from before.
func TestRelinkingCorrectsAStaleTimer(t *testing.T) {
	a, _ := newTestArchiver(t)
	clock(a, t0+100)
	a.handle(unwrapped(dana, dana, "M1", t0, timed("a week's timer", 7*24*hour)))
	a.handle(history(waHistorySync.HistorySync_INITIAL_BOOTSTRAP, dana, "Dana", web(dana, "H2", dana, false, t0+500, text("since then, no timer"))))
	if d, _, err := sendTimer(t, a, dana); err != nil || d != 0 {
		t.Errorf("after linking again: %v %v", d, err)
	}
}

// "Off" is read only from the kinds of message the phone's app certainly
// puts the chat's timer on; any kind carrying one says "on".
func TestOnlyCertainKindsFromThePhoneSayTheTimerIsOff(t *testing.T) {
	media := func() (*string, []byte) { return proto.String("/v/x"), make([]byte, 32) }
	path, key := media()
	uncertain := map[string]*waE2E.Message{
		"location": {LocationMessage: &waE2E.LocationMessage{DegreesLatitude: proto.Float64(1.5), DegreesLongitude: proto.Float64(2.5)}},
		"contact":  {ContactMessage: &waE2E.ContactMessage{DisplayName: proto.String("Kim Lee"), Vcard: proto.String("BEGIN:VCARD\nFN:Kim Lee\nEND:VCARD")}},
		"sticker":  {StickerMessage: &waE2E.StickerMessage{DirectPath: path, MediaKey: key}},
		"poll":     {PollCreationMessage: &waE2E.PollCreationMessage{Name: proto.String("Lunch?"), Options: []*waE2E.PollCreationMessage_Option{{OptionName: proto.String("Yes")}}}},
		"album":    {AlbumMessage: &waE2E.AlbumMessage{ExpectedImageCount: proto.Uint32(2)}},
		"gif":      {VideoMessage: &waE2E.VideoMessage{DirectPath: path, MediaKey: key, GifPlayback: proto.Bool(true)}},
		"unknown":  {EventMessage: &waE2E.EventMessage{Name: proto.String("party")}},
	}
	certain := map[string]*waE2E.Message{
		"text":          text("hi"),
		"extended text": {ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("https://example.com")}},
		"photo":         {ImageMessage: downloadable("")},
		"video":         {VideoMessage: &waE2E.VideoMessage{DirectPath: path, MediaKey: key}},
		"voice note":    {AudioMessage: &waE2E.AudioMessage{DirectPath: path, MediaKey: key, PTT: proto.Bool(true)}},
		"document":      {DocumentMessage: &waE2E.DocumentMessage{DirectPath: path, MediaKey: key, FileName: proto.String("a.pdf")}},
	}
	for name, m := range uncertain {
		a, _ := newTestArchiver(t)
		a.handle(unwrapped(dana, dana, "M1", t0, timed("a week's timer", 7*24*hour)))
		a.handle(liveFrom(dana, me, "M2", t0+10, m))
		if d, _, _ := sendTimer(t, a, dana); d != 7*24*time.Hour {
			t.Errorf("%s from the phone without a timer turned it off", name)
		}
	}
	for name, m := range certain {
		a, _ := newTestArchiver(t)
		a.handle(unwrapped(dana, dana, "M1", t0, timed("a week's timer", 7*24*hour)))
		a.handle(liveFrom(dana, me, "M2", t0+10, m))
		if d, _, err := sendTimer(t, a, dana); err != nil || d != 0 {
			t.Errorf("%s from the phone without a timer: still %v (%v)", name, d, err)
		}
	}
	// With a timer on it, any kind says so.
	a, _ := newTestArchiver(t)
	sticker := &waE2E.Message{StickerMessage: &waE2E.StickerMessage{DirectPath: path, MediaKey: key, ContextInfo: &waE2E.ContextInfo{Expiration: proto.Uint32(24 * hour)}}}
	a.handle(liveFrom(dana, me, "M1", time.Now().Unix()-5, sticker))
	if d, _, err := sendTimer(t, a, dana); err != nil || d != 24*time.Hour {
		t.Errorf("a sticker with a timer: %v %v", d, err)
	}
}
