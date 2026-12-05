package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/accounts"
	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/internal/archiver"
	"github.com/ferdousbhai/messages-for-omarchy/internal/lock"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/skill"
	"github.com/ferdousbhai/messages-for-omarchy/internal/sources"
	"github.com/ferdousbhai/messages-for-omarchy/internal/wa"
	watchpkg "github.com/ferdousbhai/messages-for-omarchy/internal/watch"
	"github.com/spf13/cobra"
)

type chatRow struct {
	Account  string    `json:"account"`
	Name     string    `json:"name"`
	JID      string    `json:"jid"`
	Kind     string    `json:"kind"`
	Path     string    `json:"path"`
	Messages int       `json:"messages"`
	Last     time.Time `json:"last"`
	Complete bool      `json:"history_complete"`
	inboxRow
}

// inboxRow is what every tool's `chats --json` says of a chat beside its
// own fields, for an app that lists the chats of all of them.
type inboxRow struct {
	ID string `json:"id"` // the chat, as `watch` names its thread
	// Unread: it holds messages you haven't read, as far as the sync saw
	// (see `watch`); muted chats too, which the bar leaves out.
	Unread bool `json:"unread"`
	// Muted: it is unread, and muted or archived on the phone, so the bar
	// does not count it.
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

// newest fills the chat's row with its newest message (not an empty line),
// when it has one.
func (r *inboxRow) newest(m watchpkg.Message, ok bool) {
	if !ok {
		return
	}
	r.LastFrom, r.LastFromMe, r.LastKind, r.LastText = m.From, m.FromMe, m.Kind, m.Text
}

func newChatsCmd(f *rootFlags) *cobra.Command {
	var query string
	cmd := &cobra.Command{
		Use:   "chats",
		Short: "List saved chats and where their folders are",
		RunE: func(cmd *cobra.Command, _ []string) error {
			reg, err := readRegistry(f)
			if err != nil {
				return err
			}
			list, err := reg.Filter(f.account)
			if errors.Is(err, accounts.ErrNone) {
				list, err = nil, nil // nothing archived yet: an empty list
			}
			if err != nil {
				return err
			}
			rows := []chatRow{}
			for _, a := range list {
				ar, err := f.openArchive(reg, a, true)
				if err != nil {
					return fmt.Errorf("%s: %w", a.Label(), err)
				}
				unread, quiet, list := archiver.UnreadSaved(ar.Root()), archiver.QuietSaved(ar.Root()), archiver.OpenScreener(ar.Root())
				archived := archiver.ArchivedSaved(ar.Root())
				for _, info := range ar.Chats() {
					if query != "" && !strings.Contains(strings.ToLower(info.Name+" "+info.Folder+" "+info.JID), strings.ToLower(query)) {
						continue
					}
					c, err := ar.Chat(info.JID)
					if err != nil {
						logf("skipping %s: %v", info.Folder, err) // one bad chat mustn't hide the rest
						continue
					}
					r := chatRow{Account: a.Folder, Name: info.Name, JID: info.JID, Kind: info.Kind, Path: c.Dir(), Messages: c.Len(), Complete: info.BackfillDone}
					if all := c.Rows(); len(all) > 0 {
						r.Last = time.Unix(all[len(all)-1].TS, 0)
					}
					r.inboxRow = inboxRow{ID: info.JID, Unread: unread[info.JID], Muted: unread[info.JID] && quiet[info.JID], Archived: archived[info.JID], Screen: list.State(info.JID)}
					r.newest(archiver.LastMessage(c))
					rows = append(rows, r)
				}
			}
			sources.Listed("wacli", rows, func(r chatRow) sources.Item {
				return sources.Chat(r.Account, r.ID, r.Name, r.Last, r.LastFrom, r.LastText)
			})
			if f.asJSON {
				return f.mode.Write(os.Stdout, out.Result{Data: rows, Summary: out.Plural(len(rows), "chat"), Breadcrumbs: []out.Crumb{
					{Action: "read", Command: "wacli messages --chat <id>", Description: "A chat's newest messages"},
					{Action: "search", Command: "wacli search <words>", Description: "Search every chat's messages"},
				}})
			}
			w := out.NewTable(os.Stdout, "LAST\tMESSAGES\tACCOUNT\tNAME\tJID\tFOLDER")
			for _, r := range rows {
				w.Row("%s\t%d\t%s\t%s\t%s\t%s", r.Last.Format("2006-01-02 15:04"), r.Messages, r.Account, r.Name, r.JID, filepath.Base(r.Path))
			}
			return w.Flush()
		},
	}
	cmd.PersistentFlags().StringVar(&query, "query", "", "filter by name, folder or JID")
	addAccountFlag(cmd, f, allAccountUsage)
	// Accept the old `wacli chats list` spelling.
	cmd.AddCommand(&cobra.Command{Use: "list", Hidden: true, RunE: cmd.RunE})
	return cmd
}

func newBackfillCmd(f *rootFlags) *cobra.Command {
	r := request{Op: "backfill"}
	cmd := &cobra.Command{
		Use:   "backfill",
		Short: "Ask the phone for older history of a chat (or --all)",
		Long: `Walks back through a chat's history from its newest message, 50 messages per
request, until the phone has nothing older. Gaps in the middle of a chat are
filled too. Progress is saved, so it can be stopped and resumed. The phone must
be online.`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if r.Chat == "" && !r.All {
				return fmt.Errorf("pass --chat or --all")
			}
			r.Account = f.account
			res, err := execute(f, r)
			if err != nil {
				return err
			}
			data, _ := json.Marshal(res)
			var results []archiver.BackfillResult
			_ = json.Unmarshal(data, &results)
			if f.asJSON {
				return f.mode.Write(os.Stdout, out.Result{Data: res, Summary: "history asked for in " + out.Plural(len(results), "chat")})
			}
			for _, b := range results {
				state := "more available, run again"
				if b.Done {
					state = "complete"
				}
				fmt.Printf("%s: +%d messages, back to %s (%s)\n", b.Folder, b.Added, b.Oldest.Format("2006-01-02"), state)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&r.Chat, "chat", "", "chat JID, phone number or name")
	cmd.Flags().BoolVar(&r.All, "all", false, "every chat whose history is not complete yet")
	cmd.Flags().IntVar(&r.Count, "count", 50, "messages per request")
	cmd.Flags().IntVar(&r.Requests, "requests", 1000, "maximum requests per chat")
	cmd.Flags().DurationVar(&r.Wait, "wait", time.Minute, "how long to wait for each answer from the phone")
	addAccountFlag(cmd, f, oneAccountUsage)
	return cmd
}

func doBackfill(ctx context.Context, s *account, r request) (any, error) {
	var jids []string
	if r.All {
		for _, c := range s.ar.Chats() {
			if !c.BackfillDone {
				jids = append(jids, c.JID)
			}
		}
	} else {
		jid, err := resolveChat(s.ar, r.Chat, s.lidOf(ctx))
		if err != nil {
			return nil, err
		}
		jids = []string{jid.String()}
	}
	var results []archiver.BackfillResult
	unanswered, answered := 0, false
	for _, jid := range jids {
		if err := s.waitLoggedIn(ctx); err != nil { // rides out a short reconnect
			return results, err
		}
		res, err := s.arc.Backfill(ctx, jid, r.Count, r.Requests, r.Wait)
		if left := r.Requests - (res.Requests - 1); errors.Is(err, wa.ErrNotConnected) && left > 0 && s.waitLoggedIn(ctx) == nil {
			// Dropped mid-chat and back: carry on from its saved cursor.
			more, merr := s.arc.Backfill(ctx, jid, r.Count, left, r.Wait)
			more.Added, more.Requests = more.Added+res.Added, more.Requests+res.Requests-1 // that one wasn't sent
			res, err = more, merr
		}
		results = append(results, res)
		switch {
		case err == nil || res.Requests > 1: // some page came back
			answered = true
		case errors.Is(err, archiver.ErrNoAnswer):
			unanswered++
		}
		if err != nil {
			// The first three chats silent: the phone is offline, not the
			// chats. Without a connection nothing can be asked.
			offline := unanswered >= 3 && !answered || errors.Is(err, wa.ErrNotConnected)
			if r.All && ctx.Err() == nil && !offline {
				logf("%s: %v", res.Folder, err)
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

func newRefetchCmd(f *rootFlags) *cobra.Command {
	r := request{Op: "refetch"}
	cmd := &cobra.Command{
		Use:   "refetch",
		Short: "Ask the phone again for messages saved as empty lines",
		Long: `Finds lines with nothing after the sender's name (in one chat, or all) and
asks your phone for the history around them again. The phone sends it to wacli
only; nothing goes to the chat. Lines wacli can show are filled in, and each
message's type is reported and remembered, so a line is asked about once
(--again asks about all of them). Album headers are empty lines in iPhone
exports too, so they stay empty.

A running sync does this by itself, a few requests at a time, whenever
WhatsApp is in use on the phone: it answers only while open.`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			r.Account = f.account
			res, err := execute(f, r)
			if err != nil {
				return err
			}
			data, _ := json.Marshal(res)
			var rr refetchReply
			_ = json.Unmarshal(data, &rr)
			if f.asJSON {
				return f.mode.Write(os.Stdout, out.Result{Data: res, Summary: fmt.Sprintf("%s checked, %d left to check", out.Plural(len(rr.Items), "empty line"), rr.Left)})
			}
			kinds := map[string]int{}
			filled := 0
			for _, it := range rr.Items {
				kind := it.Kind
				if kind == "" {
					kind = "no answer"
				}
				kinds[kind]++
				if it.Filled {
					filled++
					kind += " (filled in)"
				}
				if it.Kind != "album" {
					fmt.Printf("%s  %s  %s: %s\n", it.Time.Format("2006-01-02 15:04"), it.Folder, it.ID, kind)
				}
			}
			fmt.Printf("%d empty lines checked, %d filled in, %d left to check.", len(rr.Items), filled, rr.Left)
			for _, k := range slices.Sorted(maps.Keys(kinds)) {
				fmt.Printf(" %s: %d.", k, kinds[k])
			}
			fmt.Println()
			if rr.Stopped != "" {
				fmt.Fprintln(os.Stderr, "Stopped: "+rr.Stopped)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&r.Chat, "chat", "", "chat JID, phone number or name (default: all chats)")
	cmd.Flags().BoolVar(&r.Again, "again", false, "ask about lines already checked too")
	cmd.Flags().IntVar(&r.Count, "count", 50, "messages per request")
	cmd.Flags().DurationVar(&r.Wait, "wait", 30*time.Second, "how long to wait for the phone's answer to each request")
	addAccountFlag(cmd, f, oneAccountUsage)
	return cmd
}

// refetchReply is a Refetch result, and why it stopped early if it did.
type refetchReply struct {
	archiver.RefetchResult
	Stopped string `json:"stopped,omitempty"`
}

func doRefetch(ctx context.Context, s *account, r request) (any, error) {
	o := archiver.RefetchOptions{Count: r.Count, Wait: r.Wait, Again: r.Again}
	if r.Chat != "" {
		jid, err := resolveChat(s.ar, r.Chat, s.lidOf(ctx))
		if err != nil {
			return nil, err
		}
		o.Chat = jid.String()
	}
	if err := s.waitLoggedIn(ctx); err != nil {
		return nil, err
	}
	res, err := s.arc.Refetch(ctx, o)
	if err != nil && (len(res.Items) > 0 || errors.Is(err, archiver.ErrPhoneQuiet)) {
		// What was learnt is recorded; show it with why the run stopped.
		return refetchReply{res, err.Error()}, nil
	}
	return refetchReply{RefetchResult: res}, err
}

func newDoctorCmd(f *rootFlags) *cobra.Command {
	var check bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Show link status, sync health and where the chats are saved",
		RunE: func(cmd *cobra.Command, _ []string) error {
			reg, err := readRegistry(f)
			if err != nil {
				return err
			}
			list, err := reg.Filter(f.account)
			if err != nil && !errors.Is(err, accounts.ErrNone) {
				return err
			}
			type opened struct {
				accounts.Account
				ar     *archive.Archive
				st     archiver.Status
				ok     bool // st was read
				linked bool
			}
			var accs []opened
			for _, a := range list {
				ar, err := f.openArchive(reg, a, true)
				if err != nil {
					return fmt.Errorf("%s: %w", a.Label(), err)
				}
				st, err := archiver.ReadStatus(ar.Root())
				accs = append(accs, opened{a, ar, st, err == nil, isLinked(reg.SessionPath(a))})
			}
			var seen []lock.Report
			for _, o := range accs {
				if o.ok {
					seen = append(seen, lock.Report{PIDNamespace: o.st.PIDNamespace, Stopped: o.st.Stopped, UpdatedAt: o.st.UpdatedAt})
				}
			}
			running := lock.SyncRunning(f.storeDir, seen)
			info := map[string]any{
				"dir":          f.archiveDir,
				"store":        f.storeDir,
				"sync_running": running,
			}
			var problems []string
			if len(reg.Accounts) == 0 {
				problems = append(problems, "not linked to WhatsApp yet: run `wacli auth`, then start the sync")
			}
			if reg.LegacyArchive() {
				problems = append(problems, "chat folders from before accounts sit directly in "+f.archiveDir+" and belong to no linked account; `wacli auth` moves them into the account it links if it's the only one, else move them into an account's folder yourself")
			}
			anyLinked := false
			for _, o := range accs {
				anyLinked = anyLinked || o.linked
			}
			rows := []map[string]any{}
			for _, o := range accs {
				st := o.st
				row := map[string]any{
					"account":     o.Folder,
					"jid":         o.JID,
					"dir":         o.ar.Root(),
					"chats":       len(o.ar.Chats()),
					"date_format": o.ar.DateFormat(),
				}
				complete := 0
				for _, c := range o.ar.Chats() {
					if c.BackfillDone {
						complete++
					}
				}
				row["chats_history_complete"] = complete
				linked := o.linked
				row["linked"] = linked
				var probs []string
				if !running && linked && st.Halted == "" && !st.LoggedOut {
					probs = append(probs, "sync is not running, so new messages aren't being saved (`systemctl --user start wacli-sync`)")
				}
				if !linked && !st.LoggedOut && !anyLinked { // with others linked: logged out on purpose
					probs = append(probs, "not linked: run `wacli auth`, then start the sync")
				}
				if o.ok {
					row["connected"] = running && st.Connected
					if !st.LastArchived.IsZero() {
						row["last_saved"] = st.LastArchived.Format(time.RFC3339)
					}
					row["status_updated"] = st.UpdatedAt.Format(time.RFC3339)
					row["pending_media"] = st.PendingMedia
					if running {
						row["empty_lines_to_check"] = st.EmptyLines
					}
					if st.Halted != "" { // stays until a connection succeeds
						probs = append(probs, "sync stopped at "+st.HaltedAt.Format(time.RFC3339)+": "+st.Halted)
					}
					if st.LoggedOut {
						probs = append(probs, "WhatsApp unlinked this computer at "+st.LoggedOutAt.Format(time.RFC3339)+"; run `wacli auth`")
					}
					if running && linked && !st.LoggedOut && st.Halted == "" {
						if time.Since(st.UpdatedAt) > 2*time.Minute {
							probs = append(probs, "sync is running but hasn't reported for "+time.Since(st.UpdatedAt).Round(time.Second).String()+" (stuck? restart it: systemctl --user restart wacli-sync)")
						} else if !st.Connected {
							probs = append(probs, "sync is running but not connected to WhatsApp")
						}
					}
					probs = append(probs, st.Problems...)
				}
				if check {
					// Read-only: what a repair would do is reported, not done.
					for _, c := range o.ar.Chats() {
						if _, err := o.ar.Chat(c.JID); err != nil {
							probs = append(probs, c.Folder+": "+err.Error())
						}
					}
					probs = append(probs, o.ar.Problems()...)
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
				// Optional: only wacli's own copy gone stale is a problem.
				if st == skill.Outdated {
					problems = append(problems, "agent skill "+sp.Label(st)+": run `wacli skill install`")
				}
			}
			info["problems"] = append([]string{}, problems...)
			if f.asJSON {
				summary := "no problems found"
				if len(problems) > 0 {
					summary = out.Plural(len(problems), "problem")
				}
				return f.mode.Write(os.Stdout, out.Result{Data: info, Summary: summary})
			}
			w := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
			for _, k := range []string{"dir", "store", "sync_running", "agent_skill"} {
				if v, ok := info[k]; ok {
					fmt.Fprintf(w, "%s\t%v\n", strings.ToUpper(k), v)
				}
			}
			for i, row := range rows {
				fmt.Fprintf(w, "\nACCOUNT\t%s\n", accs[i].Label())
				for _, k := range []string{"dir", "linked", "connected", "last_saved", "status_updated", "chats", "chats_history_complete", "pending_media", "empty_lines_to_check", "date_format"} {
					if v, ok := row[k]; ok {
						fmt.Fprintf(w, "  %s\t%v\n", strings.ToUpper(k), v)
					}
				}
			}
			if err := w.Flush(); err != nil {
				return err
			}
			fmt.Println()
			if len(problems) == 0 {
				fmt.Println("No problems found.")
			}
			for _, p := range problems {
				fmt.Println("PROBLEM:", p)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&check, "check", false, "also read every chat and verify its files (changes nothing)")
	addAccountFlag(cmd, f, allAccountUsage)
	return cmd
}

func newLogoutCmd(f *rootFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "logout",
		Short: "Unlink an account from this computer (its chat folders are kept)",
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := openSession(f, one(f.account))
			if errors.Is(err, errUnlinked) {
				fmt.Fprintln(os.Stderr, "Already unlinked.")
				return nil
			}
			if err != nil {
				return err
			}
			defer s.close()
			a := s.accounts[0]
			ctx, cancel := signalContext()
			defer cancel()
			if !a.wa.IsAuthed() {
				fmt.Fprintln(os.Stderr, "Already unlinked. Chat folders in", a.ar.Root(), "are untouched.")
				return nil
			}
			if err := a.wa.Connect(ctx, wa.ConnectOptions{}); err != nil {
				return err
			}
			if err := a.waitLoggedIn(ctx); errors.Is(err, errUnlinked) {
				fmt.Fprintln(os.Stderr, "Already unlinked. Chat folders in", a.ar.Root(), "are untouched.")
				return nil
			} else if err != nil {
				return err
			}
			if err := a.wa.Logout(ctx); err != nil {
				return err
			}
			fmt.Fprintln(os.Stderr, "Unlinked", a.Label()+". Chat folders in", a.ar.Root(), "are untouched.")
			return nil
		},
	}
	addAccountFlag(cmd, f, "the WhatsApp account to unlink, needed when several are linked")
	return cmd
}
