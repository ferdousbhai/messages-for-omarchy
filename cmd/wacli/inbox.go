package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/ferdousbhai/messages-for-omarchy/internal/accounts"
	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/internal/archiver"
	"github.com/ferdousbhai/messages-for-omarchy/internal/chatfile"
	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/screen"
	"github.com/ferdousbhai/messages-for-omarchy/internal/sources"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
	watchpkg "github.com/ferdousbhai/messages-for-omarchy/internal/watch"

	"go.mau.fi/whatsmeow/types"
)

// What an app that shows the chats needs beside `chats`, `send` and `watch`:
// a chat's messages (`messages`), telling WhatsApp it was read (`mark-read`)
// and the Screener (`screener`). Every tool has the three, with the same
// flags and the same JSON.

// savedChat is a saved chat and the account it is in.
type savedChat struct {
	accounts.Account
	ar  *archive.Archive
	jid types.JID
}

// findSaved is the saved chat a name, number or JID names, in the account
// sel names or the only one that has it. A name several chats of one
// account have counts as that account having it, so another account's chat
// of that name is never picked in its place.
func findSaved(f *rootFlags, sel, chat string) (savedChat, error) {
	reg, err := readRegistry(f)
	if err != nil {
		return savedChat{}, err
	}
	list, err := reg.Filter(sel)
	if err != nil {
		return savedChat{}, err
	}
	var found []savedChat
	var names []string // the accounts that have it, once or more
	var ambiguous, firstErr error
	for _, a := range list {
		ar, err := f.openArchive(reg, a, true)
		if err != nil {
			return savedChat{}, fmt.Errorf("%s: %w", a.Label(), err)
		}
		jid, err := resolveChat(ar, chat, nil)
		switch {
		case errors.Is(err, errAmbiguousChat):
			ambiguous = errors.Join(ambiguous, fmt.Errorf("%s: %w", a.Folder, err))
			names = append(names, a.Folder)
			continue
		case err != nil:
			firstErr = errors.Join(firstErr, err)
			continue
		}
		if _, ok := ar.Info(jid.String()); ok {
			found = append(found, savedChat{a, ar, jid})
			names = append(names, a.Folder)
		}
	}
	switch {
	case len(names) > 1:
		return savedChat{}, out.WithHint(
			out.Ambiguous(fmt.Errorf("%q is a chat in several accounts (%s): pass --account", chat, strings.Join(names, ", "))),
			"pass --account <account> (Try: wacli chats --json)",
		)
	case ambiguous != nil:
		return savedChat{}, ambiguous
	case len(found) == 1:
		return found[0], nil
	case firstErr != nil:
		return savedChat{}, firstErr
	}
	return savedChat{}, out.WithHint(out.NotFound(fmt.Errorf("no saved chat is %q (see `wacli chats`)", chat)), "Try: wacli chats")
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
back. With --json each is the object ` + "`wacli watch`" + ` prints for a new one
(kind is text, media, system or delete; a deleted message has no text).

It reads the chat's folder and nothing else: no WhatsApp connection, and it
works whether or not the sync is running. Nothing is marked read.`,
		Args: subcmd.NoArgs,
		RunE: func(cmd *subcmd.Command, _ []string) error {
			if limit < 0 {
				return out.WithHint(out.Usage(errors.New("--limit must be 0 (all) or greater")), "Try: wacli messages --chat \"<name>\" --limit 20")
			}
			reqLimit := limit
			if limit > 0 {
				reqLimit = limit + 1
			}
			var msgs []watchpkg.Message
			var chatID string
			handled := false
			if !f.typedDate {
				var lines []watchpkg.Line
				var err error
				handled, err = cli.TryRead(context.Background(), f.storeDir, request{
					Op: "messages", Account: f.account, Dir: f.archiveDir,
					Chat: chat, Before: before, Limit: reqLimit,
				}, &lines)
				if err != nil {
					return err
				}
				if handled {
					msgs = make([]watchpkg.Message, len(lines))
					for i, l := range lines {
						msgs[i] = l.Message
					}
					if len(msgs) > 0 {
						chatID = msgs[0].Thread
					}
				}
			}
			if !handled {
				c, err := findSaved(f, f.account, chat)
				if err != nil {
					return err
				}
				msgs, err = chatfile.PageFast(c.ar, c.jid.String(), before, reqLimit)
				if err != nil {
					return err
				}
				chatID = c.jid.String()
			}
			more := false
			if limit > 0 && len(msgs) > limit {
				msgs = msgs[len(msgs)-limit:]
				more = true
			}
			sources.Read("wacli", msgs)
			if f.asJSON {
				return f.mode.Write(os.Stdout, watchpkg.Result("wacli", "whatsapp", chatID, msgs, more, limit))
			}
			return watchpkg.PrintPage(os.Stdout, "wacli", chatID, msgs, more)
		},
	}
	cmd.Flags().StringVar(&chat, "chat", "", "the chat: a name, number or JID")
	cmd.Flags().IntVar(&limit, "limit", 50, "how many messages at most (0: all)")
	cmd.Flags().Int64Var(&before, "before", 0, "only messages sent at or before this time (unix ms)")
	_ = cmd.MarkFlagRequired("chat")
	addAccountFlag(cmd, f, "the WhatsApp account the chat is in, needed when several have it")
	return cmd
}

func newMarkReadCmd(f *rootFlags) *subcmd.Command {
	cmd := cli.ChatCommand{
		Use:   "mark-read",
		Short: "Tell WhatsApp you have read a chat, as opening it on a phone does",
		Long: `Marks a chat read on WhatsApp: your phone and other devices stop showing it
unread, the bar stops counting it, and the people who wrote see their messages
read, unless read receipts are off in your WhatsApp settings.

Reading the chat's folder never does this. Only run it when the person the
account belongs to has read the messages or asked for it.`,
		ChatUsage: "the chat: a name, number or JID",
		Run: func(chat string) (any, error) {
			return execute(f, request{Op: "read", Account: f.account, Chat: chat})
		},
		Done: "Marked", After: "read", Summary: "marked read",
		JSON: &f.asJSON, Mode: &f.mode, Out: os.Stdout,
	}.Cmd()
	addAccountFlag(cmd, f, oneAccountUsage)
	return cmd
}

// savedJID is the saved chat r.Chat names in the account.
func savedJID(ctx context.Context, s *account, chat string) (types.JID, error) {
	jid, err := resolveChat(s.ar, chat, s.lidOf(ctx))
	if err != nil {
		return types.JID{}, err
	}
	if _, ok := s.ar.Info(jid.String()); !ok {
		return types.JID{}, out.WithHint(out.NotFound(fmt.Errorf("no saved chat is %q (see `wacli chats`)", chat)), "Nothing was changed; Try: wacli chats")
	}
	return jid, nil
}

// What mark-read and block ask of the account: to be logged in, and the
// archiver's message to WhatsApp (variables for tests).
var (
	waitReady    = (*account).waitLoggedIn
	markChatRead = (*archiver.Archiver).MarkRead
	blockChat    = (*archiver.Archiver).Block
)

func doMarkRead(ctx context.Context, s *account, r request) (any, error) {
	jid, err := savedJID(ctx, s, r.Chat)
	if err != nil {
		return nil, err
	}
	if err := waitReady(s, ctx); err != nil {
		return nil, err
	}
	n, err := markChatRead(s.arc, ctx, jid.String())
	if err != nil {
		return nil, err
	}
	return map[string]any{"chat": jid.String(), "messages": n}, nil
}

func doBlock(ctx context.Context, s *account, r request) (any, error) {
	jid, err := savedJID(ctx, s, r.Chat)
	if err != nil {
		return nil, err
	}
	if err := waitReady(s, ctx); err != nil {
		return nil, err
	}
	if err := blockChat(s.arc, ctx, jid.String()); err != nil {
		return nil, err
	}
	return map[string]any{"chat": jid.String()}, nil
}

func newScreenerCmd(f *rootFlags) *subcmd.Command {
	return screen.Command{
		Tool: "wacli", JSON: &f.asJSON, Mode: &f.mode, Out: os.Stdout,
		Accounts: func(sel string) ([]screen.Account, error) {
			reg, list, err := savedAccounts(f, sel)
			if err != nil {
				return nil, err
			}
			var accts []screen.Account
			for _, a := range list {
				ar, err := f.openArchive(reg, a, true)
				if err != nil {
					return nil, fmt.Errorf("%s: %w", a.Label(), err)
				}
				accts = append(accts, screen.Account{
					Name: a.Folder, List: archiver.OpenScreener(ar.Root()),
					Find: func(arg string) (screen.Chat, bool, error) {
						jid, err := resolveChat(ar, arg, nil)
						if err != nil {
							if errors.Is(err, errAmbiguousChat) {
								return screen.Chat{}, false, err
							}
							return screen.Chat{}, false, nil
						}
						info, ok := ar.Info(jid.String())
						return screen.Chat{ID: info.JID, Name: info.Name}, ok, nil
					},
					Named: func(id string) string {
						info, _ := ar.Info(id)
						return info.Name
					},
				})
			}
			return accts, nil
		},
		Block: func(account, id string) error {
			_, err := execute(f, request{Op: "block", Account: account, Chat: id})
			return err
		},
	}.Cmd()
}
