package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/screen"
	"github.com/ferdousbhai/messages-for-omarchy/internal/sources"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
	"github.com/ferdousbhai/messages-for-omarchy/texts/internal/smsarchiver"
	"github.com/ferdousbhai/messages-for-omarchy/texts/internal/tool"
)

// What an app that shows the chats needs beside `chats`, `send` and `watch`:
// a chat's messages (`messages`), telling the phone it was read
// (`mark-read`), deleting it (`delete-chat`, `report-spam`) and the Screener
// (`screener`). Every tool has them, with the same flags and the same JSON.

func noSavedChat(arg string) error {
	return out.WithHint(out.NotFound(fmt.Errorf(tool.Text("no saved chat is %q; use its id or its name, in any case (see `{tool} chats`)"), arg)), tool.Text("Try: {tool} chats"))
}

// savedChat is a saved chat and the account it is in.
type savedChat struct {
	saved
	info archive.ChatInfo
}

// findSaved is the saved chat an id or a name (ignoring case) names, in the
// account sel names or the only one that has it.
func findSaved(f *rootFlags, sel, chat string) (savedChat, error) {
	all, err := openAll(f, sel)
	if err != nil {
		return savedChat{}, err
	}
	return findIn(all, chat)
}

func findIn(all []saved, chat string) (savedChat, error) {
	var found []savedChat
	var names []string
	for _, s := range all {
		info, ok, err := s.find(chat)
		if err != nil {
			return savedChat{}, err
		}
		if ok {
			found = append(found, savedChat{s, info})
			names = append(names, s.Folder)
		}
	}
	switch len(found) {
	case 0:
		return savedChat{}, noSavedChat(chat)
	case 1:
		return found[0], nil
	}
	return savedChat{}, out.WithHint(
		out.Ambiguous(fmt.Errorf("%q is a chat in several accounts (%s): pass --account", chat, strings.Join(names, ", "))),
		tool.Text("pass --account <account> (Try: {tool} chats --json)"),
	)
}

