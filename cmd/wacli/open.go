package main

import (
	"errors"
	"os"

	"github.com/ferdousbhai/messages-for-omarchy/internal/accounts"
	"github.com/ferdousbhai/messages-for-omarchy/internal/archiver"
	"github.com/ferdousbhai/messages-for-omarchy/internal/open"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
)

// newOpenCmd is `wacli open` (internal/open): a chat, its draft or a search
// hit, shown in the Messages app's window.
func newOpenCmd(f *rootFlags) *subcmd.Command {
	return open.Command{
		Tool: "wacli", Source: "whatsapp",
		JSON: &f.asJSON, Mode: &f.mode, Out: os.Stdout,
		Find: func(account, chat string) (string, string, string, error) {
			c, err := findSaved(f, account, chat)
			if err == nil {
				info, _ := c.ar.Info(c.jid.String())
				return c.Folder, info.JID, info.Name, nil
			}
			if errors.Is(err, accounts.ErrNoSuch) {
				// An id whose folder is no account's names no saved chat.
				return "", "", "", out.NotFound(err)
			}
			if out.ExitCode(err) == out.ExitNotFound {
				if reg, list, rerr := savedAccounts(f, account); rerr == nil {
					for _, a := range list {
						if a.Folder != account {
							continue
						}
						if d, ok, derr := archiver.OpenDrafts(reg.ArchiveRoot(a)).Get(chat); derr == nil && ok && d.Chat == chat {
							return a.Folder, d.Chat, d.Name, nil
						}
					}
				}
			}
			return "", "", "", err
		},
	}.Cmd()
}
