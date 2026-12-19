package main

import (
	"context"

	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
)

// `archive` and `unarchive`: a chat moved into Telegram's archive or out of
// it, as in an app. Every tool has the two, with the same flags and the
// same JSON.

func newArchiveCmd(f *rootFlags, undo bool) *subcmd.Command {
	c := cli.ChatCommand{
		Use:   "archive",
		Short: "Move a chat into Telegram's archive, as archiving it in an app does",
		Long: `Archives a chat on Telegram: your phone and other devices move it out of the
chat list into Archived Chats, and the bar stops counting it. Nobody in the
chat is told. Its folder and its messages here stay as they are.

Telegram takes a chat that is not muted out of the archive again when a new
message arrives. ` + "`tgcli unarchive`" + ` does it by hand.`,
		ChatUsage: "the chat: its name, folder or id",
		Run: func(chat string) (any, error) {
			return execute(f, request{Op: "archive", Account: f.account, Chat: chat, Undo: undo})
		},
		Done: "Archived", Summary: "archived",
		JSON: &f.asJSON, Mode: &f.mode, Out: stdout,
	}
	if undo {
		c.Use, c.Done, c.Summary = "unarchive", "Unarchived", "unarchived"
		c.Short = "Take a chat out of Telegram's archive"
		c.Long = `Takes a chat out of Telegram's archive: your phone and other devices show it
in the chat list again. Nobody in the chat is told.`
	}
	cmd := c.Cmd()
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
