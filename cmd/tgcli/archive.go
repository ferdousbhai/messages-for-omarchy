package main

import (
	"context"

	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
)

// `archive`: a chat moved into Telegram's archive, or out of it with --undo,
// as in an app.

func newArchiveCmd(f *rootFlags) *subcmd.Command {
	var undo bool
	cmd := cli.ChatCommand{
		Use:   "archive",
		Short: "Move a chat into Telegram's archive, or out of it with --undo",
		Long: `Archives a chat on Telegram (or takes it out of the archive with --undo):
your phone and other devices move it between the chat list and Archived
Chats, and the bar stops counting an archived chat. Nobody in the chat is
told. Its folder and its messages here stay as they are.

Telegram takes a chat that is not muted out of the archive again when a new
message arrives.`,
		ChatUsage: "the chat: its name, folder or id",
		Run: func(chat string) (any, error) {
			return execute(f, request{Op: "archive", Account: f.account, Chat: chat, Undo: undo})
		},
		SummaryOf: cli.ArchiveSummary,
		Text:      cli.ArchiveText,
		JSON:      &f.asJSON, Mode: &f.mode, Out: stdout,
	}.Cmd()
	cmd.Flags().BoolVar(&undo, "undo", false, "take the chat out of Telegram's archive instead")
	addAccountFlag(cmd, f, oneAccountUsage)
	return cmd
}

func doArchive(ctx context.Context, a *account, r request) (any, error) {
	peer, err := connectedChat(ctx, a, r)
	if err != nil {
		return nil, err
	}
	if err := a.arc.SetArchived(ctx, peer, !r.Undo); err != nil {
		return nil, err
	}
	return map[string]any{"chat": string(peer), "archived": !r.Undo}, nil
}
