package tg

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gotd/td/telegram/uploader"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

// Sending is the one thing here that is not passive, and it only happens
// when the caller asks. Nothing is sent around it: no typing indicator
// before and no read receipt for the chat written to.

// Block has Telegram block a user: they can no longer write to the account.
// Like sending, it only happens when the caller asks. Groups and channels
// cannot be blocked.
func (c *Client) Block(ctx context.Context, user PeerID) error {
	if user.Type != PeerUser {
		return fmt.Errorf("%s is not a user: only a user can be blocked", user)
	}
	api, err := c.api()
	if err != nil {
		return err
	}
	peer, err := c.inputPeer(user)
	if err != nil {
		return err
	}
	if _, err := api.ContactsBlock(ctx, &tg.ContactsBlockRequest{ID: peer}); err != nil {
		return fmt.Errorf("block %s: %w", user, err)
	}
	return nil
}

// SaveDraft writes text (and optional replyTo message ID) as a chat's draft
// on Telegram, which the account's other devices show in the chat's message
// box; "" takes the draft away. Nobody else sees a draft: nothing is sent,
// and no typing is shown.
func (c *Client) SaveDraft(ctx context.Context, to PeerID, text string, replyTo int) error {
	api, err := c.api()
	if err != nil {
		return err
	}
	peer, err := c.inputPeer(to)
	if err != nil {
		return err
	}
	req := &tg.MessagesSaveDraftRequest{Peer: peer, Message: text}
	if text != "" && replyTo > 0 {
		req.SetReplyTo(&tg.InputReplyToMessage{ReplyToMsgID: replyTo})
	}
	if _, err := api.MessagesSaveDraft(ctx, req); err != nil {
		return fmt.Errorf("save the draft: %w", err)
	}
	return nil
}

// ErrSent is a send that failed after Telegram took the message: it went
// out, and sent again it would arrive twice.
var ErrSent = errors.New("the message was sent")

// EditWindow is how long after sending Telegram lets a user edit a message
// in a chat other than Saved Messages.
const EditWindow = 48 * time.Hour

var (
	// ErrEditExpired: the message is older than Telegram lets be edited.
	ErrEditExpired = errors.New("Telegram no longer takes an edit to that message")
	// ErrEditNotFound: Telegram no longer has that message in the chat.
	ErrEditNotFound = errors.New("that message is not in this chat on Telegram")
	// ErrEditNotAllowed: Telegram refused to edit the message (not yours, read-only chat, etc.).
	ErrEditNotAllowed = errors.New("Telegram would not edit that message")
	// ErrNotModified: the new text matches what Telegram already has.
	ErrNotModified = errors.New("the message already has that text")
)

// Draft asks Telegram for a chat's draft as it is now: its text, "" for
// none, its optional reply-to message ID (0 for none), and when it was
// written or taken away. Nothing is marked read by asking.
func (c *Client) Draft(ctx context.Context, of PeerID) (string, int, time.Time, error) {
	api, err := c.api()
	if err != nil {
		return "", 0, time.Time{}, err
	}
	peer, err := c.inputPeer(of)
	if err != nil {
		return "", 0, time.Time{}, err
	}
	res, err := api.MessagesGetPeerDialogs(ctx, []tg.InputDialogPeerClass{&tg.InputDialogPeer{Peer: peer}})
	if err != nil {
		return "", 0, time.Time{}, fmt.Errorf("ask for the draft: %w", err)
	}
	for _, d := range res.Dialogs {
		if d, ok := d.(*tg.Dialog); ok && convertPeerID(d.Peer) == of {
			text, replyTo, date := convertDraft(d.Draft)
			return text, replyTo, date, nil
		}
	}
	// Not "no draft": that would be taken for a draft that went.
	return "", 0, time.Time{}, fmt.Errorf("ask for the draft: Telegram's answer did not include the chat %s", of)
}

// randomID is the id Telegram uses to drop a request it has already seen,
// so a message retried after a lost answer is not delivered twice.
func randomID() (int64, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 0, err
	}
	return int64(binary.LittleEndian.Uint64(b[:])), nil
}

