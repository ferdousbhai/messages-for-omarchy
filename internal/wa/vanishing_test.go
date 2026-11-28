package wa

import (
	"reflect"
	"testing"
	"time"

	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
)

func wrap(m *waProto.Message) *waE2E.FutureProofMessage {
	return &waE2E.FutureProofMessage{Message: m}
}

// both parses m as a live message would arrive (whatsmeow unwraps the
// envelopes itself and says so) and as history carries it (still wrapped).
func both(m *waProto.Message) []ParsedMessage {
	evt := liveEvent(nil)
	evt.RawMessage = m
	evt.UnwrapRaw()
	return []ParsedMessage{
		ParseLiveMessage(evt),
		ParseLiveMessage(liveEvent(m)), // an envelope whatsmeow left in place
		ParseHistoryMessage("15555550123@s.whatsapp.net", &waProto.WebMessageInfo{Message: m}),
	}
}

// Nothing of a view-once message is parsed but its kind: no caption, no
// text, and none of the keys a download needs.
func TestViewOnceKeepsOnlyItsKind(t *testing.T) {
	key := []byte{1, 2, 3}
	image := func(once bool) *waProto.Message {
		return &waProto.Message{ImageMessage: &waE2E.ImageMessage{
			Caption: proto.String("for your eyes"), DirectPath: proto.String("/v/x"), MediaKey: key,
			FileSHA256: key, FileEncSHA256: key, FileLength: proto.Uint64(9), ViewOnce: proto.Bool(once),
		}}
	}
	video := &waProto.Message{VideoMessage: &waE2E.VideoMessage{Caption: proto.String("clip"), DirectPath: proto.String("/v/y"), MediaKey: key}}
	voice := &waProto.Message{AudioMessage: &waE2E.AudioMessage{DirectPath: proto.String("/v/z"), MediaKey: key, PTT: proto.Bool(true)}}
	for _, tc := range []struct {
		name string
		m    *waProto.Message
		kind string
	}{
		{"v1 photo", &waProto.Message{ViewOnceMessage: wrap(image(false))}, "image"},
		{"v2 photo", &waProto.Message{ViewOnceMessageV2: wrap(image(false))}, "image"},
		{"v2 extension photo", &waProto.Message{ViewOnceMessageV2Extension: wrap(image(false))}, "image"},
		{"v1 video", &waProto.Message{ViewOnceMessage: wrap(video)}, "video"},
		{"v2 video", &waProto.Message{ViewOnceMessageV2: wrap(video)}, "video"},
		{"v2 extension voice note", &waProto.Message{ViewOnceMessageV2Extension: wrap(voice)}, "audio"},
		{"flag only", image(true), "image"},
		{"in a disappearing chat", &waProto.Message{EphemeralMessage: wrap(&waProto.Message{ViewOnceMessageV2: wrap(image(false))})}, "image"},
		{"inside an edit", &waProto.Message{EditedMessage: wrap(&waProto.Message{ViewOnceMessageV2: wrap(image(false))})}, "image"},
		{"inside another wrapper", &waProto.Message{AssociatedChildMessage: wrap(&waProto.Message{ViewOnceMessage: wrap(video)})}, "video"},
	} {
		for i, pm := range both(tc.m) {
			if !pm.ViewOnce || pm.Media == nil || !reflect.DeepEqual(*pm.Media, Media{Type: tc.kind}) || pm.Text != "" {
				t.Errorf("%s (%d): viewOnce=%v text=%q media=%+v", tc.name, i, pm.ViewOnce, pm.Text, pm.Media)
			}
		}
	}
	// An edit naming a message, carrying view-once content.
	edit := &waProto.Message{ProtocolMessage: &waE2E.ProtocolMessage{
		Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(), Key: &waCommon.MessageKey{ID: proto.String("T")},
		EditedMessage: &waProto.Message{ViewOnceMessageV2: wrap(image(false))},
	}}
	if pm := ParseLiveMessage(liveEvent(edit)); !pm.ViewOnce || pm.ID != "T" || pm.Media.DirectPath != "" || pm.Text != "" {
		t.Errorf("protocol edit: %+v", pm)
	}
	// View-once text: an empty message.
	note := &waProto.Message{ViewOnceMessageV2: wrap(&waProto.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("read once")}})}
	for i, pm := range both(note) {
		if !pm.ViewOnce || pm.Text != "" || pm.HasContent() {
			t.Errorf("text (%d): %+v", i, pm)
		}
	}
	// And an ordinary photo is untouched.
	if pm := ParseLiveMessage(liveEvent(image(false))); pm.ViewOnce || pm.Media.DirectPath != "/v/x" || pm.Text != "for your eyes" {
		t.Errorf("ordinary photo: %+v %+v", pm, pm.Media)
	}
}

