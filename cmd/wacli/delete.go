package main

import (
	"context"
	"fmt"
	"os"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archiver"
	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"

	"go.mau.fi/whatsmeow/types"
)

// `delete-chat` and `report-spam` (AGENTS.md, "Deleting a chat and
// reporting spam"): a chat deleted on WhatsApp, on every device of the
// account, and then here. Every tool has the two, with the same flags and
// the same JSON.

func newDeleteChatCmd(f *rootFlags) *subcmd.Command {
	cmd := cli.ChatCommand{
		Use:   "delete-chat",
		Short: "Delete a chat on WhatsApp, on every device of the account, and its saved copy here",
		Long: `Deletes the chat as "Delete chat" on a phone does, and then its saved copy
here. WhatsApp deletes it on your phone and every other device, media
included, up to its newest saved message. A group is left first, as the
phone has you exit a group before deleting it: the group sees that you left.
Then the chat's folder goes, with its line in .wacli/chats.json, its index,
the files it was still waiting for, its Screener entry, its draft and what
is unread of it, and ` + "`wacli watch`" + ` prints a "gone" line for it.

There is no undo: the saved history is gone too. Your own chat (messages to
yourself) can't be deleted here. A message that arrives afterwards begins
the chat anew. A chat deleted on your phone or another device is deleted
here too, the same way, while the account is linked.`,
		ChatUsage: "the chat: a name, number or JID",
		Run: func(chat string) (any, error) {
			return runChatRequest(f, request{Op: "delete-chat", Account: f.account, Chat: chat})
		},
		Done: "Deleted", Summary: "deleted",
		JSON: &f.asJSON, Mode: &f.mode, Out: os.Stdout,
	}.Cmd()
	addAccountFlag(cmd, f, oneAccountUsage)
	return cmd
}

func newReportSpamCmd(f *rootFlags) *subcmd.Command {
	cmd := cli.ChatCommand{
		Use:   "report-spam",
		Short: "Block the person a chat is with and delete the chat (WhatsApp is not told it was spam)",
		Long: `Blocks the person a one-to-one chat is with and deletes the chat as
` + "`wacli delete-chat`" + ` does; a group is left and deleted, and nobody is
blocked. WhatsApp is not told it was spam: the library wacli connects with
has no way to report one, and a report made up by hand could get your number
flagged. Report it on the phone first if WhatsApp should know. At a terminal
it says what it did.

Unblock someone on the phone. Your own chat can't be reported.`,
		ChatUsage: "the chat: a name, number or JID",
		Run: func(chat string) (any, error) {
			return runChatRequest(f, request{Op: "report-spam", Account: f.account, Chat: chat})
		},
		Done: "Deleted", Summary: "deleted as spam",
		Text: cli.SpamText("WhatsApp"),
		JSON: &f.asJSON, Mode: &f.mode, Out: os.Stdout,
	}.Cmd()
	addAccountFlag(cmd, f, oneAccountUsage)
	return cmd
}

// How delete-chat and report-spam run (execute; a test's) and what they
// ask of the archiver (variables for tests).
var (
	runChatRequest = execute
	deleteChat     = (*archiver.Archiver).DeleteChat
	reportSpam     = (*archiver.Archiver).ReportSpam
)

// deletable is the saved chat r.Chat names, if it may be deleted: never
// the account's own chat, nor what wacli doesn't save (status updates,
// channels). Asked before WhatsApp is.
func deletable(ctx context.Context, s *account, chat string) (types.JID, error) {
	jid, err := resolveChat(s.ar, chat, s.lidOf(ctx))
	if err != nil {
		return types.JID{}, err
	}
	if err := s.arc.Undeletable(jid.String()); err != nil {
		return types.JID{}, out.WithHint(out.Usage(err), "Nothing was deleted; self-chats and broadcast/channel chats cannot be deleted here")
	}
	if _, ok := s.ar.Info(jid.String()); !ok {
		return types.JID{}, out.WithHint(out.NotFound(fmt.Errorf("no saved chat is %q (see `wacli chats`)", chat)), "Nothing was deleted; Try: wacli chats")
	}
	return jid, nil
}

func doDeleteChat(ctx context.Context, s *account, r request) (any, error) {
	jid, err := deletable(ctx, s, r.Chat)
	if err != nil {
		return nil, err
	}
	if err := waitReady(s, ctx); err != nil {
		return nil, err
	}
	if r.Op == "report-spam" {
		blocked, left, err := reportSpam(s.arc, ctx, jid.String())
		if err != nil {
			return nil, err
		}
		return map[string]any{"chat": jid.String(), "reported": false, "blocked": blocked, "deleted": true, "left": left}, nil
	}
	left, err := deleteChat(s.arc, ctx, jid.String())
	if err != nil {
		return nil, err
	}
	return map[string]any{"chat": jid.String(), "deleted": true, "left": left}, nil
}
