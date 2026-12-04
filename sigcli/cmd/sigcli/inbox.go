package main

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/screen"
	"github.com/ferdousbhai/messages-for-omarchy/internal/sources"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigaccounts"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigarchiver"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigexport"
)

// What an app that shows the chats needs beside `chats`, `send` and `watch`:
// a chat's messages (`messages`), telling Signal it was read (`mark-read`)
// and the Screener (`screener`). Every tool has the three, with the same
// flags and the same JSON.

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
	return chatRow{}, false, out.Ambiguous(fmt.Errorf("%q matches several: %s; pass a chat id from `sigcli chats`", out.SanitizeHuman(arg), strings.Join(opts, "; ")))
}

func noSavedChat(arg string) error {
	return out.NotFound(fmt.Errorf("no saved chat is %q; use its id or its name, in any case (see `sigcli chats`)", arg))
}

// savedChat is a saved chat and the account folder it is in, open to read.
type savedChat struct {
	sigaccounts.Account
	store *sigexport.Store // the caller closes it
	row   chatRow
	id    uint64
}

// findSaved is the saved chat an id or a name (ignoring case) names, in the account
// --account names or the only one that has it.
func findSaved(f *rootFlags, chat string) (savedChat, error) {
	reg, err := loadRegistry(f, false)
	if err != nil {
		return savedChat{}, err
	}
	list, err := reg.Filter(f.account)
	if errors.Is(err, sigaccounts.ErrNone) {
		list, err = nil, nil // nothing saved yet: no chat
	}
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
	return savedChat{}, out.Ambiguous(fmt.Errorf("%q is a chat in several accounts (%s): pass --account", chat, strings.Join(names, ", ")))
}

func newMessagesCmd(f *rootFlags) *cobra.Command {
	var chat string
	var limit int
	var before int64
	cmd := &cobra.Command{
		Use:   "messages",
		Short: "Print a saved chat's messages, the newest ones by default",
		Long: `Prints the messages of one saved chat, oldest first: the newest --limit of
them, or with --before the ones sent at or before that time, to go further
back. With --json each is the object ` + "`sigcli watch`" + ` prints for a new one
(kind is text, media, system or delete; a deleted message has no text).

It reads the account's main.jsonl and nothing else: no Signal connection,
and it works whether or not the sync is running. Nothing is marked read.
Disappearing messages are not in the file, and so not here.`,
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			c, err := findSaved(f, chat)
			if err != nil {
				return err
			}
			defer c.store.Close()
			msgs, err := sigarchiver.ChatMessages(c.store, c.id)
			if err != nil {
				return err
			}
			msgs = watch.Page(msgs, before, limit)
			sources.Read("sigcli", msgs)
			if f.asJSON {
				return f.mode.Write(stdout, watch.Result("sigcli", "signal", c.row.ID, msgs))
			}
			return watch.Print(stdout, msgs)
		},
	}
	cmd.Flags().StringVar(&chat, "chat", "", "the chat: its id or its name (case does not matter)")
	cmd.Flags().IntVar(&limit, "limit", 50, "how many messages at most (0: all)")
	cmd.Flags().Int64Var(&before, "before", 0, "only messages sent at or before this time (unix ms)")
	_ = cmd.MarkFlagRequired("chat")
	addAccountFlag(cmd, f, "the Signal account the chat is in, needed when several have it")
	return cmd
}

func newMarkReadCmd(f *rootFlags) *cobra.Command {
	var chat string
	cmd := &cobra.Command{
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
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			res, err := execute(f, request{Op: "read", Account: f.account, Chat: chat})
			if err != nil {
				return err
			}
			if f.asJSON {
				return f.mode.Write(stdout, out.Result{Data: res, Summary: "marked read"})
			}
			if m, ok := res.(map[string]any); ok {
				fmt.Fprintf(stdout, "Marked %v read\n", m["chat"])
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&chat, "chat", "", "the chat: its id or its name (case does not matter)")
	_ = cmd.MarkFlagRequired("chat")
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

func doMarkRead(ctx context.Context, a *account, r request) (any, error) {
	id, err := savedID(a, r.Chat)
	if err != nil {
		return nil, err
	}
	if err := a.waitConnected(ctx); err != nil { // also in a sync that is reconnecting
		return nil, err
	}
	n, err := a.arc.MarkRead(ctx, id)
	if err != nil {
		return nil, err
	}
	return map[string]any{"chat": strconv.FormatUint(id, 10), "messages": n}, nil
}

func doBlock(ctx context.Context, a *account, r request) (any, error) {
	id, err := savedID(a, r.Chat)
	if err != nil {
		return nil, err
	}
	if err := a.waitConnected(ctx); err != nil {
		return nil, err
	}
	if err := a.arc.Block(ctx, id); err != nil {
		return nil, err
	}
	return map[string]any{"chat": strconv.FormatUint(id, 10)}, nil
}

func newScreenerCmd(f *rootFlags) *cobra.Command {
	return screen.Command{
		Tool: "sigcli", JSON: &f.asJSON, Mode: &f.mode, Out: stdout,
		Accounts: func(sel string) ([]screen.Account, error) {
			reg, err := loadRegistry(f, false)
			if err != nil {
				return nil, err
			}
			list, err := reg.Filter(sel)
			if errors.Is(err, sigaccounts.ErrNone) {
				list, err = nil, nil // nothing saved yet: nobody waits
			}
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
	}.Cobra()
}
