package main

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/screen"
	"github.com/ferdousbhai/messages-for-omarchy/internal/sources"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigaccounts"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigarchiver"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigexport"
)

// What an app that shows the chats needs beside `chats`, `send` and `watch`:
// a chat's messages (`messages`), telling Signal it was read (`mark-read`),
// deleting it (`delete-chat`, `report-spam`) and the Screener (`screener`).
// Every tool has them, with the same flags and the same JSON.

// findChat is the saved chat arg names among rows: by its id, or by its
// whole name, ignoring case. ok is false when there is none; a name several chats have is
// an error that lists them.
func findChat(rows []chatRow, arg string) (row chatRow, ok bool, err error) {
	arg = strings.TrimSpace(arg)
	var named []chatRow
	for _, r := range rows {
		if r.ID == arg {
			return r, true, nil
		}
		if strings.EqualFold(r.Name, arg) {
			named = append(named, r)
		}
	}
	switch len(named) {
	case 0:
		return chatRow{}, false, nil
	case 1:
		return named[0], true, nil
	}
	var opts []string
	for _, r := range named {
		opts = append(opts, fmt.Sprintf("%s (%s, chat id %s)", out.SanitizeHuman(r.Name), r.Kind, r.ID))
	}
	return chatRow{}, false, out.WithHint(
		out.Ambiguous(fmt.Errorf("%q matches several: %s; pass a chat id from `sigcli chats`", out.SanitizeHuman(arg), strings.Join(opts, "; "))),
		"pass the chat's id (Try: sigcli chats --json)",
	)
}

func noSavedChat(arg string) error {
	return out.WithHint(out.NotFound(fmt.Errorf("no saved chat is %q; use its id or its name, in any case (see `sigcli chats`)", arg)), "Try: sigcli chats")
}

// savedChat is a saved chat and the account folder it is in, open to read.
type savedChat struct {
	sigaccounts.Account
	store *sigexport.Store // the caller closes it
	row   chatRow
	id    uint64
}

// findSaved is the saved chat an id or a name (ignoring case) names, in the account
// sel names or the only one that has it.
func findSaved(f *rootFlags, sel, chat string) (savedChat, error) {
	reg, list, err := savedAccounts(f, sel)
	if err != nil {
		return savedChat{}, err
	}
	var found []savedChat
	closeAll := func() {
		for _, c := range found {
			c.store.Close()
		}
	}
	for _, a := range list {
		store, err := openReadOnly(reg, a)
		if err != nil {
			closeAll()
			return savedChat{}, fmt.Errorf("%s: %w", a.Label(), err)
		}
		row, ok, err := findChat(chatRows(store, a.Folder), chat)
		if err != nil || !ok {
			store.Close()
			if err != nil {
				closeAll()
				return savedChat{}, err
			}
			continue
		}
		id, _ := strconv.ParseUint(row.ID, 10, 64)
		found = append(found, savedChat{a, store, row, id})
	}
	switch len(found) {
	case 0:
		return savedChat{}, noSavedChat(chat)
	case 1:
		return found[0], nil
	}
	var names []string
	for _, c := range found {
		names = append(names, c.Folder)
	}
	closeAll()
	return savedChat{}, out.WithHint(
		out.Ambiguous(fmt.Errorf("%q is a chat in several accounts (%s): pass --account", chat, strings.Join(names, ", "))),
		"pass --account <account> (Try: sigcli chats --json)",
	)
}

