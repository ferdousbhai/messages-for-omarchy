package main

import (
	"fmt"
	"os"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/internal/archiver"
	"github.com/ferdousbhai/messages-for-omarchy/internal/search"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
	watchpkg "github.com/ferdousbhai/messages-for-omarchy/internal/watch"
)

// searched is a saved chat as `search` reads it. Listing it reads nothing
// of it but the end of its index (when its newest message was sent, which
// puts the chats in order); it is read when its turn comes, newest message
// first and one at a time, and let go once read. So a search holds one
// chat in memory however many are saved, and the chats older than the hits
// it has by then are never read. A chat that cannot be read fails the
// search, or with skip is left out, said in the log.
func searched(ar *archive.Archive, info archive.ChatInfo, skip bool) search.Chat {
	return search.Chat{Last: ar.LastSent(info.JID) * 1000, NewestFirst: true, Each: func(yield func(watchpkg.Message) bool) error {
		c, err := ar.Chat(info.JID)
		if err != nil {
			if skip {
				logf("skipping %s: %v", info.Folder, err) // one bad chat mustn't hide the rest
				return nil
			}
			return err
		}
		defer c.Unload()
		archiver.EachNewest(c, yield)
		return nil
	}}
}

func newSearchCmd(f *rootFlags) *subcmd.Command {
	cmd := search.Command{
		Tool: "wacli", Source: "whatsapp", JSON: &f.asJSON, Mode: &f.mode, Out: os.Stdout,
		Chats: func(chat string, _ func([]byte) bool) ([]search.Chat, func(), error) {
			done := func() {}
			if chat != "" {
				c, err := findSaved(f, f.account, chat)
				if err != nil {
					return nil, nil, err
				}
				info, _ := c.ar.Info(c.jid.String())
				return []search.Chat{searched(c.ar, info, false)}, done, nil
			}
			reg, list, err := savedAccounts(f, f.account)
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
					chats = append(chats, searched(ar, info, true))
				}
			}
			return chats, done, nil
		},
	}.Cmd()
	addAccountFlag(cmd, f, "only this WhatsApp account (default: all)")
	return cmd
}
