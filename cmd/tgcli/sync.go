package main

import (
	"context"
	"fmt"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/bar"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgarchiver"
	"github.com/spf13/cobra"
)

func newSyncCmd(f *rootFlags) *cobra.Command {
	var follow bool
	var idle time.Duration
	cmd := &cobra.Command{
		Use:   "sync",
		Short: "Save new messages of every linked account (keep running with --follow)",
		Long: `Saves what Telegram has that the folders don't: new messages, edits,
deletions, reactions, files, and older history, paged gently until every
chat is complete. Without --follow it stops once nothing new has come for a
while; with it, it runs until stopped (normally as the tgcli-sync systemd
user service).`,
	}
	channels := addChannelsFlag(cmd)
	cmd.RunE = func(*cobra.Command, []string) error {
		choice, err := channels()
		if err != nil {
			return err
		}
		s, err := openSession(f, every, choice)
		if err != nil {
			return err
		}
		defer s.close()
		ctx, cancel := signalContext()
		defer cancel()
		live := s.linked()
		if len(live) == 0 {
			return errUnlinked
		}
		for _, a := range s.accounts {
			if !a.tg.IsAuthed() {
				logf("%s is not linked; `tgcli auth` links it again", a.Label())
			}
		}
		for _, a := range live {
			a.start(ctx)
		}
		if !follow {
			if live, err = runUntilIdle(ctx, live, idle); err != nil {
				return err
			}
			var sums []map[string]any
			for _, a := range live {
				sums = append(sums, a.summary())
			}
			return report(f, sums...)
		}
		stop, err := serveIPC(ctx, f, s)
		if err != nil {
			return err
		}
		defer stop()
		barCtx, stopBar := context.WithCancel(ctx)
		barDone := followBar(barCtx, f, s.accounts)
		defer func() { stopBar(); barDone() }()
		for _, a := range live {
			fmt.Fprintf(stderr, "Saving %s into %s; Ctrl+C to stop.\n", a.Key, a.store.Root())
		}
		return runFollowing(ctx, live)
	}
	cmd.Flags().BoolVar(&follow, "follow", false, "keep running and save messages as they arrive")
	cmd.Flags().DurationVar(&idle, "idle-exit", 30*time.Second, "without --follow, finish after this long with nothing new saved")
	return cmd
}

// runFollowing runs until Ctrl+C, or until every account's run has ended
// for good: an account unlinked or stopped is left out while the others go
// on, and the last one's reason is returned.
func runFollowing(ctx context.Context, live []*account) error {
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
		var err error
		if live, err = dropEnded(live); err != nil {
			return err
		}
	}
}

// followBar keeps the bar's line for Telegram current until ctx ends, then
// removes it (see internal/bar). The returned func waits for that.
func followBar(ctx context.Context, f *rootFlags, accts []*account) (wait func()) {
	path := bar.Path("telegram")
	if path == "" {
		return func() {}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		w := &bar.Writer{Path: path}
		t := time.NewTicker(tick)
		defer t.Stop()
		for {
			w.Say(f.dir, barLine(accts), time.Now())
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

// barLine is how every account stands.
func barLine(accts []*account) []bar.Account {
	line := make([]bar.Account, 0, len(accts))
	for _, a := range accts {
		// An account that ended keeps saying why; one not linked has no
		// connection to wait for.
		state := a.arc.Standing()
		if state == "connecting" && !a.tg.IsAuthed() {
			state = "unlinked"
		}
		waiting := a.arc.WaitingChats()
		line = append(line, bar.Account{
			Name: a.Folder, State: state, Unread: a.arc.Unread(), Chats: barChats(a.arc.UnreadChats(), a.arc, &a.said),
			Waiting: len(waiting), Screener: barChats(waiting, nil, nil),
		})
	}
	return line
}

// barChats is chats as the bar's line names them: with arc, each also says
// what its newest message does, which is for the unread ones.
func barChats(chats []tgarchiver.Named, arc *tgarchiver.Archiver, said *bar.Newest) []bar.Chat {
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

func report(f *rootFlags, data ...map[string]any) error {
	if f.asJSON {
		if len(data) == 1 {
			return f.mode.Write(stdout, out.Result{Data: data[0], Summary: "sync finished"})
		}
		return f.mode.Write(stdout, out.Result{Data: data, Summary: "sync finished for " + out.Plural(len(data), "account")})
	}
	for _, d := range data {
		fmt.Fprintf(stdout, "Account: %v\nFolder: %v\nChats: %v\nNew messages: %v\nAttachments still pending: %v\nChats with older history to go: %v\n",
			d["account"], d["dir"], d["chats"], d["new_messages"], d["pending_media"], d["chats_history_left"])
	}
	return nil
}
