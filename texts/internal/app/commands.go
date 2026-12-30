package app

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/internal/bar"
	"github.com/ferdousbhai/messages-for-omarchy/internal/chatfile"
	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/delegate"
	"github.com/ferdousbhai/messages-for-omarchy/internal/draft"
	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
	"github.com/ferdousbhai/messages-for-omarchy/internal/lock"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/skill"
	"github.com/ferdousbhai/messages-for-omarchy/internal/sources"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
	"github.com/ferdousbhai/messages-for-omarchy/texts/internal/gm"
	"github.com/ferdousbhai/messages-for-omarchy/texts/internal/smsaccounts"
	"github.com/ferdousbhai/messages-for-omarchy/texts/internal/smsarchiver"
	"github.com/ferdousbhai/messages-for-omarchy/texts/internal/tool"
)

// ---- auth ----

const authAndroid = `Pairs as Google Messages' web page does. On the phone, open Google Messages,
sign in with your Google account (your profile picture) and turn on Device
pairing. Then run this: a Chrome window opens to sign in to the same Google
account, and the phone asks you to tap the emoji shown here.

The chats already on the phone are saved first, then what comes in. The
pairing is kept in the store folder, readable by you alone, with the Google
sign-in it needs: treat that folder like a password.
`

const authIPhone = `On a Mac this takes up its Messages app: the whole history, what comes in, and
sending. That needs Full Disk Access.

On Linux it connects the iPhone over Bluetooth: pair it with this computer in
the Bluetooth menu first, then turn on Show Notifications for this computer in
the phone's Bluetooth settings. Messages then come in and go out while the
phone is near. The history comes with ` + "`{tool} import`" + `.
`

