package main

import (
	"context"
	"os"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archiver"
	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/draft"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
)

// newDraftCmd is `wacli draft` (internal/draft): WhatsApp has no draft its
// devices share, so a draft is in the account's bookkeeping folder alone.
func newDraftCmd(f *rootFlags) *subcmd.Command {
	return draft.Command{
		Tool: "wacli", Messenger: "WhatsApp", AccountEnv: "WACLI_ACCOUNT",
		JSON: &f.asJSON, Mode: &f.mode, Out: os.Stdout,
		ListIPC: func(sel string) ([]draft.Row, bool, error) {
			var rows []draft.Row
			handled, err := cli.TryRead(context.Background(), f.storeDir, request{
				Op: "drafts", Account: sel, Dir: f.archiveDir,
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
				accts = append(accts, draft.Account{Name: a.Folder, Store: archiver.OpenDrafts(reg.ArchiveRoot(a))})
			}
			return accts, nil
		},
		Find: func(sel, to string) (string, draft.Chat, error) {
			c, err := findSaved(f, sel, to)
			if err != nil {
				return "", draft.Chat{}, err
			}
			info, _ := c.ar.Info(c.jid.String())
			return c.Folder, draft.Chat{ID: info.JID, Name: info.Name}, nil
		},
		Send: func(account string, d draft.Draft) (any, error) {
			r := request{Op: "send", Account: account, To: d.Chat, Text: d.Text}
			if d.File != "" {
				r.Text, r.File, r.Caption = "", d.File, d.Text
			}
			return sendDraft(f, r)
		},
	}.Cmd()
}

// sendDraft is how a draft goes out: as `wacli send` sends (a variable for
// tests, which never connect).
var sendDraft = execute
