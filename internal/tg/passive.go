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
		if name := methodName(input); reveals(name) {
			return fmt.Errorf("%s: %w", name, ErrForbiddenRequest)
		}
		return next.Invoke(ctx, input, output)
	}
}