func newAuthCmd(f *rootFlags) *subcmd.Command {
	var name string
	var phone int
	var idle time.Duration
	short, long := "Pair with Google Messages on an Android phone", authAndroid
	which := "with several phones on the Google account, which: 1 is the one used last, 2 the next"
	if tool.Current == tool.IMessage {
		short, long = "Connect your iPhone, or on a Mac its Messages app", authIPhone
		which = "with several iPhones paired over Bluetooth, which, as listed"
	}
	cmd := &subcmd.Command{
		Use:   "auth",
		Short: short,
		Long: long + `
Run it once per phone, each with a --name: it names the phone's folder.
--account pairs a phone you had again, or the one that took its place, into
the same folder. Stop a running sync first (systemctl --user stop
{tool}-sync) and start it again afterwards.`,
		Args: subcmd.NoArgs,
		RunE: func(*subcmd.Command, []string) error {
			ctx, cancel := signalContext()
			defer cancel()
			return runAuth(ctx, f, name, phone, idle)
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "what to call the phone: its folder's name (default "+tool.Current.Account+")")
	cmd.Flags().IntVar(&phone, "phone", 0, which)
	cmd.Flags().DurationVar(&idle, "idle-exit", 30*time.Second, "finish after this long with nothing new saved")
	addAccountFlag(cmd, f, "pair this phone again")
	cmd.AddCommand(newLogoutCmd(f))
	return cmd
}

func runAuth(ctx context.Context, f *rootFlags, name string, phone int, idle time.Duration) error {
	if phone < 0 {
		return out.Usage(errors.New("--phone counts from 1"))
	}
	s, err := openSession(f, nil)
	if errors.Is(err, errBusy) {
		return errAuthBusy
	}
	if err != nil {
		return err
	}
	defer s.close()
	var again *smsaccounts.Account
	if f.account != "" && name == "" {
		list, err := s.reg.Filter(f.account)
		if err != nil {
			return err
		}
		again = &list[0]
	}
	if name != "" {
		if name, err = s.freeName(name); err != nil {
			return err
		}
	}
	if tool.Current == tool.IMessage {
		var a smsaccounts.Account
		if onMac {
			a, err = s.authMac(ctx, name, again)
		} else {
			a, err = s.authIPhone(ctx, name, phone, again)
		}
		if err != nil {
			return err
		}
		return s.firstSync(ctx, a, idle)
	}
	// Until the phone is known the pairing is in pending/; one stopped
	// before it was recorded is taken up from there.
	pending := filepath.Join(f.storeDir, smsaccounts.Pending)
	if err := fsutil.EnsurePrivateDir(pending); err != nil {
		return err
	}
	if !isLinked(pending) {
		o := gm.PairOptions{
			Phone: max(phone, 1) - 1,
			Say:   func(line string) { fmt.Fprintln(stderr, line) },
			Emoji: func(e string) { fmt.Fprintf(stderr, "\nTap this emoji on the phone: %s\n\n", e) },
		}
		if again != nil {
			o.Again = s.reg.SessionDir(*again)
		}
		if err := pair(ctx, pending, o); err != nil {
			return err
		}
	}
	a, err := s.adopt(pending, name, again)
	if err != nil {
		return err
	}
	return s.firstSync(ctx, a, idle)
}

// firstSync saves what a phone just paired has.
func (s *session) firstSync(ctx context.Context, a smsaccounts.Account, idle time.Duration) error {
	acct, err := s.open(a)
	if err != nil {
		return err
	}
	if acct.arc == nil {
		return errors.New(tool.Text("the pairing was not kept; run `{tool} auth` again"))
	}
	fmt.Fprintf(stderr, "Paired %s. Saving into %s; Ctrl+C to stop (the sync carries on from there)…\n", a.Folder, acct.root)
	acct.start(ctx)
	if _, err := runUntilIdle(ctx, []*account{acct}, idle); err != nil {
		return err
	}
	return report(s.f, acct.summary())
}

// freeName is name as a new phone's folder can have it.
func (s *session) freeName(name string) (string, error) {
	clean := smsaccounts.CleanName(name)
	if clean == "" {
		return "", out.Usage(fmt.Errorf("%q can't be a folder's name", name))
	}
	if s.named(clean) {
		return "", out.WithHint(out.Usage(fmt.Errorf("there is a phone %q already", clean)), fmt.Sprintf("Try: --account %q for that phone, or another --name", clean))
	}
	return clean, nil
}

// named is whether a phone is called name already.
func (s *session) named(name string) bool {
	return slices.ContainsFunc(s.reg.Accounts, func(a smsaccounts.Account) bool {
		return strings.EqualFold(a.Folder, name) || strings.EqualFold(a.Key, name) || strings.EqualFold(a.Store, name)
	})
}

// adopt records the phone a new pairing is with and moves the pairing from
// pending/ to the account's own store folder: again's, else that of the
// account paired with the same phone, else a new one called name.
func (s *session) adopt(pending, name string, again *smsaccounts.Account) (smsaccounts.Account, error) {
	reg := s.reg
	id := phoneID(pending)
	if id == "" {
		return smsaccounts.Account{}, fmt.Errorf(tool.Text("the pairing in %s can't be read; delete that folder and run `{tool} auth` again"), pending)
	}
	a := again
	for i := range reg.Accounts {
		if a == nil && phoneID(reg.SessionDir(reg.Accounts[i])) == id {
			a = &reg.Accounts[i]
			logf("this phone is %s already: its pairing is replaced. The old one may still be listed on the phone, in Google Messages → Device pairing, and can be removed there.", a.Label())
		}
	}
	if a == nil {
		if name == "" {
			name = tool.Current.Account
			for n := 2; s.named(name); n++ {
				name = fmt.Sprintf("%s-%d", tool.Current.Account, n)
			}
		}
		a = reg.Add(strings.ToLower(rand.Text()), name)
	}
	acct := *a
	if err := reg.Save(); err != nil {
		return acct, err
	}
	if err := smsarchiver.ClearUnpaired(reg.Root(acct)); err != nil {
		return acct, err
	}
	target := reg.SessionDir(acct)
	if err := os.RemoveAll(target); err != nil {
		return acct, err
	}
	if err := os.Rename(pending, target); err != nil {
		return acct, fmt.Errorf(tool.Text("moving the pairing into %s: %w (run `{tool} auth` again to finish)"), target, err)
	}
	return acct, nil
}

// ---- sync ----

func newSyncCmd(f *rootFlags) *subcmd.Command {
	var follow bool
	var idle time.Duration
	cmd := &subcmd.Command{
		Use:   "sync",
		Short: "Save new messages of every paired phone (keep running with --follow)",
		Long: `Saves what the phone has that is not saved yet: messages with their photos
and files, reactions, what was taken back, and what was read on the phone.
Without --follow it stops once nothing new has come for a while; with it, it
runs until stopped (normally as the {tool}-sync systemd user service).

One computer at a time: opening Google Messages' own web page with the same
phone takes the connection over, and the sync gets it back when it
reconnects. What it missed is read from the phone then.`,
		Args: subcmd.NoArgs,
		RunE: func(*subcmd.Command, []string) error {
			s, err := openSession(f, every)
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
				if a.arc == nil {
					logf(tool.Text("%s is not paired; `{tool} auth --account` pairs it"), a.Label())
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
				fmt.Fprintf(stderr, "Saving %s into %s; Ctrl+C to stop.\n", a.Folder, a.root)
			}
			return runFollowing(ctx, live)
		},
	}
	cmd.Flags().BoolVar(&follow, "follow", false, "keep running and save messages as they arrive")
	cmd.Flags().DurationVar(&idle, "idle-exit", 30*time.Second, "without --follow, finish after this long with nothing new saved")
	return cmd
}

// runFollowing runs until Ctrl+C, or until every account's run has ended
// for good; the last one's reason is returned.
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

// followBar keeps the bar's line for SMS current until ctx ends, then
// removes it (see internal/bar). The returned func waits for that.
func followBar(ctx context.Context, f *rootFlags, accts []*account) (wait func()) {
	chs := make([]<-chan struct{}, 0, len(accts))
	for _, a := range accts {
		if a.arc != nil {
			chs = append(chs, a.arc.Notify())
		}
	}
	return bar.Follow(ctx, tool.Current.Source, f.dir, 5*tick, bar.Merge(ctx, chs...), func() []bar.Account { return barLine(accts) })
}

// barLine is how every account stands.
func barLine(accts []*account) []bar.Account {
	line := make([]bar.Account, 0, len(accts))
	for _, a := range accts {
		if a.arc == nil {
			line = append(line, bar.Account{Name: a.Folder, State: "unlinked"})
			continue
		}
		waiting := a.arc.WaitingChats()
		unread := a.arc.Unread()
		line = append(line, bar.Account{
			Name: a.Folder, State: a.arc.Standing(), Unread: len(unread), Chats: bar.Chats(unread, a.arc.NewestMessage, &a.said),
			Waiting: len(waiting), Screener: bar.Chats(waiting, nil, nil),
		})
	}
	return line
}

func report(f *rootFlags, data ...map[string]any) error {
	if f.asJSON {
		if len(data) == 1 {
			return f.mode.Write(stdout, out.Result{Data: data[0], Summary: "sync finished"})
		}
		return f.mode.Write(stdout, out.Result{Data: data, Summary: "sync finished for " + out.Plural(len(data), "account")})
	}
	for _, d := range data {
		fmt.Fprintf(stdout, "Account: %v\nFolder: %v\nChats: %v\nMessages: %v\nNew messages: %v\nAttachments still pending: %v\n",
			d["account"], d["dir"], d["chats"], d["messages"], d["new_messages"], d["pending_media"])
	}
	return nil
}

// ---- chats ----

type chatRow struct {
	Account  string    `json:"account"`
	Name     string    `json:"name"`
	ID       string    `json:"id"`   // the other's number, or a group's own id
	Kind     string    `json:"kind"` // dm | group
	Path     string    `json:"path"` // the chat's folder
	Messages int       `json:"messages"`
	Last     time.Time `json:"last"`
	Complete bool      `json:"history_complete"`
	RCS      bool      `json:"rcs"`
	ReadOnly bool      `json:"read_only"` // nobody can answer it
	watch.Listed
}

// saved is an account's folder open to read: beside a running sync, in it,
// or without one.
type saved struct {
	smsaccounts.Account
	ar    *archive.Archive
	state smsarchiver.State
}

func openSaved(reg *smsaccounts.Registry, a smsaccounts.Account) (saved, error) {
	ar, err := smsarchiver.OpenArchive(reg.Root(a), true, accountLog(a))
	if err != nil {
		return saved{}, fmt.Errorf("%s: %w", a.Label(), err)
	}
	st, err := smsarchiver.ReadState(reg.Root(a))
	if err != nil {
		return saved{}, fmt.Errorf("%s: state.json: %w", a.Label(), err)
	}
	return saved{a, ar, st}, nil
}

// openAll is every account sel names (all for ""), open to read.
func openAll(f *rootFlags, sel string) ([]saved, error) {
	reg, list, err := savedAccounts(f, sel)
	if err != nil {
		return nil, err
	}
	var all []saved
	for _, a := range list {
		s, err := openSaved(reg, a)
		if err != nil {
			return nil, err
		}
		all = append(all, s)
	}
	return all, nil
}

// saved is the accounts sel names as the running sync has them.
func (s *session) saved(sel string) ([]saved, error) {
	list, err := s.reg.Filter(sel)
	if errors.Is(err, smsaccounts.ErrNone) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var all []saved
	for _, a := range list {
		i := slices.IndexFunc(s.accounts, func(x *account) bool { return x.ID == a.ID })
		if i < 0 {
			continue
		}
		if arc := s.accounts[i].arc; arc != nil {
			all = append(all, saved{a, arc.Archive(), arc.State()})
			continue
		}
		one, err := openSaved(s.reg, a)
		if err != nil {
			return nil, err
		}
		all = append(all, one)
	}
	return all, nil
}

// find is the saved chat arg names in the account: by its id (a number in
// any spelling) or its whole name, ignoring case. ok is false when there is
// none; a name several chats have is an error that lists them.
func (s saved) find(arg string) (info archive.ChatInfo, ok bool, err error) {
	arg = strings.TrimSpace(arg)
	number := plainNumber(arg)
	var named []archive.ChatInfo
	for _, i := range s.ar.Chats() {
		if i.JID == arg || i.JID == number {
			return i, true, nil
		}
		if strings.EqualFold(i.Name, arg) {
			named = append(named, i)
		}
	}
	switch len(named) {
	case 0:
		return archive.ChatInfo{}, false, nil
	case 1:
		return named[0], true, nil
	}
	var opts []string
	for _, i := range named {
		opts = append(opts, fmt.Sprintf("%s (%s, chat id %s)", out.SanitizeHuman(i.Name), i.Kind, out.SanitizeHuman(i.JID)))
	}
	return archive.ChatInfo{}, false, out.WithHint(
		out.Ambiguous(fmt.Errorf(tool.Text("%q matches several: %s; pass a chat id from `{tool} chats`"), out.SanitizeHuman(arg), strings.Join(opts, "; "))),
		tool.Text("pass the chat's id (Try: {tool} chats --json)"),
	)
}

// plainNumber is a phone number with its country code as the phone writes
// it, "+15551234567"; "" for anything else.
func plainNumber(s string) string {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "+") || strings.Trim(s, "+0123456789 -().") != "" {
		return ""
	}
	n := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
	if len(n) < 7 || len(n) > 15 {
		return ""
	}
	return "+" + n
}

