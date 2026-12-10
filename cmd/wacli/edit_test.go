package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/wa"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
)

func insertEditMsg(t *testing.T, c *archive.Chat, id string, ts time.Time, fromMe bool, e archive.Entry) {
	t.Helper()
	e.Time = ts
	if e.Sender == "" {
		e.Sender = "Me"
	}
	if _, err := c.Insert(archive.Row{ID: id, TS: ts.Unix(), FromMe: fromMe}, func(int) archive.Entry { return e }); err != nil {
		t.Fatalf("insert %s: %v", id, err)
	}
}

func TestEditableRefusesInvalidMessages(t *testing.T) {
	ar, err := archive.Open(archive.Options{Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	c, _, err := ar.EnsureChat(sendTo, "Maya", "dm", "")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1700001000, 0)
	insertEditMsg(t, c, "MINE", now.Add(-2*time.Minute), true, archive.Entry{Text: "hello"})
	insertEditMsg(t, c, "EDITED", now.Add(-2*time.Minute), true, archive.Entry{Text: "hello again", Edited: true})
	insertEditMsg(t, c, "THEIRS", now.Add(-2*time.Minute), false, archive.Entry{Sender: "Maya", Text: "hi"})
	insertEditMsg(t, c, "DEL", now.Add(-2*time.Minute), true, archive.Entry{Deleted: archive.DeletedByMe})
	insertEditMsg(t, c, "SYS", now.Add(-2*time.Minute), true, archive.Entry{System: true, Text: "notice"})
	insertEditMsg(t, c, "ATT", now.Add(-2*time.Minute), true, archive.Entry{Attachment: "00000001-PHOTO.jpg", Text: "cap"})
	insertEditMsg(t, c, "OMIT", now.Add(-2*time.Minute), true, archive.Entry{Omitted: "image omitted"})
	insertEditMsg(t, c, "DOC", now.Add(-2*time.Minute), true, archive.Entry{Attachment: "00000002-notes.pdf", DocLabel: "notes.pdf"})
	insertEditMsg(t, c, "OLD", now.Add(-wa.EditWindow-time.Minute), true, archive.Entry{Text: "too old"})

	for _, id := range []string{"MINE", " MINE ", "EDITED"} {
		if err := editable(c, id, now); err != nil {
			t.Errorf("%q should be editable: %v", id, err)
		}
	}
	if err := editable(c, "", now); out.ExitCode(err) != out.ExitNotFound {
		t.Errorf("empty id: %v", err)
	}
	if err := editable(c, "MISSING", now); out.ExitCode(err) != out.ExitNotFound {
		t.Errorf("missing id: %v", err)
	}
	for _, tc := range []struct {
		id, want string
	}{
		{"THEIRS", "only your own"},
		{"DEL", "deleted"},
		{"SYS", "not a message"},
		{"ATT", "has a file"},
		{"OMIT", "has a file"},
		{"DOC", "has a file"},
		{"OLD", "no longer takes an edit"},
	} {
		err := editable(c, tc.id, now)
		if out.Describe(err).Code != "usage" || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want usage containing %q", tc.id, err, tc.want)
		}
	}
}

