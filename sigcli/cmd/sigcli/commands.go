package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/google/uuid"

	"github.com/ferdousbhai/messages-for-omarchy/internal/bar"
	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/delegate"
	"github.com/ferdousbhai/messages-for-omarchy/internal/draft"
	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
	"github.com/ferdousbhai/messages-for-omarchy/internal/lock"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/qr"
	"github.com/ferdousbhai/messages-for-omarchy/internal/skill"
	"github.com/ferdousbhai/messages-for-omarchy/internal/sources"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/backuppb"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sig"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigaccounts"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigarchiver"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigexport"
)

// ---- auth ----

func newAuthCmd(f *rootFlags) *subcmd.Command {
	var idle time.Duration
	cmd := &subcmd.Command{
		Use:   "auth",
		Short: "Link a Signal account to this computer",
		Long: `Shows a QR code to scan with the phone: Signal → Settings → Linked devices →
Link a new device. The phone then asks whether to transfer message history:
with "Transfer", the account's messages so far are saved too (attachments of
about the last 45 days; Signal's servers keep none longer); without, saving
starts now. Either way the folder is named after the account's number.
Accounts linked before keep working: run it once per account.

The phone can take a long while to prepare its history; Ctrl+C stops the
wait and the sync carries on from there. Stop a running sync first
(systemctl --user stop sigcli-sync) and start it again afterwards, so it
serves the new account too.`,
		Args: subcmd.NoArgs,
		RunE: func(*subcmd.Command, []string) error {
			ctx, cancel := signalContext()
			defer cancel()
			return runAuth(ctx, f, idle)
		},
	}
	cmd.Flags().DurationVar(&idle, "idle-exit", time.Minute, "finish after this long with nothing new saved")
	cmd.AddCommand(newLogoutCmd(f))
	return cmd
}

var errAuthBusy = out.WithHint(errors.New("a sigcli sync is running; stop it (systemctl --user stop sigcli-sync), run `sigcli auth`, then start it again (systemctl --user start sigcli-sync) to serve the new account too"), "Try: systemctl --user stop sigcli-sync")

var errAlreadyLinked = errors.New("this account is linked already")

func runAuth(ctx context.Context, f *rootFlags, idle time.Duration) error {
	s, err := openSession(f, nil)
	if errors.Is(err, errBusy) {
		return errAuthBusy
	}
	if err != nil {
		return err
	}
	defer s.close()
	// The account, and so its folder, is only known once linked: until
	// then the session lives in pending/.
	pending := filepath.Join(f.storeDir, sigaccounts.Pending)
	if err := fsutil.EnsurePrivateDir(pending); err != nil {
		return err
	}
	c, err := newClient(pending, logf)
	if err != nil {
		return err
	}
	self, ok := c.Self() // linked before, but stopped before it was recorded
	if !ok {
		self, err = c.Link(ctx, sig.LinkOptions{DeviceName: deviceName(), ShowQR: showQR})
	}
	if err != nil {
		c.Close()
		return err
	}
	a, err := s.adopt(ctx, c, self, pending)
	if err != nil {
		return err
	}
	acct, err := s.open(a)
	if err != nil {
		return err
	}
	if acct.arc == nil {
		return fmt.Errorf("the link to %s was not kept; run `sigcli auth` again", a.Key)
	}
	fmt.Fprintf(stderr, "Linked %s. Saving into %s; Ctrl+C to stop (the sync carries on from there)…\n", a.Key, acct.store.Root())
	acct.start(ctx)
	if _, err := runUntilIdle(ctx, []*account{acct}, idle); err != nil {
		return err
	}
	return report(f, acct.summary())
}

// showQR draws a linking code; a code lasts under a minute, and the next
// is drawn in its place. Beside the other progress, not on stdout.
func showQR(url string) {
	qr.Show(stderr, "Scan this with your phone: Signal → Settings → Linked devices → Link a new device.\nA code works for under a minute; a new one replaces it here.", url)
}

// adopt records the account a new link is for and moves its session from
// pending/ to the account's own store folder. It closes c.
func (s *session) adopt(ctx context.Context, c client, self sig.Self, pending string) (sigaccounts.Account, error) {
	reg := s.reg
	id := strings.ToLower(self.ACI)
	a, known := reg.Find(id)
	// A session Signal has dropped (the sync said so) is replaced by the
	// new link; one that may still work is not.
	dropped := false
	if known {
		st, err := sigarchiver.ReadStatus(reg.Root(*a))
		dropped = err == nil && st.LoggedOut
	}
	if known && isLinked(reg.SessionDir(*a)) && !dropped {
		err := fmt.Errorf("%w as %s, so this extra link is removed; if you removed this computer under Signal → Settings → Linked devices, run `sigcli auth logout --account %s` first, then `sigcli auth` again", errAlreadyLinked, a.Label(), a.Key)
		lctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		if lerr := c.Logout(lctx); lerr != nil {
			logf("couldn't remove the extra link (%v): remove it on the phone, under Signal → Settings → Linked devices", lerr)
		}
		c.Close()
		_ = os.RemoveAll(pending)
		return sigaccounts.Account{}, err
	}
	if dropped && isLinked(reg.SessionDir(*a)) {
		logf("replacing the session of %s that Signal no longer accepted. The old device may still be listed on the phone (Signal → Settings → Linked devices) and can be removed there.", a.Label())
	}
	if err := c.Close(); err != nil { // the database's files are about to move
		return sigaccounts.Account{}, err
	}
	if !known {
		a = reg.Add(id, sigaccounts.Key(id, self.Number))
	}
	if err := reg.Save(); err != nil {
		return sigaccounts.Account{}, err
	}
	// A new session starts: nothing an earlier one knew of itself carries
	// over, whether this store remembers the account or only its folder
	// does (kept from before, or put back from a copy).
	if err := sigarchiver.ResetSession(reg.Root(*a)); err != nil {
		return sigaccounts.Account{}, err
	}
	// Over what a logged-out link left there. Stopped part way, the next
	// `sigcli auth` finds the rest in pending/ and finishes.
	target := reg.SessionDir(*a)
	if err := os.RemoveAll(target); err != nil {
		return sigaccounts.Account{}, err
	}
	if err := fsutil.EnsurePrivateDir(filepath.Dir(target)); err != nil {
		return sigaccounts.Account{}, err
	}
	if err := os.Rename(pending, target); err != nil {
		return sigaccounts.Account{}, fmt.Errorf("moving the session into %s: %w (run `sigcli auth` again to finish)", target, err)
	}
	return *a, nil
}

