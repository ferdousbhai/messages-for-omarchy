package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/draft"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tg"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgarchiver"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
)

func newSendCmd(f *rootFlags) *subcmd.Command {
	cmd := &subcmd.Command{Use: "send", Short: "Send a message; it is saved like any other"}
	addAccountFlag(cmd, f, "the Telegram account to send from, needed when several are linked")
	const toUsage = "@username, phone number (+14155551212), exact chat title, or a chat id from tgcli chats"

	var to, message, replyTo string
	var escapes bool
	text := &subcmd.Command{
		Use:   "text",
		Short: "Send a text message",
		Args:  subcmd.NoArgs,
		RunE: func(*subcmd.Command, []string) error {
			if escapes {
				message = cli.UnescapeMessage(message)
			}
			res, err := execute(f, request{Op: "send", Account: f.account, To: to, Text: message, ReplyTo: strings.TrimSpace(replyTo)})
			return cli.PrintSent(stdout, stderr, &f.mode, f.asJSON, res, err)
		},
	}
	text.Flags().StringVar(&to, "to", "", toUsage)
	text.Flags().StringVar(&message, "message", "", "message text")
	text.Flags().StringVar(&replyTo, "reply-to", "", "message id to reply to (quotes that message)")
	text.Flags().BoolVar(&escapes, "message-escapes", false, `interpret \n, \r and \t in --message`)
	_ = text.MarkFlagRequired("to")
	_ = text.MarkFlagRequired("message")

	var fileTo, path, caption, fileReplyTo string
	file := &subcmd.Command{
		Use:   "file",
		Short: "Send a photo or any other file",
		Args:  subcmd.NoArgs,
		RunE: func(*subcmd.Command, []string) error {
			abs, err := filepath.Abs(path)
			if err != nil {
				return err
			}
			res, err := execute(f, request{Op: "send", Account: f.account, To: fileTo, File: abs, Caption: caption, ReplyTo: strings.TrimSpace(fileReplyTo)})
			return cli.PrintSent(stdout, stderr, &f.mode, f.asJSON, res, err)
		},
	}
	file.Flags().StringVar(&fileTo, "to", "", toUsage)
	file.Flags().StringVar(&path, "file", "", "file to send")
	file.Flags().StringVar(&caption, "caption", "", "caption")
	file.Flags().StringVar(&fileReplyTo, "reply-to", "", "message id to reply to (quotes that message)")
	_ = file.MarkFlagRequired("to")
	_ = file.MarkFlagRequired("file")

	mdDraft := draft.SendFileCommand{
		Tool: "tgcli", Account: &f.account, JSON: &f.asJSON, Mode: &f.mode, Out: stdout, Warn: stderr,
		Resolve: func(sel, to string) (draft.Resolved, error) {
			return resolveDraftTarget(f, sel, to)
		},
		CheckReplyTo: func(account, chat, id string) error {
			return checkReplyTarget(f, account, chat, id)
		},
		Send: func(account string, fd draft.FileDraft) (any, error) {
			r := request{Op: "send", Account: account, To: fd.To, Text: fd.Text, ReplyTo: fd.ReplyTo}
			if fd.File != "" {
				r.Text, r.File, r.Caption = "", fd.File, fd.Text
			}
			return execute(f, r)
		},
	}.Cmd()

	cmd.AddCommand(text, file, mdDraft)
	return cmd
}

func resolveDraftTarget(f *rootFlags, sel, to string) (draft.Resolved, error) {
	reg, err := loadRegistry(f, false)
	if err != nil {
		return draft.Resolved{}, err
	}
	a, err := selectAccount(reg, sel)
	if err != nil {
		return draft.Resolved{}, err
	}
	store, err := openReadOnly(reg, a)
	if err != nil {
		return draft.Resolved{}, fmt.Errorf("%s: %w", a.Label(), err)
	}
	to = strings.TrimSpace(to)
	peer, err := resolveChat(store, to)
	if err == nil {
		info, _ := store.Info(peer)
		return draft.Resolved{Account: a.Folder, Chat: string(peer), Name: chatName(info)}, nil
	}
	if errors.Is(err, errSeveral) {
		return draft.Resolved{}, err
	}
	if target, ok := normalizeDirectTelegramTarget(to); ok {
		return draft.Resolved{Account: a.Folder, Chat: target}, nil
	}
	return draft.Resolved{}, err
}

