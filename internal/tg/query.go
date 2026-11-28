package tg

import (
	"context"
	"fmt"

	"github.com/gotd/td/tg"
)

// pageLimit is the most Telegram returns per request for dialogs, history
// and messages by id.
const pageLimit = 100

// Dialogs calls yield for every chat of the account: the main list, then
// the archive. Each dialog's peer is recorded in the peer store on the way,
// which is what makes every chat addressable afterwards. An error from
// yield stops the listing and is returned.
//
// Listing dialogs does not mark anything as read.
func (c *Client) Dialogs(ctx context.Context, yield func(Dialog) error) error {
	api, err := c.api()
	if err != nil {
		return err
	}
	for _, folder := range []int{0, archiveFolder} {
		if err := c.dialogsIn(ctx, api, folder, yield); err != nil {
			return err
		}
	}
	return nil
}

type messageKey struct {
	peer PeerID
	id   int
}

func (c *Client) dialogsIn(ctx context.Context, api *tg.Client, folder int, yield func(Dialog) error) error {
	req := &tg.MessagesGetDialogsRequest{OffsetPeer: &tg.InputPeerEmpty{}, Limit: pageLimit}
	req.SetFolderID(folder)
	selfID := c.selfID()
	// A chat that gets a new message while the list is paged moves to the
	// top and can show up on two pages.
	seen := map[PeerID]bool{}
	for {
		res, err := api.MessagesGetDialogs(ctx, req)
		if err != nil {
			return fmt.Errorf("list dialogs: %w", err)
		}
		var (
			dialogs []tg.DialogClass
			msgs    []tg.MessageClass
			total   = -1
		)
		switch r := res.(type) {
		case *tg.MessagesDialogs:
			// The whole list in one answer.
			dialogs, msgs = r.Dialogs, r.Messages
			c.remember(r.Users, r.Chats)
		case *tg.MessagesDialogsSlice:
			dialogs, msgs, total = r.Dialogs, r.Messages, r.Count
			c.remember(r.Users, r.Chats)
		default:
			return nil
		}
		last := map[messageKey]Message{}
		for _, m := range convertMessages(msgs, selfID) {
			last[messageKey{m.Peer, m.ID}] = m
		}

		var (
			next     *Message
			progress bool
		)
		for _, dc := range dialogs {
			d, ok := dc.(*tg.Dialog)
			if !ok {
				// The archive's own entry in the main list.
				continue
			}
			dialog := convertDialog(d)
			if p, ok := c.peers.get(dialog.Peer.PeerID); ok {
				dialog.Peer = p
			}
			if m, ok := last[messageKey{dialog.Peer.PeerID, dialog.TopMessage}]; ok {
				dialog.Last = &m
				next = &m
			}
			if seen[dialog.Peer.PeerID] {
				continue
			}
			seen[dialog.Peer.PeerID], progress = true, true
			if err := yield(dialog); err != nil {
				return err
			}
		}
		// A page that brought nothing new ends the listing too: asking
		// again from the same place would loop.
		if total < 0 || !progress || len(seen) >= total || next == nil {
			return nil
		}
		// The next page starts below the last dialog whose newest message
		// came along: Telegram orders the list by that message's date.
		offsetPeer, err := c.inputPeer(next.Peer)
		if err != nil {
			return err
		}
		req.OffsetDate, req.OffsetID, req.OffsetPeer = int(next.Date.Unix()), next.ID, offsetPeer
	}
}

// History returns up to limit messages of a chat older than beforeID,
// newest first; beforeID 0 starts from the newest message. An empty page
// means the beginning of the chat was reached. To page a whole chat, pass
// the smallest id of each page as the next beforeID.
//
// Reading history does not mark the chat as read.
func (c *Client) History(ctx context.Context, peer PeerID, beforeID, limit int) (Page, error) {
	api, err := c.api()
	if err != nil {
		return Page{}, err
	}
	input, err := c.inputPeer(peer)
	if err != nil {
		return Page{}, err
	}
	if limit <= 0 || limit > pageLimit {
		limit = pageLimit
	}
	res, err := api.MessagesGetHistory(ctx, &tg.MessagesGetHistoryRequest{
		Peer: input, OffsetID: beforeID, Limit: limit,
	})
	if err != nil {
		return Page{}, fmt.Errorf("get history of %s: %w", peer, err)
	}
	return c.page(res), nil
}

// Messages fetches messages of a chat by id. Ids that do not exist (any
// more) are left out of the result.
func (c *Client) Messages(ctx context.Context, peer PeerID, ids []int) (Page, error) {
	api, err := c.api()
	if err != nil {
		return Page{}, err
	}
	var out Page
	for start := 0; start < len(ids); start += pageLimit {
		chunk := ids[start:min(start+pageLimit, len(ids))]
		input := make([]tg.InputMessageClass, 0, len(chunk))
		for _, id := range chunk {
			input = append(input, &tg.InputMessageID{ID: id})
		}
		var res tg.MessagesMessagesClass
		if peer.Type == PeerChannel {
			// A channel numbers its own messages.
			hash, ok := c.peers.hash(peer)
			if !ok {
				return Page{}, fmt.Errorf("%s: %w", peer, ErrPeerNotFound)
			}
			res, err = api.ChannelsGetMessages(ctx, &tg.ChannelsGetMessagesRequest{
				Channel: &tg.InputChannel{ChannelID: peer.ID, AccessHash: hash}, ID: input,
			})
		} else {
			// Private chats and basic groups share one id space, so the
			// answer is filtered to the chat asked for.
			res, err = api.MessagesGetMessages(ctx, input)
		}
		if err != nil {
			return Page{}, fmt.Errorf("get messages of %s: %w", peer, err)
		}
		page := c.page(res)
		for _, m := range page.Messages {
			if m.Peer == peer {
				out.Messages = append(out.Messages, m)
			}
		}
		out.Peers = append(out.Peers, page.Peers...)
	}
	out.Total = len(out.Messages)
	return out, nil
}

// page converts a messages answer and records its peers.
func (c *Client) page(res tg.MessagesMessagesClass) Page {
	var (
		msgs  []tg.MessageClass
		users []tg.UserClass
		chats []tg.ChatClass
		total int
	)
	switch r := res.(type) {
	case *tg.MessagesMessages:
		msgs, users, chats, total = r.Messages, r.Users, r.Chats, len(r.Messages)
	case *tg.MessagesMessagesSlice:
		msgs, users, chats, total = r.Messages, r.Users, r.Chats, r.Count
	case *tg.MessagesChannelMessages:
		msgs, users, chats, total = r.Messages, r.Users, r.Chats, r.Count
	}
	peers, _ := c.remember(users, chats)
	return Page{Messages: convertMessages(msgs, c.selfID()), Peers: peers, Total: total}
}