func newMessagesCmd(f *rootFlags) *subcmd.Command {
	var chat string
	var limit int
	var before int64
	cmd := &subcmd.Command{
		Use:    "messages",
		Hidden: true,
		Short:  "Print a saved chat's messages, the newest ones by default",
		Long: `Prints the messages of one saved chat, oldest first: the newest --limit of
them, or with --before the ones sent at or before that time, to go further
back. With --json each is the object ` + "`sigcli watch`" + ` prints for a new one
(kind is text, media, system or delete; a deleted message has no text).

It reads the account's main.jsonl and nothing else: no Signal connection,
and it works whether or not the sync is running. Nothing is marked read.
Disappearing messages are not in the file, and so not here.`,
		Args: subcmd.NoArgs,
		RunE: func(*subcmd.Command, []string) error {
			if limit < 0 {
				return out.WithHint(out.Usage(errors.New("--limit must be 0 (all) or greater")), "Try: sigcli messages --chat \"<name>\" --limit 20")
			}
			reqLimit := limit
			if limit > 0 {
				reqLimit = limit + 1
			}
			var msgs []watch.Message
			var chatID string
			var lines []watch.Line
			handled, err := cli.TryRead(context.Background(), f.storeDir, request{
				Op: "messages", Account: f.account, Dir: f.dir,
				Chat: chat, Before: before, Limit: reqLimit,
			}, &lines)
			if err != nil {
				return err
			}
			if handled {
				msgs = make([]watch.Message, len(lines))
				for i, l := range lines {
					msgs[i] = l.Message
				}
				if len(msgs) > 0 {
					chatID = msgs[0].Thread
				}
			} else {
				c, err := findSaved(f, f.account, chat)
				if err != nil {
					return err
				}
				defer c.store.Close()
				msgs, err = sigarchiver.ChatMessagesPage(c.store, c.id, before, reqLimit)
				if err != nil {
					return err
				}
				chatID = c.row.ID
			}
			more := false
			if limit > 0 && len(msgs) > limit {
				msgs = msgs[len(msgs)-limit:]
				more = true
			}
			sources.Read("sigcli", msgs)
			if f.asJSON {
				return f.mode.Write(stdout, watch.Result("sigcli", "signal", chatID, msgs, more, limit))
			}
			return watch.PrintPage(stdout, "sigcli", chatID, msgs, more)
		},
	}
	cmd.Flags().StringVar(&chat, "chat", "", "the chat: its id or its name (case does not matter)")
	cmd.Flags().IntVar(&limit, "limit", 50, "how many messages at most (0: all)")
	cmd.Flags().Int64Var(&before, "before", 0, "only messages sent at or before this time (unix ms)")
	_ = cmd.MarkFlagRequired("chat")
	addAccountFlag(cmd, f, "the Signal account the chat is in, needed when several have it")
	return cmd
}

func newMarkReadCmd(f *rootFlags) *subcmd.Command {
	cmd := cli.ChatCommand{
		Use:   "mark-read",
		Short: "Tell Signal you have read a chat, as opening it in Signal does",
		Long: `Marks a chat read on Signal: your phone and other devices stop showing its
messages unread, the bar stops counting it, and the people who wrote see
their messages read, unless read receipts are off in your Signal settings
(or they are blocked, or their message request is not accepted).

Disappearing messages are not saved, so they can't all be named: in a chat
with one person the newest is, in a group none are, and those stay unread
on your phone. A chat you only marked unread on the phone stays marked
there.

Reading main.jsonl never does this. Only run it when the person the account
belongs to has read the messages or asked for it.`,
		ChatUsage: "the chat: its id or its name (case does not matter)",
		Run: func(chat string) (any, error) {
			return execute(f, request{Op: "read", Account: f.account, Chat: chat})
		},
		Done: "Marked", After: "read", Summary: "marked read",
		JSON: &f.asJSON, Mode: &f.mode, Out: stdout,
	}.Cmd()
	addAccountFlag(cmd, f, "the Signal account the chat is in, needed when several are linked")
	return cmd
}

// savedID is the saved chat r.Chat names in the account.
func savedID(a *account, chat string) (uint64, error) {
	row, ok, err := findChat(chatRows(a.store, a.Folder), chat)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, noSavedChat(chat)
	}
	return strconv.ParseUint(row.ID, 10, 64)
}

func connectedChat(ctx context.Context, a *account, chat string) (uint64, error) {
	id, err := savedID(a, chat)
	if err != nil {
		return 0, err
	}
	if err := a.waitConnected(ctx); err != nil { // also in a sync that is reconnecting
		return 0, err
	}
	return id, nil
}

func doMarkRead(ctx context.Context, a *account, r request) (any, error) {
	id, err := connectedChat(ctx, a, r.Chat)
	if err != nil {
		return nil, err
	}
	n, err := a.arc.MarkRead(ctx, id)
	if err != nil {
		return nil, err
	}
	return map[string]any{"chat": strconv.FormatUint(id, 10), "messages": n}, nil
}

func newDeleteChatCmd(f *rootFlags) *subcmd.Command {
	cmd := cli.ChatCommand{
		Use:   "delete-chat",
		Short: "Delete a chat on Signal, on every device of the account, and its saved copy here",
		Long: `Deletes the chat as "Delete chat" on a phone does, and then its saved copy
here. A group is left first, as the phone has you leave it before deleting
it: the group sees that you left (as on the phone, its only administrator
can't leave a group others are in). Then your phone and other devices are
told to delete the chat, as far as its newest messages go, and then it goes
from main.jsonl: every message of it, its files in files/, its chat frame,
and what sigcli keeps of it beside the file (its Screener entry, its draft,
what is unread of it, the files it was still waiting for, what reports it
as spam). Whoever the chat was with stays in the file as a recipient, since
other chats may name them. ` + "`sigcli watch`" + ` prints a "gone" line for it.

There is no undo: the saved history is gone too. Note to Self can't be
deleted here. A message that arrives afterwards begins the chat anew. A
chat deleted on your phone or another device is deleted here too, the same
way.`,
		ChatUsage: "the chat: its id or its name (case does not matter)",
		Run: func(chat string) (any, error) {
			return execute(f, request{Op: "delete-chat", Account: f.account, Chat: chat})
		},
		Done: "Deleted", Summary: "deleted",
		JSON: &f.asJSON, Mode: &f.mode, Out: stdout,
	}.Cmd()
	addAccountFlag(cmd, f, "the Signal account the chat is in, needed when several are linked")
	return cmd
}

