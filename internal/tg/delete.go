package tg

import (
	"context"
	"errors"
	"fmt"

	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

// Deleting a chat, reporting one as spam, and asking whether one is still
// there: like sending, the first two only happen when the caller asks.

// ErrOwnChat is a request to delete the account's own chat, Saved
// Messages, which the apps do not offer either.
var ErrOwnChat = errors.New("Saved Messages is the account's own chat and can't be deleted")

// DeleteChat deletes a chat for the account on every device, as an app's
// "Delete chat" does, for the account alone (nobody else's copy changes):
// a person's or a bot's chat loses its history and leaves the chat list; a
// basic group is left, as "Delete and leave" does, and its history deleted;
// a supergroup or channel is left, which takes it off the list. left says
// whether a group or channel was left: one the account was no longer in
// is deleted all the same.
func (c *Client) DeleteChat(ctx context.Context, chat PeerID) (left bool, err error) {
	api, err := c.api()
	if err != nil {
		return false, err
	}
	if chat.Type == PeerUser && chat.ID == c.selfID() {
		return false, ErrOwnChat
	}
	input, err := c.inputPeer(chat)
	if err != nil {
		return false, err
	}
	switch peer := input.(type) {
	case *tg.InputPeerChannel:
		// The answer's updates are passed on to the updates manager, as a
		// sent message's are.
		_, err := api.ChannelsLeaveChannel(ctx, &tg.InputChannel{ChannelID: peer.ChannelID, AccessHash: peer.AccessHash})
		switch {
		case notMember(err):
			return false, nil
		case err != nil:
			return false, fmt.Errorf("leave %s: %w", chat, err)
		}
		return true, nil
	case *tg.InputPeerChat:
		// As Telegram Desktop does: a group the account is no longer in
		// (it left already, was removed, the group was upgraded) still has
		// its history deleted.
		_, err := api.MessagesDeleteChatUser(ctx, &tg.MessagesDeleteChatUserRequest{ChatID: peer.ChatID, UserID: &tg.InputUserSelf{}})
		switch {
		case notMember(err):
		case err != nil:
			return false, fmt.Errorf("leave %s: %w", chat, err)
		default:
			left = true
		}
	}
	if err := c.deleteHistory(ctx, api, input); err != nil {
		return left, fmt.Errorf("delete %s: %w", chat, err)
	}
	return left, nil
}

// deleteHistory deletes a chat's history for the account alone, all of it,
// in as many requests as Telegram asks for, stopping only if ctx ends or
// Telegram stops making progress across consecutive rounds. The answers move
// the account's update counter on; they are not passed to the updates manager,
// which notices the step it missed with the next update and asks Telegram for
// the difference (whose deletes find nothing saved any more).
func (c *Client) deleteHistory(ctx context.Context, api *tg.Client, peer tg.InputPeerClass) error {
	var prevOffset int
	hasPrev := false
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		res, err := api.MessagesDeleteHistory(ctx, &tg.MessagesDeleteHistoryRequest{Peer: peer, MaxID: 0})
		if err != nil {
			return err
		}
		if res.Offset <= 0 {
			return nil
		}
		if hasPrev && res.PtsCount <= 0 && res.Offset >= prevOffset {
			return errors.New("Telegram kept saying there was more to delete")
		}
		prevOffset, hasPrev = res.Offset, true
	}
}

// notMember is Telegram's answer to leaving a group or channel the account
// is not in: left already, removed from it, or a basic group upgraded to a
// supergroup (whose old id Telegram no longer takes).
func notMember(err error) bool {
	return tgerr.Is(err, "USER_NOT_PARTICIPANT", "CHANNEL_PRIVATE", "CHAT_ID_INVALID")
}

// ReportSpam tells Telegram that a chat is spam: messages.reportSpam, the
// report the apps offer on a new chat with someone unknown, and where
// Telegram does not take that one (it is for chats whose settings offer
// it), account.reportPeer with spam as the reason. reported is false when
// Telegram took neither. An error is a failure to ask at all (no
// connection, a wait Telegram asked for), not Telegram saying no.
func (c *Client) ReportSpam(ctx context.Context, chat PeerID) (reported bool, err error) {
	api, err := c.api()
	if err != nil {
		return false, err
	}
	input, err := c.inputPeer(chat)
	if err != nil {
		return false, err
	}
	ok, err := api.MessagesReportSpam(ctx, input)
	switch {
	case err == nil && ok:
		return true, nil
	case err != nil && !refused(err):
		return false, fmt.Errorf("report %s: %w", chat, err)
	}
	ok, err = api.AccountReportPeer(ctx, &tg.AccountReportPeerRequest{Peer: input, Reason: &tg.InputReportReasonSpam{}})
	switch {
	case err == nil:
		return ok, nil
	case refused(err):
		return false, nil
	}
	return false, fmt.Errorf("report %s: %w", chat, err)
}

// refused is an answer of Telegram's that says no to a request, as opposed
// to one that could not be made or must wait.
func refused(err error) bool {
	var flood *FloodWaitError
	if errors.As(err, &flood) {
		return false
	}
	_, ok := tgerr.As(err)
	return ok
}

// HasDialog asks Telegram whether a chat is on the account's chat list (in
// the archive or not): false is Telegram's explicit answer that there is
// no such dialog, as after the chat was deleted on another device. A chat
// Telegram will not answer about (a channel gone private, a group the
// account was removed from) is an error, not false. Nothing is marked read
// by asking.
func (c *Client) HasDialog(ctx context.Context, chat PeerID) (bool, error) {
	api, err := c.api()
	if err != nil {
		return false, err
	}
	input, err := c.inputPeer(chat)
	if err != nil {
		return false, err
	}
	res, err := api.MessagesGetPeerDialogs(ctx, []tg.InputDialogPeerClass{&tg.InputDialogPeer{Peer: input}})
	if err != nil {
		return false, fmt.Errorf("ask for the chat %s: %w", chat, err)
	}
	c.remember(res.Users, res.Chats)
	for _, d := range res.Dialogs {
		if d, ok := d.(*tg.Dialog); ok && convertPeerID(d.Peer) == chat {
			return true, nil
		}
	}
	return false, nil
}