func (s saved) rows(query string) []chatRow {
	list := smsarchiver.OpenScreener(s.ar.Root())
	var rows []chatRow
	for _, info := range s.ar.Chats() {
		if !strings.Contains(strings.ToLower(info.Name+" "+info.JID), strings.ToLower(query)) {
			continue
		}
		c, err := s.ar.Chat(info.JID)
		if err != nil {
			logf("skipping %s: %v", info.Folder, err) // one bad chat mustn't hide the rest
			continue
		}
		r := chatRow{
			Account: s.Folder, Name: info.Name, ID: info.JID, Kind: info.Kind, Path: filepath.Join(s.ar.Root(), info.Folder),
			Messages: c.Len(), Complete: info.BackfillDone, Listed: watch.Listed{Screen: list.State(info.JID)},
		}
		if at := s.ar.LastSent(info.JID); at > 0 {
			r.Last = time.Unix(at, 0)
		}
		if st := s.state.Chats[info.JID]; st != nil {
			r.Unread, r.Archived, r.RCS, r.ReadOnly = st.Unread, st.Archived, st.RCS, st.ReadOnly
			r.Complete = r.Complete && !st.Partial
		}
		r.Newest(chatfile.Last(c))
		c.Unload()
		rows = append(rows, r)
	}
	return rows
}

