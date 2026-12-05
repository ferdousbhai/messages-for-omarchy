package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/ferdousbhai/messages-for-omarchy/internal/bar"
	"github.com/ferdousbhai/messages-for-omarchy/internal/delegate"
	"github.com/ferdousbhai/messages-for-omarchy/internal/draft"
	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
	"github.com/ferdousbhai/messages-for-omarchy/internal/lock"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/qr"
	"github.com/ferdousbhai/messages-for-omarchy/internal/skill"
	"github.com/ferdousbhai/messages-for-omarchy/internal/sources"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/backuppb"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sig"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigaccounts"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigarchiver"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigexport"
)

// ---- auth ----

func newAuthCmd(f *rootFlags) *cobra.Command {
	var idle time.Duration
	cmd := &cobra.Command{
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
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			ctx, cancel := signalContext()
			defer cancel()
			return runAuth(ctx, f, idle)
		},
	}
	cmd.Flags().DurationVar(&idle, "idle-exit", time.Minute, "finish after this long with nothing new saved")
	return cmd
}

var errAuthBusy = errors.New("a sigcli sync is running; stop it (systemctl --user stop sigcli-sync), run `sigcli auth`, then start it again (systemctl --user start sigcli-sync) to serve the new account too")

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
		err := fmt.Errorf("%w as %s, so this extra link is removed; if you removed this computer under Signal → Settings → Linked devices, run `sigcli logout --account %s` first, then `sigcli auth` again", errAlreadyLinked, a.Label(), a.Key)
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

func newSyncCmd(f *rootFlags) *cobra.Command {
	var follow bool
	var idle time.Duration
	cmd := &cobra.Command{
		Use:   "sync",
		Short: "Save new messages of every linked account (keep running with --follow)",
		Long: `Saves what Signal delivers to this device: new messages, edits, deletions,
reactions, attachments, and what was read on your other devices. Without
--follow it stops once nothing new has come for a while; with it, it runs
until stopped (normally as the sigcli-sync systemd user service). Signal
holds messages for a linked device only while that device connects now and
then, so the service is what keeps the folder complete.`,
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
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
	path := bar.Path("signal")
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
		if a.arc == nil {
			line = append(line, bar.Account{Name: a.Folder, State: "unlinked"})
			continue
		}
		waiting := a.arc.WaitingChats()
		unread, chats := a.arc.UnreadBoth()
		line = append(line, bar.Account{
			Name: a.Folder, State: a.arc.Standing(), Unread: unread, Chats: barChats(chats, a.arc, &a.said),
			Waiting: len(waiting), Screener: barChats(waiting, nil, nil),
		})
	}
	return line
}

// barChats is chats as the bar's line names them: with arc, each also says
// what its newest message does, which is for the unread ones.
func barChats(chats []sigarchiver.Named, arc *sigarchiver.Archiver, said *bar.Newest) []bar.Chat {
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
		fmt.Fprintf(stdout, "Account: %v\nFile: %v\nChats: %v\nMessages: %v\nNew messages: %v\nAttachments still pending: %v\n",
			d["account"], d["file"], d["chats"], d["messages"], d["new_messages"], d["pending_media"])
	}
	return nil
}

// ---- chats ----

type chatRow struct {
	Account   string    `json:"account"`
	Name      string    `json:"name"`
	ID        string    `json:"id"`           // the chat's id in main.jsonl: chatItem.chatId
	Recipient string    `json:"recipient_id"` // its recipient's id in main.jsonl
	Kind      string    `json:"kind"`         // contact | group | self | …
	Path      string    `json:"path"`         // the account's main.jsonl, which holds every chat
	Messages  int       `json:"messages"`
	Last      time.Time `json:"last"`
	inboxRow
}

// inboxRow is what every tool's `chats --json` says of a chat beside its
// own fields, for an app that lists the chats of all of them. (The chat's
// id, which `watch` names its thread by, is the row's own.)
type inboxRow struct {
	// Unread: it holds messages you haven't read on any device, as far as
	// the sync saw (or is marked unread); muted and archived chats too,
	// which the bar leaves out.
	Unread bool `json:"unread"`
	// Muted: it is unread, and muted or archived, so the bar does not count
	// it.
	Muted bool `json:"muted"`
	// Archived: it is in the archive on the phone.
	Archived bool `json:"archived"`
	// Screen is how the Screener has it: in, waiting or out.
	Screen string `json:"screen"`
	// The newest message: who wrote it, and its text ("" for a file
	// without a caption, whose kind is then "media").
	LastFrom   string `json:"last_from"`
	LastFromMe bool   `json:"last_from_me"`
	LastKind   string `json:"last_kind"`
	LastText   string `json:"last_text"`
}

