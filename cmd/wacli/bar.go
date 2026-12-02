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
		said := map[*account]*bar.Newest{}
		for _, a := range accts {
			said[a] = &bar.Newest{}
		}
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
				unread, chats := a.arc.Unread(ctx)
				line = append(line, bar.Account{
					Name: a.Folder, State: state, Unread: unread, Chats: barChats(chats, a.arc, said[a]),
					Waiting: len(waiting), Screener: barChats(waiting, nil, nil),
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

// barChats is chats as the bar's line names them: with arc, each also says
// what its newest message does, which is for the unread ones.
func barChats(chats []archiver.Named, arc *archiver.Archiver, said *bar.Newest) []bar.Chat {
	out := make([]bar.Chat, 0, min(len(chats), bar.MaxChats))
	for _, c := range chats {
		if len(out) == bar.MaxChats {
			break
		}
		chat := bar.Chat{Name: c.Name, At: c.At, ID: c.ID}
		if arc != nil {
			said.Fill(&chat, time.Now(), func(chat *bar.Chat) {
				if m, ok := arc.NewestMessage(chat.ID); ok {
					chat.Said(m.From, m.Kind, m.Text, m.FromMe)
				}
			})
		}
		out = append(out, chat)
	}
	return bar.Clean(out)
}