// chatID is the id of the account's saved chat that chat names.
func (s saved) chatID(chat string) (string, error) {
	info, ok, err := s.find(chat)
	if err == nil && !ok {
		err = noSavedChat(chat)
	}
	return info.JID, err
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
back. With --json each is the object ` + "`{tool} watch`" + ` prints for a new one
(kind is text, media, system or delete; a deleted message has no text).

It reads the chat's folder and nothing else: the phone is not asked, and it
works whether or not the sync is running. Nothing is marked read.`,
		Args: subcmd.NoArgs,
		RunE: func(*subcmd.Command, []string) error {
			if limit < 0 {
				return out.WithHint(out.Usage(errors.New("--limit must be 0 (all) or greater")), tool.Text("Try: {tool} messages --chat \"<name>\" --limit 20"))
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
				msgs, err = smsarchiver.Messages(c.ar, c.info.JID, before, reqLimit)
				if err != nil {
					return err
				}
				chatID = c.info.JID
			}
			more := false
			if limit > 0 && len(msgs) > limit {
				msgs = msgs[len(msgs)-limit:]
				more = true
			}
			sources.Read(tool.Current.Name, msgs)
			if f.asJSON {
				return f.mode.Write(stdout, watch.Result(tool.Current.Name, tool.Current.Source, chatID, msgs, more, limit))
			}
			return watch.PrintPage(stdout, tool.Current.Name, chatID, msgs, more)
		},
	}
	cmd.Flags().StringVar(&chat, "chat", "", "the chat: its id or its name (case does not matter)")
	cmd.Flags().IntVar(&limit, "limit", 50, "how many messages at most (0: all)")
	cmd.Flags().Int64Var(&before, "before", 0, "only messages sent at or before this time (unix ms)")
	_ = cmd.MarkFlagRequired("chat")
	addAccountFlag(cmd, f, "the phone the chat is on, needed when several have it")
	return cmd
}

func newMarkReadCmd(f *rootFlags) *subcmd.Command {
	cmd := cli.ChatCommand{
		Use:   "mark-read",
		Short: "Mark a chat read on the phone, as opening it there does",
		Long: `Marks a chat read on the phone: it stops showing the messages unread, and
the bar stops counting them. In an RCS chat the people who wrote see their
messages read, unless read receipts are off in Google Messages' settings.

Reading the folder never does this. Only run it when the person the phone
belongs to has read the messages or asked for it.`,
		ChatUsage: "the chat: its id or its name (case does not matter)",
		Run: func(chat string) (any, error) {
			return execute(f, request{Op: "read", Account: f.account, Chat: chat})
		},
		Done: "Marked", After: "read", Summary: "marked read",
		JSON: &f.asJSON, Mode: &f.mode, Out: stdout,
	}.Cmd()
	addAccountFlag(cmd, f, "the phone the chat is on, needed when several are paired")
	return cmd
}

func newDeleteChatCmd(f *rootFlags) *subcmd.Command {
	cmd := cli.ChatCommand{
		Use:   "delete-chat",
		Short: "Delete a chat on the phone, and its saved copy here",
		Long: `Deletes the chat as "Delete" in Google Messages does, and then its saved
copy here: its folder with every message and file, its draft and its
Screener entry. An RCS group is left first, and the group sees that you
left. A text (MMS) group can't be left: a message sent to it later begins
the chat anew, as any message that arrives afterwards does. ` + "`{tool} watch`" + `
prints a "gone" line for it.

There is no undo: the saved history is gone too. A chat deleted on the
phone is deleted here the same way. A chat of a phone you no longer have is
deleted here alone.`,
		ChatUsage: "the chat: its id or its name (case does not matter)",
		Run: func(chat string) (any, error) {
			return execute(f, request{Op: "delete-chat", Account: f.account, Chat: chat})
		},
		Done: "Deleted", Summary: "deleted",
		JSON: &f.asJSON, Mode: &f.mode, Out: stdout,
	}.Cmd()
	addAccountFlag(cmd, f, "the phone the chat is on, needed when several are paired")
	return cmd
}

func newReportSpamCmd(f *rootFlags) *subcmd.Command {
	cmd := cli.ChatCommand{
		Use:   "report-spam",
		Short: "Report a chat as spam, block the sender, and delete the chat",
		Long: `Does what "Block & report spam" in Google Messages does: Google is told the
chat is spam and the phone blocks who it is with. Then the chat is deleted
as ` + "`{tool} delete-chat`" + ` does. In a group nobody is blocked.

Unblock someone on the phone.`,
		ChatUsage: "the chat: its id or its name (case does not matter)",
		Run: func(chat string) (any, error) {
			return execute(f, request{Op: "report-spam", Account: f.account, Chat: chat})
		},
		Done: "Deleted", Summary: "reported and deleted",
		Text: cli.SpamText("Google"),
		JSON: &f.asJSON, Mode: &f.mode, Out: stdout,
	}.Cmd()
	addAccountFlag(cmd, f, "the phone the chat is on, needed when several are paired")
	return cmd
}

func connectedChat(ctx context.Context, a *account, chat string) (string, error) {
	id, err := a.saved().chatID(chat)
	if err != nil {
		return "", err
	}
	return id, a.waitConnected(ctx) // also in a sync that is reconnecting
}

func doMarkRead(ctx context.Context, a *account, r request) (any, error) {
	id, err := connectedChat(ctx, a, r.Chat)
	if err != nil {
		return nil, err
	}
	if err := a.arc.MarkRead(ctx, id); err != nil {
		return nil, err
	}
	return map[string]any{"chat": id}, nil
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
	return map[string]any{"chat": id, "deleted": true, "left": left}, nil
}

func doReportSpam(ctx context.Context, a *account, r request) (any, error) {
	id, err := connectedChat(ctx, a, r.Chat)
	if err != nil {
		return nil, err
	}
	blocked, left, err := a.arc.ReportSpam(ctx, id)
	if err != nil {
		return nil, err
	}
	return map[string]any{"chat": id, "reported": true, "blocked": blocked, "deleted": true, "left": left}, nil
}

func doBlock(ctx context.Context, a *account, r request) (any, error) {
	id, err := connectedChat(ctx, a, r.Chat)
	if err != nil {
		return nil, err
	}
	if err := a.arc.Block(ctx, id); err != nil {
		return nil, err
	}
	return map[string]any{"chat": id}, nil
}

func newScreenerCmd(f *rootFlags) *subcmd.Command {
	return screen.Command{
		Tool: tool.Current.Name, JSON: &f.asJSON, Mode: &f.mode, Out: stdout,
		Accounts: func(sel string) ([]screen.Account, error) {
			all, err := openAll(f, sel)
			if err != nil {
				return nil, err
			}
			var accts []screen.Account
			for _, s := range all {
				accts = append(accts, screen.Account{
					Name: s.Folder, List: smsarchiver.OpenScreener(s.ar.Root()),
					Find: func(arg string) (screen.Chat, bool, error) {
						info, ok, err := s.find(arg)
						return screen.Chat{ID: info.JID, Name: info.Name}, ok, err
					},
					Named: func(id string) string {
						info, _ := s.ar.Info(id)
						return info.Name
					},
				})
			}
			return accts, nil
		},
		// The phone keeps the block list, and blocks.
		Block: func(account, id string) error {
			_, err := execute(f, request{Op: "block", Account: account, Chat: id})
			return err
		},
	}.Cmd()
}
