package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archiver"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/spf13/cobra"
)

// `archive` and `unarchive`: a chat moved into WhatsApp's archive or out of
// it, as on a phone. Every tool has the two, with the same flags and the
// same JSON.

func newArchiveCmd(f *rootFlags, undo bool) *cobra.Command {
	var chat string
	cmd := &cobra.Command{
		Use:   "archive",
		Short: "Move a chat into WhatsApp's archive, as archiving it on a phone does",
		Long: `Archives a chat on WhatsApp: your phone and other devices move it out of the
chat list into Archived, and the bar stops counting it. Nobody in the chat is
told. Its folder and its messages here stay as they are.

WhatsApp takes a chat out of the archive again when a new message arrives,
unless "Keep chats archived" is on in its settings. ` + "`wacli unarchive`" + ` does
it by hand.`,
		Args: cobra.NoArgs,
	}
	if undo {
		cmd.Use = "unarchive"
		cmd.Short = "Take a chat out of WhatsApp's archive"
		cmd.Long = `Takes a chat out of WhatsApp's archive: your phone and other devices show it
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
			return f.mode.Write(os.Stdout, out.Result{Data: res, Summary: strings.ToLower(done)})
		}
		if m, ok := res.(map[string]any); ok {
			fmt.Printf("%s %v\n", done, m["chat"])
		}
		return nil
	}
	cmd.Flags().StringVar(&chat, "chat", "", "the chat: a name, number or JID")
	_ = cmd.MarkFlagRequired("chat")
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
