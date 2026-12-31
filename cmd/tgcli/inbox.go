package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/screen"
	"github.com/ferdousbhai/messages-for-omarchy/internal/sources"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgaccounts"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgarchiver"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
)

// What an app that shows the chats needs beside `chats`, `send` and `watch`:
// a chat's messages (`messages`), telling Telegram it was read (`mark-read`)
// and the Screener (`screener`). Every tool has the three, with the same
// flags and the same JSON.

// savedChat is a saved chat and the account it is in.
type savedChat struct {
	tgaccounts.Account
	store *tgexport.Store
	peer  tgexport.PeerID
}

// findSaved is the saved chat a name, folder or id names, in the account
// sel names or the only one that has it. A name several chats of one
// account have counts as that account having it, so another account's chat
// of that name is never picked in its place.
func findSaved(f *rootFlags, sel, chat string) (savedChat, error) {
	reg, list, err := savedAccounts(f, sel)
	if err != nil {
		return savedChat{}, err
	}
	var found []savedChat
	var names []string // the accounts that have it, once or more
	var ambiguous, firstErr error
	for _, a := range list {
		store, err := openReadOnly(reg, a)
		if err != nil {
			return savedChat{}, fmt.Errorf("%s: %w", a.Label(), err)
		}
		peer, err := resolveChat(store, chat)
		switch {
		case errors.Is(err, errSeveral):
			ambiguous = errors.Join(ambiguous, fmt.Errorf("%s: %w", a.Folder, err))
			names = append(names, a.Folder)
			continue
		case err != nil:
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		found = append(found, savedChat{a, store, peer})
		names = append(names, a.Folder)
	}
	switch {
	case len(names) > 1:
		return savedChat{}, out.WithHint(
			out.Ambiguous(fmt.Errorf("%q is a chat in several accounts (%s): pass --account", chat, strings.Join(names, ", "))),
			"pass --account <account> (Try: tgcli chats --json)",
		)
	case ambiguous != nil:
		return savedChat{}, ambiguous
	case len(found) == 1:
		return found[0], nil
	case firstErr != nil:
		return savedChat{}, firstErr
	}
	return savedChat{}, out.WithHint(out.NotFound(fmt.Errorf("no saved chat %q; use its name, folder or id (see `tgcli chats`)", chat)), "Try: tgcli chats")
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
back. With --json each is the object ` + "`tgcli watch`" + ` prints for a new one
(kind is text, media or system; a message deleted in Telegram is gone from
the folder, so it is not printed).

It reads the chat's folder and nothing else: no Telegram connection, and it
works whether or not the sync is running. Nothing is marked read.`,
		Args: subcmd.NoArgs,
		RunE: func(*subcmd.Command, []string) error {
			if limit < 0 {
				return out.WithHint(out.Usage(errors.New("--limit must be 0 (all) or greater")), "Try: tgcli messages --chat \"<name>\" --limit 20")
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
				saved, err := c.store.Chat(c.peer)
				if err != nil {
					return err
				}
				msgs = tgarchiver.ChatMessagesPage(c.store, c.ID, saved, before, reqLimit)
				chatID = string(c.peer)
			}
			more := false
			if limit > 0 && len(msgs) > limit {
				msgs = msgs[len(msgs)-limit:]
				more = true
			}
			sources.Read("tgcli", msgs)
			if f.asJSON {
				return f.mode.Write(stdout, watch.Result("tgcli", "telegram", chatID, msgs, more, limit))
			}
			return watch.PrintPage(stdout, "tgcli", chatID, msgs, more)
		},
	}
	cmd.Flags().StringVar(&chat, "chat", "", "the chat: its name, folder or id")
	cmd.Flags().IntVar(&limit, "limit", 50, "how many messages at most (0: all)")
	cmd.Flags().Int64Var(&before, "before", 0, "only messages sent at or before this time (unix ms)")
	_ = cmd.MarkFlagRequired("chat")
	addAccountFlag(cmd, f, "the Telegram account the chat is in, needed when several have it")
	return cmd
}

func newMarkReadCmd(f *rootFlags) *subcmd.Command {
	cmd := cli.ChatCommand{
		Use:   "mark-read",
		Short: "Tell Telegram you have read a chat, as opening it in an app does",
		Long: `Marks a chat read on Telegram: your phone and other devices stop showing it
unread, the bar stops counting it, and the people who wrote see their messages
read. Telegram has no setting that hides this from them.

Reading the chat's folder never does this. Only run it when the person the
account belongs to has read the messages or asked for it.`,
		ChatUsage: "the chat: its name, folder or id",
		Run: func(chat string) (any, error) {
			return execute(f, request{Op: "read", Account: f.account, Chat: chat})
		},
		Done: "Marked", After: "read", Summary: "marked read",
		JSON: &f.asJSON, Mode: &f.mode, Out: stdout,
	}.Cmd()
	addAccountFlag(cmd, f, oneAccountUsage)
	return cmd
}

// connectedChat is the saved chat a request names, once the account is
// connected: what mark-read and block need.
func connectedChat(ctx context.Context, a *account, r request) (tgexport.PeerID, error) {
	peer, err := resolveChat(a.store, r.Chat)
	if err != nil {
		return "", err
	}
	return peer, a.waitConnected(ctx)
}

func doMarkRead(ctx context.Context, a *account, r request) (any, error) {
	peer, err := connectedChat(ctx, a, r)
	if err != nil {
		return nil, err
	}
	n, err := a.arc.MarkRead(ctx, peer)
	if err != nil {
		return nil, err
	}
	return map[string]any{"chat": string(peer), "messages": n}, nil
}

func doBlock(ctx context.Context, a *account, r request) (any, error) {
	peer, err := connectedChat(ctx, a, r)
	if err != nil {
		return nil, err
	}
	if err := a.arc.Block(ctx, peer); err != nil {
		return nil, err
	}
	return map[string]any{"chat": string(peer)}, nil
}

func newScreenerCmd(f *rootFlags) *subcmd.Command {
	return screen.Command{
		Tool: "tgcli", JSON: &f.asJSON, Mode: &f.mode, Out: stdout,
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
				accts = append(accts, screen.Account{
					Name: a.Folder, List: tgarchiver.OpenScreener(store.Root()),
					Find: func(arg string) (screen.Chat, bool, error) {
						peer, err := resolveChat(store, arg)
						if err != nil {
							if errors.Is(err, errSeveral) {
								return screen.Chat{}, false, err
							}
							return screen.Chat{}, false, nil
						}
						info, ok := store.Info(peer)
						return screen.Chat{ID: string(peer), Name: chatName(info)}, ok, nil
					},
					Named: func(id string) string {
						info, ok := store.Info(tgexport.PeerID(id))
						if !ok {
							return ""
						}
						return chatName(info)
					},
				})
			}
			return accts, nil
		},
		// With the account's folder as the account: the list was changed in
		// that one, and a name alone could be another account's chat too.
		Block: func(account, id string) error {
			_, err := execute(f, request{Op: "block", Account: account, Chat: id})
			return err
		},
	}.Cmd()
}
