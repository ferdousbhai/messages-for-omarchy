package main

import (
	"fmt"

	"github.com/ferdousbhai/messages-for-omarchy/internal/search"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigarchiver"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigexport"
)

// searched is one chat of an account's main.jsonl as `search` reads it:
// newest message first via ReadAt using the store's index, so chats older than
// the hits already found are never read.
func searched(store *sigexport.Store, st sigexport.ChatStat, maybe func([]byte) bool) search.Chat {
	return search.Chat{
		Last:        int64(st.Last),
		NewestFirst: true,
		Each: func(yield func(watch.Message) bool) error {
			return sigarchiver.EachChatNewest(store, st.Chat.Id, maybe, yield)
		},
	}
}

func newSearchCmd(f *rootFlags) *subcmd.Command {
	cmd := search.Command{
		Tool: "sigcli", Source: "signal", JSON: &f.asJSON, Mode: &f.mode, Out: stdout,
		Chats: func(chat string, maybe func([]byte) bool) ([]search.Chat, func(), error) {
			if chat != "" {
				c, err := findSaved(f, f.account, chat)
				if err != nil {
					return nil, nil, err
				}
				st, _ := c.store.ChatStat(c.id)
				return []search.Chat{searched(c.store, st, maybe)}, func() { c.store.Close() }, nil
			}
			reg, list, err := savedAccounts(f, f.account)
			if err != nil {
				return nil, nil, err
			}
			var chats []search.Chat
			var stores []*sigexport.Store
			done := func() {
				for _, s := range stores {
					s.Close()
				}
			}
			for _, a := range list {
				store, err := openReadOnly(reg, a)
				if err != nil {
					done()
					return nil, nil, fmt.Errorf("%s: %w", a.Label(), err)
				}
				stores = append(stores, store)
				for _, st := range store.Chats() {
					if st.Items == 0 {
						continue
					}
					chats = append(chats, searched(store, st, maybe))
				}
			}
			return chats, done, nil
		},
	}.Cmd()
	addAccountFlag(cmd, f, allAccountUsage)
	return cmd
}
