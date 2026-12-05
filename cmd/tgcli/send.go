package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/draft"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tg"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgarchiver"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
	"github.com/spf13/cobra"
)

func newSendCmd(f *rootFlags) *cobra.Command {
	cmd := &cobra.Command{Use: "send", Short: "Send a message; it is saved like any other"}
	addAccountFlag(cmd, f, "the Telegram account to send from, needed when several are linked")
	const toUsage = "@username, phone number (+14155551212), exact chat title, or a chat id from tgcli chats"

	var to, message string
	text := &cobra.Command{
		Use:   "text",
		Short: "Send a text message",
		RunE: func(*cobra.Command, []string) error {
			res, err := execute(f, request{Op: "send", Account: f.account, To: to, Text: message})
			return printSent(f, res, err)
		},
	}
	text.Flags().StringVar(&to, "to", "", toUsage)
	text.Flags().StringVar(&message, "message", "", "message text")
	_ = text.MarkFlagRequired("to")
	_ = text.MarkFlagRequired("message")

	var fileTo, path, caption string
	file := &cobra.Command{
		Use:   "file",
		Short: "Send a photo or any other file",
		RunE: func(*cobra.Command, []string) error {
			abs, err := filepath.Abs(path)
			if err != nil {
				return err
			}
			res, err := execute(f, request{Op: "send", Account: f.account, To: fileTo, File: abs, Caption: caption})
			return printSent(f, res, err)
		},
	}
	file.Flags().StringVar(&fileTo, "to", "", toUsage)
	file.Flags().StringVar(&path, "file", "", "file to send")
	file.Flags().StringVar(&caption, "caption", "", "caption")
	_ = file.MarkFlagRequired("to")
	_ = file.MarkFlagRequired("file")

	cmd.AddCommand(text, file)
	return cmd
}

func printSent(f *rootFlags, res any, err error) error {
	if err != nil {
		return err
	}
	m, isMap := res.(map[string]any)
	if f.asJSON || !isMap {
		summary := "sent"
		if isMap {
			summary = fmt.Sprintf("sent %v to %v", m["id"], m["chat"])
		}
		return f.mode.Write(stdout, out.Result{Data: res, Summary: summary})
	}
	fmt.Fprintf(stdout, "Sent %v to %s\n", m["id"], plain(fmt.Sprint(m["chat"])))
	return nil
}

func doSend(ctx context.Context, a *account, r request) (any, error) {
	if err := a.waitConnected(ctx); err != nil { // also in a sync that is reconnecting
		return nil, err
	}
	to, err := resolveRecipient(ctx, a, r.To)
	if err != nil {
		return nil, err
	}
	if r.Undraft {
		// A draft of Telegram's is sent as Telegram has it now, or not at all.
		if err := draftIsCurrent(ctx, a, to.PeerID, r.Text); err != nil {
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
		msg, err = a.tg.SendText(ctx, to.PeerID, r.Text)
	} else {
		// Looked at in the sync, which must not block on a pipe.
		st, serr := os.Stat(r.File)
		switch {
		case serr != nil:
			return nil, serr
		case !st.Mode().IsRegular():
			return nil, fmt.Errorf("%s is not a regular file", r.File)
		}
		msg, err = a.tg.SendFile(ctx, to.PeerID, r.File, r.Caption)
	}
	if errors.Is(err, tg.ErrSent) {
		return nil, gone(err)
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
		a.arc.WaitMedia(wait)
		cancel()
		a.arc.Flush() // and its message points to it
	}
	res := map[string]any{"id": msg.ID, "chat": chatLabel(to), "thread": threadID(to.PeerID)}
	if r.Undraft {
		undraft(ctx, a, res, threadID(to.PeerID))
	}
	return res, nil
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
		return tg.Peer{}, out.Ambiguous(fmt.Errorf("%q matches several chats: %s; pass one's id or @username to --to", to, strings.Join(opts, "; ")))
	case errors.Is(err, tg.ErrPeerNotFound):
		return tg.Peer{}, fmt.Errorf("no chat %q; use a @username, a phone number, the exact title, or an id from `tgcli chats`", to)
	}
	return p, err
}
