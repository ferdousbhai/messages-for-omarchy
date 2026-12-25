package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
	"github.com/ferdousbhai/messages-for-omarchy/internal/wa"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

func newEditCmd(f *rootFlags) *subcmd.Command {
	var chat, id, message string
	var escapes bool
	cmd := &subcmd.Command{
		Use:   "edit",
		Short: "Change the text of a message you sent, as editing it on a phone does",
		Long: `Changes the text of one of your own text messages for everyone in the chat,
as "Edit" on a phone does: their phones show the new text, marked edited,
and so does the chat's folder here. WhatsApp takes an edit for ` + fmt.Sprint(wa.EditWindow.Minutes()) + ` minutes
after the message was sent; an older one is refused, as are someone else's
messages, a deleted message, and a message with a file (its caption can't be
changed here).

--id is the message's id, as ` + "`wacli messages --chat <chat> --json`" + ` and
` + "`wacli search`" + ` print it ("from_me": true).`,
		Args: subcmd.NoArgs,
		RunE: func(cmd *subcmd.Command, _ []string) error {
			if escapes {
				message = cli.UnescapeMessage(message)
			}
			res, err := runEditRequest(f, request{Op: "edit", Account: f.account, Chat: chat, ID: id, Text: message})
			return cli.PrintEdited(os.Stdout, &f.mode, f.asJSON, res, err)
		},
	}
	addAccountFlag(cmd, f, oneAccountUsage)
	cmd.Flags().StringVar(&chat, "chat", "", "the chat: a name, number or JID")
	cmd.Flags().StringVar(&id, "id", "", "the message's id")
	cmd.Flags().StringVar(&message, "message", "", "the new text")
	cmd.Flags().BoolVar(&escapes, "message-escapes", false, `interpret \n, \r and \t in --message`)
	_ = cmd.MarkFlagRequired("chat")
	_ = cmd.MarkFlagRequired("id")
	_ = cmd.MarkFlagRequired("message")
	return cmd
}

// How edit runs (execute; a test's).
var runEditRequest = execute

// editVia is what editing needs of an account (or of a test).
type editVia struct {
	ready  func(context.Context) error // logged in, also in a sync that is reconnecting
	timer  func(context.Context, types.JID) (time.Duration, int64, error)
	send   func(context.Context, types.JID, *waE2E.Message) (types.MessageID, error)
	record func(context.Context, types.JID, types.MessageID, *waE2E.Message, []byte)
	now    func() time.Time
}

func doEdit(ctx context.Context, s *account, r request) (any, error) {
	jid, c, err := editTarget(ctx, s, r, time.Now())
	if err != nil {
		return nil, err
	}
	return editMessage(ctx, editVia{
		ready:  s.waitLoggedIn,
		timer:  s.arc.SendTimer,
		send:   s.wa.SendProtoMessage,
		record: s.arc.RecordSent,
		now:    time.Now,
	}, jid, c, r)
}

// editTarget is the saved chat r.Chat names, if r.ID is a message in it
// that may be edited at now. Asked before WhatsApp is, and again once
// connected.
func editTarget(ctx context.Context, s *account, r request, now time.Time) (types.JID, *archive.Chat, error) {
	if strings.TrimSpace(r.Text) == "" {
		return types.JID{}, nil, out.WithHint(out.Usage(errors.New("the new text is empty; to take a message back, delete it on your phone")), "Nothing was edited; pass non-empty --message text")
	}
	jid, err := savedJID(ctx, s, r.Chat)
	if err != nil {
		return types.JID{}, nil, err
	}
	c, err := s.ar.Chat(jid.String())
	if err != nil {
		return types.JID{}, nil, err
	}
	if err := editable(c, r.ID, now); err != nil {
		return types.JID{}, nil, err
	}
	return jid, c, nil
}

// editable says why message id of c can't be edited at now, if it can't.
func editable(c *archive.Chat, id string, now time.Time) error {
	id = strings.TrimSpace(id)
	row, e, ok := c.RowEntry(id)
	if id == "" || !ok {
		return out.WithHint(out.NotFound(fmt.Errorf("no message %q in this chat (ids: `wacli messages --chat <chat> --json`)", id)), "Nothing was edited; Try: wacli messages --chat \"<name>\" --json")
	}
	switch {
	case !row.FromMe:
		return out.WithHint(out.Usage(errors.New("only your own messages can be edited")), "Nothing was edited; pick one of your own messages (from_me: true)")
	case e.Deleted != "":
		return out.WithHint(out.Usage(errors.New("that message was deleted")), "Nothing was edited")
	case e.System:
		return out.WithHint(out.Usage(errors.New("that line is not a message")), "Nothing was edited")
	case e.Attachment != "" || e.Omitted != "" || e.DocLabel != "":
		return out.WithHint(out.Usage(errors.New("that message has a file; only a text message can be edited here")), "Nothing was edited")
	}
	if sent := time.Unix(row.TS, 0); now.Sub(sent) > wa.EditWindow {
		return out.WithHint(out.Usage(fmt.Errorf("that message was sent at %s, more than %v minutes ago: WhatsApp no longer takes an edit to it",
			sent.Format("2006-01-02 15:04"), wa.EditWindow.Minutes())), "Nothing was edited; send a follow-up with `wacli send text` instead")
	}
	return nil
}

// editMessage sends the edit of r.ID in jid and has it saved: the message's
// line in the folder takes the new text, marked edited. The chat's timer,
// where it is known, goes with the new text as with a message sent.
func editMessage(ctx context.Context, via editVia, jid types.JID, c *archive.Chat, r request) (any, error) {
	if err := via.ready(ctx); err != nil {
		return nil, err
	}
	// Asked again: a wait to connect may have taken it out of the window.
	if err := editable(c, r.ID, via.now()); err != nil {
		return nil, err
	}
	id := types.MessageID(strings.TrimSpace(r.ID))
	content := &waE2E.Message{Conversation: proto.String(r.Text)}
	if timer, setAt, err := via.timer(ctx, jid); err == nil {
		content = wa.WithTimer(content, timer, setAt)
	}
	msg := wa.BuildEdit(jid, id, content)
	sent, err := via.send(ctx, jid, msg)
	if err != nil {
		return nil, err
	}
	via.record(ctx, jid, sent, msg, nil)
	return map[string]any{"chat": jid.String(), "id": string(id), "edited": true}, nil
}
