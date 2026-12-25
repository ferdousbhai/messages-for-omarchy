package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
	watchpkg "github.com/ferdousbhai/messages-for-omarchy/internal/watch"

	"go.mau.fi/whatsmeow/types"
)

func newWatchCmd(f *rootFlags) *subcmd.Command {
	var o watchOptions
	var chat string
	cmd := &subcmd.Command{
		Use:   "watch",
		Short: "Print new messages as JSON lines while `sync --follow` saves them",
		Long: `Prints one JSON object per line for every new, edited or deleted message
(and every deleted chat) the running ` + "`wacli sync --follow`" + ` saves, once it
is on disk:

  {"source":"whatsapp","account":"<account folder>","id":"…",
   "thread":"<chat JID>","chat":"<name>","at":<unix ms>,"from":"<sender>",
   "from_me":false,"kind":"text","text":"…","media":"<file or empty>",
   "ref":"<…/<account folder>/WhatsApp Chat - <name>/_chat.txt>"}

kind is text, media, system, edit, delete or gone; an edit or delete has its
own id (<message id>:edit-<ms>, <message id>:delete-<ms>), and gone says the
whole chat was deleted, here or on another device (its folder is no more;
ref names its file as it was). Every linked account
is watched unless --account. Your own messages are left out unless
--include-mine. --exit-on-first exits 0 after the first matching incoming
text or media message (ignoring system, edit, delete and gone frames), and
--timeout stops cleanly (exit 0) after a duration. It opens no WhatsApp
connection of its own and exits non-zero when no sync is running or the
sync stops.`,
		Args: subcmd.NoArgs,
		RunE: func(cmd *subcmd.Command, _ []string) error {
			if err := watchpkg.CheckTimeout(o.Timeout); err != nil {
				return err
			}
			o.Account = f.account
			if chat != "" {
				jid, acct, err := resolveWatchedChat(f, chat)
				if err != nil {
					return err
				}
				o.Thread = jid.String()
				if o.Account == "" && acct != "" {
					o.Account = acct
				}
			}
			ctx, cancel := signalContext()
			defer cancel()
			return watch(ctx, f.storeDir, o, os.Stdout)
		},
	}
	cmd.Flags().Int64Var(&o.Since, "since", 0, "first print saved messages sent since this time (unix ms), to catch up")
	cmd.Flags().StringVar(&chat, "chat", "", "only this chat (a name, number or JID)")
	cmd.Flags().BoolVar(&o.IncludeMine, "include-mine", false, "also print messages you sent")
	cmd.Flags().BoolVar(&o.ExitOnFirst, "exit-on-first", false, "exit 0 after printing the first matching incoming text or media message")
	cmd.Flags().DurationVar(&o.Timeout, "timeout", 0, "stop watching cleanly after this long (for example 30m or 2h)")
	addAccountFlag(cmd, f, allAccountUsage)
	return cmd
}

// resolveWatchedChat finds the chat in the watched accounts' archives: the
// one account that has it (or every account when they share the exact same
// JID), or a number/JID none has yet. Ambiguous names across accounts fail.
func resolveWatchedChat(f *rootFlags, chat string) (types.JID, string, error) {
	reg, err := readRegistry(f)
	if err != nil {
		return types.JID{}, "", err
	}
	list, err := reg.Filter(f.account)
	if err != nil {
		return types.JID{}, "", err
	}
	var found []struct {
		acct string
		jid  types.JID
	}
	var names []string
	var ambiguous, firstErr error
	var number types.JID
	for _, a := range list {
		ar, err := f.openArchive(reg, a, true)
		if err != nil {
			return types.JID{}, "", err
		}
		jid, err := resolveChat(ar, chat, nil)
		switch {
		case errors.Is(err, errAmbiguousChat):
			ambiguous = errors.Join(ambiguous, fmt.Errorf("%s: %w", a.Folder, err))
			names = append(names, a.Folder)
			continue
		case err != nil:
			firstErr = cmp.Or(firstErr, err)
			continue
		}
		if _, ok := ar.Info(jid.String()); ok {
			found = append(found, struct {
				acct string
				jid  types.JID
			}{a.Folder, jid})
			names = append(names, a.Folder)
		} else {
			number = jid
		}
	}
	if len(found) == 1 && ambiguous == nil {
		return found[0].jid, found[0].acct, nil
	}
	if len(found) > 1 && ambiguous == nil {
		same := true
		for _, m := range found[1:] {
			if m.jid != found[0].jid {
				same = false
				break
			}
		}
		if same {
			return found[0].jid, "", nil
		}
	}
	if len(names) > 1 {
		return types.JID{}, "", out.WithHint(
			out.Ambiguous(fmt.Errorf("%q is a chat in several accounts (%s): pass --account", chat, strings.Join(names, ", "))),
			"pass --account <account> (Try: wacli chats --json)",
		)
	}
	if ambiguous != nil {
		return types.JID{}, "", ambiguous
	}
	if !number.IsEmpty() {
		return number, "", nil
	}
	return types.JID{}, "", firstErr
}

type watchOptions struct {
	Account     string // only this account (--account); "" for all
	Since       int64
	Thread      string // only this chat; "" for all
	IncludeMine bool
	ExitOnFirst bool
	Timeout     time.Duration
}

var errNoSync = out.NoSync(errors.New("no `wacli sync --follow` is running to watch (start it: systemctl --user start wacli-sync)"), "Try: systemctl --user start wacli-sync")

func watch(ctx context.Context, storeDir string, o watchOptions, w io.Writer) error {
	return watchpkg.Client{
		Tool: "wacli", Source: "whatsapp", NoSync: errNoSync, Logf: logf,
		Request: request{Op: "watch", Account: o.Account, Since: o.Since},
		Thread:  o.Thread, IncludeMine: o.IncludeMine,
		ExitOnFirst: o.ExitOnFirst, Timeout: o.Timeout,
	}.Follow(ctx, storeDir, w)
}

// watchSource returns the accounts sel names (all for "") as one source.
func (s *session) watchSource(sel string) (watchpkg.Source, error) {
	list, err := s.reg.Filter(sel)
	if err != nil {
		return nil, err
	}
	var src watchpkg.Multi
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