func normalizeDirectTelegramTarget(to string) (string, bool) {
	to = strings.TrimSpace(to)
	if strings.HasPrefix(to, "@") && len(to) > 1 && !strings.ContainsAny(to, " \t\r\n/#") && !strings.ContainsFunc(to, unicode.IsControl) {
		return to, true
	}
	if strings.HasPrefix(to, "+") && strings.Trim(to, "+0123456789 -()") == "" {
		digits := strings.Map(func(r rune) rune {
			if r >= '0' && r <= '9' {
				return r
			}
			return -1
		}, to)
		if digits != "" {
			return "+" + digits, true
		}
	}
	return "", false
}

func doSend(ctx context.Context, a *account, r request) (any, error) {
	if err := a.waitConnected(ctx); err != nil { // also in a sync that is reconnecting
		return nil, err
	}
	to, err := resolveRecipient(ctx, a, r.To)
	if err != nil {
		return nil, err
	}
	replyID := 0
	if rawReply := strings.TrimSpace(r.ReplyTo); rawReply != "" {
		replyID, err = replyTargetForAccount(a, tgarchiver.StorePeer(to.PeerID), rawReply)
		if err != nil {
			return nil, err
		}
	}
	if r.Undraft {
		// A draft of Telegram's is sent as Telegram has it now, or not at all.
		if err := draftIsCurrent(ctx, a, to.PeerID, r.Text, replyID); err != nil {
			return nil, err
		}
	}
	// gone is for a failure after the message went out: its draft is taken
	// away all the same, and the failure says that it went.
	gone := func(err error) error {
		if r.Undraft {
			undraft(ctx, a, map[string]any{}, threadID(to.PeerID))
		}
		return draft.Sent(err)
	}
	var msg tg.Message
	if r.File == "" {
		msg, err = a.tg.SendText(ctx, to.PeerID, r.Text, replyID)
	} else {
		// Looked at in the sync, which must not block on a pipe.
		st, serr := os.Stat(r.File)
		switch {
		case serr != nil:
			return nil, serr
		case !st.Mode().IsRegular():
			return nil, fmt.Errorf("%s is not a regular file", r.File)
		}
		msg, err = a.tg.SendFile(ctx, to.PeerID, r.File, r.Caption, replyID)
	}
	if errors.Is(err, tg.ErrSent) {
		return nil, gone(err)
	}
	if errors.Is(err, tg.ErrEditNotFound) {
		return nil, out.NotFound(err)
	}
	if err != nil {
		return nil, err
	}
	if err := a.arc.RecordSent(msg, r.File); err != nil {
		return nil, gone(fmt.Errorf("sent as message %d, but not saved: %w", msg.ID, err))
	}
	if r.File != "" {
		// Its file is in the folder when the command returns, if it can be.
		wait, cancel := context.WithTimeout(ctx, time.Minute)
		a.arc.WaitMediaMessage(wait, tgarchiver.StorePeer(to.PeerID), int64(msg.ID))
		cancel()
		a.arc.Flush() // and its message points to it
	}
	res := map[string]any{"id": msg.ID, "chat": chatLabel(to), "thread": threadID(to.PeerID)}
	if replyID > 0 {
		res["reply_to"] = strconv.Itoa(replyID)
	}
	if r.Undraft {
		undraft(ctx, a, res, threadID(to.PeerID))
	}
	return res, nil
}

// replyTargetInStore validates that rawID is a replyable message in the saved
// chat named by target.
func replyTargetInStore(store *tgexport.Store, target, rawID string) (int, error) {
	peer, err := resolveChat(store, target)
	if err != nil {
		return 0, err
	}
	msgID, err := parseMessageID(rawID)
	if err != nil {
		return 0, err
	}
	chat, err := store.Chat(peer)
	if err != nil {
		return 0, err
	}
	m, err := chat.Message(msgID)
	if errors.Is(err, tgexport.ErrNotFound) {
		return 0, out.WithHint(out.NotFound(fmt.Errorf("no message %d in this chat (ids: `tgcli messages --chat <chat> --json`)", msgID)), "Nothing was sent; Try: tgcli messages --chat \"<name>\" --json")
	}
	if err != nil {
		return 0, err
	}
	if m == nil || m.Type != tgexport.TypeMessage || m.Actor != nil {
		return 0, out.WithHint(out.Usage(errors.New("that line is not a message")), "Nothing was sent; pick a text or media message id from `tgcli messages --chat \"<name>\" --json`")
	}
	return int(msgID), nil
}

