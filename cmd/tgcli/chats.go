package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/lock"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/skill"
	"github.com/ferdousbhai/messages-for-omarchy/internal/sources"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tg"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgaccounts"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgarchiver"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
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
	watch.Listed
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

func appendChatRows(rows []chatRow, a tgaccounts.Account, store *tgexport.Store, unread, quiet, archived map[tgexport.PeerID]bool, query string) []chatRow {
	complete := tgarchiver.HistoryComplete(store.Root())
	list := tgarchiver.OpenScreener(store.Root())
	sums := tgarchiver.LoadSummaries(store, a.ID)
	for _, info := range store.Chats() {
		name := chatName(info)
		if query != "" && !strings.Contains(strings.ToLower(name+" "+info.Folder+" "+string(info.Peer)), strings.ToLower(query)) {
			continue
		}
		sum, dir, err := sums.Get(info)
		if err != nil {
			logf("skipping %s: %v", info.Folder, err) // one bad chat mustn't hide the rest
			continue
		}
		r := chatRow{
			Account: a.Folder, Name: name, ID: string(info.Peer), Kind: info.Type, Path: dir,
			Messages: sum.Messages, Last: sum.LastTime(), Complete: complete[info.Peer],
		}
		r.Listed = watch.Listed{Unread: unread[info.Peer], Muted: quiet[info.Peer], Archived: archived[info.Peer], Screen: list.State(string(info.Peer))}
		r.Newest(sum.LastMessage())
		rows = append(rows, r)
	}
	sums.Save()
	return rows
}

func newChatsCmd(f *rootFlags) *subcmd.Command {
	var query string
	var limit int
	cmd := &subcmd.Command{
		Use:    "chats",
		Hidden: true,
		Short:  "List saved chats and where their folders are",
		Args:   subcmd.NoArgs,
		RunE: func(*subcmd.Command, []string) error {
			if limit < 0 {
				return out.WithHint(out.Usage(errors.New("--limit must be 0 (all) or greater")), "Try: tgcli chats --limit 20 (or --limit 0 for all)")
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
				now := time.Now()
				for _, a := range list {
					store, err := openReadOnly(reg, a)
					if err != nil {
						return fmt.Errorf("%s: %w", a.Label(), err)
					}
					unread, quiet, archived, err := tgarchiver.SavedReadState(store.Root(), now)
					if err != nil {
						return fmt.Errorf("%s: %w", a.Label(), err)
					}
					rows = appendChatRows(rows, a, store, unread, quiet, archived, query)
				}
			}
			total := len(rows)
			more := false
			if limit > 0 && len(rows) > limit {
				slices.SortStableFunc(rows, func(a, b chatRow) int { return b.Last.Compare(a.Last) })
				rows = rows[:limit]
				more = true
			}
			sources.Listed("tgcli", rows, func(r chatRow) sources.Item {
				return sources.Chat(r.Account, r.ID, r.Name, r.Last, r.LastFrom, r.LastText)
			})
			if f.asJSON {
				summary := out.Plural(len(rows), "chat")
				var meta map[string]any
				crumbs := []out.Crumb{
					{Action: "read", Command: "tgcli messages --chat <id>", Description: "A chat's newest messages"},
				}
				if more {
					summary = fmt.Sprintf("showing %d of %d chats", len(rows), total)
					meta = map[string]any{"total": total, "more": true, "limit": limit}
					crumbs = append(crumbs, out.Crumb{Action: "all", Command: "tgcli chats --limit 0", Description: "List all saved chats (or filter with --query)"})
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
			w := out.NewTable(stdout, "LAST\tMESSAGES\tACCOUNT\tNAME\tID\tFOLDER")
			for _, r := range rows {
				w.Row("%s\t%d\t%s\t%s\t%s\t%s", r.Last.Format("2006-01-02 15:04"), r.Messages, plain(r.Account), plain(r.Name), r.ID, plain(filepath.Base(r.Path)))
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
	cmd.Flags().StringVar(&query, "query", "", "filter by name, folder or id")
	cmd.Flags().IntVar(&limit, "limit", 50, "how many chats at most (0: all)")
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
		return "", out.WithHint(out.NotFound(fmt.Errorf("no saved chat %q; use its name, folder or id (see `tgcli chats`)", chat)), "Try: tgcli chats")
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
var errSeveral = out.WithHint(out.Ambiguous(errors.New("matches several chats")), "pass the chat's id (Try: tgcli chats --json)")

func newBackfillCmd(f *rootFlags) *subcmd.Command {
	r := request{Op: "backfill"}
	cmd := &subcmd.Command{
		Use:   "backfill",
		Short: "Page older history of a chat (or --all) now",
		Long: `Pages a chat's older history, 100 messages per request, until Telegram has
nothing older. A running sync does this by itself, one chat after another;
this does one chat (or all that are not complete) right away. How far each
chat got is saved, so it can be stopped and resumed.`,
		Args: subcmd.NoArgs,
		RunE: func(*subcmd.Command, []string) error {
			if r.Chat == "" && !r.All {
				return out.WithHint(out.Usage(errors.New("pass --chat or --all")), "Try: tgcli backfill --chat \"<name>\" (or tgcli backfill --all)")
			}
			r.Account = f.account
			res, err := execute(f, r)
			data, _ := json.Marshal(res)
			var results []tgarchiver.BackfillResult
			_ = json.Unmarshal(data, &results)
			if f.asJSON {
				// What a program reads is JSON or nothing: the chats done
				// before a failure are lines for people.
				if err != nil {
					return err
				}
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

func newDoctorCmd(f *rootFlags) *subcmd.Command {
	cmd := &subcmd.Command{
		Use:   "doctor",
		Short: "Show link status, sync health and where the chats are saved",
		Args:  subcmd.NoArgs,
		RunE: func(*subcmd.Command, []string) error {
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
					"linked":                 o.linked,
				}
				var probs []string
				if settings, err := tgarchiver.LoadSettings(o.store.Root()); err == nil {
					row["include_channels"] = settings.IncludeChannels
				} else {
					probs = append(probs, err.Error())
				}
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
				for i := range probs {
					probs[i] = out.Native(probs[i])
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

func newLogoutCmd(f *rootFlags) *subcmd.Command {
	cmd := &subcmd.Command{
		Use:   "logout",
		Short: "End this computer's Telegram session (the chat folders are kept)",
		Long: `Ends the session of this computer only: it leaves the account's list of
devices, and your phone and other devices stay signed in. The chat folders
are kept, and ` + "`tgcli auth`" + ` with the same account links it again into them.
Stop the sync first (systemctl --user stop tgcli-sync).`,
		Args: subcmd.NoArgs,
		RunE: func(*subcmd.Command, []string) error {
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
