package main

import (
	"fmt"

	"github.com/ferdousbhai/messages-for-omarchy/internal/search"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgarchiver"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
)

// searched is a saved chat as `search` reads it: a message at a time, from
// its file.
func searched(store *tgexport.Store, self int64, c *tgexport.Chat, maybe func([]byte) bool) search.Chat {
	sc := search.Chat{NewestFirst: true, Each: func(yield func(watch.Message) bool) error {
		tgarchiver.EachMessage(store, self, c, maybe, yield)
		return nil
	}}
	if m, ok, err := c.LastMessage(); err == nil && ok {
		sc.Last = m.Date.UnixMilli()
	}
	return sc
}

// searchedLazy delays opening the chat's index and result.json until search
// actually reaches it, using the stat-validated summary timestamp for ordering.
func searchedLazy(store *tgexport.Store, self int64, info tgexport.ChatInfo, lastAt int64, maybe func([]byte) bool) search.Chat {
	return search.Chat{Last: lastAt, NewestFirst: true, Each: func(yield func(watch.Message) bool) error {
		c, err := store.Chat(info.Peer)
		if err != nil {
			logf("skipping %s: %v", info.Folder, err) // one bad chat mustn't hide the rest
			return nil
		}
		tgarchiver.EachMessage(store, self, c, maybe, yield)
		return nil
	}}
}

func newSearchCmd(f *rootFlags) *subcmd.Command {
	cmd := search.Command{
		Tool: "tgcli", Source: "telegram", JSON: &f.asJSON, Mode: &f.mode, Out: stdout,
		Chats: func(chat string, maybe func([]byte) bool) ([]search.Chat, func(), error) {
			done := func() {}
			if chat != "" {
				c, err := findSaved(f, f.account, chat)
				if err != nil {
					return nil, nil, err
				}
				saved, err := c.store.Chat(c.peer)
				if err != nil {
					return nil, nil, err
				}
				return []search.Chat{searched(c.store, c.ID, saved, maybe)}, done, nil
			}
			reg, list, err := savedAccounts(f, f.account)
			if err != nil {
				return nil, nil, err
			}
			var chats []search.Chat
			for _, a := range list {
				store, err := openReadOnly(reg, a)
				if err != nil {
					return nil, nil, fmt.Errorf("%s: %w", a.Label(), err)
				}
				sums := tgarchiver.LoadSummaries(store, a.ID)
				for _, info := range store.Chats() {
					sum, _, err := sums.Get(info)
					if err != nil {
						logf("skipping %s: %v", info.Folder, err) // one bad chat mustn't hide the rest
						continue
					}
					chats = append(chats, searchedLazy(store, a.ID, info, sum.LastAt, maybe))
				}
				sums.Save()
			}
			return chats, done, nil
		},
	}.Cmd()
	addAccountFlag(cmd, f, allAccountUsage)
	return cmd
}