// replyTargetForAccount validates that rawID is a replyable message in peer
// against the archiver's current view (including queued unflushed changes).
func replyTargetForAccount(a *account, peer tgexport.PeerID, rawID string) (int, error) {
	if _, ok := a.store.Info(peer); !ok {
		return 0, out.WithHint(out.NotFound(fmt.Errorf("no saved chat %q (cannot reply to a message in an unsaved chat)", peer)), "Nothing was sent; Try: tgcli chats")
	}
	msgID, err := parseMessageID(rawID)
	if err != nil {
		return 0, err
	}
	m, _, err := a.arc.Message(peer, msgID)
	if errors.Is(err, tgexport.ErrNotFound) {
		return 0, out.WithHint(out.NotFound(fmt.Errorf("no message %d in this chat (ids: `tgcli messages --chat <chat> --json`)", msgID)), "Nothing was sent; Try: tgcli messages --chat \"<name>\" --json")
	}
	if err != nil {
		return 0, err
	}
	if m == nil || m.Type != tgexport.TypeMessage || m.Actor != nil {
		return 0, out.WithHint(out.Usage(errors.New("that line is not a message")), "Nothing was sent; pick a text or media message id from `tgcli messages --chat \"<name>\" --json`")
	}
	return int(msgID), nil
}

// checkReplyTarget validates offline that id is a replyable message in chat of
// account sel.
func checkReplyTarget(f *rootFlags, sel, chat, id string) error {
	reg, err := loadRegistry(f, false)
	if err != nil {
		return err
	}
	a, err := selectAccount(reg, sel)
	if err != nil {
		return err
	}
	store, err := openReadOnly(reg, a)
	if err != nil {
		return fmt.Errorf("%s: %w", a.Label(), err)
	}
	_, err = replyTargetInStore(store, chat, id)
	return err
}

// threadID is a chat's id as `tgcli chats` and `watch` print it, and as the
// export names it: "user123", "chat123", "channel123".
func threadID(p tg.PeerID) string { return string(tgarchiver.StorePeer(p)) }

func chatLabel(p tg.Peer) string {
	if name := p.Name(); name != "" {
		return name
	}
	if p.Username != "" {
		return "@" + p.Username
	}
	return threadID(p.PeerID)
}

// resolveRecipient finds who --to names: a username, a phone number, an
// exact chat title, or a chat id. A title several chats have is refused,
// with the chats listed.
func resolveRecipient(ctx context.Context, a *account, to string) (tg.Peer, error) {
	to = strings.TrimSpace(to)
	if to == "" {
		return tg.Peer{}, errors.New("recipient is required")
	}
	target := to
	if id, ok := tgarchiver.TGPeer(tgexport.PeerID(to)); ok {
		target = id.String()
	}
	p, err := a.tg.Resolve(ctx, target)
	var several *tg.AmbiguousPeerError
	switch {
	case errors.As(err, &several):
		var opts []string
		for _, m := range several.Matches {
			opt := fmt.Sprintf("%s (%s, %s", chatLabel(m), m.Kind, threadID(m.PeerID))
			if m.Username != "" {
				opt += ", @" + m.Username
			}
			opts = append(opts, opt+")")
		}
		return tg.Peer{}, out.WithHint(
			out.Ambiguous(fmt.Errorf("%q matches several chats: %s; pass one's id or @username to --to", to, strings.Join(opts, "; "))),
			"Nothing was sent; pass the chat's id or @username (Try: tgcli chats --json)",
		)
	case errors.Is(err, tg.ErrPeerNotFound):
		return tg.Peer{}, out.WithHint(
			out.NotFound(fmt.Errorf("no chat %q; use a @username, a phone number, the exact title, or an id from `tgcli chats`", to)),
			"Nothing was sent; Try: tgcli chats",
		)
	}
	return p, err
}
