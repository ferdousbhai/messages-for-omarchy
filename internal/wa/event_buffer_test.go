package wa

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mattn/go-sqlite3"
	"go.mau.fi/libsignal/ecc"
	"go.mau.fi/libsignal/keys/identity"
	"go.mau.fi/libsignal/keys/prekey"
	"go.mau.fi/libsignal/util/optional"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
	"google.golang.org/protobuf/proto"
)

// ackLog counts what an offline client tried to tell WhatsApp it received.
type ackLog struct {
	waLog.Logger
	acks int
}

func (l *ackLog) Warnf(format string, args ...any) {
	if strings.HasPrefix(format, "Failed to send receipt") || strings.HasPrefix(format, "Failed to send acknowledgement") {
		l.acks++
	}
}

// encryptedFor is msg as a stranger's device sends it to c.
func encryptedFor(t *testing.T, c *Client, id string, msg *waE2E.Message) *waBinary.Node {
	t.Helper()
	ctx := t.Context()
	peer, err := New(Options{StorePath: newPairedSessionStore(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(peer.Close)
	own := c.client.Store
	pre, err := own.PreKeys.GenOnePreKey(ctx)
	if err != nil {
		t.Fatal(err)
	}
	bundle := prekey.NewBundle(own.RegistrationID, 0, optional.NewOptionalUint32(pre.KeyID), own.SignedPreKey.KeyID,
		ecc.NewDjbECPublicKey(*pre.Pub), ecc.NewDjbECPublicKey(*own.SignedPreKey.Pub), *own.SignedPreKey.Signature,
		identity.NewKey(ecc.NewDjbECPublicKey(*own.IdentityKey.Pub)))
	plain, err := proto.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	enc, _, err := peer.client.DangerousInternals().EncryptMessageForDevice(ctx, plain, own.ID.ToNonAD(), bundle, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return &waBinary.Node{Tag: "message", Content: []waBinary.Node{*enc}, Attrs: waBinary.Attrs{
		"id": id, "from": types.NewJID("15550000001", types.DefaultUserServer), "t": fmt.Sprint(time.Now().Unix()), "type": "text",
	}}
}

func TestMessageIsAcknowledgedOnlyOnceSaved(t *testing.T) {
	path := newPairedSessionStore(t)
	open := func(saves bool) (*Client, *ackLog, *[]string) {
		c, err := New(Options{StorePath: path})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(c.Close)
		log, got := &ackLog{Logger: waLog.Noop}, &[]string{}
		c.client.Log = log
		c.AddEventHandler(func(evt any) bool {
			if m, ok := evt.(*events.Message); ok {
				*got = append(*got, m.Message.GetConversation())
			}
			return saves
		})
		return c, log, got
	}
	c, log, got := open(false)
	node := encryptedFor(t, c, "M1", &waE2E.Message{Conversation: proto.String("meet at the harbour")})
	c.client.DangerousInternals().HandleEncryptedMessage(t.Context(), node)
	if len(*got) != 1 || log.acks != 0 {
		t.Fatalf("handled %q, %d acknowledgements; want one message and none", *got, log.acks)
	}
	c.Close()

	// The next run gets it again. It cannot be decrypted twice.
	c, log, got = open(true)
	c.client.DangerousInternals().HandleEncryptedMessage(t.Context(), node)
	if len(*got) != 1 || (*got)[0] != "meet at the harbour" || log.acks != 1 {
		t.Fatalf("redelivered: handled %q, %d acknowledgements", *got, log.acks)
	}
	// Once saved, a repeat is acknowledged and not handled, and nothing of
	// the message is left in the session store.
	c.client.DangerousInternals().HandleEncryptedMessage(t.Context(), node)
	if len(*got) != 1 || log.acks != 2 {
		t.Fatalf("repeated: handled %q, %d acknowledgements", *got, log.acks)
	}
	c.Close()
	if data, err := os.ReadFile(path); err != nil || bytes.Contains(data, []byte("harbour")) {
		t.Fatalf("the session store still holds the message (%v)", err)
	}
}

func TestViewOnceNeverReachesTheEventBuffer(t *testing.T) {
	secret := []byte("SECRETSECRETSECRETSECRETSECRET!!")
	photo := &waE2E.ImageMessage{Caption: proto.String("SECRET"), DirectPath: proto.String("/v/SECRET"), MediaKey: secret, JPEGThumbnail: secret}
	flagged := proto.Clone(photo).(*waE2E.ImageMessage)
	flagged.ViewOnce = proto.Bool(true)
	wrap := func(m *waE2E.Message) *waE2E.FutureProofMessage { return &waE2E.FutureProofMessage{Message: m} }
	for name, tc := range map[string]struct {
		msg  *waE2E.Message
		kind string
	}{
		"photo":       {&waE2E.Message{ViewOnceMessageV2: wrap(&waE2E.Message{ImageMessage: photo})}, "image"},
		"flag only":   {&waE2E.Message{ImageMessage: flagged}, "image"},
		"disappears":  {&waE2E.Message{EphemeralMessage: wrap(&waE2E.Message{ViewOnceMessage: wrap(&waE2E.Message{ImageMessage: photo})})}, "image"},
		"sent by you": {&waE2E.Message{DeviceSentMessage: &waE2E.DeviceSentMessage{Message: &waE2E.Message{ViewOnceMessageV2: wrap(&waE2E.Message{ImageMessage: photo})}}}, "image"},
		"video":       {&waE2E.Message{ViewOnceMessageV2: wrap(&waE2E.Message{VideoMessage: &waE2E.VideoMessage{MediaKey: secret}})}, "video"},
		"voice":       {&waE2E.Message{ViewOnceMessageV2Extension: wrap(&waE2E.Message{AudioMessage: &waE2E.AudioMessage{MediaKey: secret}})}, "audio"},
		"text":        {&waE2E.Message{ViewOnceMessageV2: wrap(&waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("SECRET")}})}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			path := newPairedSessionStore(t)
			c, err := New(Options{StorePath: path})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(c.Close)
			c.client.Log = waLog.Noop
			var got []ParsedMessage
			c.AddEventHandler(func(evt any) bool {
				if m, ok := evt.(*events.Message); ok {
					got = append(got, ParseLiveMessage(m))
				}
				return false // so it stays in the buffer
			})
			node := encryptedFor(t, c, "V1", tc.msg)
			c.client.DangerousInternals().HandleEncryptedMessage(t.Context(), node)
			if data, err := os.ReadFile(path); err != nil || bytes.Contains(data, []byte("SECRET")) {
				t.Fatalf("view-once content was written to the session store (%v)", err)
			}
			c.client.DangerousInternals().HandleEncryptedMessage(t.Context(), node)
			if len(got) != 2 {
				t.Fatalf("handled %d times, want 2", len(got))
			}
			again := got[1]
			if !again.ViewOnce || (tc.kind == "") != (again.Media == nil) || (again.Media != nil && again.Media.Type != tc.kind) {
				t.Errorf("redelivered as %+v, want view-once %q", again, tc.kind)
			}
		})
	}
}

func TestFailingSessionStoreIsNotTakenForABadMessage(t *testing.T) {
	c, err := New(Options{StorePath: newPairedSessionStore(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	log := &ackLog{Logger: waLog.Noop}
	c.client.Log = log
	var failed, bad int
	c.AddEventHandler(func(evt any) bool {
		switch evt.(type) {
		case StoreFailed:
			failed++
		case *events.UndecryptableMessage:
			bad++
		}
		return true
	})
	node := encryptedFor(t, c, "M1", &waE2E.Message{Conversation: proto.String("hello")})
	buf := c.client.Store.EventBuffer.(*eventBuffer)
	buf.EventBuffer = fullDisk{buf.EventBuffer}
	c.client.DangerousInternals().HandleEncryptedMessage(t.Context(), node)
	if failed != 1 || bad != 0 || log.acks != 0 {
		t.Fatalf("%d store failures, %d undecryptable, %d acknowledgements; want 1, 0, 0", failed, bad, log.acks)
	}
}

// fullDisk is an event buffer whose transactions cannot be committed.
type fullDisk struct{ store.EventBuffer }

func (fullDisk) DoDecryptionTxn(context.Context, func(context.Context) error) error {
	return fmt.Errorf("commit: %w", sqlite3.Error{Code: sqlite3.ErrFull})
}
