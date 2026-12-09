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
// complete reports whether every chat of both lists was yielded, as far as
// Telegram's own count of them says: a listing that stopped early (a page
// that brought nothing new, a chat that moved while the list was paged)
// is not, and a chat it did not yield may still be there.
//
// Listing dialogs does not mark anything as read.
func (c *Client) Dialogs(ctx context.Context, yield func(Dialog) error) (complete bool, err error) {
	api, err := c.api()
	if err != nil {
		return false, err
	}
	complete = true
	for _, folder := range []int{0, archiveFolder} {
		whole, err := c.dialogsIn(ctx, api, folder, yield)
		if err != nil {
			return false, err
		}
		complete = complete && whole
	}
	return complete, nil
}

type messageKey struct {
	peer PeerID
	id   int
}

func (c *Client) dialogsIn(ctx context.Context, api *tg.Client, folder int, yield func(Dialog) error) (complete bool, err error) {
	req := &tg.MessagesGetDialogsRequest{OffsetPeer: &tg.InputPeerEmpty{}, Limit: pageLimit}
	req.SetFolderID(folder)
	selfID := c.selfID()
	// A chat that gets a new message while the list is paged moves to the
	// top and can show up on two pages.
	seen := map[PeerID]bool{}
	// The archive's own entry in the main list, which Telegram's count may
	// take in.
	folders := map[int]bool{}
	for {
		res, err := api.MessagesGetDialogs(ctx, req)
		if err != nil {
			return false, fmt.Errorf("list dialogs: %w", err)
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
			return false, nil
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
				if f, ok := dc.(*tg.DialogFolder); ok {
					folders[f.Folder.ID] = true
				}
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
				return false, err
			}
		}
		// A page that brought nothing new ends the listing too: asking
		// again from the same place would loop.
		if total < 0 || !progress || len(seen) >= total || next == nil {
			return total < 0 || len(seen)+len(folders) >= total, nil
		}
		// The next page starts below the last dialog whose newest message
		// came along: Telegram orders the list by that message's date.
		offsetPeer, err := c.inputPeer(next.Peer)
		if err != nil {
			return false, err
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

// Found is the answer to a request for messages by id: for each id asked
// about, exactly one of three things.
type Found struct {
	// Page holds the messages that are there, in the chat asked about.
	Page
	// Gone are the ids Telegram answered with an explicit "no such
	// message": the only evidence that a message was deleted.
	Gone []int
	// Unknown are the ids the answer says nothing usable about: left out,
	// given as a message of another chat, or part of an answer of a kind
	// this package does not know. A caller must not read them as deleted.
	Unknown []int
}

// Messages asks about messages of a chat by id, and says for every id
// whether the message is there (Found.Messages), is explicitly gone
// (Found.Gone), or could not be told (Found.Unknown).
func (c *Client) Messages(ctx context.Context, peer PeerID, ids []int) (Found, error) {
	api, err := c.api()
	if err != nil {
		return Found{}, err
	}
	var out Found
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
				return Found{}, fmt.Errorf("%s: %w", peer, ErrPeerNotFound)
			}
			res, err = api.ChannelsGetMessages(ctx, &tg.ChannelsGetMessagesRequest{
				Channel: &tg.InputChannel{ChannelID: peer.ID, AccessHash: hash}, ID: input,
			})
		} else {
			// Private chats and basic groups share one id space: a message
			// of another chat under an id asked about is not this chat's.
			res, err = api.MessagesGetMessages(ctx, input)
		}
		if err != nil {
			return Found{}, fmt.Errorf("get messages of %s: %w", peer, err)
		}
		c.account(&out, peer, chunk, res)
	}
	return out, nil
}

// account sorts the ids of one request by what its answer says of each.
func (c *Client) account(out *Found, peer PeerID, asked []int, res tg.MessagesMessagesClass) {
	msgs, users, chats, ok := unpack(res)
	if !ok {
		// "Not modified", or a kind added since: nothing is known.
		out.Unknown = append(out.Unknown, asked...)
		return
	}
	peers, _ := c.remember(users, chats)
	out.Peers = append(out.Peers, peers...)
	want := make(map[int]bool, len(asked))
	for _, id := range asked {
		want[id] = true
	}
	selfID := c.selfID()
	for _, raw := range msgs {
		id := raw.GetID()
		if !want[id] {
			continue // not asked about, or answered twice
		}
		delete(want, id)
		if _, empty := raw.(*tg.MessageEmpty); empty {
			out.Gone = append(out.Gone, id)
			continue
		}
		if m, ok := convertMessage(raw, selfID); ok && m.Peer == peer {
			out.Messages = append(out.Messages, m)
		} else {
			out.Unknown = append(out.Unknown, id)
		}
	}
	for _, id := range asked {
		if want[id] {
			out.Unknown = append(out.Unknown, id)
		}
	}
}

// page converts a messages answer and records its peers.
func (c *Client) page(res tg.MessagesMessagesClass) Page {
	msgs, users, chats, _ := unpack(res)
	peers, _ := c.remember(users, chats)
	return Page{Messages: convertMessages(msgs, c.selfID()), Peers: peers}
}

// unpack is the messages of an answer with the users and chats they name;
// false for an answer that holds none ("not modified", or a kind added
// since).
func unpack(res tg.MessagesMessagesClass) ([]tg.MessageClass, []tg.UserClass, []tg.ChatClass, bool) {
	switch r := res.(type) {
	case *tg.MessagesMessages:
		return r.Messages, r.Users, r.Chats, true
	case *tg.MessagesMessagesSlice:
		return r.Messages, r.Users, r.Chats, true
	case *tg.MessagesChannelMessages:
		return r.Messages, r.Users, r.Chats, true
	}
	return nil, nil, nil, false
}
