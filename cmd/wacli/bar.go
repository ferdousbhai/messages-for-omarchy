package main

import (
	"context"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/bar"
)

// followBar keeps the bar's line for WhatsApp current until ctx ends, then
// removes it (see internal/bar). The returned func waits for that.
func followBar(ctx context.Context, f *rootFlags, accts []*account) (wait func()) {
	said := map[*account]*bar.Newest{}
	chs := make([]<-chan struct{}, 0, len(accts))
	for _, a := range accts {
		said[a] = &bar.Newest{}
		chs = append(chs, a.arc.Notify())
	}
	return bar.Follow(ctx, "whatsapp", f.archiveDir, 5*time.Second, bar.Merge(ctx, chs...), func() []bar.Account {
		line := make([]bar.Account, 0, len(accts))
		for _, a := range accts {
			// An account that ended keeps saying why; one never
			// linked again has no connection to wait for.
			state := a.arc.Standing()
			if state == "connecting" && !a.wa.IsAuthed() {
				state = "unlinked"
			}
			waiting := a.arc.WaitingChats()
			unread, chats := a.arc.Unread(ctx)
			line = append(line, bar.Account{
				Name: a.Folder, State: state, Unread: unread, Chats: bar.Chats(chats, a.arc.NewestMessage, said[a]),
				Waiting: len(waiting), Screener: bar.Chats(waiting, nil, nil),
			})
		}
		return line
	})
}