func newChatsCmd(f *rootFlags) *subcmd.Command {
	var query string
	var limit int
	cmd := &subcmd.Command{
		Use:   "chats",
		Short: "List saved chats and where their folders are",
		Long: `Lists the saved chats and their folders. A chat with one person has their
number as its id, or the name a sender goes by; a group has an id of its
own. read_only is a chat nobody can answer, rcs one whose messages take
reactions and quotes.`,
		Args: subcmd.NoArgs,
		RunE: func(*subcmd.Command, []string) error {
			if limit < 0 {
				return out.WithHint(out.Usage(errors.New("--limit must be 0 (all) or greater")), tool.Text("Try: {tool} chats --limit 20 (or --limit 0 for all)"))
			}
			rows := []chatRow{}
			handled, err := cli.TryRead(context.Background(), f.storeDir, request{
				Op: "chats", Account: f.account, Dir: f.dir, Query: query,
			}, &rows)
			if err != nil {
				return err
			}
			if !handled {
				all, err := openAll(f, f.account)
				if err != nil {
					return err
				}
				for _, s := range all {
					rows = append(rows, s.rows(query)...)
				}
			}
			total := len(rows)
			more := false
			if limit > 0 && len(rows) > limit {
				slices.SortStableFunc(rows, func(a, b chatRow) int { return b.Last.Compare(a.Last) })
				rows = rows[:limit]
				more = true
			}
			sources.Listed(tool.Current.Name, rows, func(r chatRow) sources.Item {
				return sources.Chat(r.Account, r.ID, r.Name, r.Last, r.LastFrom, r.LastText)
			})
			if f.asJSON {
				summary := out.Plural(len(rows), "chat")
				var meta map[string]any
				crumbs := []out.Crumb{
					{Action: "read", Command: tool.Text("{tool} messages --chat <id>"), Description: "A chat's newest messages"},
					{Action: "search", Command: tool.Text("{tool} search <words>"), Description: "Search every chat's messages"},
				}
				if more {
					summary = fmt.Sprintf("showing %d of %d chats", len(rows), total)
					meta = map[string]any{"total": total, "more": true, "limit": limit}
					crumbs = append(crumbs, out.Crumb{Action: "all", Command: tool.Text("{tool} chats --limit 0"), Description: "List all saved chats (or filter with --query)"})
				}
				return f.mode.Write(stdout, out.Result{Data: rows, Summary: summary, Breadcrumbs: crumbs, Meta: meta})
			}
			if len(rows) == 0 {
				if query != "" {
					fmt.Fprintln(stdout, "No matching chats (0).")
				} else {
					fmt.Fprintln(stdout, "No chats (0).")
				}
				return nil
			}
			w := out.NewTable(stdout, "LAST\tMESSAGES\tACCOUNT\tID\tKIND\tNAME")
			for _, r := range rows {
				last := ""
				if !r.Last.IsZero() {
					last = r.Last.Format("2006-01-02 15:04")
				}
				w.Row("%s\t%d\t%s\t%s\t%s\t%s", last, r.Messages, out.SanitizeHuman(r.Account), out.SanitizeHuman(r.ID), r.Kind, out.SanitizeHuman(r.Name))
			}
			if err := w.Flush(); err != nil {
				return err
			}
			if more {
				fmt.Fprintln(stdout, out.Dim(stdout, fmt.Sprintf("Showing %d of %d chats (newest first). Filter with --query <text> or pass --limit 0 for all.", len(rows), total)))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&query, "query", "", "filter by name or id")
	cmd.Flags().IntVar(&limit, "limit", 50, "how many chats at most (0: all)")
	addAccountFlag(cmd, f, allAccountUsage)
	return cmd
}

// ---- send ----

func newSendCmd(f *rootFlags) *subcmd.Command {
	cmd := &subcmd.Command{Use: "send", Short: "Send a message; the phone sends it, and it is saved like any other"}
	addAccountFlag(cmd, f, "the phone to send from, needed when several are paired")
	const toUsage = "a chat id from {tool} chats, the name of a person or group (case does not matter), or a phone number with its country code (+14155551212)"

	var to, message, replyTo string
	var escapes bool
	text := &subcmd.Command{
		Use:   "text",
		Short: "Send a text message",
		Args:  subcmd.NoArgs,
		RunE: func(*subcmd.Command, []string) error {
			if escapes {
				message = cli.UnescapeMessage(message)
			}
			res, err := execute(f, request{Op: "send", Account: f.account, To: to, Text: message, ReplyTo: strings.TrimSpace(replyTo)})
			return cli.PrintSent(stdout, stderr, &f.mode, f.asJSON, res, err)
		},
	}
	text.Flags().StringVar(&to, "to", "", toUsage)
	text.Flags().StringVar(&message, "message", "", "message text")
	text.Flags().BoolVar(&escapes, "message-escapes", false, `interpret \n, \r and \t in --message`)
	_ = text.MarkFlagRequired("to")
	_ = text.MarkFlagRequired("message")

	var fileTo, path, caption, fileReplyTo string
	file := &subcmd.Command{
		Use:   "file",
		Short: "Send a photo or any other file",
		Args:  subcmd.NoArgs,
		RunE: func(*subcmd.Command, []string) error {
			abs, err := filepath.Abs(path)
			if err != nil {
				return err
			}
			res, err := execute(f, request{Op: "send", Account: f.account, To: fileTo, File: abs, Text: caption, ReplyTo: strings.TrimSpace(fileReplyTo)})
			return cli.PrintSent(stdout, stderr, &f.mode, f.asJSON, res, err)
		},
	}
	file.Flags().StringVar(&fileTo, "to", "", toUsage)
	file.Flags().StringVar(&path, "file", "", "file to send")
	file.Flags().StringVar(&caption, "caption", "", "caption")
	if tool.Current != tool.IMessage { // an iPhone lets nobody else quote
		text.Flags().StringVar(&replyTo, "reply-to", "", "message id to reply to (quotes that message; RCS only)")
		file.Flags().StringVar(&fileReplyTo, "reply-to", "", "message id to reply to (quotes that message; RCS only)")
	}
	_ = file.MarkFlagRequired("to")
	_ = file.MarkFlagRequired("file")

	mdDraft := draft.SendFileCommand{
		Tool: tool.Current.Name, Account: &f.account, JSON: &f.asJSON, Mode: &f.mode, Out: stdout, Warn: stderr,
		Resolve: func(sel, to string) (draft.Resolved, error) {
			return resolveDraftTarget(f, sel, to)
		},
		CheckReplyTo: func(account, chat, id string) error {
			return checkReplyTarget(f, account, chat, id)
		},
		Send: func(account string, fd draft.FileDraft) (any, error) {
			// A file's caption is the message's text, as in `send file`.
			return execute(f, request{Op: "send", Account: account, To: fd.To, Text: fd.Text, File: fd.File, ReplyTo: fd.ReplyTo})
		},
	}.Cmd()

	cmd.AddCommand(text, file, mdDraft)
	return cmd
}

// target is who --to names: a saved chat, or a number there is no chat with
// yet (Name is then the number, and new is true).
func (s saved) target(to string) (r draft.Resolved, isNew bool, err error) {
	if strings.TrimSpace(to) == "" {
		return r, false, out.Usage(errors.New("recipient is required"))
	}
	info, ok, err := s.find(to)
	if err != nil {
		return r, false, err
	}
	if !ok {
		if n := plainNumber(to); n != "" {
			return draft.Resolved{Account: s.Folder, Chat: n, Name: n}, true, nil
		}
		return r, false, out.WithHint(
			out.NotFound(fmt.Errorf(tool.Text("no chat %q; use a chat id from `{tool} chats`, the name (case does not matter), or a phone number with its country code"), to)),
			tool.Text("Nothing was sent; Try: {tool} chats"),
		)
	}
	if st := s.state.Chats[info.JID]; st != nil && st.ReadOnly {
		return r, false, out.WithHint(out.Usage(fmt.Errorf("nobody can answer %s: the phone takes no messages for this chat", out.SanitizeHuman(info.Name))), "Nothing was sent")
	}
	return draft.Resolved{Account: s.Folder, Chat: info.JID, Name: info.Name}, false, nil
}

func resolveDraftTarget(f *rootFlags, sel, to string) (draft.Resolved, error) {
	s, err := openOne(f, sel)
	if err != nil {
		return draft.Resolved{}, err
	}
	r, _, err := s.target(to)
	return r, err
}

// openOne is the one account sel names, open to read.
func openOne(f *rootFlags, sel string) (saved, error) {
	reg, err := loadRegistry(f, false)
	if err != nil {
		return saved{}, err
	}
	a, err := selectAccount(reg, sel)
	if err != nil {
		return saved{}, err
	}
	return openSaved(reg, a)
}

func checkReplyTarget(f *rootFlags, sel, chat, id string) error {
	s, err := openOne(f, sel)
	if err != nil {
		return err
	}
	to, isNew, err := s.target(chat)
	if err != nil {
		return err
	}
	if isNew {
		return out.WithHint(out.NotFound(errors.New("cannot reply to a message in an unsaved chat")), tool.Text("Nothing was sent; Try: {tool} chats"))
	}
	return smsarchiver.CheckReply(s.ar, s.state, to.Chat, id)
}

// maxSendBytes is what Google Messages takes over RCS, and iMessage. A carrier takes far
// less over MMS; the phone shrinks photos to fit, and says when it can't.
const maxSendBytes = 100 << 20

// checkSend is what can be wrong with a message before the phone is asked.
func (s saved) checkSend(r request) (to draft.Resolved, isNew bool, err error) {
	if to, isNew, err = s.target(r.To); err != nil {
		return to, isNew, err
	}
	if r.File == "" && strings.TrimSpace(r.Text) == "" {
		return to, isNew, out.Usage(errors.New("the message is empty"))
	}
	if r.ReplyTo != "" {
		if isNew {
			return to, isNew, out.WithHint(out.NotFound(errors.New("cannot reply to a message in an unsaved chat")), tool.Text("Nothing was sent; Try: {tool} chats"))
		}
		if err := smsarchiver.CheckReply(s.ar, s.state, to.Chat, r.ReplyTo); err != nil {
			return to, isNew, err
		}
	}
	if r.File != "" { // looked at here, in the sync, which must not block on a pipe
		st, err := os.Stat(r.File)
		switch {
		case err != nil:
			return to, isNew, err
		case !st.Mode().IsRegular():
			return to, isNew, fmt.Errorf("%s is not a regular file", r.File)
		case st.Size() > maxSendBytes:
			return to, isNew, fmt.Errorf(tool.Text("%s is larger than {messenger} takes (100 MB)"), r.File)
		}
	}
	return to, isNew, nil
}

func (a *account) saved() saved { return saved{a.Account, a.arc.Archive(), a.arc.State()} }

func doSend(ctx context.Context, a *account, r request) (any, error) {
	to, isNew, err := a.saved().checkSend(r)
	if err != nil {
		return nil, err
	}
	if err := a.waitConnected(ctx); err != nil { // also in a sync that is reconnecting
		return nil, err
	}
	sent, err := a.arc.Send(ctx, to.Chat, !isNew, gm.Outgoing{Text: r.Text, File: r.File, ReplyTo: r.ReplyTo})
	if err != nil {
		return nil, err
	}
	res := map[string]any{"id": sent.ID, "chat": sent.Name, "at": sent.At.UnixMilli(), "thread": sent.Chat}
	if sent.ReplyTo != "" {
		res["reply_to"] = sent.ReplyTo
	}
	return res, nil
}

// ---- watch ----

func newWatchCmd(f *rootFlags) *subcmd.Command {
	var since int64
	var chat string
	var mine, exitOnFirst bool
	var timeout time.Duration
	cmd := &subcmd.Command{
		Use:   "watch",
		Short: "Print new messages as JSON lines while `sync --follow` saves them",
		Long: `Prints one JSON object per line for every message the running
` + "`{tool} sync --follow`" + ` saves, once it is on disk:

  {"source":"` + tool.Current.Source + `","account":"<account folder>","id":"<message id>",
   "thread":"<chat id>","chat":"<name>","at":<unix ms>,"from":"<sender>",
   "from_me":false,"kind":"text","text":"…","media":"<file or empty>",
   "ref":"<…/_chat.txt>"}

kind is text, media, system, edit, react or delete; a change of a saved
message has an id of its own (<id>:edit-<ms>, <id>:delete-<ms>). A chat
deleted on the phone gives a "gone" line. A message with a file is held up
to a minute, until the file is there. Every phone is watched unless
--account. Your own messages are left out unless --include-mine.
--exit-on-first exits 0 after the first matching incoming text or media
message, and --timeout stops cleanly (exit 0) after a duration. It opens no
connection of its own and exits non-zero when no sync is running or the
sync stops.`,
		Args: subcmd.NoArgs,
		RunE: func(cmd *subcmd.Command, _ []string) error {
			if err := watch.CheckTimeout(timeout); err != nil {
				return err
			}
			c := watch.Client{
				Tool: tool.Current.Name, Source: tool.Current.Source, NoSync: errNoSync, Logf: logf,
				Request:     request{Op: "watch", Account: f.account, Since: since},
				IncludeMine: mine, ExitOnFirst: exitOnFirst, Timeout: timeout,
			}
			if chat != "" {
				found, err := findSaved(f, f.account, chat)
				if err != nil {
					return err
				}
				c.Thread = found.info.JID
				if f.account == "" {
					c.Request = request{Op: "watch", Account: found.Folder, Since: since}
				}
			}
			ctx, cancel := signalContext()
			defer cancel()
			return c.Follow(ctx, f.storeDir, cmd.OutOrStdout())
		},
	}
	cmd.Flags().Int64Var(&since, "since", 0, "first print saved messages sent since this time (unix ms), to catch up")
	cmd.Flags().StringVar(&chat, "chat", "", "only this chat (its id or its name, in any case)")
	cmd.Flags().BoolVar(&mine, "include-mine", false, "also print messages you sent")
	cmd.Flags().BoolVar(&exitOnFirst, "exit-on-first", false, "exit 0 after printing the first matching incoming text or media message")
	cmd.Flags().DurationVar(&timeout, "timeout", 0, "stop watching cleanly after this long (for example 30m or 2h)")
	addAccountFlag(cmd, f, allAccountUsage)
	return cmd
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
			if acct.ID == a.ID && acct.arc != nil {
				src = append(src, acct.arc)
			}
		}
	}
	if len(src) == 0 {
		return nil, errors.New("no paired phone to watch")
	}
	return src, nil
}