// inbox fills the rows of one account's chats with what an app listing them
// shows: read from the folder alone, beside a running sync or without one.
func inbox(store *sigexport.Store, rows []chatRow) error {
	last, err := sigarchiver.LastMessages(store)
	if err != nil {
		return err
	}
	unread, list := sigarchiver.UnreadSaved(store), sigarchiver.OpenScreener(store.Root())
	quiet := sigarchiver.QuietChats(store, time.Now())
	archived := map[uint64]bool{}
	for _, st := range store.Chats() {
		archived[st.Chat.Id] = st.Chat.Archived
	}
	for i := range rows {
		id, _ := strconv.ParseUint(rows[i].ID, 10, 64)
		r := inboxRow{Unread: unread[id], Muted: unread[id] && quiet[id], Archived: archived[id], Screen: list.State(rows[i].ID)}
		if m, ok := last[id]; ok {
			r.LastFrom, r.LastFromMe, r.LastKind, r.LastText = m.From, m.FromMe, m.Kind, m.Text
		}
		rows[i].inboxRow = r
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
		row := chatRow{
			Account: account, Name: sigarchiver.Name(r), ID: strconv.FormatUint(c.Chat.Id, 10),
			Recipient: strconv.FormatUint(c.Chat.RecipientId, 10), Kind: sigarchiver.Kind(r), Path: store.MainPath(), Messages: c.Items,
		}
		if c.Last > 0 {
			row.Last = time.UnixMilli(int64(c.Last))
		}
		rows = append(rows, row)
	}
	return rows
}

func newChatsCmd(f *rootFlags) *cobra.Command {
	var query string
	cmd := &cobra.Command{
		Use:   "chats",
		Short: "List saved chats with their ids",
		Long: `Lists the chats in each account's main.jsonl. A chat's id is what its
messages carry as chatItem.chatId:

  jq -c 'select(.chatItem.chatId == "<id>")' ~/Signal/<account>/main.jsonl`,
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			reg, err := loadRegistry(f, false)
			if err != nil {
				return err
			}
			list, err := reg.Filter(f.account)
			if errors.Is(err, sigaccounts.ErrNone) {
				list, err = nil, nil // nothing saved yet: an empty list
			}
			if err != nil {
				return err
			}
			rows := []chatRow{}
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
			sources.Listed("sigcli", rows, func(r chatRow) sources.Item {
				return sources.Chat(r.Account, r.ID, r.Name, r.Last, r.LastFrom, r.LastText)
			})
			if f.asJSON {
				return f.mode.Write(stdout, out.Result{Data: rows, Summary: out.Plural(len(rows), "chat"), Breadcrumbs: []out.Crumb{
					{Action: "read", Command: "sigcli messages --chat <id>", Description: "A chat's newest messages"},
					{Action: "search", Command: "sigcli search <words>", Description: "Search every chat's messages"},
				}})
			}
			w := out.NewTable(stdout, "LAST\tMESSAGES\tACCOUNT\tID\tKIND\tNAME")
			for _, r := range rows {
				last := ""
				if !r.Last.IsZero() {
					last = r.Last.Format("2006-01-02 15:04")
				}
				w.Row("%s\t%d\t%s\t%s\t%s\t%s", last, r.Messages, r.Account, r.ID, r.Kind, out.SanitizeHuman(r.Name))
			}
			return w.Flush()
		},
	}
	cmd.Flags().StringVar(&query, "query", "", "filter by name or id")
	addAccountFlag(cmd, f, allAccountUsage)
	return cmd
}

// ---- send ----

