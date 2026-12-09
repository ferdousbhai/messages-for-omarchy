package main

import (
	"errors"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
	"github.com/spf13/cobra"
)

func newWatchCmd(f *rootFlags) *cobra.Command {
	var since int64
	var chat string
	var mine bool
	cmd := &cobra.Command{
		Use:   "watch",
		Short: "Print new messages as JSON lines while `sync --follow` saves them",
		Long: `Prints one JSON object per line for every new, edited or deleted message
(and every deleted chat) the running ` + "`tgcli sync --follow`" + ` saves, once it
is on disk:

  {"source":"telegram","account":"<account folder>","id":"…",
   "thread":"<chat id>","chat":"<name>","at":<unix ms>,"from":"<sender>",
   "from_me":false,"kind":"text","text":"…","media":"<file or empty>",
   "ref":"<…/<account folder>/<chat folder>/result.json>"}

kind is text, media, system, edit, delete or gone; an edit or delete has its
own id (<message id>:edit-<ms>, <message id>:delete-<ms>), and gone says the
whole chat was deleted, here or on another device (its folder is no more;
ref names its file as it was). result.json is one
JSON document, which tail -F cannot follow: this is how to follow a chat.
Every linked account is watched unless --account. Your own messages are
left out unless --include-mine. It opens no Telegram connection of its own
and exits non-zero when no sync is running or the sync stops.`,
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			c := watch.Client{
				Tool: "tgcli", Source: "telegram", NoSync: errNoSync, Logf: logf,
				Request:     request{Op: "watch", Account: f.account, Since: since},
				IncludeMine: mine,
			}
			if chat != "" {
				peer, err := resolveWatchedChat(f, chat)
				if err != nil {
					return err
				}
				c.Thread = string(peer)
			}
			ctx, cancel := signalContext()
			defer cancel()
			return c.Follow(ctx, f.storeDir, stdout)
		},
	}
	cmd.Flags().Int64Var(&since, "since", 0, "first print saved messages sent since this time (unix ms), to catch up")
	cmd.Flags().StringVar(&chat, "chat", "", "only this chat (its name, folder or id)")
	cmd.Flags().BoolVar(&mine, "include-mine", false, "also print messages you sent")
	addAccountFlag(cmd, f, allAccountUsage)
	return cmd
}

var errNoSync = out.NoSync(errors.New("no `tgcli sync --follow` is running to watch (start it: systemctl --user start tgcli-sync)"), "systemctl --user start tgcli-sync")

// resolveWatchedChat finds the chat in the watched accounts' folders: the
// first that has it.
func resolveWatchedChat(f *rootFlags, chat string) (tgexport.PeerID, error) {
	reg, err := loadRegistry(f, false)
	if err != nil {
		return "", err
	}
	list, err := reg.Filter(f.account)
	if err != nil {
		return "", err
	}
	var first error
	for _, a := range list {
		store, err := openReadOnly(reg, a)
		if err != nil {
			return "", err
		}
		peer, err := resolveChat(store, chat)
		if err == nil {
			return peer, nil
		}
		if first == nil {
			first = err
		}
	}
	return "", first
}

// watchSource returns the accounts sel names (all for "") as one source.
func (s *session) watchSource(sel string) (watch.Source, error) {
	list, err := s.reg.Filter(sel)
	if err != nil {
		return nil, err
	}
	var src watch.Multi
	for _, a := range list {
		for _, acct := range s.accounts {
			if acct.ID == a.ID && acct.tg.IsAuthed() {
				src = append(src, acct.arc)
			}
		}
	}
	if len(src) == 0 {
		return nil, errors.New("no linked account to watch")
	}
	return src, nil
}
