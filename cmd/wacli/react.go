package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
	"github.com/ferdousbhai/messages-for-omarchy/internal/wa"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
)

func newReactCmd(f *rootFlags) *subcmd.Command {
	cmd := cli.ReactCommand{
		Long: `Puts an emoji on a message for everyone in the chat, as reacting on a phone
does. It takes the place of any reaction of yours on that message, and
--remove takes yours away. Anyone's message can be reacted to, your own
too, except a deleted one or a line that is not a message.

Reactions are not saved here. Like an iPhone export, the chat's folder has
no place for them, so neither yours nor anyone else's shows in it, in
` + "`wacli messages`" + ` or in Messages.

--id is the message's id, as ` + "`wacli messages --chat <chat> --json`" + ` and
` + "`wacli search`" + ` print it.`,
		ChatUsage: "the chat: a name, number or JID",
		Run: func(chat, id, emoji string) (any, error) {
			return runReactRequest(f, request{Op: "react", Account: f.account, Chat: chat, ID: id, Emoji: emoji})
		},
		JSON: &f.asJSON, Mode: &f.mode, Out: os.Stdout,
	}.Cmd()
	addAccountFlag(cmd, f, oneAccountUsage)
	return cmd
}

// How react runs (execute; a test's).
var runReactRequest = execute

// reactVia is what reacting needs of an account (or of a test).
type reactVia struct {
	ready func(context.Context) error // logged in, also in a sync that is reconnecting
	send  func(context.Context, types.JID, *waE2E.Message) (types.MessageID, error)
}

func doReact(ctx context.Context, s *account, r request) (any, error) {
	jid, c, err := reactTarget(ctx, s, r)
	if err != nil {
		return nil, err
	}
	return reactTo(ctx, reactVia{ready: s.waitLoggedIn, send: s.wa.SendProtoMessage}, jid, c, r)
}

// reactTarget is the saved chat r.Chat names, if r.ID is a message in it
// that can be reacted to. Asked before WhatsApp is, and again once
// connected.
func reactTarget(ctx context.Context, s *account, r request) (types.JID, *archive.Chat, error) {
	jid, err := savedJID(ctx, s, r.Chat)
	if err != nil {
		return types.JID{}, nil, err
	}
	c, err := s.ar.Chat(jid.String())
	if err != nil {
		return types.JID{}, nil, err
	}
	if _, err := reactable(c, r.ID); err != nil {
		return types.JID{}, nil, err
	}
	return jid, c, nil
}

// reactable is the saved row of message id of c, or why it can't be
// reacted to.
func reactable(c *archive.Chat, id string) (archive.Row, error) {
	id = strings.TrimSpace(id)
	row, e, ok := c.RowEntry(id)
	if id == "" || !ok {
		return archive.Row{}, out.WithHint(out.NotFound(fmt.Errorf("no message %q in this chat (ids: `wacli messages --chat <chat> --json`)", id)), "Nothing was changed; Try: wacli messages --chat \"<name>\" --json")
	}
	switch {
	case e.System || strings.Contains(row.ID, ":"): // a line wacli wrote has no WhatsApp id
		return archive.Row{}, out.WithHint(out.Usage(errors.New("that line is not a message")), "Nothing was changed")
	case e.Deleted != "":
		return archive.Row{}, out.WithHint(out.Usage(errors.New("that message was deleted")), "Nothing was changed")
	}
	return row, nil
}

// reactTo sends your reaction r.Emoji ("" for none) to message r.ID of
// jid. Nothing is saved: the folder keeps no reactions.
func reactTo(ctx context.Context, via reactVia, jid types.JID, c *archive.Chat, r request) (any, error) {
	if err := via.ready(ctx); err != nil {
		return nil, err
	}
	// Asked again: the message may have been deleted while connecting.
	row, err := reactable(c, r.ID)
	if err != nil {
		return nil, err
	}
	sender, _ := types.ParseJID(row.Sender)
	if !row.FromMe && jid.Server == types.GroupServer && sender.IsEmpty() {
		return nil, errors.New("who wrote that message is not saved, and WhatsApp needs it to place a reaction in a group")
	}
	if _, err := via.send(ctx, jid, wa.BuildReaction(jid, sender, row.FromMe, types.MessageID(row.ID), r.Emoji)); err != nil {
		return nil, err
	}
	return map[string]any{"chat": jid.String(), "id": row.ID, "emoji": r.Emoji}, nil
}