func newSendCmd(f *rootFlags) *cobra.Command {
	cmd := &cobra.Command{Use: "send", Short: "Send a message; it is saved like any other, unless the chat has disappearing messages on"}
	addAccountFlag(cmd, f, "the Signal account to send from, needed when several are linked")
	const toUsage = "a chat id from sigcli chats, the name of a person or group (case does not matter), or the phone number (+14155551212) of someone the account knows"

	var to, message string
	text := &cobra.Command{
		Use:   "text",
		Short: "Send a text message",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			res, err := execute(f, request{Op: "send", Account: f.account, To: to, Text: message})
			return printSent(f, res, err)
		},
	}
	text.Flags().StringVar(&to, "to", "", toUsage)
	text.Flags().StringVar(&message, "message", "", "message text")
	_ = text.MarkFlagRequired("to")
	_ = text.MarkFlagRequired("message")

	var fileTo, path, caption string
	file := &cobra.Command{
		Use:   "file",
		Short: "Send a photo or any other file",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			abs, err := filepath.Abs(path)
			if err != nil {
				return err
			}
			res, err := execute(f, request{Op: "send", Account: f.account, To: fileTo, File: abs, Text: caption})
			return printSent(f, res, err)
		},
	}
	file.Flags().StringVar(&fileTo, "to", "", toUsage)
	file.Flags().StringVar(&path, "file", "", "file to send")
	file.Flags().StringVar(&caption, "caption", "", "caption")
	_ = file.MarkFlagRequired("to")
	_ = file.MarkFlagRequired("file")

	cmd.AddCommand(text, file)
	return cmd
}