// ---- IPC ----

// request is a unit of work a command can run itself or hand to a running
// `sync --follow`, which owns the connections to the phones.
type request struct {
	Op      string `json:"op"`                // send | react | read | block | delete-chat | report-spam | watch | chats | messages | drafts
	Account string `json:"account,omitempty"` // --account; "" with one account (all, for watch/chats/messages/drafts)
	Dir     string `json:"dir,omitempty"`     // chats, messages, drafts: archive folder the caller expects
	Chat    string `json:"chat,omitempty"`    // react, read, block, delete-chat, report-spam, messages: the chat's id or name (ignoring case)
	ID      string `json:"id,omitempty"`      // react: the message's id
	Emoji   string `json:"emoji,omitempty"`   // react: the emoji; "" takes yours away
	To      string `json:"to,omitempty"`
	Text    string `json:"text,omitempty"`
	File    string `json:"file,omitempty"`
	ReplyTo string `json:"reply_to,omitempty"`
	Query   string `json:"query,omitempty"`  // chats: filter by name or id
	Before  int64  `json:"before,omitempty"` // messages: only messages sent at or before this time (unix ms)
	Limit   int    `json:"limit,omitempty"`  // messages: how many messages at most (0: all)
	Since   int64  `json:"since,omitempty"`  // watch: unix ms to catch up from
}

