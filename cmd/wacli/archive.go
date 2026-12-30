package main

import (
	"context"
	"os"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archiver"
	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
)

// `archive`: a chat moved into WhatsApp's archive, or out of it with --undo,
// as on a phone.

func newArchiveCmd(f *rootFlags) *subcmd.Command {
	var undo bool
	cmd := cli.ChatCommand{
		Use:   "archive",
		Short: "Move a chat into WhatsApp's archive, or out of it with --undo",
		Long: `Archives a chat on WhatsApp (or takes it out of the archive with --undo):
your phone and other devices move it between the chat list and Archived, and
the bar stops counting an archived chat. Nobody in the chat is told. Its
folder and its messages here stay as they are.

WhatsApp takes a chat out of the archive again when a new message arrives,
unless "Keep chats archived" is on in its settings.`,
		ChatUsage: "the chat: a name, number or JID",
		Run: func(chat string) (any, error) {
			return execute(f, request{Op: "archive", Account: f.account, Chat: chat, Undo: undo})
		},
		SummaryOf: cli.ArchiveSummary,
		Text:      cli.ArchiveText,
		JSON:      &f.asJSON, Mode: &f.mode, Out: os.Stdout,
	}.Cmd()
	cmd.Flags().BoolVar(&undo, "undo", false, "take the chat out of WhatsApp's archive instead")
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