func TestDisappearingTimerIsReadFromEveryKindOfMessage(t *testing.T) {
	week := &waE2E.ContextInfo{Expiration: proto.Uint32(7 * 24 * 3600), EphemeralSettingTimestamp: proto.Int64(1700000000)}
	for _, tc := range []struct {
		name string
		m    *waProto.Message
		want time.Duration
	}{
		{"text", &waProto.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("hi"), ContextInfo: week}}, 7 * 24 * time.Hour},
		{"photo", &waProto.Message{ImageMessage: &waE2E.ImageMessage{ContextInfo: week}}, 7 * 24 * time.Hour},
		{"voice note", &waProto.Message{AudioMessage: &waE2E.AudioMessage{ContextInfo: week}}, 7 * 24 * time.Hour},
		{"document", &waProto.Message{DocumentMessage: &waE2E.DocumentMessage{ContextInfo: week}}, 7 * 24 * time.Hour},
		{"sticker", &waProto.Message{StickerMessage: &waE2E.StickerMessage{ContextInfo: week}}, 7 * 24 * time.Hour},
		{"a kind wacli can't show", &waProto.Message{EventMessage: &waE2E.EventMessage{ContextInfo: week}}, 7 * 24 * time.Hour},
		{"in its envelope", &waProto.Message{EphemeralMessage: wrap(&waProto.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("hi"), ContextInfo: week}})}, 7 * 24 * time.Hour},
		{"envelope without a timer", &waProto.Message{EphemeralMessage: wrap(&waProto.Message{Conversation: proto.String("hi")})}, LongestTimer},
		{"context without a timer", &waProto.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("hi"), ContextInfo: &waE2E.ContextInfo{}}}, 0},
		{"ordinary", &waProto.Message{Conversation: proto.String("hi")}, 0},
	} {
		for i, pm := range both(tc.m) {
			if pm.Timer != tc.want || pm.Kept {
				t.Errorf("%s (%d): timer %v, want %v", tc.name, i, pm.Timer, tc.want)
			}
		}
	}
	// History also tells the timer beside the message, and whether it was kept.
	hist := &waProto.WebMessageInfo{
		Message:           &waProto.Message{Conversation: proto.String("hi")},
		EphemeralDuration: proto.Uint32(86400),
		KeepInChat:        &waProto.KeepInChat{KeepType: waE2E.KeepType_KEEP_FOR_ALL.Enum()},
	}
	if pm := ParseHistoryMessage("15555550123@s.whatsapp.net", hist); pm.Timer != 24*time.Hour || !pm.Kept {
		t.Errorf("history: timer %v kept %v", pm.Timer, pm.Kept)
	}
}

func TestKeepInChatNamesItsMessage(t *testing.T) {
	keep := func(kind waE2E.KeepType) *waProto.Message {
		return &waProto.Message{KeepInChatMessage: &waE2E.KeepInChatMessage{Key: &waCommon.MessageKey{ID: proto.String("T")}, KeepType: kind.Enum()}}
	}
	if pm := ParseLiveMessage(liveEvent(keep(waE2E.KeepType_KEEP_FOR_ALL))); pm.KeepID != "T" || !pm.Keep {
		t.Errorf("keep: %+v", pm)
	}
	if pm := ParseLiveMessage(liveEvent(keep(waE2E.KeepType_UNDO_KEEP_FOR_ALL))); pm.KeepID != "T" || pm.Keep {
		t.Errorf("undo: %+v", pm)
	}
	if pm := ParseLiveMessage(liveEvent(keep(waE2E.KeepType_UNKNOWN_KEEP_TYPE))); pm.KeepID != "" {
		t.Errorf("unknown: %+v", pm)
	}
}