func (r request) run(ctx context.Context, s *session) (any, error) {
	switch r.Op {
	case "chats", "messages", "drafts":
		if r.Dir != "" && s.f != nil && filepath.Clean(r.Dir) != filepath.Clean(s.f.dir) {
			return nil, cli.ErrDirMismatch
		}
		switch r.Op {
		case "chats":
			return doChats(s, r)
		case "messages":
			return doMessages(s, r)
		case "drafts":
			return doDrafts(s, r)
		}
	case "send", "react", "read", "block", "delete-chat", "report-spam":
	default:
		return nil, fmt.Errorf("unknown op %q", r.Op)
	}
	a, err := s.account(r.Account)
	if err != nil {
		return nil, err
	}
	switch r.Op {
	case "react":
		return doReact(ctx, a, r)
	case "read":
		return doMarkRead(ctx, a, r)
	case "block":
		return doBlock(ctx, a, r)
	case "delete-chat":
		return doDeleteChat(ctx, a, r)
	case "report-spam":
		return doReportSpam(ctx, a, r)
	}
	return doSend(ctx, a, r)
}

func doChats(s *session, r request) ([]chatRow, error) {
	all, err := s.saved(r.Account)
	if err != nil {
		return nil, err
	}
	rows := []chatRow{}
	for _, a := range all {
		rows = append(rows, a.rows(r.Query)...)
	}
	return rows, nil
}