// SendText sends a plain text message (optionally quoting replyTo when > 0)
// and returns it as sent.
func (c *Client) SendText(ctx context.Context, to PeerID, text string, replyTo int) (Message, error) {
	if strings.TrimSpace(text) == "" {
		return Message{}, errors.New("message text is empty")
	}
	api, err := c.api()
	if err != nil {
		return Message{}, err
	}
	peer, err := c.inputPeer(to)
	if err != nil {
		return Message{}, err
	}
	id, err := randomID()
	if err != nil {
		return Message{}, err
	}
	req := &tg.MessagesSendMessageRequest{Peer: peer, Message: text, RandomID: id}
	if replyTo > 0 {
		req.SetReplyTo(&tg.InputReplyToMessage{ReplyToMsgID: replyTo})
	}
	res, err := api.MessagesSendMessage(ctx, req)
	if err != nil {
		if replyTo > 0 && tgerr.Is(err, "REPLY_MESSAGE_ID_INVALID", "MESSAGE_ID_INVALID") {
			return Message{}, fmt.Errorf("%w: %v", ErrEditNotFound, err)
		}
		return Message{}, fmt.Errorf("send message: %w", err)
	}
	return c.sent(res, id, to, text, replyTo)
}

// EditText changes the text of a sent message and returns it as edited.
func (c *Client) EditText(ctx context.Context, to PeerID, id int, text string) (Message, error) {
	if strings.TrimSpace(text) == "" {
		return Message{}, errors.New("message text is empty")
	}
	api, err := c.api()
	if err != nil {
		return Message{}, err
	}
	peer, err := c.inputPeer(to)
	if err != nil {
		return Message{}, err
	}
	res, err := api.MessagesEditMessage(ctx, &tg.MessagesEditMessageRequest{Peer: peer, ID: id, Message: text})
	if err != nil {
		switch {
		case tgerr.Is(err, "MESSAGE_EDIT_TIME_EXPIRED"):
			return Message{}, fmt.Errorf("%w: %v", ErrEditExpired, err)
		case tgerr.Is(err, "MESSAGE_ID_INVALID"):
			return Message{}, fmt.Errorf("%w: %v", ErrEditNotFound, err)
		case tgerr.Is(err, "MESSAGE_NOT_MODIFIED"):
			return Message{}, fmt.Errorf("%w: %v", ErrNotModified, err)
		case tgerr.Is(err, "MESSAGE_AUTHOR_REQUIRED", "CHAT_WRITE_FORBIDDEN", "CHAT_ADMIN_REQUIRED", "MESSAGE_EMPTY"):
			return Message{}, fmt.Errorf("%w: %v", ErrEditNotAllowed, err)
		}
		return Message{}, fmt.Errorf("edit message: %w", err)
	}
	return c.edited(res, to, id, text), nil
}

// updates is what an answer of Telegram's updates, and the peers it
// names, which are remembered.
func (c *Client) updates(res tg.UpdatesClass) ([]tg.UpdateClass, []Peer) {
	switch r := res.(type) {
	case *tg.Updates:
		peers, _ := c.remember(r.Users, r.Chats)
		return r.Updates, peers
	case *tg.UpdatesCombined:
		peers, _ := c.remember(r.Users, r.Chats)
		return r.Updates, peers
	case *tg.UpdateShort:
		return []tg.UpdateClass{r.Update}, nil
	}
	return nil, nil
}

// edited finds the edited message in Telegram's answer.
func (c *Client) edited(res tg.UpdatesClass, to PeerID, id int, text string) Message {
	selfID := c.selfID()
	ups, _ := c.updates(res)
	for _, u := range ups {
		var raw tg.MessageClass
		switch u := u.(type) {
		case *tg.UpdateEditMessage:
			raw = u.Message
		case *tg.UpdateEditChannelMessage:
			raw = u.Message
		default:
			continue
		}
		msg, ok := convertMessage(raw, selfID)
		if ok && msg.Peer == to && msg.ID == id {
			return msg
		}
	}
	return Message{
		ID: id, Peer: to, From: PeerID{Type: PeerUser, ID: selfID}, Out: true,
		EditDate: time.Now(), Text: text,
	}
}

var (
	// ErrReactionInvalid: Telegram does not take that emoji as a reaction
	// in the chat (each chat may allow only some).
	ErrReactionInvalid = errors.New("Telegram does not take that emoji as a reaction in this chat")
	// ErrReactNotAllowed: Telegram refused the reaction (reactions off in
	// the chat, a read-only chat, more reactions than the account may give).
	ErrReactNotAllowed = errors.New("Telegram would not take a reaction to that message")
)

// Emoticon is emoji as Telegram names its reactions: without the
// variation selector a phone's picker adds ("❤️" is "❤" there).
func Emoticon(emoji string) string { return strings.ReplaceAll(emoji, "\ufe0f", "") }

