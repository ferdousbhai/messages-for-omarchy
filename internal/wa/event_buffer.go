package wa

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/mattn/go-sqlite3"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// StoreFailed is the event sent when the session store could not be written
// while a message was decrypted: the message is not acknowledged, so WhatsApp
// delivers it again at the next connection.
type StoreFailed struct{ Err error }

// eventBuffer is whatsmeow's event buffer, which keeps a decrypted message
// until its handler succeeds (it can be decrypted only once, so a redelivered
// one is read from here). What is view-once is taken out before it is written.
type eventBuffer struct {
	store.EventBuffer
	failed func(error)
}

func (b *eventBuffer) PutBufferedEvent(ctx context.Context, hash [32]byte, plaintext []byte, at time.Time) error {
	return b.EventBuffer.PutBufferedEvent(ctx, hash, withoutViewOnce(plaintext), at)
}

// DoDecryptionTxn tells a store that fails from a message that cannot be
// decrypted, which whatsmeow would acknowledge.
func (b *eventBuffer) DoDecryptionTxn(ctx context.Context, fn func(context.Context) error) error {
	err := b.EventBuffer.DoDecryptionTxn(ctx, fn)
	var db sqlite3.Error
	if errors.As(err, &db) {
		b.failed(err)
		return fmt.Errorf("%w: %w", whatsmeow.ErrEventBufferDB, err)
	}
	return err
}

// guardEventBuffer wraps the device's event buffer once; see guardAppStateKeys.
func guardEventBuffer(device *store.Device, failed func(error)) {
	if device == nil || device.EventBuffer == nil {
		return
	}
	if _, ok := device.EventBuffer.(*eventBuffer); !ok {
		device.EventBuffer = &eventBuffer{EventBuffer: device.EventBuffer, failed: failed}
	}
}

// withoutViewOnce returns the padded message as it may be kept: whole, or,
// when it is view-once, an empty one of its kind, which is all that is saved
// of it. What cannot be read is not kept (nil).
func withoutViewOnce(padded []byte) []byte {
	if len(padded) == 0 {
		return nil
	}
	size := len(padded) - int(padded[len(padded)-1])
	var msg waE2E.Message
	if size < 0 || proto.Unmarshal(padded[:size], &msg) != nil {
		return nil
	}
	pm := ParseLiveMessage((&events.Message{RawMessage: &msg}).UnwrapRaw())
	if !pm.ViewOnce {
		return padded
	}
	if pm.Edited || pm.Revoked || pm.PairedChild {
		return nil // changes nothing that is saved
	}
	kind := &waE2E.Message{}
	switch {
	case pm.Media == nil:
		kind.ExtendedTextMessage = &waE2E.ExtendedTextMessage{}
	case pm.Media.Type == "video":
		kind.VideoMessage = &waE2E.VideoMessage{}
	case pm.Media.Type == "audio":
		kind.AudioMessage = &waE2E.AudioMessage{}
	default:
		kind.ImageMessage = &waE2E.ImageMessage{}
	}
	stub, err := proto.Marshal(&waE2E.Message{ViewOnceMessageV2: &waE2E.FutureProofMessage{Message: kind}})
	if err != nil {
		return nil
	}
	return append(stub, 1) // one byte of padding
}
