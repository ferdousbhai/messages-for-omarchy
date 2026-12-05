package main

import (
	"errors"
	"os"

	"github.com/ferdousbhai/messages-for-omarchy/internal/accounts"
	"github.com/ferdousbhai/messages-for-omarchy/internal/open"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/spf13/cobra"
)

// newOpenCmd is `wacli open` (internal/open): a chat, its draft or a search
// hit, shown in the Messages app's window.
func newOpenCmd(f *rootFlags) *cobra.Command {
	return open.Command{
		Tool: "wacli", Source: "whatsapp",
		JSON: &f.asJSON, Mode: &f.mode, Out: os.Stdout,
		Find: func(account, chat string) (string, string, string, error) {
			f.account = account
			c, err := findSaved(f, chat)
			if errors.Is(err, accounts.ErrNoSuch) {
				// An id whose folder is no account's names no saved chat.
				err = out.NotFound(err)
			}
			if err != nil {
				return "", "", "", err
			}
			info, _ := c.ar.Info(c.jid.String())
			return c.Folder, info.JID, info.Name, nil
		},
	}.Cobra()
}