func printSent(f *rootFlags, res any, err error) error {
	if err != nil {
		return err
	}
	m, isMap := res.(map[string]any)
	if f.asJSON || !isMap {
		summary := "sent"
		if isMap {
			summary = fmt.Sprintf("sent %v to %v", m["id"], m["chat"])
		}
		return f.mode.Write(stdout, out.Result{Data: res, Summary: summary})
	}
	fmt.Fprintf(stdout, "Sent %v to %s\n", m["id"], out.SanitizeHuman(fmt.Sprint(m["chat"])))
	return nil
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
	msg := sig.Outgoing{Text: r.Text, File: r.File}
	if !to.IsGroup() {
		// Every message repeats its chat's disappearing-message timer; one
		// sent without it stays for good on the other side and can turn
		// the timer off for both. So nothing is sent on a guess. (A
		// group's timer is asked of Signal's servers as the message goes.)
		var known bool
		if msg.ExpireTimer, msg.ExpireTimerVersion, known = a.arc.ChatTimer(to); !known {
			return nil, fmt.Errorf("not sent: sigcli has not yet seen whether the chat with %s has disappearing messages on, and a message sent without the chat's timer would not disappear for them and could turn the timer off for both of you. It becomes known with the next message in that chat (from either side, from any of your devices), or by linking with \"Transfer message history\"", out.SanitizeHuman(label))
		}
	}
	sent, err := a.sig.Send(ctx, to, msg)
	if err != nil {
		return nil, err
	}
	msg.ExpireTimer = sent.ExpireTimer // what it went out with
	res := map[string]any{"id": fmt.Sprintf("%d-%d", sent.Timestamp, a.store.SelfID()), "chat": label, "at": sent.Timestamp}
	if err := recordSent(a, to, msg, sent); err != nil {
		// Marked: a draft that went out is not one to send again.
		return nil, draft.Sent(fmt.Errorf("sent at %d, but not saved: %w", sent.Timestamp, err))
	}
	if msg.ExpireTimer > 0 {
		res["note"] = "the chat has disappearing messages on: sent with its timer, and not stored"
	}
	for _, c := range a.store.Chats() {
		if rec, ok := a.store.Recipient(c.Chat.RecipientId); ok {
			if t, ok := sigarchiver.Target(rec, to.ACI); ok && t.ACI == to.ACI && t.GroupID == to.GroupID {
				res["thread"] = strconv.FormatUint(c.Chat.Id, 10)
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

// resolveRecipient finds who --to names: a chat id, a name (ignoring case), a phone
// number, or an ACI. A name several have is refused, with them listed.
func resolveRecipient(ctx context.Context, a *account, to string) (sig.Chat, string, error) {
	to = strings.TrimSpace(to)
	if to == "" {
		return sig.Chat{}, "", errors.New("recipient is required")
	}
	self, _ := a.sig.Self()
	target := func(r *backuppb.Recipient) (sig.Chat, string, error) {
		chat, ok := sigarchiver.Target(r, strings.ToLower(self.ACI))
		if !ok {
			return sig.Chat{}, "", fmt.Errorf("%q (%s) is not something a message can be sent to", sigarchiver.Name(r), sigarchiver.Kind(r))
		}
		return chat, sigarchiver.Name(r), nil
	}
	if id, err := strconv.ParseUint(to, 10, 64); err == nil {
		if c, ok := a.store.Chat(id); ok {
			r, _ := a.store.Recipient(c.RecipientId)
			return target(r)
		}
	}
	if u, err := uuid.Parse(to); err == nil {
		return sig.Chat{ACI: u.String()}, u.String(), nil
	}
	number := uint64(0)
	if strings.HasPrefix(to, "+") && strings.Trim(to, "+0123456789 -()") == "" {
		number, _ = strconv.ParseUint(sigaccounts.Key("", to)[1:], 10, 64)
	}
	var matches []*backuppb.Recipient
	for _, r := range a.store.Recipients() {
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
		return target(matches[0])
	case len(matches) > 1:
		var opts []string
		for _, m := range matches {
			opt := fmt.Sprintf("%s (%s", out.SanitizeHuman(sigarchiver.Name(m)), sigarchiver.Kind(m))
			if c, ok := a.store.ChatOf(m.Id); ok {
				opt += fmt.Sprintf(", chat id %d", c.Id)
			}
			opts = append(opts, opt+")")
		}
		return sig.Chat{}, "", out.Ambiguous(fmt.Errorf("%q matches several: %s; pass a chat id from `sigcli chats` to --to", out.SanitizeHuman(to), strings.Join(opts, "; ")))
	case number != 0:
		if p, ok := a.sig.FindNumber(ctx, sigaccounts.Key("", to)); ok {
			return sig.Chat{ACI: strings.ToLower(p.ACI)}, sigaccounts.Key("", to), nil
		}
		return sig.Chat{}, "", fmt.Errorf("the account does not know anyone with the number %s (sigcli does not look numbers up with Signal); message them once from the phone, or pass a chat id", to)
	}
	return sig.Chat{}, "", fmt.Errorf("no chat %q; use a chat id from `sigcli chats`, the name (case does not matter), or a phone number", to)
}

// ---- watch ----

func newWatchCmd(f *rootFlags) *cobra.Command {
	var since int64
	var chat string
	var mine bool
	cmd := &cobra.Command{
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
unless --account. Your own messages are left out unless --include-mine. It
opens no Signal connection of its own and exits non-zero when no sync is
running or the sync stops.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c := watch.Client{
				Tool: "sigcli", Source: "signal", NoSync: errNoSync, Logf: logf,
				Request:     request{Op: "watch", Account: f.account, Since: since},
				IncludeMine: mine,
			}
			if chat != "" {
				id, err := resolveWatchedChat(f, chat)
				if err != nil {
					return err
				}
				c.Thread = id
			}
			ctx, cancel := signalContext()
			defer cancel()
			return c.Follow(ctx, f.storeDir, cmd.OutOrStdout())
		},
	}
	cmd.Flags().Int64Var(&since, "since", 0, "first print saved messages sent since this time (unix ms), to catch up")
	cmd.Flags().StringVar(&chat, "chat", "", "only this chat (its id or its name, in any case)")
	cmd.Flags().BoolVar(&mine, "include-mine", false, "also print messages you sent")
	addAccountFlag(cmd, f, allAccountUsage)
	return cmd
}

var errNoSync = out.NoSync(errors.New("no `sigcli sync --follow` is running to watch (start it: systemctl --user start sigcli-sync)"), "systemctl --user start sigcli-sync")

// resolveWatchedChat finds the chat in the watched accounts' files: the
// first that has it.
func resolveWatchedChat(f *rootFlags, chat string) (string, error) {
	reg, err := loadRegistry(f, false)
	if err != nil {
		return "", err
	}
	list, err := reg.Filter(f.account)
	if err != nil {
		return "", err
	}
	for _, a := range list {
		store, err := openReadOnly(reg, a)
		if err != nil {
			return "", err
		}
		rows := chatRows(store, a.Folder)
		store.Close()
		for _, r := range rows {
			if r.ID == chat || strings.EqualFold(r.Name, chat) {
				return r.ID, nil
			}
		}
	}
	return "", out.NotFound(fmt.Errorf("no saved chat %q; use its id or its name, in any case (see `sigcli chats`)", chat))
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
		return nil, errors.New("no linked account to watch")
	}
	return src, nil
}

// ---- IPC ----

// request is a unit of work a command can run itself or hand to a running
// `sigcli sync --follow`, which owns the Signal connections.
type request struct {
	Op      string `json:"op"`                // send | read | block | watch
	Account string `json:"account,omitempty"` // --account; "" with one account (all, for watch)
	Chat    string `json:"chat,omitempty"`    // read, block: the chat's id or name (ignoring case)
	To      string `json:"to,omitempty"`
	Text    string `json:"text,omitempty"`
	File    string `json:"file,omitempty"`
	Since   int64  `json:"since,omitempty"` // watch: unix ms to catch up from
}

type response struct {
	Result any    `json:"result,omitempty"`
	Error  string `json:"error,omitempty"`
	// Draft is what a send's failure means for the draft that was sent
	// (draft.Mark): "sent", where it must not be put back.
	Draft string `json:"draft,omitempty"`
}

func (r request) run(ctx context.Context, s *session) (any, error) {
	switch r.Op {
	case "send", "read", "block":
	default:
		return nil, fmt.Errorf("unknown op %q", r.Op)
	}
	a, err := s.account(r.Account)
	if err != nil {
		return nil, err
	}
	switch r.Op {
	case "read":
		return doMarkRead(ctx, a, r)
	case "block":
		return doBlock(ctx, a, r)
	}
	return doSend(ctx, a, r)
}

// newerOps is the requests a sync from before 0.30.0 does not know, by the
// command that makes each.
var newerOps = map[string]string{"read": "mark-read", "block": "screener block"}

// execute runs r in this process under the store lock, or in the running
// sync if it holds the store, so the two never write at once.
func execute(f *rootFlags, r request) (any, error) {
	ctx, cancel := signalContext()
	defer cancel()
	s, err := openSession(f, one(r.Account))
	if errors.Is(err, errBusy) {
		return forward(ctx, f, r)
	}
	if err != nil {
		return nil, err
	}
	defer s.close()
	a := s.accounts[0]
	if a.arc == nil {
		return nil, fmt.Errorf("%s: %w", a.Label(), errUnlinked)
	}
	// Connected for this one request. What arrives meanwhile is saved
	// like in a sync: Signal hands a message over only once.
	a.start(ctx)
	if err := a.waitConnected(ctx); err != nil {
		return nil, err
	}
	// What was read on the phone while this computer was off is among what
	// Signal held: it is saved first, so that nobody is told twice. (A
	// running sync has it already.)
	if r.Op == "read" {
		if err := a.waitCaughtUp(ctx, markReadCatchUp); err != nil {
			return nil, err
		}
	}
	return r.run(ctx, s)
}

func forward(ctx context.Context, f *rootFlags, r request) (any, error) {
	conn, err := delegate.Dial(ctx, f.storeDir)
	if err != nil {
		return nil, fmt.Errorf("another sigcli is running and is not accepting requests (only `sigcli sync --follow` does): %v", err)
	}
	defer conn.Close()
	var resp response
	if err := delegate.Call(ctx, conn, r, &resp); err != nil {
		return nil, err
	}
	if resp.Error != "" {
		// A sync started by an older sigcli is still the one running.
		if cmd, ok := newerOps[r.Op]; ok && strings.HasPrefix(resp.Error, "unknown op") {
			return nil, fmt.Errorf("the running sync is an older sigcli without %s; update the sigcli it runs, then systemctl --user restart sigcli-sync", cmd)
		}
		return nil, draft.Marked(resp.Draft, errors.New(resp.Error))
	}
	return resp.Result, nil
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
	res, err := r.run(ctx, s)
	resp := response{Result: res}
	if err != nil {
		resp.Error, resp.Draft = err.Error(), draft.Mark(err)
	}
	_ = json.NewEncoder(conn).Encode(resp)
}

// ---- doctor ----

func newDoctorCmd(f *rootFlags) *cobra.Command {
	var verify bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Show link status, sync health and where the messages are saved",
		Long: `Shows each account's link and sync state and what is wrong, if anything.
With --verify it also runs Signal's own validator (libsignal's, as for a
plaintext export) over each account's main.jsonl.`,
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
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

func newLogoutCmd(f *rootFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "logout",
		Short: "Unlink this computer from the Signal account (the folder is kept)",
		Long: `Removes this computer from the account's linked devices; your phone and
other devices stay as they are. The account's folder is kept, and ` + "`sigcli auth`" + `
with the same account links it again into it. Stop the sync first
(systemctl --user stop sigcli-sync).`,
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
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
