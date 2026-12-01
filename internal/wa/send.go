package wa

import (
	"context"
	"time"

	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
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
