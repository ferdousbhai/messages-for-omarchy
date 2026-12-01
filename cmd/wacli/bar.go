package main

import (
	"context"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archiver"
	"github.com/ferdousbhai/messages-for-omarchy/internal/bar"
)

// followBar keeps the bar's line for WhatsApp current until ctx ends, then
// removes it (see internal/bar). The returned func waits for that.
func followBar(ctx context.Context, f *rootFlags, accts []*account) (wait func()) {
	path := bar.Path("whatsapp")
	if path == "" {
		return func() {}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		w := &bar.Writer{Path: path}
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			line := make([]bar.Account, 0, len(accts))
			for _, a := range accts {
				// An account that ended keeps saying why; one never
				// linked again has no connection to wait for.
				state := a.arc.Standing()
				if state == "connecting" && !a.wa.IsAuthed() {
					state = "unlinked"
				}
				waiting := a.arc.WaitingChats()
				line = append(line, bar.Account{
					Name: a.Folder, State: state, Unread: a.arc.Unread(ctx), Chats: barChats(a.arc.UnreadChats(ctx)),
					Waiting: len(waiting), Screener: barChats(waiting),
				})
			}
			w.Say(f.archiveDir, line, time.Now())
			select {
			case <-ctx.Done():
				w.Remove()
				return
			case <-t.C:
			}
		}
	}()
	return func() { <-done }
}

// barChats is chats as the bar's line names them.
func barChats(chats []archiver.Named) []bar.Chat {
	out := make([]bar.Chat, len(chats))
	for i, c := range chats {
		out[i] = bar.Chat{Name: c.Name, At: c.At}
	}
	return bar.Clean(out)
}
