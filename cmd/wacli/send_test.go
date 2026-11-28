package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archiver"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
)

// fakeSend records what a send did, in order.
type fakeSend struct {
	did      []string
	sent     *waE2E.Message
	recorded *waE2E.Message
	file     []byte
}

func (f *fakeSend) via(timer time.Duration, setAt int64, timerErr error) sendVia {
	return sendVia{
		ready: func(context.Context) error { f.did = append(f.did, "ready"); return nil },
		resolve: func(to string) (types.JID, error) {
			f.did = append(f.did, "resolve")
			return types.ParseJID(to)
		},
		timer: func(context.Context, types.JID) (time.Duration, int64, error) {
			f.did = append(f.did, "timer")
			return timer, setAt, timerErr
		},
		upload: func(_ context.Context, data []byte, _ whatsmeow.MediaType) (whatsmeow.UploadResponse, error) {
			f.did = append(f.did, "upload")
			return whatsmeow.UploadResponse{URL: "https://example.invalid/f", DirectPath: "/v/f"}, nil
		},
		send: func(_ context.Context, _ types.JID, msg *waE2E.Message) (types.MessageID, error) {
			f.did, f.sent = append(f.did, "send"), msg
			return "SENT1", nil
		},
		record: func(_ context.Context, _ types.JID, id types.MessageID, msg *waE2E.Message, data []byte) {
			f.did, f.recorded, f.file = append(f.did, "record:"+string(id)), msg, data
		},
	}
}

const sendTo = "6281111111111@s.whatsapp.net"

func unknownTimer() error {
	return fmt.Errorf("%w. It learns this when…", archiver.ErrTimerUnknown)
}

func TestSendCarriesTheChatsTimerAndRecordsWhatWasSent(t *testing.T) {
	f := &fakeSend{}
	res, err := sendMessage(context.Background(), f.via(7*24*time.Hour, 1700000000, nil), request{To: sendTo, Text: "hello"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if m := res.(map[string]any); m["id"] != types.MessageID("SENT1") || m["chat"] != sendTo || m["warning"] != nil {
		t.Errorf("result %v", m)
	}
	if got := strings.Join(f.did, " "); got != "ready resolve timer send record:SENT1" {
		t.Errorf("did %q", got)
	}
	ctx := f.sent.GetExtendedTextMessage().GetContextInfo()
	if f.sent.GetExtendedTextMessage().GetText() != "hello" || ctx.GetExpiration() != 7*24*3600 || ctx.GetEphemeralSettingTimestamp() != 1700000000 {
		t.Errorf("sent %v", f.sent)
	}
	if f.recorded != f.sent {
		t.Error("what was recorded isn't what was sent, so the folder wouldn't know its timer")
	}

	// No timer in the chat: the plain message, as before.
	f = &fakeSend{}
	if _, err := sendMessage(context.Background(), f.via(0, 0, nil), request{To: sendTo, Text: "hello"}, true); err != nil {
		t.Fatal(err)
	}
	if f.sent.GetConversation() != "hello" || f.sent.ExtendedTextMessage != nil {
		t.Errorf("sent %v", f.sent)
	}

	// A file: nothing is uploaded before the timer is known, and it carries it.
	path := filepath.Join(t.TempDir(), "notes.pdf")
	os.WriteFile(path, []byte("%PDF-1.4 notes"), 0o600)
	f = &fakeSend{}
	if _, err := sendMessage(context.Background(), f.via(24*time.Hour, 0, nil), request{To: sendTo, File: path, Caption: "the notes"}, true); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.did, " "); got != "ready resolve timer upload send record:SENT1" {
		t.Errorf("did %q", got)
	}
	if d := f.sent.GetDocumentMessage(); d.GetContextInfo().GetExpiration() != 24*3600 || d.GetCaption() != "the notes" || string(f.file) != "%PDF-1.4 notes" {
		t.Errorf("sent %v, file %q", f.sent, f.file)
	}
}

// The one-to-one rule is one branch and one constant: refuse, or send
// without a timer and say so.
func TestSendIntoAChatWhoseTimerIsUnknown(t *testing.T) {
	path := filepath.Join(t.TempDir(), "photo.jpg")
	os.WriteFile(path, []byte("\xff\xd8\xff jpeg"), 0o600)
	for _, r := range []request{{To: sendTo, Text: "hello"}, {To: sendTo, File: path}} {
		// Refusing (the rule in force): nothing uploaded, sent or recorded.
		f := &fakeSend{}
		res, err := sendMessage(context.Background(), f.via(0, 0, unknownTimer()), r, true)
		if res != nil || !errors.Is(err, archiver.ErrTimerUnknown) || !strings.HasPrefix(err.Error(), "not sent: wacli doesn't know yet whether disappearing messages are turned on in this chat") {
			t.Errorf("refusing: %v, %v", res, err)
		}
		if got := strings.Join(f.did, " "); got != "ready resolve timer" {
			t.Errorf("refusing did %q", got)
		}
		// Proceeding: sent without a timer, with a warning in the result.
		f = &fakeSend{}
		res, err = sendMessage(context.Background(), f.via(0, 0, unknownTimer()), r, false)
		if err != nil {
			t.Fatal(err)
		}
		m := res.(map[string]any)
		if w, _ := m["warning"].(string); !strings.HasPrefix(w, "sent without a disappearing-messages timer: wacli doesn't know yet") || m["id"] != types.MessageID("SENT1") {
			t.Errorf("proceeding: %v", m)
		}
		if f.sent == nil || f.recorded != f.sent || f.sent.GetExtendedTextMessage() != nil || f.sent.GetImageMessage().GetContextInfo() != nil {
			t.Errorf("proceeding sent %v", f.sent)
		}
	}
	if refuseUnknownTimer {
		t.Error("the rule in force is to send with a warning (see refuseUnknownTimer for why); changing it means updating docs/commands.md, docs/whatsapp.md and the skill with it")
	}
	// Any other failure to learn the timer (a group WhatsApp didn't answer
	// about) stops the send whatever the rule.
	for _, refuse := range []bool{true, false} {
		f := &fakeSend{}
		_, err := sendMessage(context.Background(), f.via(0, 0, errors.New("WhatsApp didn't tell")), request{To: sendTo, Text: "x"}, refuse)
		if err == nil || !strings.HasPrefix(err.Error(), "not sent: ") || len(f.did) != 3 {
			t.Errorf("refuse=%v: %v after %v", refuse, err, f.did)
		}
	}
}
