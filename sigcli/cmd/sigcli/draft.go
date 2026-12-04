package main

import (
	"errors"

	"github.com/spf13/cobra"

	"github.com/ferdousbhai/messages-for-omarchy/internal/draft"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigaccounts"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigarchiver"
)

// newDraftCmd is `sigcli draft` (internal/draft): Signal's draft of a chat
// stays on the device it was typed on, so a draft is in the account's
// bookkeeping folder alone.
func newDraftCmd(f *rootFlags) *cobra.Command {
	return draft.Command{
		Tool: "sigcli", Messenger: "Signal", AccountEnv: "SIGCLI_ACCOUNT",
		JSON: &f.asJSON, Mode: &f.mode, Out: stdout,
		Accounts: func(sel string) ([]draft.Account, error) {
			reg, err := loadRegistry(f, false)
			if err != nil {
				return nil, err
			}
			list, err := reg.Filter(sel)
			if errors.Is(err, sigaccounts.ErrNone) {
				list, err = nil, nil // nothing saved yet: no drafts
			}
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
			f.account = sel
			c, err := findSaved(f, to)
			if err != nil {
				return "", draft.Chat{}, err
			}
			c.store.Close()
			return c.Folder, draft.Chat{ID: c.row.ID, Name: c.row.Name}, nil
		},
		Send: func(account string, d draft.Draft) (any, error) {
			// A file's caption is the message's text, as in `send file`.
			return execute(f, request{Op: "send", Account: account, To: d.Chat, Text: d.Text, File: d.File})
		},
	}.Cobra()
}