func doMessages(s *session, r request) ([]watch.Line, error) {
	all, err := s.saved(r.Account)
	if err != nil {
		return nil, err
	}
	c, err := findIn(all, r.Chat)
	if err != nil {
		return nil, err
	}
	msgs, err := smsarchiver.Messages(c.ar, c.info.JID, r.Before, r.Limit)
	if err != nil {
		return nil, err
	}
	lines := make([]watch.Line, len(msgs))
	for i, m := range msgs {
		lines[i] = watch.Line{Source: tool.Current.Source, Message: m}
	}
	return lines, nil
}

func doDrafts(s *session, r request) ([]draft.Row, error) {
	all, err := s.saved(r.Account)
	if err != nil {
		return nil, err
	}
	var list []draft.Account
	for _, a := range all {
		list = append(list, draft.Account{Name: a.Folder, Store: smsarchiver.OpenDrafts(a.ar.Root())})
	}
	return draft.ListRows(list)
}

// execute runs r in this process under the store lock, or in the running
// sync if it holds the store, so the two never write at once.
func execute(f *rootFlags, r request) (any, error) {
	ctx, cancel := signalContext()
	defer cancel()
	s, err := openSession(f, one(r.Account))
	if errors.Is(err, errBusy) {
		return cli.Forward(ctx, f.storeDir, tool.Current.Name, r.Op, r)
	}
	if err != nil {
		return nil, err
	}
	defer s.close()
	a := s.accounts[0]
	if a.arc == nil {
		return nil, fmt.Errorf("%s: %w", a.Label(), errUnlinked)
	}
	// What can't be done is said before the phone is asked.
	var refused error
	switch r.Op {
	case "react":
		_, _, refused = a.saved().reactTarget(r)
	case "send":
		_, _, refused = a.saved().checkSend(r)
	default:
		_, refused = a.saved().chatID(r.Chat)
	}
	if refused != nil {
		return nil, refused
	}
	// Connected for this one request; what arrives meanwhile is saved too.
	a.start(ctx)
	if err := a.waitConnected(ctx); err != nil {
		return nil, err
	}
	return r.run(ctx, s)
}

// serveIPC takes requests on the store's socket. The stop it returns lets
// requests in flight finish before the session shuts down.
func serveIPC(ctx context.Context, f *rootFlags, s *session) (func(), error) {
	stop, err := delegate.Serve(f.storeDir, func(conn net.Conn, quit <-chan struct{}) {
		handleConn(ctx, s, conn, quit)
	})
	if err != nil {
		return nil, fmt.Errorf("listen for requests: %w", err)
	}
	return stop, nil
}

func handleConn(ctx context.Context, s *session, conn net.Conn, quit <-chan struct{}) {
	var r request
	ctx, cancel, err := delegate.Receive(ctx, conn, &r) // if the client goes away, its work stops
	if err != nil {
		return
	}
	defer cancel()
	if r.Op == "watch" {
		src, err := s.watchSource(r.Account)
		if err != nil {
			_ = json.NewEncoder(conn).Encode(watch.Frame{Error: err.Error()})
			return
		}
		watch.Serve(ctx, quit, src, conn, r.Since)
		return
	}
	_ = json.NewEncoder(conn).Encode(cli.Respond(r.run(ctx, s)))
}

// ---- doctor ----

