package app

import (
	"context"

	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/draft"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
	"github.com/ferdousbhai/messages-for-omarchy/texts/internal/smsarchiver"
	"github.com/ferdousbhai/messages-for-omarchy/texts/internal/tool"
)

// newDraftCmd is `draft` (internal/draft): the phone's own draft of a
// chat stays on the phone, so a draft is in the account's bookkeeping folder
// alone.
func newDraftCmd(f *rootFlags) *subcmd.Command {
	return draft.Command{
		Tool: tool.Current.Name, Messenger: tool.Current.Messenger, AccountEnv: tool.Env("ACCOUNT"),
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
				accts = append(accts, draft.Account{Name: a.Folder, Store: smsarchiver.OpenDrafts(reg.Root(a))})
			}
			return accts, nil
		},
		Find: func(sel, to string) (string, draft.Chat, error) {
			c, err := findSaved(f, sel, to)
			if err == nil {
				return c.Folder, draft.Chat{ID: c.info.JID, Name: c.info.Name}, nil
			}
			if out.ExitCode(err) == out.ExitNotFound && plainNumber(to) != "" { // no chat with them yet
				r, err := resolveDraftTarget(f, sel, to)
				return r.Account, draft.Chat{ID: r.Chat, Name: r.Name}, err
			}
			return "", draft.Chat{}, err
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