func TestWithTimerPutsTheChatsTimerOnWhatIsSent(t *testing.T) {
	const week = 7 * 24 * time.Hour
	for _, tc := range []struct {
		name string
		m    *waProto.Message
	}{
		{"text", &waProto.Message{Conversation: proto.String("hi")}},
		{"image", &waProto.Message{ImageMessage: &waE2E.ImageMessage{Caption: proto.String("hi")}}},
		{"video", &waProto.Message{VideoMessage: &waE2E.VideoMessage{Caption: proto.String("hi")}}},
		{"audio", &waProto.Message{AudioMessage: &waE2E.AudioMessage{DirectPath: proto.String("/v/a")}}},
		{"document", &waProto.Message{DocumentMessage: &waE2E.DocumentMessage{Caption: proto.String("hi"), FileName: proto.String("a.pdf")}}},
	} {
		before := ParseLiveMessage(liveEvent(proto.Clone(tc.m).(*waProto.Message)))
		if same := WithTimer(proto.Clone(tc.m).(*waProto.Message), 0, 0); !proto.Equal(same, tc.m) {
			t.Errorf("%s: changed without a timer: %v", tc.name, same)
		}
		sent := WithTimer(tc.m, week, 1700000000)
		pm := ParseLiveMessage(liveEvent(sent))
		if pm.Timer != week || pm.TimerSetAt != 1700000000 {
			t.Errorf("%s: timer %v set at %d", tc.name, pm.Timer, pm.TimerSetAt)
		}
		if pm.Text != before.Text || (pm.Media == nil) != (before.Media == nil) || pm.UnhandledPayload != "" {
			t.Errorf("%s: content changed: %+v", tc.name, pm)
		}
	}
	// The time it was set is left out when not known.
	sent := WithTimer(&waProto.Message{Conversation: proto.String("hi")}, week, 0)
	if ctx := sent.GetExtendedTextMessage().GetContextInfo(); ctx.GetExpiration() != 7*24*3600 || ctx.EphemeralSettingTimestamp != nil {
		t.Errorf("context %v", ctx)
	}
}

func TestTimerChangeNoticeAndWhatIsExemptFromTimers(t *testing.T) {
	notice := &waProto.Message{ProtocolMessage: &waE2E.ProtocolMessage{
		Type: waE2E.ProtocolMessage_EPHEMERAL_SETTING.Enum(), EphemeralExpiration: proto.Uint32(86400), EphemeralSettingTimestamp: proto.Int64(1700000000),
	}}
	if pm := ParseLiveMessage(liveEvent(notice)); pm.ChatTimer == nil || *pm.ChatTimer != 24*time.Hour || pm.TimerSetAt != 1700000000 || pm.HasContent() {
		t.Errorf("notice: %+v", pm)
	}
	off := &waProto.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_EPHEMERAL_SETTING.Enum()}}
	if pm := ParseLiveMessage(liveEvent(off)); pm.ChatTimer == nil || *pm.ChatTimer != 0 {
		t.Errorf("turned off: %+v", pm)
	}
	timer := &waE2E.ContextInfo{Expiration: proto.Uint32(86400)}
	for name, m := range map[string]*waProto.Message{
		"order":   {OrderMessage: &waE2E.OrderMessage{ContextInfo: timer}},
		"invoice": {InvoiceMessage: &waE2E.InvoiceMessage{Note: proto.String("x")}},
		"payment": {SendPaymentMessage: &waE2E.SendPaymentMessage{NoteMessage: &waProto.Message{Conversation: proto.String("x")}}},
	} {
		for i, pm := range both(&waProto.Message{EphemeralMessage: wrap(m)}) {
			if !pm.TimerExempt || pm.Timer != 0 {
				t.Errorf("%s (%d): exempt=%v timer=%v", name, i, pm.TimerExempt, pm.Timer)
			}
		}
	}
	if pm := ParseLiveMessage(liveEvent(&waProto.Message{Conversation: proto.String("hi")})); pm.TimerExempt || pm.ChatTimer != nil {
		t.Errorf("ordinary: %+v", pm)
	}
}

// History's own account of when the phone removes a message, in seconds
// or milliseconds.
func TestHistoryTellsWhenThePhoneRemovesAMessage(t *testing.T) {
	msg := &waProto.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("hi"), ContextInfo: &waE2E.ContextInfo{Expiration: proto.Uint32(3600)}}}
	parse := func(start, end uint64) time.Time {
		h := &waProto.WebMessageInfo{Message: msg, MessageTimestamp: proto.Uint64(1700000000)}
		if start != 0 {
			h.EphemeralStartTimestamp = proto.Uint64(start)
		}
		if end != 0 {
			h.EphemeralExpirationTimestamp = proto.Uint64(end)
		}
		return ParseHistoryMessage("15555550123@s.whatsapp.net", h).Expires
	}
	at := func(s int64) time.Time { return time.Unix(s, 0).UTC() }
	for _, tc := range []struct {
		name       string
		start, end uint64
		want       time.Time
	}{
		{"neither", 0, 0, time.Time{}},
		{"start, seconds", 1700000600, 0, at(1700000600 + 3600)},
		{"start, milliseconds", 1700000600000, 0, at(1700000600 + 3600)},
		{"expiration, seconds", 0, 1700009000, at(1700009000)},
		{"expiration, milliseconds", 0, 1700009000000, at(1700009000)},
		{"both: the later", 1700000600, 1700009000, at(1700009000)},
		{"both: the later (start)", 1700008000, 1700009000, at(1700008000 + 3600)},
	} {
		if got := parse(tc.start, tc.end); !got.Equal(tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}
