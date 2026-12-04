package main

import (
	"errors"
	"os"

	"github.com/ferdousbhai/messages-for-omarchy/internal/accounts"
	"github.com/ferdousbhai/messages-for-omarchy/internal/archiver"
	"github.com/ferdousbhai/messages-for-omarchy/internal/draft"
	"github.com/spf13/cobra"
)

// newDraftCmd is `wacli draft` (internal/draft): WhatsApp has no draft its
// devices share, so a draft is in the account's bookkeeping folder alone.
func newDraftCmd(f *rootFlags) *cobra.Command {
	return draft.Command{
		Tool: "wacli", Messenger: "WhatsApp", AccountEnv: "WACLI_ACCOUNT",
		JSON: &f.asJSON, Mode: &f.mode, Out: os.Stdout,
		Accounts: func(sel string) ([]draft.Account, error) {
			reg, err := readRegistry(f)
			if err != nil {
				return nil, err
			}
			list, err := reg.Filter(sel)
			if errors.Is(err, accounts.ErrNone) {
				list, err = nil, nil // nothing saved yet: no drafts
			}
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
			f.account = sel
			c, err := findSaved(f, to)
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
	}.Cobra()
}

// sendDraft is how a draft goes out: as `wacli send` sends (a variable for
// tests, which never connect).
var sendDraft = execute
