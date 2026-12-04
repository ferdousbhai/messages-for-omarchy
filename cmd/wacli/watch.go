package main

import (
	"cmp"
	"context"
	"errors"
	"io"
	"net"
	"os"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	watchpkg "github.com/ferdousbhai/messages-for-omarchy/internal/watch"
	"github.com/spf13/cobra"

	"go.mau.fi/whatsmeow/types"
)

func newWatchCmd(f *rootFlags) *cobra.Command {
	var o watchOptions
	var chat string
	cmd := &cobra.Command{
		Use:   "watch",
		Short: "Print new messages as JSON lines while `sync --follow` saves them",
		Long: `Prints one JSON object per line for every new, edited or deleted message
the running ` + "`wacli sync --follow`" + ` saves, once it is on disk:

  {"source":"whatsapp","account":"<account folder>","id":"…",
   "thread":"<chat JID>","chat":"<name>","at":<unix ms>,"from":"<sender>",
   "from_me":false,"kind":"text","text":"…","media":"<file or empty>",
   "ref":"<…/<account folder>/WhatsApp Chat - <name>/_chat.txt>"}

kind is text, media, system, edit or delete; an edit or delete has its own
id (<message id>:edit-<ms>, <message id>:delete-<ms>). Every linked account
is watched unless --account. Your own messages are left out unless
--include-mine. It opens no WhatsApp connection of its own
and exits non-zero when no sync is running or the sync stops.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			o.Account = f.account
			if chat != "" {
				jid, err := resolveWatchedChat(f, chat)
				if err != nil {
					return err
				}
				o.Thread = jid.String()
			}
			ctx, cancel := signalContext()
			defer cancel()
			return watch(ctx, f.storeDir, o, os.Stdout)
		},
	}
	cmd.Flags().Int64Var(&o.Since, "since", 0, "first print saved messages sent since this time (unix ms), to catch up")
	cmd.Flags().StringVar(&chat, "chat", "", "only this chat (a name, number or JID)")
	cmd.Flags().BoolVar(&o.IncludeMine, "include-mine", false, "also print messages you sent")
	addAccountFlag(cmd, f, allAccountUsage)
	return cmd
}

// resolveWatchedChat finds the chat in the watched accounts' archives: the
// first that has it, or a number none has yet.
func resolveWatchedChat(f *rootFlags, chat string) (types.JID, error) {
	reg, err := readRegistry(f)
	if err != nil {
		return types.JID{}, err
	}
	list, err := reg.Filter(f.account)
	if err != nil {
		return types.JID{}, err
	}
	var firstErr error
	var number types.JID
	for _, a := range list {
		ar, err := f.openArchive(reg, a, true)
		if err != nil {
			return types.JID{}, err
		}
		jid, err := resolveChat(ar, chat, nil)
		if err != nil {
			firstErr = cmp.Or(firstErr, err)
			continue
		}
		if _, ok := ar.Info(jid.String()); ok {
			return jid, nil
		}
		number = jid
	}
	if !number.IsEmpty() {
		return number, nil
	}
	return types.JID{}, firstErr
}

type watchOptions struct {
	Account     string // only this account (--account); "" for all
	Since       int64
	Thread      string // only this chat; "" for all
	IncludeMine bool
}

// The stream itself is shared with the other tools (internal/watch).
type (
	watchLine   = watchpkg.Line   // the printed form
	watchFrame  = watchpkg.Frame  // one line from the sync
	watchSource = watchpkg.Source // the running sync's archivers
	multiSource = watchpkg.Multi  // several accounts as one source
)

var errNoSync = out.NoSync(errors.New("no `wacli sync --follow` is running to watch (start it: systemctl --user start wacli-sync)"), "systemctl --user start wacli-sync")

func watch(ctx context.Context, storeDir string, o watchOptions, w io.Writer) error {
	return watchpkg.Client{
		Tool: "wacli", Source: "whatsapp", NoSync: errNoSync, Logf: logf,
		Request: request{Op: "watch", Account: o.Account, Since: o.Since},
		Thread:  o.Thread, IncludeMine: o.IncludeMine,
	}.Follow(ctx, storeDir, w)
}

// watchSource returns the accounts sel names (all for "") as one source.
func (s *session) watchSource(sel string) (watchSource, error) {
	list, err := s.reg.Filter(sel)
	if err != nil {
		return nil, err
	}
	var src multiSource
	for _, a := range list {
		for _, acct := range s.accounts {
			if acct.JID == a.JID && acct.wa.IsAuthed() {
				src = append(src, acct.arc)
			}
		}
	}
	if len(src) == 0 {
		return nil, errors.New("no linked account to watch")
	}
	return src, nil
}

// serveWatch streams changes to a `wacli watch` until it leaves, the sync
// stops (quit), or it falls too far behind.
func serveWatch(ctx context.Context, quit <-chan struct{}, src watchSource, conn net.Conn, since int64) {
	watchpkg.Serve(ctx, quit, src, conn, since)
}
