package wa

import (
	"context"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func (c *Client) SendProtoMessage(ctx context.Context, to types.JID, msg *waProto.Message) (types.MessageID, error) {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if !ready(cli) {
		return "", ErrNotConnected
	}
	resp, err := cli.SendMessage(ctx, to, msg)
	if err != nil {
		return "", err
	}
	return resp.ID, nil
}

func (c *Client) Upload(ctx context.Context, data []byte, mediaType whatsmeow.MediaType) (whatsmeow.UploadResponse, error) {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if !ready(cli) {
		return whatsmeow.UploadResponse{}, ErrNotConnected
	}
	return cli.Upload(ctx, data, mediaType)
}

// MarkRead sends your read receipt for one sender's messages in chat, as
// reading them on a phone does (sender is who wrote them: the chat itself,
// one-to-one).
func (c *Client) MarkRead(ctx context.Context, ids []types.MessageID, at time.Time, chat, sender types.JID) error {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if !ready(cli) {
		return ErrNotConnected
	}
	return cli.MarkRead(ctx, ids, at, chat, sender)
}

// Block puts jid on the account's block list.
func (c *Client) Block(ctx context.Context, jid types.JID) error {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if !ready(cli) {
		return ErrNotConnected
	}
	_, err := cli.UpdateBlocklist(ctx, jid.ToNonAD(), events.BlocklistChangeActionBlock, "")
	return err
}

// LastMessage names a chat's newest message, which WhatsApp wants with an
// archive request.
type LastMessage struct {
	ID     types.MessageID
	At     time.Time
	FromMe bool
	Sender types.JID // who wrote it, in a group
}

// SetArchived moves a chat into WhatsApp's archive, or out of it, on every
// device of the account: the app state the phone syncs, as archiving there
// does. The chat is named as the phone's settings name it (its number or
// its hidden ID), where they name it at all.
func (c *Client) SetArchived(ctx context.Context, chat types.JID, archived bool, last *LastMessage) error {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if !ready(cli) {
		return ErrNotConnected
	}
	target := chat.ToNonAD()
	if cli.Store != nil && cli.Store.ChatSettings != nil {
		for _, j := range []types.JID{chat, c.LookupPNToLID(ctx, chat)} {
			if j.IsEmpty() {
				continue
			}
			if s, err := cli.Store.ChatSettings.GetChatSettings(ctx, j.ToNonAD()); err == nil && s.Found {
				target = j.ToNonAD()
				break
			}
		}
	}
	var at time.Time
	var key *waCommon.MessageKey
	if last != nil && last.ID != "" {
		at = last.At
		key = &waCommon.MessageKey{
			RemoteJID: proto.String(target.String()),
			FromMe:    proto.Bool(last.FromMe),
			ID:        proto.String(string(last.ID)),
		}
		if target.Server == types.GroupServer && !last.FromMe && !last.Sender.IsEmpty() {
			key.Participant = proto.String(last.Sender.ToNonAD().String())
		}
	}
	return cli.SendAppState(ctx, appstate.BuildArchive(target, archived, at, key))
}