func newReportSpamCmd(f *rootFlags) *subcmd.Command {
	cmd := cli.ChatCommand{
		Use:   "report-spam",
		Short: "Report a chat to Signal as spam, block the person, and delete the chat",
		Long: `Reports the chat as spam, as "Report spam" on a phone does, and deletes it
as ` + "`sigcli delete-chat`" + ` does. Signal is told of the chat's newest messages
from others, up to three, that arrived while sigcli ran (Signal attaches
what reports a message as it delivers it, and sigcli keeps that beside the
file); your other devices are told it was reported, and the person a
one-to-one chat is with is blocked, as on the phone. A group is left, and
nobody is blocked. A chat none of whose messages arrived while sigcli ran
is blocked and deleted without a report: at a terminal it says so.

Unblock someone on the phone. Note to Self can't be reported.`,
		ChatUsage: "the chat: its id or its name (case does not matter)",
		Run: func(chat string) (any, error) {
			return execute(f, request{Op: "report-spam", Account: f.account, Chat: chat})
		},
		Done: "Deleted", Summary: "reported and deleted",
		Text: cli.SpamText("Signal"),
		JSON: &f.asJSON, Mode: &f.mode, Out: stdout,
	}.Cmd()
	addAccountFlag(cmd, f, "the Signal account the chat is in, needed when several are linked")
	return cmd
}

func doDeleteChat(ctx context.Context, a *account, r request) (any, error) {
	id, err := connectedChat(ctx, a, r.Chat)
	if err != nil {
		return nil, err
	}
	left, err := a.arc.DeleteChat(ctx, id)
	if err != nil {
		return nil, err
	}
	return map[string]any{"chat": strconv.FormatUint(id, 10), "deleted": true, "left": left}, nil
}

func doReportSpam(ctx context.Context, a *account, r request) (any, error) {
	id, err := connectedChat(ctx, a, r.Chat)
	if err != nil {
		return nil, err
	}
	did, err := a.arc.ReportSpam(ctx, id)
	if err != nil {
		return nil, err
	}
	return map[string]any{"chat": strconv.FormatUint(id, 10), "reported": did.Reported, "blocked": did.Blocked, "deleted": true, "left": did.Left}, nil
}

func doBlock(ctx context.Context, a *account, r request) (any, error) {
	id, err := connectedChat(ctx, a, r.Chat)
	if err != nil {
		return nil, err
	}
	if err := a.arc.Block(ctx, id); err != nil {
		return nil, err
	}
	return map[string]any{"chat": strconv.FormatUint(id, 10)}, nil
}

func newScreenerCmd(f *rootFlags) *subcmd.Command {
	return screen.Command{
		Tool: "sigcli", JSON: &f.asJSON, Mode: &f.mode, Out: stdout,
		Accounts: func(sel string) ([]screen.Account, error) {
			reg, list, err := savedAccounts(f, sel)
			if err != nil {
				return nil, err
			}
			var accts []screen.Account
			for _, a := range list {
				store, err := openReadOnly(reg, a)
				if err != nil {
					return nil, fmt.Errorf("%s: %w", a.Label(), err)
				}
				rows := chatRows(store, a.Folder) // the chats as they are now
				store.Close()
				accts = append(accts, screen.Account{
					Name: a.Folder, List: sigarchiver.OpenScreener(reg.Root(a)),
					Find: func(arg string) (screen.Chat, bool, error) {
						row, ok, err := findChat(rows, arg)
						return screen.Chat{ID: row.ID, Name: row.Name}, ok, err
					},
					Named: func(id string) string {
						for _, r := range rows {
							if r.ID == id {
								return r.Name
							}
						}
						return ""
					},
				})
			}
			return accts, nil
		},
		// Signal's block: the account's other devices are told, and the
		// phone, which keeps the block list, blocks.
		Block: func(account, id string) error {
			_, err := execute(f, request{Op: "block", Account: account, Chat: id})
			return err
		},
	}.Cmd()
}
