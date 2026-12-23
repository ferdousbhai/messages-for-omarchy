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

	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/internal/archiver"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/wa"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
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

func TestSendWithQuotedReplyAndTimer(t *testing.T) {
	q := &wa.Quote{
		ID:          "ORIG-PDF",
		Participant: types.NewJID("14372647489", types.DefaultUserServer),
		Message: &waE2E.Message{DocumentMessage: &waE2E.DocumentMessage{
			FileName: proto.String("NIB.pdf"),
			Title:    proto.String("NIB.pdf"),
			Mimetype: proto.String("application/pdf"),
		}},
	}

	// Text reply with disappearing timer: quote + timer both live in ContextInfo.
	f := &fakeSend{}
	via := f.via(24*time.Hour, 1700000000, nil)
	via.quote = func(to types.JID, id string) (*wa.Quote, error) {
		f.did = append(f.did, "quote:"+id)
		return q, nil
	}
	res, err := sendMessage(context.Background(), via, request{To: sendTo, Text: "Right above", ReplyTo: "ORIG-PDF"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if m := res.(map[string]any); m["id"] != types.MessageID("SENT1") || m["reply_to"] != "ORIG-PDF" {
		t.Fatalf("result %v", m)
	}
	if got := strings.Join(f.did, " "); got != "ready resolve quote:ORIG-PDF timer send record:SENT1" {
		t.Fatalf("did %q", got)
	}
	ext := f.sent.GetExtendedTextMessage()
	ci := ext.GetContextInfo()
	if ext.GetText() != "Right above" ||
		ci.GetStanzaID() != "ORIG-PDF" ||
		ci.GetParticipant() != "14372647489@s.whatsapp.net" ||
		ci.GetQuotedMessage().GetDocumentMessage().GetFileName() != "NIB.pdf" ||
		ci.GetExpiration() != 24*3600 {
		t.Fatalf("sent %v", f.sent)
	}

	// File reply: quote validated before upload, attached to DocumentMessage.
	path := filepath.Join(t.TempDir(), "reply.pdf")
	if err := os.WriteFile(path, []byte("%PDF-1.4"), 0o600); err != nil {
		t.Fatal(err)
	}
	f = &fakeSend{}
	via = f.via(0, 0, nil)
	via.quote = func(_ types.JID, id string) (*wa.Quote, error) {
		f.did = append(f.did, "quote:"+id)
		return q, nil
	}
	if _, err := sendMessage(context.Background(), via, request{To: sendTo, File: path, Caption: "Attached", ReplyTo: "ORIG-PDF"}, true); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.did, " "); got != "ready resolve quote:ORIG-PDF timer upload send record:SENT1" {
		t.Fatalf("file did %q", got)
	}
	if ci := f.sent.GetDocumentMessage().GetContextInfo(); ci.GetStanzaID() != "ORIG-PDF" {
		t.Fatalf("doc context info %v", ci)
	}

	// Invalid quote aborts before timer or upload.
	f = &fakeSend{}
	via = f.via(0, 0, nil)
	via.quote = func(_ types.JID, id string) (*wa.Quote, error) {
		f.did = append(f.did, "quote:"+id)
		return nil, out.NotFound(errors.New("no such message"))
	}
	if _, err := sendMessage(context.Background(), via, request{To: sendTo, File: path, ReplyTo: "MISSING"}, true); out.ExitCode(err) != out.ExitNotFound {
		t.Fatalf("expected not_found, got %v", err)
	}
	if got := strings.Join(f.did, " "); got != "ready resolve quote:MISSING" {
		t.Fatalf("aborted did %q", got)
	}
}

func TestQuoteForArchiveEntries(t *testing.T) {
	ar, err := archive.Open(archive.Options{Root: t.TempDir(), Location: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	at := func(s int64) time.Time { return time.Unix(1700000000+s, 0).UTC() }
	dmJID := types.NewJID("6281236416399", types.DefaultUserServer)
	dm, _, err := ar.EnsureChat(dmJID.String(), "Yura", "dm", "")
	if err != nil {
		t.Fatal(err)
	}
	lines := []archive.Line{
		{Row: archive.Row{ID: "PDF1", TS: at(1).Unix(), FromMe: true, Sender: "14372647489@s.whatsapp.net"},
			Entry: archive.Entry{Time: at(1), Sender: "Ferdous", Text: "Latest NIB", Attachment: "00000439-2026-06-22 - NIB Amendment 2.pdf"}},
		{Row: archive.Row{ID: "IMG1", TS: at(2).Unix(), Sender: dmJID.String()},
			Entry: archive.Entry{Time: at(2), Sender: "Yura", Text: "Photo", Attachment: "00000440-PHOTO-2026-12-23-18-57-56.jpg"}},
		{Row: archive.Row{ID: "TXT1", TS: at(3).Unix()},
			Entry: archive.Entry{Time: at(3), Sender: "Yura", Text: "Hello"}},
		{Row: archive.Row{ID: "DEL1", TS: at(4).Unix(), Sender: dmJID.String()},
			Entry: archive.Entry{Time: at(4), Sender: "Yura", Deleted: archive.DeletedByThem}},
		{Row: archive.Row{ID: "SYS1", TS: at(5).Unix()},
			Entry: archive.Entry{Time: at(5), Sender: "Yura", System: true, Text: "Encrypted"}},
	}
	for _, l := range lines {
		if _, err := dm.Insert(l.Row, func(int) archive.Entry { return l.Entry }); err != nil {
			t.Fatal(err)
		}
	}

	// Own PDF message: strips 8-digit prefix and preserves caption + PDF mimetype + own participant.
	q, err := quoteFor(ar, dmJID, "PDF1", "14372647489@s.whatsapp.net", "")
	if err != nil {
		t.Fatal(err)
	}
	doc := q.Message.GetDocumentMessage()
	if q.ID != "PDF1" || q.Participant.String() != "14372647489@s.whatsapp.net" ||
		doc.GetFileName() != "2026-06-22 - NIB Amendment 2.pdf" ||
		doc.GetCaption() != "Latest NIB" ||
		doc.GetMimetype() != "application/pdf" {
		t.Fatalf("pdf quote: %+v", q)
	}

	// Image message.
	q, err = quoteFor(ar, dmJID, "IMG1", "14372647489@s.whatsapp.net", "")
	if err != nil {
		t.Fatal(err)
	}
	if q.Message.GetImageMessage().GetCaption() != "Photo" || q.Participant.String() != dmJID.String() {
		t.Fatalf("img quote: %+v", q)
	}

	// DM message with missing sender falls back to chat JID.
	q, err = quoteFor(ar, dmJID, "TXT1", "14372647489@s.whatsapp.net", "")
	if err != nil {
		t.Fatal(err)
	}
	if q.Message.GetConversation() != "Hello" || q.Participant.String() != dmJID.String() {
		t.Fatalf("txt quote: %+v", q)
	}

	// Deleted, system, and missing messages are refused.
	if _, err := quoteFor(ar, dmJID, "DEL1", "14372647489@s.whatsapp.net", ""); out.Describe(err).Code != "usage" {
		t.Fatalf("deleted: %v", err)
	}
	if _, err := quoteFor(ar, dmJID, "SYS1", "14372647489@s.whatsapp.net", ""); out.Describe(err).Code != "usage" {
		t.Fatalf("system: %v", err)
	}
	if _, err := quoteFor(ar, dmJID, "NOPE", "14372647489@s.whatsapp.net", ""); out.ExitCode(err) != out.ExitNotFound {
		t.Fatalf("missing: %v", err)
	}

	// Group message without saved sender JID is refused (WhatsApp requires participant).
	grpJID := types.NewJID("120363000000000009", types.GroupServer)
	grp, _, err := ar.EnsureChat(grpJID.String(), "Book club", "group", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := grp.Insert(archive.Row{ID: "G1", TS: at(10).Unix()}, func(int) archive.Entry {
		return archive.Entry{Time: at(10), Sender: "Maya", Text: "hi"}
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := quoteFor(ar, grpJID, "G1", "14372647489@s.whatsapp.net", ""); err == nil || !strings.Contains(err.Error(), "group") {
		t.Fatalf("group without sender: %v", err)
	}
}
