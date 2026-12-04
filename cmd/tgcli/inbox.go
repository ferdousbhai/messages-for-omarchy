package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/screen"
	"github.com/ferdousbhai/messages-for-omarchy/internal/sources"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgaccounts"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgarchiver"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
	"github.com/spf13/cobra"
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
// --account names or the only one that has it.
func findSaved(f *rootFlags, chat string) (savedChat, error) {
	reg, err := loadRegistry(f, false)
	if err != nil {
		return savedChat{}, err
	}
	list, err := reg.Filter(f.account)
	if errors.Is(err, tgaccounts.ErrNone) {
		list, err = nil, nil // nothing saved yet: no such chat
	}
	if err != nil {
		return savedChat{}, err
	}
	var found []savedChat
	var firstErr error
	for _, a := range list {
		store, err := openReadOnly(reg, a)
		if err != nil {
			return savedChat{}, fmt.Errorf("%s: %w", a.Label(), err)
		}
		peer, err := resolveChat(store, chat)
		if err != nil {
			if firstErr == nil || severalMatch(err) {
				firstErr = err
			}
			continue
		}
		found = append(found, savedChat{a, store, peer})
	}
	switch len(found) {
	case 0:
		if firstErr != nil {
			return savedChat{}, firstErr
		}
		return savedChat{}, out.NotFound(fmt.Errorf("no saved chat %q; use its name, folder or id (see `tgcli chats`)", chat))
	case 1:
		return found[0], nil
	}
	var names []string
	for _, c := range found {
		names = append(names, c.Folder)
	}
	return savedChat{}, out.Ambiguous(fmt.Errorf("%q is a chat in several accounts (%s): pass --account", chat, strings.Join(names, ", ")))
}

// severalMatch reports whether resolveChat refused a name because several
// chats of the account have it.
func severalMatch(err error) bool { return errors.Is(err, errSeveral) }

func newMessagesCmd(f *rootFlags) *cobra.Command {
	var chat string
	var limit int
	var before int64
	cmd := &cobra.Command{
		Use:   "messages",
		Short: "Print a saved chat's messages, the newest ones by default",
		Long: `Prints the messages of one saved chat, oldest first: the newest --limit of
them, or with --before the ones sent at or before that time, to go further
back. With --json each is the object ` + "`tgcli watch`" + ` prints for a new one
(kind is text, media or system; a message deleted in Telegram is gone from
the folder, so it is not printed).

It reads the chat's folder and nothing else: no Telegram connection, and it
works whether or not the sync is running. Nothing is marked read.`,
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			c, err := findSaved(f, chat)
			if err != nil {
				return err
			}
			saved, err := c.store.Chat(c.peer)
			if err != nil {
				return err
			}
			msgs := watch.Page(tgarchiver.ChatMessages(c.store, c.ID, saved), before, limit)
			sources.Read("tgcli", msgs)
			if f.asJSON {
				return f.mode.Write(stdout, watch.Result("tgcli", "telegram", string(c.peer), msgs))
			}
			return watch.Print(stdout, msgs)
		},
	}
	cmd.Flags().StringVar(&chat, "chat", "", "the chat: its name, folder or id")
	cmd.Flags().IntVar(&limit, "limit", 50, "how many messages at most (0: all)")
	cmd.Flags().Int64Var(&before, "before", 0, "only messages sent at or before this time (unix ms)")
	_ = cmd.MarkFlagRequired("chat")
	addAccountFlag(cmd, f, "the Telegram account the chat is in, needed when several have it")
	return cmd
}

func newMarkReadCmd(f *rootFlags) *cobra.Command {
	var chat string
	cmd := &cobra.Command{
		Use:   "mark-read",
		Short: "Tell Telegram you have read a chat, as opening it in an app does",
		Long: `Marks a chat read on Telegram: your phone and other devices stop showing it
unread, the bar stops counting it, and the people who wrote see their messages
read. Telegram has no setting that hides this from them.

Reading the chat's folder never does this. Only run it when the person the
account belongs to has read the messages or asked for it.`,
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
				fmt.Fprintf(stdout, "Marked %s read\n", plain(fmt.Sprint(m["chat"])))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&chat, "chat", "", "the chat: its name, folder or id")
	_ = cmd.MarkFlagRequired("chat")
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

func newScreenerCmd(f *rootFlags) *cobra.Command {
	return screen.Command{
		Tool: "tgcli", JSON: &f.asJSON, Mode: &f.mode, Out: stdout,
		Accounts: func(sel string) ([]screen.Account, error) {
			reg, err := loadRegistry(f, false)
			if err != nil {
				return nil, err
			}
			list, err := reg.Filter(sel)
			if errors.Is(err, tgaccounts.ErrNone) {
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
				accts = append(accts, screen.Account{
					Name: a.Folder, List: tgarchiver.OpenScreener(store.Root()),
					Find: func(arg string) (screen.Chat, bool, error) {
						peer, err := resolveChat(store, arg)
						if err != nil {
							if severalMatch(err) {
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
	}.Cobra()
}