// ---- sync ----

func newSyncCmd(f *rootFlags) *subcmd.Command {
	var follow bool
	var idle time.Duration
	cmd := &subcmd.Command{
		Use:   "sync",
		Short: "Save new messages of every linked account (keep running with --follow)",
		Long: `Saves what Signal delivers to this device: new messages, edits, deletions,
reactions, attachments, and what was read on your other devices. Without
--follow it stops once nothing new has come for a while; with it, it runs
until stopped (normally as the sigcli-sync systemd user service). Signal
holds messages for a linked device only while that device connects now and
then, so the service is what keeps the folder complete.`,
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
					logf("%s is not linked; `sigcli auth` links it again", a.Label())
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

// followBar keeps the bar's line for Signal current until ctx ends, then
// removes it (see internal/bar). The returned func waits for that.
func followBar(ctx context.Context, f *rootFlags, accts []*account) (wait func()) {
	chs := make([]<-chan struct{}, 0, len(accts))
	for _, a := range accts {
		if a.arc != nil {
			chs = append(chs, a.arc.Notify())
		}
	}
	return bar.Follow(ctx, "signal", f.dir, 5*tick, bar.Merge(ctx, chs...), func() []bar.Account { return barLine(accts) })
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
		unread, chats := a.arc.UnreadBoth()
		line = append(line, bar.Account{
			Name: a.Folder, State: a.arc.Standing(), Unread: unread, Chats: bar.Chats(chats, a.arc.NewestMessage, &a.said),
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
		fmt.Fprintf(stdout, "Account: %v\nFile: %v\nChats: %v\nMessages: %v\nNew messages: %v\nAttachments still pending: %v\n",
			d["account"], d["file"], d["chats"], d["messages"], d["new_messages"], d["pending_media"])
	}
	return nil
}

// ---- chats ----

type chatRow struct {
	Account    string    `json:"account"`
	Name       string    `json:"name"`
	ID         string    `json:"id"`                    // the chat's id in main.jsonl: chatItem.chatId
	Recipient  string    `json:"recipient_id"`          // its recipient's id in main.jsonl
	Kind       string    `json:"kind"`                  // contact | group | self | …
	Path       string    `json:"path"`                  // the account's main.jsonl, which holds every chat
	MirrorPath string    `json:"mirror_path,omitempty"` // key-free per-chat readable text mirror (chats/<chat>/_chat.txt)
	Messages   int       `json:"messages"`
	Last       time.Time `json:"last"`
	watch.Listed
}

// inbox fills the rows of one account's chats with what an app listing them
// shows: read from the folder alone, beside a running sync or without one.
func inbox(store *sigexport.Store, rows []chatRow) error {
	unread, err := sigarchiver.UnreadSaved(store)
	if err != nil {
		return err
	}
	return inboxWithUnread(store, rows, unread)
}

func inboxWithUnread(store *sigexport.Store, rows []chatRow, unread map[uint64]bool) error {
	last, err := sigarchiver.LastMessages(store)
	if err != nil {
		return err
	}
	list := sigarchiver.OpenScreener(store.Root())
	quiet := sigarchiver.QuietChats(store, time.Now())
	archived := map[uint64]bool{}
	for _, st := range store.Chats() {
		archived[st.Chat.Id] = st.Chat.Archived
	}
	for i := range rows {
		id, _ := strconv.ParseUint(rows[i].ID, 10, 64)
		rows[i].Listed = watch.Listed{Unread: unread[id], Muted: unread[id] && quiet[id], Archived: archived[id], Screen: list.State(rows[i].ID)}
		m, ok := last[id]
		rows[i].Newest(m, ok)
	}
	return nil
}

func openReadOnly(reg *sigaccounts.Registry, a sigaccounts.Account) (*sigexport.Store, error) {
	return sigexport.Open(sigexport.Options{Root: reg.Root(a), ReadOnly: true})
}

func chatRows(store *sigexport.Store, account string) []chatRow {
	var rows []chatRow
	for _, c := range store.Chats() {
		r, _ := store.Recipient(c.Chat.RecipientId)
		mirror := store.ChatMirrorPath(c.Chat.Id)
		if mirror != "" {
			if _, err := os.Stat(mirror); err != nil {
				mirror = ""
			}
		}
		row := chatRow{
			Account: account, Name: sigarchiver.Name(r), ID: strconv.FormatUint(c.Chat.Id, 10),
			Recipient: strconv.FormatUint(c.Chat.RecipientId, 10), Kind: sigarchiver.Kind(r), Path: store.MainPath(),
			MirrorPath: mirror, Messages: c.Items,
		}
		if c.Last > 0 {
			row.Last = time.UnixMilli(int64(c.Last))
		}
		rows = append(rows, row)
	}
	return rows
}

func newChatsCmd(f *rootFlags) *subcmd.Command {
	var query string
	var limit int
	cmd := &subcmd.Command{
		Use:    "chats",
		Hidden: true,
		Short:  "List saved chats with their ids",
		Long: `Lists the chats in each account's folder. Each chat also has a strictly
key-free readable text mirror at ~/Signal/<account>/chats/<chat>/_chat.txt
(shown as mirror_path in --json). A chat's id is what its messages carry as
chatItem.chatId in main.jsonl:

  jq -c 'select(.chatItem.chatId == "<id>")' ~/Signal/<account>/main.jsonl`,
		Args: subcmd.NoArgs,
		RunE: func(*subcmd.Command, []string) error {
			if limit < 0 {
				return out.WithHint(out.Usage(errors.New("--limit must be 0 (all) or greater")), "Try: sigcli chats --limit 20 (or --limit 0 for all)")
			}
			rows := []chatRow{}
			handled, err := cli.TryRead(context.Background(), f.storeDir, request{
				Op: "chats", Account: f.account, Dir: f.dir, Query: query,
			}, &rows)
			if err != nil {
				return err
			}
			if !handled {
				reg, list, err := savedAccounts(f, f.account)
				if err != nil {
					return err
				}
				for _, a := range list {
					store, err := openReadOnly(reg, a)
					if err != nil {
						return fmt.Errorf("%s: %w", a.Label(), err)
					}
					var mine []chatRow
					for _, r := range chatRows(store, a.Folder) {
						if query == "" || strings.Contains(strings.ToLower(r.Name+" "+r.ID), strings.ToLower(query)) {
							mine = append(mine, r)
						}
					}
					err = inbox(store, mine)
					store.Close()
					if err != nil {
						return fmt.Errorf("%s: %w", a.Label(), err)
					}
					rows = append(rows, mine...)
				}
			}
			total := len(rows)
			more := false
			if limit > 0 && len(rows) > limit {
				slices.SortStableFunc(rows, func(a, b chatRow) int { return b.Last.Compare(a.Last) })
				rows = rows[:limit]
				more = true
			}
			sources.Listed("sigcli", rows, func(r chatRow) sources.Item {
				return sources.Chat(r.Account, r.ID, r.Name, r.Last, r.LastFrom, r.LastText)
			})
			if f.asJSON {
				summary := out.Plural(len(rows), "chat")
				var meta map[string]any
				crumbs := []out.Crumb{
					{Action: "read", Command: "sigcli messages --chat <id>", Description: "A chat's newest messages"},
				}
				if more {
					summary = fmt.Sprintf("showing %d of %d chats", len(rows), total)
					meta = map[string]any{"total": total, "more": true, "limit": limit}
					crumbs = append(crumbs, out.Crumb{Action: "all", Command: "sigcli chats --limit 0", Description: "List all saved chats (or filter with --query)"})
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
				w.Row("%s\t%d\t%s\t%s\t%s\t%s", last, r.Messages, out.SanitizeHuman(r.Account), r.ID, r.Kind, out.SanitizeHuman(r.Name))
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
	cmd := &subcmd.Command{Use: "send", Short: "Send a message; it is saved like any other, unless the chat has disappearing messages on"}
	addAccountFlag(cmd, f, "the Signal account to send from, needed when several are linked")
	const toUsage = "a chat id from sigcli chats, the name of a person or group (case does not matter), or the phone number (+14155551212) of someone the account knows"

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
	text.Flags().StringVar(&replyTo, "reply-to", "", "message id to reply to (quotes that message)")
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
	file.Flags().StringVar(&fileReplyTo, "reply-to", "", "message id to reply to (quotes that message)")
	_ = file.MarkFlagRequired("to")
	_ = file.MarkFlagRequired("file")

	mdDraft := draft.SendFileCommand{
		Tool: "sigcli", Account: &f.account, JSON: &f.asJSON, Mode: &f.mode, Out: stdout, Warn: stderr,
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

func resolveDraftTarget(f *rootFlags, sel, to string) (draft.Resolved, error) {
	reg, err := loadRegistry(f, false)
	if err != nil {
		return draft.Resolved{}, err
	}
	a, err := selectAccount(reg, sel)
	if err != nil {
		return draft.Resolved{}, err
	}
	store, err := openReadOnly(reg, a)
	if err != nil {
		return draft.Resolved{}, fmt.Errorf("%s: %w", a.Label(), err)
	}
	defer store.Close()
	_, chatID, label, _, err := resolveRecipientInStore(store, a.ID, to)
	if err != nil {
		return draft.Resolved{}, err
	}
	return draft.Resolved{Account: a.Folder, Chat: chatID, Name: label}, nil
}

// maxSendBytes is Signal's limit for one attachment.
const maxSendBytes = 100 << 20

func doSend(ctx context.Context, a *account, r request) (any, error) {
	if !a.arc.Ready() {
		return nil, errors.New("the account's message history is still being transferred; try again when `sigcli doctor` no longer says so")
	}
	to, label, err := resolveRecipient(ctx, a, r.To)
	if err != nil {
		return nil, err
	}
	var quote *sig.Quote
	var replyID string
	if rawReply := strings.TrimSpace(r.ReplyTo); rawReply != "" {
		replyID, quote, err = replyTargetForChat(a.store, a.ID, to, rawReply)
		if err != nil {
			return nil, err
		}
	}
	if r.File != "" { // looked at here, in the sync, which must not block on a pipe
		st, serr := os.Stat(r.File)
		switch {
		case serr != nil:
			return nil, serr
		case !st.Mode().IsRegular():
			return nil, fmt.Errorf("%s is not a regular file", r.File)
		case st.Size() > maxSendBytes:
			return nil, fmt.Errorf("%s is larger than Signal takes (100 MB)", r.File)
		}
	}
	if err := a.waitConnected(ctx); err != nil { // also in a sync that is reconnecting
		return nil, err
	}
	msg := sig.Outgoing{Text: r.Text, File: r.File, Quote: quote}
	if !to.IsGroup() {
		// Every message repeats its chat's disappearing-message timer; one
		// sent without it stays for good on the other side and can turn
		// the timer off for both. So nothing is sent on a guess. (A
		// group's timer is asked of Signal's servers as the message goes.)
		var known bool
		if msg.ExpireTimer, msg.ExpireTimerVersion, known = a.arc.ChatTimer(to); !known {
			return nil, out.WithHint(
				fmt.Errorf("not sent: sigcli has not yet seen whether the chat with %s has disappearing messages on, and a message sent without the chat's timer would not disappear for them and could turn the timer off for both of you. It becomes known with the next message in that chat (from either side, from any of your devices), or by linking with \"Transfer message history\"", out.SanitizeHuman(label)),
				"Nothing was sent; send or receive one message on your phone first so sigcli learns the chat's timer",
			)
		}
	}
	sent, err := a.sig.Send(ctx, to, msg)
	if err != nil {
		return nil, err
	}
	msg.ExpireTimer = sent.ExpireTimer // what it went out with
	res := map[string]any{"id": fmt.Sprintf("%d-%d", sent.Timestamp, a.store.SelfID()), "chat": label, "at": sent.Timestamp}
	if replyID != "" {
		res["reply_to"] = replyID
	}
	if err := recordSent(a, to, msg, sent); err != nil {
		// Marked: a draft that went out is not one to send again.
		return nil, draft.Sent(fmt.Errorf("sent at %d, but not saved: %w", sent.Timestamp, err))
	}
	if msg.ExpireTimer > 0 {
		res["note"] = "the chat has disappearing messages on: sent with its timer, and not stored"
	}
	for _, c := range a.store.Chats() {
		if rec, ok := a.store.Recipient(c.Chat.RecipientId); ok {
			if t, ok := sigarchiver.Target(a.store, rec, strings.ToLower(a.ID)); ok && t.ACI == to.ACI && t.GroupID == to.GroupID {
				res["thread"] = strconv.FormatUint(c.Chat.Id, 10)
				break
			}
		}
	}
	return res, nil
}

// recordSent saves a message that went out (a variable for the tests,
// which have saving fail).
var recordSent = func(a *account, to sig.Chat, msg sig.Outgoing, sent sig.Sent) error {
	return a.arc.RecordSent(to, msg, sent)
}

func authorACIInStore(store *sigexport.Store, accountID string, id uint64) string {
	rec, ok := store.Recipient(id)
	if !ok {
		return ""
	}
	switch d := rec.GetDestination().(type) {
	case *backuppb.Recipient_Self:
		return strings.ToLower(accountID)
	case *backuppb.Recipient_Contact:
		if aci, err := uuid.FromBytes(d.Contact.GetAci()); err == nil {
			return aci.String()
		}
	}
	return ""
}

func replyTargetInChatID(store *sigexport.Store, accountID string, chatID uint64, rawID string) (string, *sig.Quote, error) {
	key, err := parseItemKey(rawID)
	if err != nil {
		return "", nil, err
	}
	it, ok, err := store.Item(key)
	if err != nil {
		return "", nil, err
	}
	if !ok || it.ChatId != chatID {
		return "", nil, out.WithHint(out.NotFound(fmt.Errorf("no message %q in this chat (ids: `sigcli messages --chat <chat> --json`)", strings.TrimSpace(rawID))), "Nothing was sent; Try: sigcli messages --chat \"<name>\" --json")
	}
	switch {
	case it.GetRemoteDeletedMessage() != nil || it.GetAdminDeletedMessage() != nil:
		return "", nil, out.WithHint(out.Usage(errors.New("that message was deleted")), "Nothing was sent; pick a non-deleted message id from `sigcli messages --chat \"<name>\" --json`")
	case sigarchiver.Reactions(it) == nil:
		return "", nil, out.WithHint(out.Usage(errors.New("that line is not a message")), "Nothing was sent; pick a text or media message id from `sigcli messages --chat \"<name>\" --json`")
	}
	aci := authorACIInStore(store, accountID, it.AuthorId)
	if aci == "" {
		return "", nil, errors.New("who wrote that message is not saved, and Signal needs it to quote a message")
	}
	orig := sigarchiver.OrigSent(it)
	q := &sig.Quote{Target: sig.Target{AuthorACI: aci, Sent: orig}}
	switch c := it.Item.(type) {
	case *backuppb.ChatItem_StandardMessage:
		q.Text = c.StandardMessage.GetText().GetBody()
		for _, at := range c.StandardMessage.Attachments {
			if fp := at.GetPointer(); fp != nil {
				q.Attachments = append(q.Attachments, sig.QuotedAttachment{
					ContentType: fp.GetContentType(),
					FileName:    fp.GetFileName(),
				})
				break
			}
		}
	case *backuppb.ChatItem_Poll:
		q.Kind = "poll"
		q.Text = c.Poll.GetQuestion()
	case *backuppb.ChatItem_GiftBadge:
		q.Kind = "gift-badge"
	case *backuppb.ChatItem_StickerMessage:
		q.Text = c.StickerMessage.GetSticker().GetEmoji()
	}
	return fmt.Sprintf("%d-%d", orig, it.AuthorId), q, nil
}

func replyTargetForChat(store *sigexport.Store, accountID string, to sig.Chat, rawID string) (string, *sig.Quote, error) {
	selfACI := strings.ToLower(accountID)
	for _, c := range store.Chats() {
		if rec, ok := store.Recipient(c.Chat.RecipientId); ok {
			if t, ok := sigarchiver.Target(store, rec, selfACI); ok && t.ACI == to.ACI && t.GroupID == to.GroupID {
				return replyTargetInChatID(store, accountID, c.Chat.Id, rawID)
			}
		}
	}
	return "", nil, out.WithHint(out.NotFound(errors.New("cannot reply to a message in an unsaved chat")), "Nothing was sent; Try: sigcli chats")
}

func replyTargetInStore(store *sigexport.Store, accountID, chatRef, rawID string) (string, *sig.Quote, error) {
	to, _, _, _, err := resolveRecipientInStore(store, accountID, chatRef)
	if err != nil {
		return "", nil, err
	}
	return replyTargetForChat(store, accountID, to, rawID)
}

func checkReplyTarget(f *rootFlags, sel, chat, id string) error {
	reg, err := loadRegistry(f, false)
	if err != nil {
		return err
	}
	a, err := selectAccount(reg, sel)
	if err != nil {
		return err
	}
	store, err := openReadOnly(reg, a)
	if err != nil {
		return fmt.Errorf("%s: %w", a.Label(), err)
	}
	defer store.Close()
	_, _, err = replyTargetInStore(store, a.ID, chat, id)
	return err
}

// resolveRecipient finds who --to names: a chat id, a name (ignoring case), a phone
// number, or an ACI. A name several have is refused, with them listed.
func resolveRecipient(ctx context.Context, a *account, to string) (sig.Chat, string, error) {
	chat, _, label, number, err := resolveRecipientInStore(a.store, a.ID, to)
	if err == nil {
		return chat, label, nil
	}
	if number {
		if p, ok := a.sig.FindNumber(ctx, sigaccounts.Key("", strings.TrimSpace(to))); ok {
			return sig.Chat{ACI: strings.ToLower(p.ACI)}, sigaccounts.Key("", strings.TrimSpace(to)), nil
		}
	}
	return sig.Chat{}, "", err
}

func resolveRecipientInStore(store *sigexport.Store, accountID, to string) (chat sig.Chat, chatID, label string, isNumber bool, err error) {
	to = strings.TrimSpace(to)
	if to == "" {
		return sig.Chat{}, "", "", false, errors.New("recipient is required")
	}
	selfACI := strings.ToLower(accountID)
	target := func(r *backuppb.Recipient) (sig.Chat, string, string, error) {
		ch, ok := sigarchiver.Target(store, r, selfACI)
		if !ok {
			return sig.Chat{}, "", "", fmt.Errorf("%q (%s) is not something a message can be sent to", sigarchiver.Name(r), sigarchiver.Kind(r))
		}
		cid := ch.ACI
		if cid == "" {
			cid = ch.GroupID
		}
		if c, ok := store.ChatOf(r.Id); ok {
			cid = strconv.FormatUint(c.Id, 10)
		}
		return ch, cid, sigarchiver.Name(r), nil
	}
	if id, err := strconv.ParseUint(to, 10, 64); err == nil {
		if c, ok := store.Chat(id); ok {
			r, _ := store.Recipient(c.RecipientId)
			ch, cid, name, err := target(r)
			return ch, cid, name, false, err
		}
	}
	if u, err := uuid.Parse(to); err == nil {
		return sig.Chat{ACI: u.String()}, u.String(), u.String(), false, nil
	}
	number := uint64(0)
	if strings.HasPrefix(to, "+") && strings.Trim(to, "+0123456789 -()") == "" {
		if k := sigaccounts.Key("", to); len(k) > 1 {
			number, _ = strconv.ParseUint(k[1:], 10, 64)
		}
	}
	var matches []*backuppb.Recipient
	for _, r := range store.Recipients() {
		switch sigarchiver.Kind(r) {
		case "contact", "group", "self":
		default:
			continue
		}
		if (number != 0 && r.GetContact().GetE164() == number) || (number == 0 && strings.EqualFold(sigarchiver.Name(r), to)) {
			matches = append(matches, r)
		}
	}
	switch {
	case len(matches) == 1:
		ch, cid, name, err := target(matches[0])
		return ch, cid, name, number != 0, err
	case len(matches) > 1:
		var opts []string
		for _, m := range matches {
			opt := fmt.Sprintf("%s (%s", out.SanitizeHuman(sigarchiver.Name(m)), sigarchiver.Kind(m))
			if c, ok := store.ChatOf(m.Id); ok {
				opt += fmt.Sprintf(", chat id %d", c.Id)
			}
			opts = append(opts, opt+")")
		}
		return sig.Chat{}, "", "", false, out.WithHint(
			out.Ambiguous(fmt.Errorf("%q matches several: %s; pass a chat id from `sigcli chats` to --to", out.SanitizeHuman(to), strings.Join(opts, "; "))),
			"Nothing was sent; pass a chat id (Try: sigcli chats --json)",
		)
	case number != 0:
		return sig.Chat{}, "", "", true, out.WithHint(
			out.NotFound(fmt.Errorf("the account does not know anyone with the number %s (sigcli does not look numbers up with Signal); message them once from the phone, or pass a chat id", to)),
			"Nothing was sent; Try: sigcli chats",
		)
	}
	return sig.Chat{}, "", "", false, out.WithHint(
		out.NotFound(fmt.Errorf("no chat %q; use a chat id from `sigcli chats`, the name (case does not matter), or a phone number", to)),
		"Nothing was sent; Try: sigcli chats",
	)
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
		Long: `Prints one JSON object per line for every new, edited or deleted message
the running ` + "`sigcli sync --follow`" + ` saves, once it is on disk:

  {"source":"signal","account":"<account folder>","id":"<sent ms>-<author's recipient id>",
   "thread":"<chat id>","chat":"<name>","at":<unix ms>,"from":"<sender>",
   "from_me":false,"kind":"text","text":"…","media":"<file or empty>",
   "ref":"<…/<account folder>/main.jsonl>"}

kind is text, media, system, edit or delete; an edit or delete has its own
id (<id>:edit-<ms>, <id>:delete-<ms>). New lines of main.jsonl can be
followed with tail -F, but an edit, a reaction or a delete rewrites an
earlier line: this is how to follow those. Every linked account is watched
unless --account. Your own messages are left out unless --include-mine.
--exit-on-first exits 0 after the first matching incoming text or media
message (ignoring system, edit, react, delete and gone frames), and
--timeout stops cleanly (exit 0) after a duration. It opens no Signal
connection of its own and exits non-zero when no sync is running or the
sync stops.`,
		Args: subcmd.NoArgs,
		RunE: func(cmd *subcmd.Command, _ []string) error {
			if err := watch.CheckTimeout(timeout); err != nil {
				return err
			}
			c := watch.Client{
				Tool: "sigcli", Source: "signal", NoSync: errNoSync, Logf: logf,
				Request:     request{Op: "watch", Account: f.account, Since: since},
				IncludeMine: mine, ExitOnFirst: exitOnFirst, Timeout: timeout,
			}
			if chat != "" {
				found, err := findSaved(f, f.account, chat)
				if err != nil {
					return err
				}
				found.store.Close()
				c.Thread = found.row.ID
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

var errNoSync = out.NoSync(errors.New("no `sigcli sync --follow` is running to watch (start it: systemctl --user start sigcli-sync)"), "Try: systemctl --user start sigcli-sync")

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
		return nil, errors.New("no linked account to watch")
	}
	return src, nil
}

// ---- IPC ----

// request is a unit of work a command can run itself or hand to a running
// `sigcli sync --follow`, which owns the Signal connections.
type request struct {
	Op      string `json:"op"`                // send | edit | react | read | block | delete-chat | report-spam | watch | chats | messages | drafts
	Account string `json:"account,omitempty"` // --account; "" with one account (all, for watch/chats/messages/drafts)
	Dir     string `json:"dir,omitempty"`     // chats, messages, drafts: archive folder the caller expects
	Chat    string `json:"chat,omitempty"`    // edit, react, read, block, delete-chat, report-spam, messages: the chat's id or name (ignoring case)
	ID      string `json:"id,omitempty"`      // edit, react: the message's id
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
	case "send", "edit", "react", "read", "block", "delete-chat", "report-spam":
	default:
		return nil, fmt.Errorf("unknown op %q", r.Op)
	}
	a, err := s.account(r.Account)
	if err != nil {
		return nil, err
	}
	switch r.Op {
	case "edit":
		return doEdit(ctx, a, r)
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

// selectAccounts returns the open accounts sel names (all for ""), matching
// savedAccounts for read-only IPC operations.
func (s *session) selectAccounts(sel string) ([]*account, error) {
	list, err := s.reg.Filter(sel)
	if errors.Is(err, sigaccounts.ErrNone) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	byID := make(map[string]*account, len(s.accounts))
	for _, a := range s.accounts {
		byID[a.ID] = a
	}
	accts := make([]*account, 0, len(list))
	for _, a := range list {
		if acct, ok := byID[a.ID]; ok {
			accts = append(accts, acct)
		}
	}
	return accts, nil
}

func doChats(s *session, r request) ([]chatRow, error) {
	accts, err := s.selectAccounts(r.Account)
	if err != nil {
		return nil, err
	}
	rows := []chatRow{}
	for _, a := range accts {
		var mine []chatRow
		for _, row := range chatRows(a.store, a.Folder) {
			if r.Query == "" || strings.Contains(strings.ToLower(row.Name+" "+row.ID), strings.ToLower(r.Query)) {
				mine = append(mine, row)
			}
		}
		var unread map[uint64]bool
		if a.arc != nil {
			unread = a.arc.UnreadSet()
		} else {
			if unread, err = sigarchiver.UnreadSaved(a.store); err != nil {
				return nil, fmt.Errorf("%s: %w", a.Label(), err)
			}
		}
		if err := inboxWithUnread(a.store, mine, unread); err != nil {
			return nil, fmt.Errorf("%s: %w", a.Label(), err)
		}
		rows = append(rows, mine...)
	}
	return rows, nil
}

func doMessages(s *session, r request) ([]watch.Line, error) {
	accts, err := s.selectAccounts(r.Account)
	if err != nil {
		return nil, err
	}
	type hit struct {
		acct *account
		id   uint64
	}
	var found []hit
	for _, a := range accts {
		row, ok, err := findChat(chatRows(a.store, a.Folder), r.Chat)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		id, _ := strconv.ParseUint(row.ID, 10, 64)
		found = append(found, hit{a, id})
	}
	switch len(found) {
	case 0:
		return nil, noSavedChat(r.Chat)
	case 1:
	default:
		names := make([]string, len(found))
		for i, c := range found {
			names[i] = c.acct.Folder
		}
		return nil, out.WithHint(
			out.Ambiguous(fmt.Errorf("%q is a chat in several accounts (%s): pass --account", r.Chat, strings.Join(names, ", "))),
			"pass --account <account> (Try: sigcli chats --json)",
		)
	}
	msgs, err := sigarchiver.ChatMessagesPage(found[0].acct.store, found[0].id, r.Before, r.Limit)
	if err != nil {
		return nil, err
	}
	lines := make([]watch.Line, len(msgs))
	for i, m := range msgs {
		lines[i] = watch.Line{Source: "signal", Message: m}
	}
	return lines, nil
}

func doDrafts(s *session, r request) ([]draft.Row, error) {
	accts, err := s.selectAccounts(r.Account)
	if err != nil {
		return nil, err
	}
	list := make([]draft.Account, 0, len(accts))
	for _, a := range accts {
		list = append(list, draft.Account{Name: a.Folder, Store: sigarchiver.OpenDrafts(a.store.Root())})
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
		return cli.Forward(ctx, f.storeDir, "sigcli", r.Op, r)
	}
	if err != nil {
		return nil, err
	}
	defer s.close()
	a := s.accounts[0]
	if a.arc == nil {
		return nil, fmt.Errorf("%s: %w", a.Label(), errUnlinked)
	}
	switch r.Op {
	case "edit":
		if _, err := editTarget(a, r, editNow()); err != nil {
			return nil, err
		}
	case "react":
		if _, err := reactTarget(a, r); err != nil {
			return nil, err
		}
	case "send":
		if strings.TrimSpace(r.ReplyTo) != "" {
			if _, _, err := replyTargetInStore(a.store, a.ID, r.To, r.ReplyTo); err != nil {
				return nil, err
			}
		}
	}
	// Connected for this one request. What arrives meanwhile is saved
	// like in a sync: Signal hands a message over only once.
	a.start(ctx)
	if err := a.waitConnected(ctx); err != nil {
		return nil, err
	}
	// What was read on the phone while this computer was off is among what
	// Signal held: it is saved first, so that nobody is told twice. So is
	// what came for a chat about to be deleted, which would otherwise begin
	// it anew a moment later, and with it what reports its messages. (A
	// running sync has it already.)
	if r.Op == "read" || r.Op == "delete-chat" || r.Op == "report-spam" {
		if err := a.waitCaughtUp(ctx, markReadCatchUp); err != nil {
			return nil, err
		}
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
	var verify bool
	cmd := &subcmd.Command{
		Use:   "doctor",
		Short: "Show link status, sync health and where the messages are saved",
		Long: `Shows each account's link and sync state and what is wrong, if anything.
With --verify it also runs Signal's own validator (libsignal's, as for a
plaintext export) over each account's main.jsonl.`,
		Args: subcmd.NoArgs,
		RunE: func(*subcmd.Command, []string) error {
			reg, err := loadRegistry(f, false)
			if err != nil {
				return err
			}
			list, err := reg.Filter(f.account)
			if err != nil && !errors.Is(err, sigaccounts.ErrNone) {
				return err
			}
			var seen []lock.Report
			statuses := map[string]sigarchiver.Status{}
			anyLinked := false
			for _, a := range list {
				if st, err := sigarchiver.ReadStatus(reg.Root(a)); err == nil {
					statuses[a.ID] = st
					seen = append(seen, lock.Report{PIDNamespace: st.PIDNamespace, Stopped: st.Stopped, UpdatedAt: st.UpdatedAt})
				}
				anyLinked = anyLinked || isLinked(reg.SessionDir(a))
			}
			running := lock.SyncRunning(f.storeDir, seen)
			info := map[string]any{"dir": f.dir, "store": f.storeDir, "sync_running": running, "libsignal": sig.LibsignalVersion}
			var problems []string
			if len(reg.Accounts) == 0 {
				problems = append(problems, "not linked to Signal yet: run `sigcli auth`, then start the sync")
			}
			rows := []map[string]any{}
			for _, a := range list {
				store, err := openReadOnly(reg, a)
				if err != nil {
					return fmt.Errorf("%s: %w", a.Label(), err)
				}
				linked := isLinked(reg.SessionDir(a))
				chats := store.Chats()
				messages := 0
				for _, c := range chats {
					messages += c.Items
				}
				row := map[string]any{
					"account": a.Folder, "id": a.ID, "key": a.Key, "dir": store.Root(), "file": store.MainPath(),
					"chats": len(chats), "messages": messages, "linked": linked,
				}
				var probs []string
				st, ok := statuses[a.ID]
				if !running && linked && st.Halted == "" && !st.LoggedOut {
					probs = append(probs, "sync is not running, so new messages aren't being saved (`systemctl --user start sigcli-sync`)")
				}
				if !linked && !st.LoggedOut && !anyLinked { // with others linked: logged out on purpose
					probs = append(probs, "not linked: run `sigcli auth`, then start the sync")
				}
				if ok {
					row["connected"] = running && st.Connected
					if !st.LastSaved.IsZero() {
						row["last_saved"] = st.LastSaved.Format(time.RFC3339)
					}
					row["status_updated"] = st.UpdatedAt.Format(time.RFC3339)
					row["pending_media"], row["pending_changes"] = st.PendingMedia, st.PendingFolds
					// How the question of a history transfer stands: awaited,
					// in progress, or how it ended.
					switch {
					case st.History != "" && running:
						row["history"] = st.History
					case st.History != "":
						row["history"] = st.History + " (when the sync runs)"
					case st.HistoryFailed != "":
						row["history"] = "given up: " + st.HistoryFailed
					case st.HistoryDone != "":
						row["history"] = "done: " + st.HistoryDone
					default:
						row["history"] = "none pending"
					}
					row["spooled"], row["retrying"] = st.Spooled, st.Retrying
					if st.HistoryFailed != "" {
						probs = append(probs, st.HistoryFailed)
					}
					if st.Halted != "" { // stays until a connection succeeds
						probs = append(probs, "sync stopped at "+st.HaltedAt.Format(time.RFC3339)+": "+st.Halted)
					}
					if st.LoggedOut {
						probs = append(probs, "Signal dropped this computer from the account's linked devices at "+st.LoggedOutAt.Format(time.RFC3339)+"; run `sigcli auth`")
					}
					if running && linked && !st.LoggedOut && st.Halted == "" {
						if time.Since(st.UpdatedAt) > 2*time.Minute {
							probs = append(probs, "sync is running but hasn't reported for "+time.Since(st.UpdatedAt).Round(time.Second).String()+" (stuck? restart it: systemctl --user restart sigcli-sync)")
						} else if !st.Connected {
							probs = append(probs, "sync is running but not connected to Signal")
						}
					}
				}
				if verify && store.Exists() {
					found, err := sigexport.VerifyFile(store.MainPath())
					if err != nil {
						found = append(found, err.Error())
					}
					row["valid_export"] = len(found) == 0
					for i, p := range found {
						if i == 5 {
							probs = append(probs, fmt.Sprintf("…and %d more from the validator", len(found)-5))
							break
						}
						probs = append(probs, sigexport.MainFile+" is not a valid Signal export: "+p)
					}
				}
				store.Close()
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
				if st == skill.Outdated { // optional: only sigcli's own copy gone stale is a problem
					problems = append(problems, "agent skill "+sp.Label(st)+": run `sigcli skill install`")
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
			for _, k := range []string{"dir", "store", "sync_running", "libsignal", "agent_skill"} {
				if v, ok := info[k]; ok {
					fmt.Fprintf(w, "%s\t%v\n", strings.ToUpper(k), v)
				}
			}
			for i, row := range rows {
				fmt.Fprintf(w, "\nACCOUNT\t%s\n", list[i].Label())
				for _, k := range []string{"file", "linked", "connected", "history", "spooled", "retrying", "last_saved", "status_updated", "chats", "messages", "pending_media", "pending_changes", "valid_export"} {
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
	cmd.Flags().BoolVar(&verify, "verify", false, "also check each main.jsonl with Signal's own validator")
	addAccountFlag(cmd, f, allAccountUsage)
	return cmd
}

// ---- logout ----

func newLogoutCmd(f *rootFlags) *subcmd.Command {
	cmd := &subcmd.Command{
		Use:   "logout",
		Short: "Unlink this computer from the Signal account (the folder is kept)",
		Long: `Removes this computer from the account's linked devices; your phone and
other devices stay as they are. The account's folder is kept, and ` + "`sigcli auth`" + `
with the same account links it again into it. Stop the sync first
(systemctl --user stop sigcli-sync).`,
		Args: subcmd.NoArgs,
		RunE: func(*subcmd.Command, []string) error {
			s, err := openSession(f, one(f.account))
			if errors.Is(err, errUnlinked) {
				fmt.Fprintln(stderr, "Already unlinked.")
				return nil
			}
			if err != nil {
				return err
			}
			defer s.close()
			a := s.accounts[0]
			ctx, cancel := signalContext()
			defer cancel()
			root := s.reg.Root(a.Account)
			if err := a.sig.Logout(ctx); err != nil {
				return err
			}
			// The session is over, and what it knew of itself goes with it.
			if err := sigarchiver.ResetSession(root); err != nil {
				return err
			}
			fmt.Fprintln(stderr, "Unlinked", a.Label()+". Its folder,", root+", is untouched.")
			return nil
		},
	}
	addAccountFlag(cmd, f, "the Signal account to unlink, needed when several are linked")
	return cmd
}
