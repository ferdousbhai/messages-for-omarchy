package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/spf13/cobra"
)

// `archive` and `unarchive`: a chat moved into Telegram's archive or out of
// it, as in an app. Every tool has the two, with the same flags and the
// same JSON.

func newArchiveCmd(f *rootFlags, undo bool) *cobra.Command {
	var chat string
	cmd := &cobra.Command{
		Use:   "archive",
		Short: "Move a chat into Telegram's archive, as archiving it in an app does",
		Long: `Archives a chat on Telegram: your phone and other devices move it out of the
chat list into Archived Chats, and the bar stops counting it. Nobody in the
chat is told. Its folder and its messages here stay as they are.

Telegram takes a chat that is not muted out of the archive again when a new
message arrives. ` + "`tgcli unarchive`" + ` does it by hand.`,
		Args: cobra.NoArgs,
	}
	if undo {
		cmd.Use = "unarchive"
		cmd.Short = "Take a chat out of Telegram's archive"
		cmd.Long = `Takes a chat out of Telegram's archive: your phone and other devices show it
in the chat list again. Nobody in the chat is told.`
	}
	cmd.RunE = func(*cobra.Command, []string) error {
		res, err := execute(f, request{Op: "archive", Account: f.account, Chat: chat, Undo: undo})
		if err != nil {
			return err
		}
		done := "Archived"
		if undo {
			done = "Unarchived"
		}
		if f.asJSON {
			return f.mode.Write(stdout, out.Result{Data: res, Summary: strings.ToLower(done)})
		}
		if m, ok := res.(map[string]any); ok {
			fmt.Fprintf(stdout, "%s %s\n", done, plain(fmt.Sprint(m["chat"])))
		}
		return nil
	}
	cmd.Flags().StringVar(&chat, "chat", "", "the chat: its name, folder or id")
	_ = cmd.MarkFlagRequired("chat")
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
