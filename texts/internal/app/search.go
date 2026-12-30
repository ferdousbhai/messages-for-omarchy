package app

import (
	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/internal/chatfile"
	"github.com/ferdousbhai/messages-for-omarchy/internal/search"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
	"github.com/ferdousbhai/messages-for-omarchy/texts/internal/tool"
)

// searched is a saved chat as `search` reads it: when its turn comes,
// newest message first, and let go once read.
func searched(s saved, info archive.ChatInfo, skip bool) search.Chat {
	return search.Chat{Last: s.ar.LastSent(info.JID) * 1000, NewestFirst: true, Each: func(yield func(watch.Message) bool) error {
		c, err := s.ar.Chat(info.JID)
		if err != nil {
			if skip {
				logf("skipping %s: %v", info.Folder, err) // one bad chat mustn't hide the rest
				return nil
			}
			return err
		}
		defer c.Unload()
		chatfile.EachNewest(c, yield)
		return nil
	}}
}

func newSearchCmd(f *rootFlags) *subcmd.Command {
	cmd := search.Command{
		Tool: tool.Current.Name, Source: tool.Current.Source, JSON: &f.asJSON, Mode: &f.mode, Out: stdout,
		Chats: func(chat string, _ func([]byte) bool) ([]search.Chat, func(), error) {
			done := func() {}
			if chat != "" {
				c, err := findSaved(f, f.account, chat)
				if err != nil {
					return nil, nil, err
				}
				return []search.Chat{searched(c.saved, c.info, false)}, done, nil
			}
			all, err := openAll(f, f.account)
			if err != nil {
				return nil, nil, err
			}
			var chats []search.Chat
			for _, s := range all {
				for _, info := range s.ar.Chats() {
					chats = append(chats, searched(s, info, true))
				}
			}
			return chats, done, nil
		},
	}.Cmd()
	addAccountFlag(cmd, f, allAccountUsage)
	return cmd
}
