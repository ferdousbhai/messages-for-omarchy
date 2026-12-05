package main

import (
	"errors"

	"github.com/spf13/cobra"

	"github.com/ferdousbhai/messages-for-omarchy/internal/open"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigaccounts"
)

// newOpenCmd is `sigcli open` (internal/open): a chat, its draft or a
// search hit, shown in the Messages app's window.
func newOpenCmd(f *rootFlags) *cobra.Command {
	return open.Command{
		Tool: "sigcli", Source: "signal",
		JSON: &f.asJSON, Mode: &f.mode, Out: stdout,
		Find: func(account, chat string) (string, string, string, error) {
			f.account = account
			c, err := findSaved(f, chat)
			if errors.Is(err, sigaccounts.ErrNoSuch) {
				// An id whose folder is no account's names no saved chat.
				err = out.NotFound(err)
			}
			if err != nil {
				return "", "", "", err
			}
			c.store.Close()
			return c.Folder, c.row.ID, c.row.Name, nil
		},
	}.Cobra()
}
