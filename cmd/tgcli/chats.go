package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/lock"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/skill"
	"github.com/ferdousbhai/messages-for-omarchy/internal/sources"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tg"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgaccounts"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgarchiver"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
	"github.com/spf13/cobra"
)

type chatRow struct {
	Account  string    `json:"account"`
	Name     string    `json:"name"`
	ID       string    `json:"id"`   // "user123", "chat123" or "channel123"
	Kind     string    `json:"kind"` // the export's chat type: personal_chat, private_group, …
	Path     string    `json:"path"`
	Messages int       `json:"messages"`
	Last     time.Time `json:"last"`
	Complete bool      `json:"history_complete"`
	inboxRow
}

// inboxRow is what every tool's `chats --json` says of a chat beside its
// own fields, for an app that lists the chats of all of them. The chat's
// "id" is the row's own: it is what `watch` names the thread.
type inboxRow struct {
	// Unread: it holds messages you haven't read, as Telegram told the
	// sync (see unread.json); muted and archived chats too, which the bar
	// leaves out.
	Unread bool `json:"unread"`
	// Muted: it is unread, and muted or archived, so the bar does not count
	// it.
	Muted bool `json:"muted"`
	// Archived: it is in Telegram's archive.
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

// newest fills a chat's row from its newest message m, when ok says it has
// one.
func (r *inboxRow) newest(m watch.Message, ok bool) {
	if !ok {
		return
	}
	r.LastFrom, r.LastFromMe, r.LastKind, r.LastText = m.From, m.FromMe, m.Kind, m.Text
}

// openReadOnly opens an account's folder for a command that only looks,
// maybe next to the sync that owns the files.
func openReadOnly(reg *tgaccounts.Registry, a tgaccounts.Account) (*tgexport.Store, error) {
	return tgexport.Open(tgexport.Options{Root: reg.Root(a), Location: time.Local, ReadOnly: true})
}

// chatName is what a chat is called: Saved Messages has no name of its own
// in an export.
func chatName(info tgexport.ChatInfo) string {
	if info.Type == tgexport.ChatSavedMessages {
		return "Saved Messages"
	}
	return info.Name
}

func newChatsCmd(f *rootFlags) *cobra.Command {
	var query string
	cmd := &cobra.Command{
		Use:   "chats",
		Short: "List saved chats and where their folders are",
		RunE: func(*cobra.Command, []string) error {
			reg, err := loadRegistry(f, false)
			if err != nil {
				return err
			}
			list, err := reg.Filter(f.account)
			if errors.Is(err, tgaccounts.ErrNone) {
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
				complete := tgarchiver.HistoryComplete(store.Root())
				unread, list := tgarchiver.UnreadSaved(store.Root()), tgarchiver.OpenScreener(store.Root())
				quiet := tgarchiver.QuietSaved(store.Root(), time.Now())
				archived := tgarchiver.ArchivedSaved(store.Root())
				for _, info := range store.Chats() {
					name := chatName(info)
					if query != "" && !strings.Contains(strings.ToLower(name+" "+info.Folder+" "+string(info.Peer)), strings.ToLower(query)) {
						continue
					}
					c, err := store.Chat(info.Peer)
					if err != nil {
						logf("skipping %s: %v", info.Folder, err) // one bad chat mustn't hide the rest
						continue
					}
					r := chatRow{
						Account: a.Folder, Name: name, ID: string(info.Peer), Kind: info.Type, Path: c.Dir(),
						Messages: c.Len(), Complete: complete[info.Peer],
					}
					if _, last, ok := c.Bounds(); ok {
						if m, err := c.Message(last); err == nil {
							r.Last = m.Date
						}
					}
					r.inboxRow = inboxRow{Unread: unread[info.Peer], Muted: quiet[info.Peer], Archived: archived[info.Peer], Screen: list.State(string(info.Peer))}
					r.newest(tgarchiver.LastMessage(store, a.ID, c))
					rows = append(rows, r)
				}
			}
			sources.Listed("tgcli", rows, func(r chatRow) sources.Item {
				return sources.Chat(r.Account, r.ID, r.Name, r.Last, r.LastFrom, r.LastText)
			})
			if f.asJSON {
				return f.mode.Write(stdout, out.Result{Data: rows, Summary: out.Plural(len(rows), "chat"), Breadcrumbs: []out.Crumb{
					{Action: "read", Command: "tgcli messages --chat <id>", Description: "A chat's newest messages"},
					{Action: "search", Command: "tgcli search <words>", Description: "Search every chat's messages"},
				}})
			}
			w := out.NewTable(stdout, "LAST\tMESSAGES\tACCOUNT\tNAME\tID\tFOLDER")
			for _, r := range rows {
				w.Row("%s\t%d\t%s\t%s\t%s\t%s", r.Last.Format("2006-01-02 15:04"), r.Messages, plain(r.Account), plain(r.Name), r.ID, plain(filepath.Base(r.Path)))
			}
			return w.Flush()
		},
	}
	cmd.Flags().StringVar(&query, "query", "", "filter by name, folder or id")
	addAccountFlag(cmd, f, allAccountUsage)
	return cmd
}

// resolveChat finds a saved chat by its id ("user123", or "user:123"), its
// name or its folder. A name several chats have is refused, with the chats
// listed.
func resolveChat(store *tgexport.Store, chat string) (tgexport.PeerID, error) {
	chat = strings.TrimSpace(chat)
	if chat == "" {
		return "", errors.New("a chat is required")
	}
	id := tgexport.PeerID(chat)
	if p, ok := tg.ParsePeerID(chat); ok {
		id = tgarchiver.StorePeer(p)
	}
	if _, ok := store.Info(id); ok {
		return id, nil
	}
	var matches []tgexport.ChatInfo
	for _, c := range store.Chats() {
		if strings.EqualFold(chatName(c), chat) || strings.EqualFold(c.Folder, chat) {
			matches = append(matches, c)
		}
	}
	switch len(matches) {
	case 0:
		return "", out.NotFound(fmt.Errorf("no saved chat %q; use its name, folder or id (see `tgcli chats`)", chat))
	case 1:
		return matches[0].Peer, nil
	}
	var opts []string
	for _, m := range matches {
		opts = append(opts, fmt.Sprintf("%s (%s)", m.Folder, m.Peer))
	}
	return "", fmt.Errorf("%q %w: %s; pass one's id", chat, errSeveral, strings.Join(opts, "; "))
}

// errSeveral is resolveChat's answer for a name several chats have.
var errSeveral = out.Ambiguous(errors.New("matches several chats"))

func newBackfillCmd(f *rootFlags) *cobra.Command {
	r := request{Op: "backfill"}
	cmd := &cobra.Command{
		Use:   "backfill",
		Short: "Page older history of a chat (or --all) now",
		Long: `Pages a chat's older history, 100 messages per request, until Telegram has
nothing older. A running sync does this by itself, one chat after another;
this does one chat (or all that are not complete) right away. How far each
chat got is saved, so it can be stopped and resumed.`,
		RunE: func(*cobra.Command, []string) error {
			if r.Chat == "" && !r.All {
				return fmt.Errorf("pass --chat or --all")
			}
			r.Account = f.account
			res, err := execute(f, r)
			data, _ := json.Marshal(res)
			var results []tgarchiver.BackfillResult
			_ = json.Unmarshal(data, &results)
			if f.asJSON && err == nil {
				return f.mode.Write(stdout, out.Result{Data: res, Summary: "history asked for in " + out.Plural(len(results), "chat")})
			}
			for _, b := range results {
				state := "more available, run again"
				if b.Done {
					state = "complete"
				}
				fmt.Fprintf(stdout, "%s: +%d messages, back to %s (%s)\n", plain(b.Folder), b.Added, b.Oldest.Format("2006-01-02"), state)
			}
			return err
		},
	}
	cmd.Flags().StringVar(&r.Chat, "chat", "", "the chat: its name, folder or id")
	cmd.Flags().BoolVar(&r.All, "all", false, "every chat whose history is not complete yet")
	cmd.Flags().IntVar(&r.Requests, "requests", 1000, "maximum requests per chat (0: no limit)")
	addAccountFlag(cmd, f, oneAccountUsage)
	return cmd
}

func doBackfill(ctx context.Context, a *account, r request) (any, error) {
	if err := a.waitConnected(ctx); err != nil {
		return nil, err
	}
	var peers []tgexport.PeerID
	if r.All {
		if !a.arc.Listed() {
			// Which chats there are, and what each is missing.
			if err := a.arc.Reconcile(ctx); err != nil {
				return nil, err
			}
		}
		peers = a.arc.Incomplete()
	} else {
		peer, err := resolveChat(a.store, r.Chat)
		if err != nil {
			return nil, err
		}
		peers = []tgexport.PeerID{peer}
	}
	results := []tgarchiver.BackfillResult{}
	for _, peer := range peers {
		res, err := a.arc.Backfill(ctx, peer, r.Requests)
		results = append(results, res)
		if err != nil {
			if r.All && ctx.Err() == nil && !errors.Is(err, tg.ErrNotConnected) {
				logf("%s: %v", res.Folder, err) // one chat that can't be read mustn't stop the rest
				continue
			}
			return results, err
		}
		if r.All {
			logf("%s: +%d", res.Folder, res.Added)
		}
	}
	return results, nil
}

func newDoctorCmd(f *rootFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Show link status, sync health and where the chats are saved",
		RunE: func(*cobra.Command, []string) error {
			reg, err := loadRegistry(f, false)
			if err != nil {
				return err
			}
			list, err := reg.Filter(f.account)
			if err != nil && !errors.Is(err, tgaccounts.ErrNone) {
				return err
			}
			type opened struct {
				tgaccounts.Account
				store  *tgexport.Store
				st     tgarchiver.Status
				ok     bool // st was read
				linked bool
			}
			var accs []opened
			var seen []lock.Report
			anyLinked := false
			for _, a := range list {
				store, err := openReadOnly(reg, a)
				if err != nil {
					return fmt.Errorf("%s: %w", a.Label(), err)
				}
				st, err := tgarchiver.ReadStatus(store.Root())
				o := opened{a, store, st, err == nil, isLinked(reg.SessionDir(a))}
				if o.ok {
					seen = append(seen, lock.Report{PIDNamespace: st.PIDNamespace, Stopped: st.Stopped, UpdatedAt: st.UpdatedAt})
				}
				anyLinked = anyLinked || o.linked
				accs = append(accs, o)
			}
			running := lock.SyncRunning(f.storeDir, seen)
			info := map[string]any{
				"dir":          f.dir,
				"store":        f.storeDir,
				"sync_running": running,
			}
			var problems []string
			// Only where the key comes from: the key itself is never shown.
			if key, err := lookupAPIKey(); err == nil {
				info["api_key"] = key.Source
			} else {
				info["api_key"] = "none"
				problems = append(problems, err.Error())
			}
			if len(reg.Accounts) == 0 {
				problems = append(problems, "not linked to Telegram yet: run `tgcli auth`, then start the sync")
			}
			rows := []map[string]any{}
			for _, o := range accs {
				st := o.st
				chats := o.store.Chats()
				done := 0
				for _, complete := range tgarchiver.HistoryComplete(o.store.Root()) {
					if complete {
						done++
					}
				}
				row := map[string]any{
					"account":                o.Folder,
					"id":                     o.ID,
					"key":                    o.Key,
					"dir":                    o.store.Root(),
					"chats":                  len(chats),
					"chats_history_complete": min(done, len(chats)),
					"include_channels":       tgarchiver.LoadSettings(o.store.Root()).IncludeChannels,
					"linked":                 o.linked,
				}
				var probs []string
				if reg.Missing(o.Account) {
					probs = append(probs, missingFolder(o.store.Root()))
				}
				if !running && o.linked && st.Halted == "" && !st.LoggedOut {
					probs = append(probs, "sync is not running, so new messages aren't being saved (`systemctl --user start tgcli-sync`)")
				}
				if !o.linked && !st.LoggedOut && !anyLinked { // with others linked: logged out on purpose
					probs = append(probs, "not linked: run `tgcli auth`, then start the sync")
				}
				if o.ok {
					row["connected"] = running && st.Connected
					if !st.LastSaved.IsZero() {
						row["last_saved"] = st.LastSaved.Format(time.RFC3339)
					}
					row["status_updated"] = st.UpdatedAt.Format(time.RFC3339)
					row["pending_media"] = st.PendingMedia
					if st.Halted != "" { // stays until a connection succeeds
						probs = append(probs, "sync stopped at "+st.HaltedAt.Format(time.RFC3339)+": "+st.Halted)
					}
					if st.LoggedOut {
						probs = append(probs, "this computer's Telegram session ended at "+st.LoggedOutAt.Format(time.RFC3339)+"; run `tgcli auth`")
					}
					probs = append(probs, st.Problems...) // chats that cannot be read
					if running && o.linked && !st.LoggedOut && st.Halted == "" {
						if time.Since(st.UpdatedAt) > 2*time.Minute {
							probs = append(probs, "sync is running but hasn't reported for "+time.Since(st.UpdatedAt).Round(time.Second).String()+" (stuck? restart it: systemctl --user restart tgcli-sync)")
						} else if !st.Connected {
							probs = append(probs, "sync is running but not connected to Telegram")
						}
					}
				}
				row["problems"] = append([]string{}, probs...)
				for _, p := range probs {
					problems = append(problems, o.Folder+": "+p)
				}
				rows = append(rows, row)
			}
			info["accounts"] = rows
			if sp, err := agentSkill.Default(); err == nil {
				st := sp.State()
				info["agent_skill"] = sp.Label(st)
				// Optional: only tgcli's own copy gone stale is a problem.
				if st == skill.Outdated {
					problems = append(problems, "agent skill "+sp.Label(st)+": run `tgcli skill install`")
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
			for _, k := range []string{"dir", "store", "sync_running", "api_key", "agent_skill"} {
				if v, ok := info[k]; ok {
					fmt.Fprintf(w, "%s\t%v\n", strings.ToUpper(k), v)
				}
			}
			for i, row := range rows {
				fmt.Fprintf(w, "\nACCOUNT\t%s\n", plain(accs[i].Label()))
				for _, k := range []string{"dir", "linked", "connected", "last_saved", "status_updated", "chats", "chats_history_complete", "pending_media", "include_channels"} {
					if v, ok := row[k]; ok {
						fmt.Fprintf(w, "  %s\t%s\n", strings.ToUpper(k), plain(fmt.Sprint(v)))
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
				fmt.Fprintln(stdout, "PROBLEM:", plain(redact(p)))
			}
			return nil
		},
	}
	addAccountFlag(cmd, f, allAccountUsage)
	return cmd
}

func newLogoutCmd(f *rootFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "logout",
		Short: "End this computer's Telegram session (the chat folders are kept)",
		Long: `Ends the session of this computer only: it leaves the account's list of
devices, and your phone and other devices stay signed in. The chat folders
are kept, and ` + "`tgcli auth`" + ` with the same account links it again into them.
Stop the sync first (systemctl --user stop tgcli-sync).`,
		RunE: func(*cobra.Command, []string) error {
			s, err := openSession(f, one(f.account), nil)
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
			err = tg.ErrNotAuthed
			if a.tg.IsAuthed() {
				err = a.tg.Logout(ctx)
			}
			switch {
			case errors.Is(err, tg.ErrNotAuthed), errors.Is(err, tg.ErrLoggedOut):
				fmt.Fprintln(stderr, "Already unlinked. Chat folders in", a.store.Root(), "are untouched.")
				return nil
			case err != nil:
				return err
			}
			fmt.Fprintln(stderr, "Unlinked", a.Label()+". Chat folders in", a.store.Root(), "are untouched.")
			return nil
		},
	}
	addAccountFlag(cmd, f, "the Telegram account to unlink, needed when several are linked")
	return cmd
}
