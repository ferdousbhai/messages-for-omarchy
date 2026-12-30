package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/draft"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigaccounts"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigarchiver"
)

// newDraftCmd is `sigcli draft` (internal/draft): Signal's draft of a chat
// stays on the device it was typed on, so a draft is in the account's
// bookkeeping folder alone.
func newDraftCmd(f *rootFlags) *subcmd.Command {
	return draft.Command{
		Tool: "sigcli", Messenger: "Signal", AccountEnv: "SIGCLI_ACCOUNT",
		JSON: &f.asJSON, Mode: &f.mode, Out: stdout,
		ListIPC: func(sel string) ([]draft.Row, bool, error) {
			var rows []draft.Row
			handled, err := cli.TryRead(context.Background(), f.storeDir, request{
				Op: "drafts", Account: sel, Dir: f.dir,
			}, &rows)
			return rows, handled, err
		},
		Accounts: func(sel string) ([]draft.Account, error) {
			reg, list, err := savedAccounts(f, sel)
			if err != nil {
				return nil, err
			}
			var accts []draft.Account
			for _, a := range list {
				accts = append(accts, draft.Account{Name: a.Folder, Store: sigarchiver.OpenDrafts(reg.Root(a))})
			}
			return accts, nil
		},
		Find: func(sel, to string) (string, draft.Chat, error) {
			c, err := findSaved(f, sel, to)
			if err != nil {
				if out.ExitCode(err) == out.ExitNotFound && !errors.Is(err, sigaccounts.ErrNoSuch) {
					trimmed := strings.TrimSpace(to)
					if strings.HasPrefix(trimmed, "+") && strings.Trim(trimmed, "+0123456789 -()") == "" {
						return "", draft.Chat{}, out.WithHint(
							out.NotFound(fmt.Errorf("no saved chat for %s: sigcli cannot look up unknown phone numbers or send before seeing a chat's disappearing-messages timer; message them once from your phone first", trimmed)),
							"Nothing was drafted; Try: sigcli chats",
						)
					}
				}
				return "", draft.Chat{}, err
			}
			c.store.Close()
			return c.Folder, draft.Chat{ID: c.row.ID, Name: c.row.Name}, nil
		},
		CheckReplyTo: func(account, chat, id string) error {
			return checkReplyTarget(f, account, chat, id)
		},
		Send: func(account string, d draft.Draft) (any, error) {
			// A file's caption is the message's text, as in `send file`.
			return execute(f, request{Op: "send", Account: account, To: d.Chat, Text: d.Text, File: d.File, ReplyTo: d.ReplyTo})
		},
	}.Cmd()
}
