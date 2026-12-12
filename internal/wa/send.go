package wa

import (
	"context"
	"errors"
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

// EditWindow is how long after it was sent a message can still be edited
// (whatsmeow's, which WhatsApp's own apps keep to: 15 minutes in their
// menus, with time for the edit to arrive).
const EditWindow = whatsmeow.EditWindow

// BuildEdit is the message that changes your own message id in chat to
// content, as editing it on a phone does: sent like any message, to chat.
func BuildEdit(chat types.JID, id types.MessageID, content *waProto.Message) *waProto.Message {
	// whatsmeow's builder uses nothing of the client it hangs on.
	return (&whatsmeow.Client{}).BuildEdit(chat, id, content)
}

// BuildReaction is the message that puts emoji on message id of chat in
// place of any reaction of yours there, or with emoji "" takes yours away,
// as reacting on a phone does: sent like any message, to chat. sender is
// who wrote the message, fromMe whether that was you. (whatsmeow's builder
// asks its client who you are; the saved row already says.)
func BuildReaction(chat, sender types.JID, fromMe bool, id types.MessageID, emoji string) *waProto.Message {
	key := &waCommon.MessageKey{FromMe: proto.Bool(fromMe), ID: proto.String(string(id)), RemoteJID: proto.String(chat.String())}
	if !fromMe && chat.Server != types.DefaultUserServer && chat.Server != types.HiddenUserServer && chat.Server != types.MessengerServer {
		key.Participant = proto.String(sender.ToNonAD().String()) // a group: whose message it is
	}
	return &waProto.Message{ReactionMessage: &waProto.ReactionMessage{
		Key: key, Text: proto.String(emoji), SenderTimestampMS: proto.Int64(time.Now().UnixMilli()),
	}}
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
	target := c.settingsTarget(ctx, cli, chat)
	at, key := lastMessageKey(target, last)
	return cli.SendAppState(ctx, appstate.BuildArchive(target, archived, at, key))
}

// DeleteChat deletes the chat on every device of the account, its media
// with it, as "Delete chat" on a phone does: the app state the phone syncs.
// last names the chat's newest message, up to which the devices delete.
// The chat is named as SetArchived names it.
func (c *Client) DeleteChat(ctx context.Context, chat types.JID, last *LastMessage) error {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if !ready(cli) {
		return ErrNotConnected
	}
	return cli.SendAppState(ctx, deleteChatPatch(c.settingsTarget(ctx, cli, chat), last))
}

// deleteChatPatch is the app-state change that deletes target, up to last,
// with its media.
func deleteChatPatch(target types.JID, last *LastMessage) appstate.PatchInfo {
	at, key := lastMessageKey(target, last)
	return appstate.BuildDeleteChat(target, at, key, true)
}

// settingsTarget is the ID the phone's settings name the chat by, its
// number or its hidden ID, where they name it at all; else the chat's own.
func (c *Client) settingsTarget(ctx context.Context, cli *whatsmeow.Client, chat types.JID) types.JID {
	target := chat.ToNonAD()
	if cli.Store == nil || cli.Store.ChatSettings == nil {
		return target
	}
	for _, j := range c.chatSettingJIDs(ctx, chat) {
		if s, err := cli.Store.ChatSettings.GetChatSettings(ctx, j); err == nil && s.Found {
			return j
		}
	}
	return target
}

// lastMessageKey is the time and key an app-state change names the chat's
// newest message by (none: the zero time, which whatsmeow takes as now).
func lastMessageKey(target types.JID, last *LastMessage) (time.Time, *waCommon.MessageKey) {
	if last == nil || last.ID == "" {
		return time.Time{}, nil
	}
	key := &waCommon.MessageKey{
		RemoteJID: proto.String(target.String()),
		FromMe:    proto.Bool(last.FromMe),
		ID:        proto.String(string(last.ID)),
	}
	if target.Server == types.GroupServer && !last.FromMe && !last.Sender.IsEmpty() {
		key.Participant = proto.String(last.Sender.ToNonAD().String())
	}
	return last.At, key
}

// LeaveGroup has the account leave the group, as exiting it on a phone
// does, and reports whether it did: a group the account left before, was
// removed from, or that is no more is left alone (false).
func (c *Client) LeaveGroup(ctx context.Context, group types.JID) (bool, error) {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if !ready(cli) {
		return false, ErrNotConnected
	}
	info, err := cli.GetGroupInfo(ctx, group)
	switch {
	case errors.Is(err, whatsmeow.ErrNotInGroup), errors.Is(err, whatsmeow.ErrGroupNotFound):
		return false, nil
	case err != nil:
		return false, err
	}
	var own []string
	if cli.Store != nil && cli.Store.ID != nil {
		own = append(own, cli.Store.ID.User)
	}
	if cli.Store != nil {
		if lid := cli.Store.GetLID(); !lid.IsEmpty() {
			own = append(own, lid.User)
		}
	}
	if !member(info, own) {
		return false, nil
	}
	if err := cli.LeaveGroup(ctx, group); err != nil {
		return false, err
	}
	return true, nil
}

// member reports whether the group, as WhatsApp gave it, has the account
// (by its number's or hidden ID's user part) among its participants. A
// group given without participants is taken to have it: WhatsApp answers
// only a member.
func member(info *types.GroupInfo, own []string) bool {
	if info == nil || len(info.Participants) == 0 || len(own) == 0 {
		return true
	}
	for _, p := range info.Participants {
		for _, u := range own {
			if u != "" && (p.JID.User == u || p.LID.User == u || p.PhoneNumber.User == u) {
				return true
			}
		}
	}
	return false
}