// React puts emoji on message id of to in place of the account's reaction
// there, or with emoji "" takes it away, and returns the message's
// reactions as Telegram now has them: nil when its answer did not say,
// which a later update of the chat then does.
func (c *Client) React(ctx context.Context, to PeerID, id int, emoji string) (*ReactionsChanged, error) {
	api, err := c.api()
	if err != nil {
		return nil, err
	}
	peer, err := c.inputPeer(to)
	if err != nil {
		return nil, err
	}
	req := &tg.MessagesSendReactionRequest{Peer: peer, MsgID: id}
	if emoji != "" {
		req.Reaction = []tg.ReactionClass{&tg.ReactionEmoji{Emoticon: Emoticon(emoji)}}
	}
	res, err := api.MessagesSendReaction(ctx, req)
	switch {
	case tgerr.Is(err, "MESSAGE_NOT_MODIFIED"): // already so: what Telegram has is asked
		res, err = api.MessagesGetMessagesReactions(ctx, &tg.MessagesGetMessagesReactionsRequest{Peer: peer, ID: []int{id}})
	case tgerr.Is(err, "MESSAGE_ID_INVALID"):
		return nil, fmt.Errorf("%w: %v", ErrEditNotFound, err)
	case tgerr.Is(err, "REACTION_INVALID", "REACTION_EMPTY"):
		return nil, fmt.Errorf("%w: %v", ErrReactionInvalid, err)
	case tgerr.Is(err, "REACTIONS_TOO_MANY", "PREMIUM_ACCOUNT_REQUIRED", "CHAT_WRITE_FORBIDDEN", "CHAT_ADMIN_REQUIRED", "USER_BANNED_IN_CHANNEL", "CHANNEL_PRIVATE"):
		return nil, fmt.Errorf("%w: %v", ErrReactNotAllowed, err)
	}
	if err != nil {
		return nil, fmt.Errorf("send reaction: %w", err)
	}
	return c.reacted(res, to, id), nil
}

// reacted finds the message's reactions in Telegram's answer.
func (c *Client) reacted(res tg.UpdatesClass, to PeerID, id int) *ReactionsChanged {
	ups, peers := c.updates(res)
	for _, u := range ups {
		if u, ok := u.(*tg.UpdateMessageReactions); ok && convertPeerID(u.Peer) == to && u.MsgID == id {
			return &ReactionsChanged{Peer: to, MessageID: id, Reactions: convertReactions(u.Reactions), Peers: peers}
		}
	}
	return nil
}

// photoLimit is the largest file Telegram accepts as a photo.
const photoLimit = 10 << 20

// SendFile sends a file with an optional caption and optional replyTo message
// ID. A JPEG or PNG is sent as a photo, as the apps do; anything else, and an
// image Telegram will not take as a photo (too large, extreme proportions), is
// sent as a document under its own file name.
func (c *Client) SendFile(ctx context.Context, to PeerID, path, caption string, replyTo int) (Message, error) {
	api, err := c.api()
	if err != nil {
		return Message{}, err
	}
	peer, err := c.inputPeer(to)
	if err != nil {
		return Message{}, err
	}
	mimeType, size, err := sniff(path)
	if err != nil {
		return Message{}, err
	}
	file, err := uploader.NewUploader(api).FromPath(ctx, path)
	if err != nil {
		return Message{}, fmt.Errorf("upload %s: %w", filepath.Base(path), err)
	}
	document := &tg.InputMediaUploadedDocument{
		File:       file,
		MimeType:   mimeType,
		Attributes: []tg.DocumentAttributeClass{&tg.DocumentAttributeFilename{FileName: filepath.Base(path)}},
	}
	send := func(media tg.InputMediaClass) (Message, error) {
		id, err := randomID()
		if err != nil {
			return Message{}, err
		}
		req := &tg.MessagesSendMediaRequest{
			Peer: peer, Media: media, Message: caption, RandomID: id,
		}
		if replyTo > 0 {
			req.SetReplyTo(&tg.InputReplyToMessage{ReplyToMsgID: replyTo})
		}
		res, err := api.MessagesSendMedia(ctx, req)
		if err != nil {
			if replyTo > 0 && tgerr.Is(err, "REPLY_MESSAGE_ID_INVALID", "MESSAGE_ID_INVALID") {
				return Message{}, fmt.Errorf("%w: %v", ErrEditNotFound, err)
			}
			return Message{}, err
		}
		return c.sent(res, id, to, caption, replyTo)
	}

	if (mimeType == "image/jpeg" || mimeType == "image/png") && size <= photoLimit {
		msg, err := send(&tg.InputMediaUploadedPhoto{File: file})
		if err == nil {
			return msg, nil
		}
		// The uploaded parts are still there: the same file goes out as
		// a document.
		if !tgerr.Is(err, "PHOTO_INVALID_DIMENSIONS", "PHOTO_SAVE_FILE_INVALID", "PHOTO_EXT_INVALID", "IMAGE_PROCESS_FAILED") {
			return Message{}, fmt.Errorf("send photo: %w", err)
		}
	}
	msg, err := send(document)
	if err != nil {
		return Message{}, fmt.Errorf("send file: %w", err)
	}
	return msg, nil
}

