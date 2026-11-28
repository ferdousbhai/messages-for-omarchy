package tg

import (
	"context"
	"errors"
	"fmt"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"
)

// ErrForbiddenRequest is a request this client never sends: one that would
// mark something as read, show typing, or set the account online.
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
	"messages.setTyping":            true,
	"messages.setEncryptedTyping":   true,
	"account.updateStatus":          true,
	"stories.readStories":           true,
	"stories.incrementStoryViews":   true,
}

// passiveGuard refuses forbidden methods before they reach the connection.
// It is the outermost middleware, so nothing in this package or in gotd's
// helpers can get past it.
type passiveGuard struct{}

func (passiveGuard) Handle(next tg.Invoker) telegram.InvokeFunc {
	return func(ctx context.Context, input bin.Encoder, output bin.Decoder) error {
		if name := methodName(input); forbiddenMethods[name] {
			return fmt.Errorf("%s: %w", name, ErrForbiddenRequest)
		}
		return next.Invoke(ctx, input, output)
	}
}