func newDoctorCmd(f *rootFlags) *subcmd.Command {
	cmd := &subcmd.Command{
		Use:   "doctor",
		Short: "Show pairing status, sync health and where the messages are saved",
		Long:  "Shows how each phone's pairing and sync stand and what is wrong, if anything.",
		Args:  subcmd.NoArgs,
		RunE: func(*subcmd.Command, []string) error {
			reg, err := loadRegistry(f, false)
			if err != nil {
				return err
			}
			list, err := reg.Filter(f.account)
			if err != nil && !errors.Is(err, smsaccounts.ErrNone) {
				return err
			}
			var seen []lock.Report
			statuses := map[string]smsarchiver.Status{}
			anyLinked := false
			for _, a := range list {
				if st, err := smsarchiver.ReadStatus(reg.Root(a)); err == nil {
					statuses[a.ID] = st
					seen = append(seen, lock.Report{PIDNamespace: st.PIDNamespace, Stopped: st.Stopped, UpdatedAt: st.UpdatedAt})
				}
				anyLinked = anyLinked || isLinked(reg.SessionDir(a))
			}
			running := lock.SyncRunning(f.storeDir, seen)
			info := map[string]any{"dir": f.dir, "store": f.storeDir, "sync_running": running}
			var problems []string
			if len(reg.Accounts) == 0 {
				problems = append(problems, tool.Text("no phone is paired yet: run `{tool} auth`, then start the sync"))
			}
			rows := []map[string]any{}
			for _, a := range list {
				s, err := openSaved(reg, a)
				if err != nil {
					return err
				}
				linked := isLinked(reg.SessionDir(a))
				chats, messages := s.ar.Chats(), 0
				for _, info := range chats {
					if c, err := s.ar.Chat(info.JID); err == nil {
						messages += c.Len()
						c.Unload()
					}
				}
				row := map[string]any{"account": a.Folder, "id": a.ID, "dir": s.ar.Root(), "chats": len(chats), "messages": messages, "linked": linked}
				var probs []string
				st, ok := statuses[a.ID]
				if !running && linked && !st.Unpaired {
					probs = append(probs, tool.Text("sync is not running, so new messages aren't being saved (`systemctl --user start {tool}-sync`)"))
				}
				if !linked && !anyLinked && tool.Current != tool.IMessage { // with others paired, or from a backup: on purpose
					probs = append(probs, tool.Text("not paired: run `{tool} auth --account`, then start the sync"))
				}
				if ok {
					row["connected"] = running && st.Connected
					for k, at := range map[string]time.Time{"last_saved": st.LastSaved, "caught_up": st.CaughtUp, "status_updated": st.UpdatedAt} {
						if !at.IsZero() {
							row[k] = at.Format(time.RFC3339)
						}
					}
					row["pending_media"], row["lost_media"] = st.PendingMedia, st.LostMedia
					if linked && st.Unpaired {
						probs = append(probs, "the pairing ended at "+st.UnpairedAt.Format(time.RFC3339)+tool.Text("; run `{tool} auth --account`"))
					}
					if running && linked && !st.Unpaired {
						if time.Since(st.UpdatedAt) > 2*time.Minute {
							probs = append(probs, "sync is running but hasn't reported for "+time.Since(st.UpdatedAt).Round(time.Second).String()+tool.Text(" (stuck? restart it: systemctl --user restart {tool}-sync)"))
						} else if !st.Connected {
							probs = append(probs, "sync is running but not connected to the phone"+because(st.Why))
						} else if st.Behind != "" {
							probs = append(probs, "new messages may be missing since "+st.BehindSince.Format(time.RFC3339)+because(st.Behind))
						}
					}
					probs = append(probs, st.Problems...)
				}
				for i := range probs {
					probs[i] = out.Native(probs[i])
				}
				row["problems"] = append([]string{}, probs...)
				for _, p := range probs {
					problems = append(problems, a.Folder+": "+p)
				}
				rows = append(rows, row)
			}
			info["accounts"] = rows
			if sp, err := agentSkill.Default(); err == nil {
				st := sp.State()
				info["agent_skill"] = sp.Label(st)
				if st == skill.Outdated { // optional: only the tool's own copy gone stale is a problem
					problems = append(problems, "agent skill "+sp.Label(st)+tool.Text(": run `{tool} skill install`"))
				}
			}
			info["problems"] = append([]string{}, problems...)
			if f.asJSON {
				summary := "no problems found"
				if len(problems) > 0 {
					summary = out.Plural(len(problems), "problem")
				}
				return f.mode.Write(stdout, out.Result{Data: info, Summary: summary})
			}
			w := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
			for _, k := range []string{"dir", "store", "sync_running", "agent_skill"} {
				if v, ok := info[k]; ok {
					fmt.Fprintf(w, "%s\t%v\n", strings.ToUpper(k), v)
				}
			}
			for i, row := range rows {
				fmt.Fprintf(w, "\nACCOUNT\t%s\n", list[i].Label())
				for _, k := range []string{"dir", "linked", "connected", "caught_up", "last_saved", "status_updated", "chats", "messages", "pending_media", "lost_media"} {
					if v, ok := row[k]; ok {
						fmt.Fprintf(w, "  %s\t%v\n", strings.ToUpper(k), v)
					}
				}
			}
			if err := w.Flush(); err != nil {
				return err
			}
			fmt.Fprintln(stdout)
			if len(problems) == 0 {
				fmt.Fprintln(stdout, "No problems found.")
			}
			for _, p := range problems {
				fmt.Fprintln(stdout, "PROBLEM:", p)
			}
			return nil
		},
	}
	addAccountFlag(cmd, f, allAccountUsage)
	return cmd
}

func because(why string) string {
	if why == "" {
		return ""
	}
	return ": " + why
}

// ---- logout ----

func newLogoutCmd(f *rootFlags) *subcmd.Command {
	cmd := &subcmd.Command{
		Use:   "logout",
		Short: "End the pairing with a phone (its folder is kept)",
		Long: `Ends the pairing here and on the phone, and deletes the Google sign-in kept
for it. The phone's folder is kept, and ` + "`{tool} auth --account <name>`" + `
pairs it again into it. Stop the sync first (systemctl --user stop
{tool}-sync).`,
		Args: subcmd.NoArgs,
		RunE: func(*subcmd.Command, []string) error {
			s, err := openSession(f, one(f.account))
			if errors.Is(err, errUnlinked) {
				fmt.Fprintln(stderr, "Already unpaired.")
				return nil
			}
			if err != nil {
				return err
			}
			defer s.close()
			a := s.accounts[0]
			if a.arc == nil {
				fmt.Fprintln(stderr, "Already unpaired.")
				return nil
			}
			ctx, cancel := signalContext()
			defer cancel()
			if err := a.conn.Unpair(ctx); errors.Is(err, gm.ErrNotTold) {
				logf("%v", err) // it is over here all the same
			} else if err != nil {
				return err
			}
			fmt.Fprintln(stderr, "Unpaired", a.Label()+". Its folder,", a.root+", is untouched.")
			return nil
		},
	}
	addAccountFlag(cmd, f, "the phone to unpair, needed when several are paired")
	return cmd
}
