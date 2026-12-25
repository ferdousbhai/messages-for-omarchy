package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgarchiver"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
)

// `delete-chat` and `report-spam` (AGENTS.md, "Deleting a chat and
// reporting spam"): a chat deleted on Telegram, for every device of the
// account, and then here. Every tool has the two, with the same flags and
// the same JSON.

func newDeleteChatCmd(f *rootFlags) *subcmd.Command {
	cmd := cli.ChatCommand{
		Use:   "delete-chat",
		Short: "Delete a chat on Telegram, on every device of the account, and its saved copy here",
		Long: `Deletes the chat as "Delete chat" in a Telegram app does, for you alone, and
then its saved copy here. A person's or a bot's chat loses its history on
your phone and every other device, and leaves the chat list; the other side
keeps their copy. A basic group is left and its history deleted, as "Delete
and leave" does: the group sees that you left. A supergroup or channel is
left, which takes it off the list. Then the chat's folder goes, with its
line in .tgcli/chats.json, its index, the files it was still waiting for,
its Screener entry, its draft and what is unread of it, and ` + "`tgcli watch`" + `
prints a "gone" line for it.

There is no undo: the saved history is gone too. Saved Messages can't be
deleted here. A message that arrives afterwards begins the chat anew. A chat
deleted on your phone or another device is deleted here too while the sync
runs, or when it next compares the chat list (see "Deleting a chat" in
docs/telegram.md).`,
		ChatUsage: "the chat: its name, folder or id",
		Run: func(chat string) (any, error) {
			return execute(f, request{Op: "delete-chat", Account: f.account, Chat: chat})
		},
		Done: "Deleted", Summary: "deleted",
		JSON: &f.asJSON, Mode: &f.mode, Out: stdout,
	}.Cmd()
	addAccountFlag(cmd, f, oneAccountUsage)
	return cmd
}

func newReportSpamCmd(f *rootFlags) *subcmd.Command {
	cmd := cli.ChatCommand{
		Use:   "report-spam",
		Short: "Report a chat to Telegram as spam, block the person it is with and delete it",
		Long: `Reports the chat to Telegram as spam, as an app's "Report spam" on a new
chat does (and, where Telegram does not take that report, as "Report" with
spam as the reason), blocks the person or bot a one-to-one chat is with, and
deletes the chat as ` + "`tgcli delete-chat`" + ` does. A group or channel is
reported, left and deleted; nobody is blocked.

A report Telegram does not take still blocks and deletes, and says that
Telegram was not told ("reported": false). One that can't be made at all (no
connection) does nothing. At a terminal it says what it did.

Unblock someone in a Telegram app. Saved Messages can't be reported.`,
		ChatUsage: "the chat: its name, folder or id",
		Run: func(chat string) (any, error) {
			return execute(f, request{Op: "report-spam", Account: f.account, Chat: chat})
		},
		Done: "Deleted", Summary: "deleted as spam",
		Text: cli.SpamText("Telegram"),
		JSON: &f.asJSON, Mode: &f.mode, Out: stdout,
	}.Cmd()
	addAccountFlag(cmd, f, oneAccountUsage)
	return cmd
}

// deletable is the saved chat r.Chat names, if it may be deleted: never
// Saved Messages. Asked before Telegram is.
func deletable(store *tgexport.Store, chat string) (tgexport.PeerID, error) {
	peer, err := resolveChat(store, chat)
	if err != nil {
		return "", err
	}
	if info, _ := store.Info(peer); info.Type == tgexport.ChatSavedMessages {
		return "", out.WithHint(out.Usage(tgarchiver.ErrOwnChat), "Nothing was deleted; Saved Messages cannot be deleted here")
	}
	return peer, nil
}

func doDeleteChat(ctx context.Context, a *account, r request) (any, error) {
	peer, err := deletable(a.store, r.Chat)
	if err != nil {
		return nil, err
	}
	if err := a.waitConnected(ctx); err != nil {
		return nil, err
	}
	if r.Op == "report-spam" {
		s, err := a.arc.ReportSpam(ctx, peer)
		if err != nil {
			return nil, chatError(err, r.Chat)
		}
		return map[string]any{"chat": string(peer), "reported": s.Reported, "blocked": s.Blocked, "deleted": true, "left": s.Left}, nil
	}
	left, err := a.arc.DeleteChat(ctx, peer)
	if err != nil {
		return nil, chatError(err, r.Chat)
	}
	return map[string]any{"chat": string(peer), "deleted": true, "left": left}, nil
}

// chatError is the archiver's refusal of a chat as the command's.
func chatError(err error, chat string) error {
	switch {
	case errors.Is(err, tgarchiver.ErrOwnChat):
		return out.WithHint(out.Usage(err), "Nothing was deleted; Saved Messages cannot be deleted here")
	case errors.Is(err, tgarchiver.ErrUnknownChat):
		return out.WithHint(out.NotFound(fmt.Errorf("no saved chat %q (see `tgcli chats`)", chat)), "Nothing was deleted; Try: tgcli chats")
	}
	return err
}
