package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tg"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgarchiver"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
)

func newEditCmd(f *rootFlags) *subcmd.Command {
	var chat, id, message string
	var escapes bool
	cmd := &subcmd.Command{
		Use:   "edit",
		Short: "Change the text of a message you sent, as editing it on Telegram does",
		Long: `Changes the text of one of your own text messages for everyone in the chat,
as "Edit" on Telegram does: their clients show the new text, marked edited,
and so does the chat's folder here. Telegram takes an edit for 48 hours
after the message was sent (no time limit in Saved Messages); an older one
is refused, as are someone else's messages, forwarded messages, and messages
with a file or attachment.

--id is the message's id, as ` + "`tgcli messages --chat <chat> --json`" + ` and
` + "`tgcli search`" + ` print it ("from_me": true).`,
		Args: subcmd.NoArgs,
		RunE: func(*subcmd.Command, []string) error {
			if escapes {
				message = cli.UnescapeMessage(message)
			}
			res, err := execute(f, request{Op: "edit", Account: f.account, Chat: chat, ID: id, Text: message})
			return cli.PrintEdited(stdout, &f.mode, f.asJSON, res, err)
		},
	}
	addAccountFlag(cmd, f, oneAccountUsage)
	cmd.Flags().StringVar(&chat, "chat", "", "the chat: its title, folder name or id (user…, chat…, channel…)")
	cmd.Flags().StringVar(&id, "id", "", "the message's id")
	cmd.Flags().StringVar(&message, "message", "", "the new text")
	cmd.Flags().BoolVar(&escapes, "message-escapes", false, `interpret \n, \r and \t in --message`)
	_ = cmd.MarkFlagRequired("chat")
	_ = cmd.MarkFlagRequired("id")
	_ = cmd.MarkFlagRequired("message")
	return cmd
}

var editNow = time.Now

func parseMessageID(raw string) (int64, error) {
	raw = strings.TrimSpace(raw)
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n <= 0 || n > math.MaxInt32 {
		return 0, out.WithHint(out.NotFound(fmt.Errorf("no message %q in this chat (ids: `tgcli messages --chat <chat> --json`)", raw)), "Nothing was changed; Try: tgcli messages --chat \"<name>\" --json")
	}
	return n, nil
}

// editTarget is the saved chat and message r names, if it may be edited at now.
// Checked before connecting to Telegram, and again once connected.
func editTarget(a *account, r request, now time.Time) (tgexport.PeerID, tg.PeerID, int64, *tgexport.Message, error) {
	if strings.TrimSpace(r.Text) == "" {
		return "", tg.PeerID{}, 0, nil, out.WithHint(out.Usage(errors.New("the new text is empty; to take a message back, delete it on Telegram")), "Nothing was edited; pass non-empty --message text")
	}
	peer, err := resolveChat(a.store, r.Chat)
	if err != nil {
		return "", tg.PeerID{}, 0, nil, err
	}
	tgPeer, ok := tgarchiver.TGPeer(peer)
	if !ok {
		return "", tg.PeerID{}, 0, nil, fmt.Errorf("chat %s has no Telegram id", peer)
	}
	msgID, err := parseMessageID(r.ID)
	if err != nil {
		return "", tg.PeerID{}, 0, nil, err
	}
	cur, info, err := a.arc.Message(peer, msgID)
	if errors.Is(err, tgexport.ErrNotFound) {
		return "", tg.PeerID{}, 0, nil, out.WithHint(out.NotFound(fmt.Errorf("no message %d in this chat (ids: `tgcli messages --chat <chat> --json`)", msgID)), "Nothing was edited; Try: tgcli messages --chat \"<name>\" --json")
	}
	if err != nil {
		return "", tg.PeerID{}, 0, nil, err
	}
	if err := editable(cur, info, a.ID, now); err != nil {
		return "", tg.PeerID{}, 0, nil, err
	}
	return peer, tgPeer, msgID, cur, nil
}

// editable says why message m of info can't be edited by selfID at now, if it can't.
func editable(m *tgexport.Message, info tgexport.ChatInfo, selfID int64, now time.Time) error {
	switch {
	case m == nil:
		return out.WithHint(out.Usage(errors.New("that message can't be edited here")), "Nothing was edited")
	case m.Type != tgexport.TypeMessage || m.Actor != nil:
		return out.WithHint(out.Usage(errors.New("that line is not a message")), "Nothing was edited")
	case m.From == nil || m.From.ID != string(tgexport.UserPeer(selfID)):
		return out.WithHint(out.Usage(errors.New("only your own messages can be edited")), "Nothing was edited; pick one of your own messages (from_me: true)")
	case m.ForwardedFrom != nil:
		return out.WithHint(out.Usage(errors.New("forwarded messages can't be edited")), "Nothing was edited")
	case m.Photo != nil || m.File != nil || m.Contact != nil || m.Location != nil ||
		m.Poll != nil || m.Invoice != nil || m.GameTitle != "" || m.RichMessage != nil:
		return out.WithHint(out.Usage(errors.New("that message has a file or attachment; only a text message can be edited here")), "Nothing was edited")
	}
	if info.Type != tgexport.ChatSavedMessages && !m.Date.IsZero() && now.Sub(m.Date) > tg.EditWindow {
		return out.WithHint(out.Usage(fmt.Errorf("that message was sent at %s, more than %v hours ago: Telegram no longer takes an edit to it",
			m.Date.Format("2006-01-02 15:04"), tg.EditWindow.Hours())), "Nothing was edited; send a follow-up with `tgcli send text` instead")
	}
	return nil
}

func doEdit(ctx context.Context, a *account, r request) (any, error) {
	if _, _, _, _, err := editTarget(a, r, editNow()); err != nil {
		return nil, err
	}
	if err := a.waitConnected(ctx); err != nil {
		return nil, err
	}
	// Checked again: waiting to connect may have crossed the edit window.
	peer, tgPeer, msgID, cur, err := editTarget(a, r, editNow())
	if err != nil {
		return nil, err
	}
	edited, err := a.tg.EditText(ctx, tgPeer, int(msgID), r.Text)
	if err != nil {
		switch {
		case errors.Is(err, tg.ErrEditNotFound):
			return nil, out.NotFound(err)
		case errors.Is(err, tg.ErrEditExpired), errors.Is(err, tg.ErrEditNotAllowed), errors.Is(err, tg.ErrNotModified):
			return nil, out.Usage(err)
		}
		return nil, err
	}
	if edited.Date.IsZero() {
		edited.Date = cur.Date
	}
	if err := a.arc.RecordEdit(edited); err != nil {
		return nil, fmt.Errorf("edited on Telegram, but not saved: %w", err)
	}
	return map[string]any{"chat": string(peer), "id": strconv.FormatInt(msgID, 10), "edited": true}, nil
}
