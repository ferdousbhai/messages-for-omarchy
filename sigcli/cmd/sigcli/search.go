package main

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/ferdousbhai/messages-for-omarchy/internal/search"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigaccounts"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigarchiver"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigexport"
)

// searched is an account's main.jsonl as `search` reads it: one pass over
// the file, a message at a time, of one chat or of all. The file is not in
// the order of the messages' times, so nothing says when its newest is.
func searched(store *sigexport.Store, chat uint64, all bool, maybe func([]byte) bool) search.Chat {
	return search.Chat{Each: func(yield func(watch.Message) bool) error {
		return sigarchiver.EachMessage(store, chat, all, maybe, yield)
	}}
}

func newSearchCmd(f *rootFlags) *cobra.Command {
	cmd := search.Command{
		Tool: "sigcli", Source: "signal", JSON: &f.asJSON, Mode: &f.mode, Out: stdout,
		Chats: func(chat string, maybe func([]byte) bool) ([]search.Chat, func(), error) {
			if chat != "" {
				c, err := findSaved(f, chat)
				if err != nil {
					return nil, nil, err
				}
				return []search.Chat{searched(c.store, c.id, false, maybe)}, func() { c.store.Close() }, nil
			}
			reg, err := loadRegistry(f, false)
			if err != nil {
				return nil, nil, err
			}
			list, err := reg.Filter(f.account)
			if errors.Is(err, sigaccounts.ErrNone) {
				list, err = nil, nil // nothing saved yet: no hits
			}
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
				chats = append(chats, searched(store, 0, true, maybe))
			}
			return chats, done, nil
		},
	}.Cobra()
	addAccountFlag(cmd, f, allAccountUsage)
	return cmd
}
