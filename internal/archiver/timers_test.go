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
	"google.golang.org/protobuf/proto"
)

const kim = "6283333333333@s.whatsapp.net"

func sendTimer(t *testing.T, a *Archiver, chat string) (time.Duration, int64, error) {
	t.Helper()
	return a.SendTimer(context.Background(), mustJID(chat))
}

// A message into a one-to-one chat carries the timer last seen there, and
// isn't sent while none was seen.
func TestSendTimerOfAOneToOneChatIsTheOneLastSeenThere(t *testing.T) {
	a, ar := newTestArchiver(t)
	clock(a, t0+100)
	_, _, err := sendTimer(t, a, dana)
	if !errors.Is(err, ErrTimerUnknown) || !strings.Contains(err.Error(), "not sent") || !strings.Contains(err.Error(), "any message in the chat") {
		t.Fatalf("never seen: %v", err)
	}
	// A chat saved by an earlier wacli is no better known.
	a.handle(history(waHistorySync.HistorySync_ON_DEMAND, kim, "Kim", web(kim, "H0", kim, false, t0-50, text("a backfill page"))))
	a.timers.chats = map[string]*chatTimer{}
	if _, _, err := sendTimer(t, a, kim); !errors.Is(err, ErrTimerUnknown) {
		t.Fatalf("saved, timer never seen: %v", err)
	}

	week := &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("hi"), ContextInfo: &waE2E.ContextInfo{
		Expiration: proto.Uint32(7 * 24 * hour), EphemeralSettingTimestamp: proto.Int64(t0 - 1000),
	}}}
	a.handle(unwrapped(dana, dana, "M1", t0, week))
	if d, set, err := sendTimer(t, a, dana); err != nil || d != 7*24*time.Hour || set != t0-1000 {
		t.Fatalf("after a message with a timer: %v %d %v", d, set, err)
	}
	// An older message arriving late (a backlog, history) doesn't change it;
	// nor do an edit, a delete or a reaction.
	a.handle(live(dana, dana, "M0", false, t0-10, text("before the timer")))
	a.handle(live(dana, dana, "E1", false, t0+5, edit("M1", text("hi!"))))
	a.handle(live(dana, dana, "R1", false, t0+6, &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{Text: proto.String("👍")}}))
	if d, _, _ := sendTimer(t, a, dana); d != 7*24*time.Hour {
		t.Fatalf("changed by something that tells nothing: %v", d)
	}
	b, _ := New(ar, a.wa, t.Logf) // known after a restart
	clock(b, t0+100)
	if d, set, err := sendTimer(t, b, dana); err != nil || d != 7*24*time.Hour || set != t0-1000 {
		t.Fatalf("after a restart: %v %d %v", d, set, err)
	}
	// A newer message without one: turned off.
	b.handle(live(dana, me, "M2", true, t0+20, text("sent from the phone, no timer")))
	if d, _, err := sendTimer(t, b, dana); err != nil || d != 0 {
		t.Fatalf("after a message without a timer: %v %v", d, err)
	}
	// The notice of a change, from either side.
	notice := &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
		Type: waE2E.ProtocolMessage_EPHEMERAL_SETTING.Enum(), EphemeralExpiration: proto.Uint32(24 * hour), EphemeralSettingTimestamp: proto.Int64(t0 + 30),
	}}
	b.handle(live(dana, dana, "N1", false, t0+30, notice))
	if d, set, err := sendTimer(t, b, dana); err != nil || d != 24*time.Hour || set != t0+30 {
		t.Fatalf("after a change notice: %v %d %v", d, set, err)
	}
	if got := chatFile(t, ar, dana); strings.Count(got, "\r\n") != 3 {
		t.Errorf("a notice was written as a line: %q", got)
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
	if _, _, err := sendTimer(t, a, group); err == nil || !strings.Contains(err.Error(), "not sent") {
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
	a.handle(live(dana, dana, "M1", false, t0, text("hi")))
	if _, _, err := sendTimer(t, a, dana); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(a.timers.path, []byte("{broken"), 0o600)
	b, _ := New(ar, a.wa, t.Logf)
	if _, _, err := sendTimer(t, b, dana); !errors.Is(err, ErrTimerUnknown) {
		t.Errorf("guessed a timer: %v", err)
	}
}
