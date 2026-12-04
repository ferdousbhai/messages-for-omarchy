package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/ferdousbhai/messages-for-omarchy/internal/accounts"
	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/internal/archiver"
	"github.com/ferdousbhai/messages-for-omarchy/internal/search"
	watchpkg "github.com/ferdousbhai/messages-for-omarchy/internal/watch"
	"github.com/spf13/cobra"
)

// searched is a saved chat as `search` reads it.
func searched(c *archive.Chat) search.Chat {
	sc := search.Chat{Each: func(yield func(watchpkg.Message) bool) error {
		for _, m := range archiver.ChatMessages(c) {
			if !yield(m) {
				break
			}
		}
		return nil
	}}
	if rows := c.Rows(); len(rows) > 0 {
		sc.Last = rows[len(rows)-1].TS * 1000
	}
	return sc
}

func newSearchCmd(f *rootFlags) *cobra.Command {
	cmd := search.Command{
		Tool: "wacli", Source: "whatsapp", JSON: &f.asJSON, Mode: &f.mode, Out: os.Stdout,
		Chats: func(chat string, _ func([]byte) bool) ([]search.Chat, func(), error) {
			done := func() {}
			if chat != "" {
				c, err := findSaved(f, chat)
				if err != nil {
					return nil, nil, err
				}
				saved, err := c.ar.Chat(c.jid.String())
				if err != nil {
					return nil, nil, err
				}
				return []search.Chat{searched(saved)}, done, nil
			}
			reg, err := readRegistry(f)
			if err != nil {
				return nil, nil, err
			}
			list, err := reg.Filter(f.account)
			if errors.Is(err, accounts.ErrNone) {
				list, err = nil, nil // nothing saved yet: no hits
			}
			if err != nil {
				return nil, nil, err
			}
			var chats []search.Chat
			for _, a := range list {
				ar, err := f.openArchive(reg, a, true)
				if err != nil {
					return nil, nil, fmt.Errorf("%s: %w", a.Label(), err)
				}
				for _, info := range ar.Chats() {
					c, err := ar.Chat(info.JID)
					if err != nil {
						logf("skipping %s: %v", info.Folder, err) // one bad chat mustn't hide the rest
						continue
					}
					chats = append(chats, searched(c))
				}
			}
			return chats, done, nil
		},
	}.Cobra()
	addAccountFlag(cmd, f, "only this WhatsApp account (default: all)")
	return cmd
}
