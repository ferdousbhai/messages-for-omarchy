package main

import (
	"context"
	"os"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archiver"
	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
)

// `archive` and `unarchive`: a chat moved into WhatsApp's archive or out of
// it, as on a phone. Every tool has the two, with the same flags and the
// same JSON.

func newArchiveCmd(f *rootFlags, undo bool) *subcmd.Command {
	c := cli.ChatCommand{
		Use:   "archive",
		Short: "Move a chat into WhatsApp's archive, as archiving it on a phone does",
		Long: `Archives a chat on WhatsApp: your phone and other devices move it out of the
chat list into Archived, and the bar stops counting it. Nobody in the chat is
told. Its folder and its messages here stay as they are.

WhatsApp takes a chat out of the archive again when a new message arrives,
unless "Keep chats archived" is on in its settings. ` + "`wacli unarchive`" + ` does
it by hand.`,
		ChatUsage: "the chat: a name, number or JID",
		Run: func(chat string) (any, error) {
			return execute(f, request{Op: "archive", Account: f.account, Chat: chat, Undo: undo})
		},
		Done: "Archived", Summary: "archived",
		JSON: &f.asJSON, Mode: &f.mode, Out: os.Stdout,
	}
	if undo {
		c.Use, c.Done, c.Summary = "unarchive", "Unarchived", "unarchived"
		c.Short = "Take a chat out of WhatsApp's archive"
		c.Long = `Takes a chat out of WhatsApp's archive: your phone and other devices show it
in the chat list again. Nobody in the chat is told.`
	}
	cmd := c.Cmd()
	addAccountFlag(cmd, f, oneAccountUsage)
	return cmd
}

// What archive asks of the archiver (a variable for tests).
var archiveChat = (*archiver.Archiver).SetArchived

func doArchive(ctx context.Context, s *account, r request) (any, error) {
	jid, err := savedJID(ctx, s, r.Chat)
	if err != nil {
		return nil, err
	}
	if err := waitReady(s, ctx); err != nil {
		return nil, err
	}
	if err := archiveChat(s.arc, ctx, jid.String(), !r.Undo); err != nil {
		return nil, err
	}
	return map[string]any{"chat": jid.String(), "archived": !r.Undo}, nil
}
