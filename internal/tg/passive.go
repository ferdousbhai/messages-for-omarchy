package tg

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"
)

// ErrForbiddenRequest is a request this client never sends: one that would
// mark something as read, show typing, or set the account online. (Marking
// a chat read when the owner asks for exactly that is MarkRead, below.)
var ErrForbiddenRequest = errors.New("request would reveal activity (read receipt, typing or online status)")

// forbiddenMethods are the methods that tell other people what the account
// is doing. The tool saves chats without the owner having read them, so none
// of them may ever be sent; gotd itself sends none on its own (it has no
// online-status setting: an account is only shown online when a client calls
// account.updateStatus, which gotd leaves to the application).
//
// This is the only file that may name them. A test scans the rest of the
// package for these names, in TL and in Go spelling.
var forbiddenMethods = map[string]bool{
	"messages.readHistory":          true,
	"channels.readHistory":          true,
	"messages.readMessageContents":  true,
	"channels.readMessageContents":  true,
	"messages.readMentions":         true,
	"messages.readReactions":        true,
	"messages.readDiscussion":       true,
	"messages.readEncryptedHistory": true,
	"messages.readSavedHistory":     true,
	"messages.readPollVotes":        true,
	"messages.markDialogUnread":     true,
	"messages.getMessagesViews":     true, // can count a view
	// Acknowledgements and reports of what was seen or done on this device.
	"messages.receivedMessages":           true,
	"messages.receivedQueue":              true,
	"messages.sendScreenshotNotification": true,
	"messages.reportReadMetrics":          true,
	"messages.viewSponsoredMessage":       true,
	"messages.clickSponsoredMessage":      true,
	"phone.receivedCall":                  true,
	"messages.setTyping":                  true,
	"messages.setEncryptedTyping":         true,
	"account.updateStatus":                true,
	"stories.readStories":                 true,
	"stories.incrementStoryViews":         true,
}

// passiveGuard refuses forbidden methods before they reach the connection.
// It is the outermost middleware, so nothing in this package or in gotd's
// helpers can get past it.
type passiveGuard struct{}

// reveals reports whether a method reveals activity: one of the list, or
// one named like them (a "read…", "received…" or "…Typing" method Telegram
// adds later is refused before anyone lists it).
//
// The guard is a deny-list, not a list of the few methods this tool calls:
// gotd makes requests of its own through the same path (key exchange,
// configuration, moving to another data center, files from the CDN, update
// differences), which ones depends on what Telegram answers, and those
// answers cannot be had without a real connection. A method missed from
// such an allow-list would break logins or downloads in ways no offline
// test shows.
func reveals(name string) bool {
	if forbiddenMethods[name] {
		return true
	}
	_, method, _ := strings.Cut(name, ".")
	return strings.HasPrefix(method, "read") || strings.HasPrefix(method, "received") || strings.HasSuffix(method, "Typing")
}

func (passiveGuard) Handle(next tg.Invoker) telegram.InvokeFunc {
	return func(ctx context.Context, input bin.Encoder, output bin.Decoder) error {
		if name := methodName(input); reveals(name) && !(asked(ctx) && markReadMethods[name]) {
			return fmt.Errorf("%s: %w", name, ErrForbiddenRequest)
		}
		return next.Invoke(ctx, input, output)
	}
}

// markReadMethods are the forbidden methods MarkRead, and nothing else, may
// send: the ones that say a chat was read.
var markReadMethods = map[string]bool{
	"messages.readHistory":      true,
	"channels.readHistory":      true,
	"messages.markDialogUnread": true,
}

// ownerAsked marks the context of a request the owner asked for by name.
// Only MarkRead sets it, so no other code path gets past the guard.
type ownerAsked struct{}

func asked(ctx context.Context) bool { return ctx.Value(ownerAsked{}) != nil }

// MarkRead tells Telegram the account has read a chat up to message maxID,
// as opening the chat in an app does: the account's other devices stop
// showing it unread, and the people in it see their messages read. With
// unmark it also takes away the chat's manual "mark as unread". A maxID of
// 0 reads nothing: only the mark is taken away, if unmark asks.
//
// It is the one request of this package that reveals activity, and it is
// only for the owner's explicit command: nothing may call it because
// messages were saved, listed or printed.
func (c *Client) MarkRead(ctx context.Context, peer PeerID, maxID int, unmark bool) error {
	api, err := c.api()
	if err != nil {
		return err
	}
	input, err := c.inputPeer(peer)
	if err != nil {
		return err
	}
	ctx = context.WithValue(ctx, ownerAsked{}, true)
	switch ch, isChannel := input.(*tg.InputPeerChannel); {
	case maxID <= 0:
		// Nothing to read up to: Telegram would take 0 as everything.
	case isChannel:
		// A supergroup or channel keeps its own read state.
		_, err = api.ChannelsReadHistory(ctx, &tg.ChannelsReadHistoryRequest{
			Channel: &tg.InputChannel{ChannelID: ch.ChannelID, AccessHash: ch.AccessHash}, MaxID: maxID,
		})
	default:
		// The answer moves the account's update counter on. It is not
		// passed to the updates manager, which notices the step it missed
		// with the next update and asks Telegram for the difference.
		_, err = api.MessagesReadHistory(ctx, &tg.MessagesReadHistoryRequest{Peer: input, MaxID: maxID})
	}
	if err != nil {
		return fmt.Errorf("mark %s read: %w", peer, err)
	}
	if unmark {
		if _, err := api.MessagesMarkDialogUnread(ctx, &tg.MessagesMarkDialogUnreadRequest{Peer: &tg.InputDialogPeer{Peer: input}}); err != nil {
			return fmt.Errorf("unmark %s: %w", peer, err)
		}
	}
	return nil
}
