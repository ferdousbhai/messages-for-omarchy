package main

import (
	"errors"
	"fmt"

	"github.com/ferdousbhai/messages-for-omarchy/internal/search"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgaccounts"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgarchiver"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
	"github.com/spf13/cobra"
)

// searched is a saved chat as `search` reads it: a message at a time, from
// its file.
func searched(store *tgexport.Store, self int64, c *tgexport.Chat, maybe func([]byte) bool) search.Chat {
	sc := search.Chat{NewestFirst: true, Each: func(yield func(watch.Message) bool) error {
		tgarchiver.EachMessage(store, self, c, maybe, yield)
		return nil
	}}
	if _, last, ok := c.Bounds(); ok {
		if m, err := c.Message(last); err == nil {
			sc.Last = m.Date.UnixMilli()
		}
	}
	return sc
}

func newSearchCmd(f *rootFlags) *cobra.Command {
	cmd := search.Command{
		Tool: "tgcli", Source: "telegram", JSON: &f.asJSON, Mode: &f.mode, Out: stdout,
		Chats: func(chat string, maybe func([]byte) bool) ([]search.Chat, func(), error) {
			done := func() {}
			if chat != "" {
				c, err := findSaved(f, chat)
				if err != nil {
					return nil, nil, err
				}
				saved, err := c.store.Chat(c.peer)
				if err != nil {
					return nil, nil, err
				}
				return []search.Chat{searched(c.store, c.ID, saved, maybe)}, done, nil
			}
			reg, err := loadRegistry(f, false)
			if err != nil {
				return nil, nil, err
			}
			list, err := reg.Filter(f.account)
			if errors.Is(err, tgaccounts.ErrNone) {
				list, err = nil, nil // nothing saved yet: no hits
			}
			if err != nil {
				return nil, nil, err
			}
			var chats []search.Chat
			for _, a := range list {
				store, err := openReadOnly(reg, a)
				if err != nil {
					return nil, nil, fmt.Errorf("%s: %w", a.Label(), err)
				}
				for _, info := range store.Chats() {
					c, err := store.Chat(info.Peer)
					if err != nil {
						logf("skipping %s: %v", info.Folder, err) // one bad chat mustn't hide the rest
						continue
					}
					chats = append(chats, searched(store, a.ID, c, maybe))
				}
			}
			return chats, done, nil
		},
	}.Cobra()
	addAccountFlag(cmd, f, allAccountUsage)
	return cmd
}