// sniff returns a file's content type and size. The content decides, as a
// renamed file would otherwise be sent as the wrong thing; the extension
// only names what the content does not give away.
func sniff(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", 0, err
	}
	if info.IsDir() {
		return "", 0, fmt.Errorf("%s is a directory", path)
	}
	head := make([]byte, 512)
	n, err := io.ReadFull(f, head)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return "", 0, err
	}
	mimeType, _, _ := strings.Cut(http.DetectContentType(head[:n]), ";")
	if mimeType == "application/octet-stream" || mimeType == "text/plain" {
		if byExt, _, _ := strings.Cut(mime.TypeByExtension(filepath.Ext(path)), ";"); byExt != "" {
			mimeType = byExt
		}
	}
	return mimeType, info.Size(), nil
}

// sent finds the message just sent in Telegram's answer.
func (c *Client) sent(res tg.UpdatesClass, random int64, to PeerID, text string, replyTo int) (Message, error) {
	selfID := c.selfID()
	var ups []tg.UpdateClass
	switch r := res.(type) {
	case *tg.UpdateShortSentMessage:
		// The short answer to a private or basic-group message: only what
		// the client does not know already.
		msg := Message{
			ID: r.ID, Peer: to, From: PeerID{Type: PeerUser, ID: selfID}, Out: true,
			Date: unix(r.Date), Text: text, Entities: convertEntities(r.Entities),
			Media: convertMedia(r.Media), TTLPeriod: r.TTLPeriod,
		}
		if replyTo > 0 {
			msg.ReplyTo = &Reply{MessageID: replyTo}
		}
		return msg, nil
	case *tg.Updates:
		ups = r.Updates
		c.remember(r.Users, r.Chats)
	case *tg.UpdatesCombined:
		ups = r.Updates
		c.remember(r.Users, r.Chats)
	case *tg.UpdateShort:
		ups = []tg.UpdateClass{r.Update}
	}
	id := 0
	for _, u := range ups {
		if m, ok := u.(*tg.UpdateMessageID); ok && m.RandomID == random {
			id = m.ID
		}
	}
	for _, u := range ups {
		var raw tg.MessageClass
		switch u := u.(type) {
		case *tg.UpdateNewMessage:
			raw = u.Message
		case *tg.UpdateNewChannelMessage:
			raw = u.Message
		default:
			continue
		}
		msg, ok := convertMessage(raw, selfID)
		if !ok {
			continue
		}
		// The answer can carry other people's messages (or messages in
		// channels whose IDs are independent of this chat's) that arrived in
		// the same moment. Match the target peer as well as the id.
		if msg.Peer == to && (msg.ID == id || (id == 0 && msg.Out)) {
			return msg, nil
		}
	}
	return Message{}, fmt.Errorf("%w, but Telegram's answer (%T) did not include it", ErrSent, res)
}

// SetArchived moves a chat into Telegram's archive folder, or out of it, on
// every device of the account. Nobody in the chat is told. Like sending, it
// only happens when the caller asks.
func (c *Client) SetArchived(ctx context.Context, chat PeerID, archived bool) error {
	api, err := c.api()
	if err != nil {
		return err
	}
	peer, err := c.inputPeer(chat)
	if err != nil {
		return err
	}
	folder := 0
	if archived {
		folder = archiveFolder
	}
	_, err = api.FoldersEditPeerFolders(ctx, []tg.InputFolderPeer{{Peer: peer, FolderID: folder}})
	if err != nil {
		return fmt.Errorf("archive %s: %w", chat, err)
	}
	return nil
}