func TestEditMessageSendsBuiltEditWithTimerAndChecksWindowAfterReady(t *testing.T) {
	ar, err := archive.Open(archive.Options{Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	c, _, err := ar.EnsureChat(sendTo, "Maya", "dm", "")
	if err != nil {
		t.Fatal(err)
	}
	sentAt := time.Unix(1700000000, 0)
	insertEditMsg(t, c, "M1", sentAt, true, archive.Entry{Text: "typo"})
	jid, _ := types.ParseJID(sendTo)

	var did []string
	var gotMsg, recMsg *waE2E.Message
	via := editVia{
		ready: func(context.Context) error { did = append(did, "ready"); return nil },
		timer: func(context.Context, types.JID) (time.Duration, int64, error) {
			did = append(did, "timer")
			return 7 * 24 * time.Hour, 1700000000, nil
		},
		send: func(_ context.Context, _ types.JID, msg *waE2E.Message) (types.MessageID, error) {
			did, gotMsg = append(did, "send"), msg
			return "EDIT1", nil
		},
		record: func(_ context.Context, _ types.JID, id types.MessageID, msg *waE2E.Message, _ []byte) {
			did, recMsg = append(did, "record:"+string(id)), msg
		},
		now: func() time.Time { return sentAt.Add(time.Minute) },
	}
	res, err := editMessage(context.Background(), via, jid, c, request{ID: " M1 ", Text: "fixed"})
	if err != nil {
		t.Fatal(err)
	}
	if m := res.(map[string]any); m["chat"] != sendTo || m["id"] != "M1" || m["edited"] != true {
		t.Errorf("result %v", m)
	}
	if got := strings.Join(did, " "); got != "ready timer send record:EDIT1" {
		t.Errorf("did %q", got)
	}
	if recMsg != gotMsg {
		t.Error("recorded message differs from sent message")
	}
	pm := gotMsg.GetEditedMessage().GetMessage().GetProtocolMessage()
	if pm.GetType() != waE2E.ProtocolMessage_MESSAGE_EDIT || pm.GetKey().GetID() != "M1" || !pm.GetKey().GetFromMe() || pm.GetKey().GetRemoteJID() != sendTo {
		t.Fatalf("protocol message: %v", pm)
	}
	ext := pm.GetEditedMessage().GetExtendedTextMessage()
	if ext.GetText() != "fixed" || ext.GetContextInfo().GetExpiration() != 7*24*3600 {
		t.Fatalf("edited content: %v", pm.GetEditedMessage())
	}

	// If waiting for ready took the message past the window, nothing is sent.
	did = nil
	via.now = func() time.Time { return sentAt.Add(wa.EditWindow + time.Second) }
	if _, err := editMessage(context.Background(), via, jid, c, request{ID: "M1", Text: "too late"}); out.Describe(err).Code != "usage" {
		t.Fatalf("expired after ready: %v", err)
	}
	if got := strings.Join(did, " "); got != "ready" {
		t.Fatalf("expired did %q, want ready only", got)
	}
}

func TestEditCLIAndPreConnectValidation(t *testing.T) {
	s, _, _ := liveSession(t)
	a := s.accounts[0]
	c, err := a.ar.Chat(rinaLID)
	if err != nil {
		t.Fatal(err)
	}
	insertEditMsg(t, c, "M1", time.Now().Add(-time.Minute), true, archive.Entry{Text: "before"})

	ctx := context.Background()
	if err := a.checkChat(ctx, request{Op: "edit", Chat: "+1 555 000 1111", ID: "M1", Text: "after"}); err != nil {
		t.Fatalf("valid edit refused before connect: %v", err)
	}
	if err := a.checkChat(ctx, request{Op: "edit", Chat: "Rina", ID: "M1", Text: "   "}); out.Describe(err).Code != "usage" {
		t.Errorf("blank text: %v", err)
	}
	if err := a.checkChat(ctx, request{Op: "edit", Chat: "Nobody", ID: "M1", Text: "after"}); out.ExitCode(err) != out.ExitNotFound {
		t.Errorf("unsaved chat: %v", err)
	}

	oldRun := runEditRequest
	t.Cleanup(func() { runEditRequest = oldRun })
	var got request
	runEditRequest = func(_ *rootFlags, r request) (any, error) {
		got = r
		return map[string]any{"chat": rinaLID, "id": r.ID, "edited": true}, nil
	}

	sources := filepath.Join(t.TempDir(), "sources.jsonl")
	t.Setenv("GHOST_SOURCES", sources)

	printed, err := run(t, s.f, "edit", "--chat", "Rina", "--id", "M1", "--message", `line 1\nline 2`, "--message-escapes")
	if err != nil || printed != "Edited M1 in "+rinaLID+"\n" || got.Text != "line 1\nline 2" {
		t.Fatalf("human edit: %q, req=%+v, err=%v", printed, got, err)
	}
	printed, err = run(t, s.f, "edit", "--chat", "Rina", "--id", "M1", "--message", "fixed", "--json")
	res := decode[map[string]any](t, printed)
	if err != nil || res["chat"] != rinaLID || res["id"] != "M1" || res["edited"] != true {
		t.Fatalf("json edit: %q, err=%v", printed, err)
	}
	if _, err := os.Stat(sources); !errors.Is(err, os.ErrNotExist) {
		data, _ := os.ReadFile(sources)
		t.Fatalf("edit wrote GHOST_SOURCES: %q", data)
	}
}
