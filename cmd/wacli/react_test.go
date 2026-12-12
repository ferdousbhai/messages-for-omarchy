package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
)

func TestReactableRefusesWhatIsNotAMessage(t *testing.T) {
	ar, err := archive.Open(archive.Options{Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	c, _, err := ar.EnsureChat(sendTo, "Maya", "dm", "")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Unix(1700000000, 0)
	insertEditMsg(t, c, "MINE", at, true, archive.Entry{Text: "hello"})
	insertEditMsg(t, c, "THEIRS", at, false, archive.Entry{Sender: "Maya", Text: "hi"})
	insertEditMsg(t, c, "PHOTO", at, false, archive.Entry{Sender: "Maya", Attachment: "00000001-PHOTO.jpg"})
	insertEditMsg(t, c, "DEL", at, false, archive.Entry{Sender: "Maya", Deleted: archive.DeletedByThem})
	insertEditMsg(t, c, "SYS", at, true, archive.Entry{System: true, Text: "notice"})
	insertEditMsg(t, c, "wacli:leave:1", at, true, archive.Entry{Text: "You left"})

	for _, id := range []string{"MINE", " THEIRS ", "PHOTO"} {
		if _, err := reactable(c, id); err != nil {
			t.Errorf("%q: %v", id, err)
		}
	}
	for _, id := range []string{"", "MISSING"} {
		if _, err := reactable(c, id); out.ExitCode(err) != out.ExitNotFound {
			t.Errorf("%q: %v, want not found", id, err)
		}
	}
	for id, want := range map[string]string{"DEL": "deleted", "SYS": "not a message", "wacli:leave:1": "not a message"} {
		if _, err := reactable(c, id); out.Describe(err).Code != "usage" || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want usage containing %q", id, err, want)
		}
	}
}

func TestReactToNamesTheMessageAsWhatsAppKeysIt(t *testing.T) {
	ar, err := archive.Open(archive.Options{Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	const group, member = "120363000000000001@g.us", "15550100@s.whatsapp.net"
	at := time.Unix(1700000000, 0)
	g, _, err := ar.EnsureChat(group, "Book club", "group", "")
	if err != nil {
		t.Fatal(err)
	}
	put := func(c *archive.Chat, id string, fromMe bool, sender string) {
		if _, err := c.Insert(archive.Row{ID: id, TS: at.Unix(), FromMe: fromMe, Sender: sender}, func(int) archive.Entry {
			return archive.Entry{Time: at, Sender: "Sam", Text: "hi"}
		}); err != nil {
			t.Fatal(err)
		}
	}
	put(g, "THEIRS", false, member)
	put(g, "MINE", true, "")
	put(g, "NOBODY", false, "")
	gjid, _ := types.ParseJID(group)

	for _, tc := range []struct {
		id, emoji   string
		fromMe      bool
		participant string
	}{
		{"THEIRS", "👍", false, member},
		{"MINE", "", true, ""},
	} {
		var did []string
		var got *waE2E.Message
		via := reactVia{
			ready: func(context.Context) error { did = append(did, "ready"); return nil },
			send: func(_ context.Context, to types.JID, msg *waE2E.Message) (types.MessageID, error) {
				did, got = append(did, "send:"+to.String()), msg
				return "R1", nil
			},
		}
		res, err := reactTo(context.Background(), via, gjid, g, request{ID: tc.id, Emoji: tc.emoji})
		if err != nil {
			t.Fatal(err)
		}
		if m := res.(map[string]any); m["chat"] != group || m["id"] != tc.id || m["emoji"] != tc.emoji {
			t.Errorf("%s: result %v", tc.id, m)
		}
		if strings.Join(did, " ") != "ready send:"+group {
			t.Errorf("%s: did %v", tc.id, did)
		}
		r := got.GetReactionMessage()
		k := r.GetKey()
		if r.GetText() != tc.emoji || r.GetSenderTimestampMS() == 0 || k.GetID() != tc.id || k.GetRemoteJID() != group ||
			k.GetFromMe() != tc.fromMe || k.GetParticipant() != tc.participant {
			t.Errorf("%s: sent %v", tc.id, r)
		}
	}

	// One to one, WhatsApp names no participant: the chat says whose it is.
	d, _, err := ar.EnsureChat(sendTo, "Maya", "dm", "")
	if err != nil {
		t.Fatal(err)
	}
	put(d, "HERS", false, sendTo)
	djid, _ := types.ParseJID(sendTo)
	var got *waE2E.Message
	via := reactVia{
		ready: func(context.Context) error { return nil },
		send: func(_ context.Context, _ types.JID, msg *waE2E.Message) (types.MessageID, error) {
			got = msg
			return "R2", nil
		},
	}
	if _, err := reactTo(context.Background(), via, djid, d, request{ID: "HERS", Emoji: "❤️"}); err != nil {
		t.Fatal(err)
	}
	if k := got.GetReactionMessage().GetKey(); k.GetFromMe() || k.Participant != nil || k.GetRemoteJID() != sendTo {
		t.Errorf("one to one: key %v", k)
	}

	sent := false
	via = reactVia{
		ready: func(context.Context) error { return nil },
		send:  func(context.Context, types.JID, *waE2E.Message) (types.MessageID, error) { sent = true; return "", nil },
	}
	if _, err := reactTo(context.Background(), via, gjid, g, request{ID: "NOBODY", Emoji: "👍"}); err == nil || sent {
		t.Errorf("a group message without its sender: err %v, sent %v", err, sent)
	}
	via.ready = func(context.Context) error { return errors.New("offline") }
	if _, err := reactTo(context.Background(), via, gjid, g, request{ID: "THEIRS", Emoji: "👍"}); err == nil || sent {
		t.Errorf("not connected: err %v, sent %v", err, sent)
	}
}
