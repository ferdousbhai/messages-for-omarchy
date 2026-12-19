package main

import (
	"errors"

	"github.com/ferdousbhai/messages-for-omarchy/internal/open"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgaccounts"
)

// newOpenCmd is `tgcli open` (internal/open): a chat, its draft or a search
// hit, shown in the Messages app's window.
func newOpenCmd(f *rootFlags) *subcmd.Command {
	return open.Command{
		Tool: "tgcli", Source: "telegram",
		JSON: &f.asJSON, Mode: &f.mode, Out: stdout,
		Find: func(account, chat string) (string, string, string, error) {
			c, err := findSaved(f, account, chat)
			if errors.Is(err, tgaccounts.ErrNoSuch) {
				// An id whose folder is no account's names no saved chat.
				err = out.NotFound(err)
			}
			if err != nil {
				return "", "", "", err
			}
			info, _ := c.store.Info(c.peer)
			return c.Folder, string(c.peer), chatName(info), nil
		},
	}.Cmd()
}
