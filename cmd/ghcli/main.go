// Command ghcli shows the GitHub notifications you take part in, through
// the `gh` command and its sign-in, with the commands and the JSON wacli,
// tgcli and sigcli have, for the Messages app and for an agent.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/github"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/sources"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
	"github.com/spf13/cobra"
)

// version is released together with wacli's (cmd/wacli/main.go).
const version = "0.30.1"

// stdout and stderr are where the commands print, and client what asks
// GitHub. Tests point them elsewhere, once, before anything runs.
var (
	stdout, stderr io.Writer = os.Stdout, os.Stderr
	client                   = github.New()
)

// pollEvery is how often `watch` asks GitHub, which wants a minute between.
const pollEvery = time.Minute

type rootFlags struct {
	mode   out.Mode
	asJSON bool
}

func main() {
	if err := newRoot().Execute(); err != nil {
		cli.PrintUnprinted(err, stdout, stderr)
		os.Exit(out.ExitCode(err))
	}
}

var examples = map[string]string{
	"chats": `
ghcli chats
ghcli chats --json`,
	"messages": `
ghcli messages --chat 27716535983 --json`,
	"mark-read": `
ghcli mark-read --chat 27716535983`,
	"archive": `
ghcli archive --chat 27716535983`,
	"watch": `
ghcli watch
ghcli watch --since 1700000000000`,
	"doctor": `
ghcli doctor
ghcli doctor --json`,
}

func newRoot() *cobra.Command {
	f := &rootFlags{}
	root := &cobra.Command{
		Use:   "ghcli",
		Short: "The GitHub notifications you take part in, as the Messages app lists chats",
		Long: `ghcli lists the GitHub notifications you take part in: a mention, a review
asked of you, an issue or pull request of yours, one you are assigned or
wrote in. It asks GitHub through the gh command, with gh's sign-in, and
keeps nothing but the newest comments it showed.

A notification is named by its ID (ghcli chats). mark-read tells GitHub you
read it; archive marks it done, which takes it out of your inbox there.
ghcli writes no comment and changes nothing else.`,
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) (err error) {
			f.asJSON, err = f.mode.Resolve(cmd, stdout)
			return err
		},
	}
	f.mode.Flags(root.PersistentFlags())
	root.AddCommand(newChatsCmd(f), newMessagesCmd(f), newMarkReadCmd(f), newArchiveCmd(f), newWatchCmd(), newDoctorCmd(f))
	cli.Help(root, &f.mode, stdout, examples)
	root.SetOut(stdout)
	root.SetErr(stderr)
	cli.WrapErrors(root, &f.mode, stdout, stderr)
	return root
}

// failure is err as the commands answer it: signed out and no gh say what to run.
func failure(err error) error {
	switch {
	case errors.Is(err, github.ErrSignedOut):
		return out.NotLinked(err, "run `gh auth login`")
	case errors.Is(err, github.ErrNoGH):
		return out.NotLinked(err, "install the github-cli package, then run `gh auth login`")
	}
	return err
}

// chatRow is a notification as the other tools' `chats --json` gives a chat,
// with what only GitHub has.
type chatRow struct {
	Account    string    `json:"account"` // the GitHub login
	Name       string    `json:"name"`    // "<repository>#<number>: <title>"
	ID         string    `json:"id"`      // the notification's
	Kind       string    `json:"kind"`    // issue, pull_request, discussion, release, …
	Last       time.Time `json:"last"`    // when it was last written in
	Unread     bool      `json:"unread"`
	Muted      bool      `json:"muted"`    // never
	Archived   bool      `json:"archived"` // never: one marked done is not listed
	Screen     string    `json:"screen"`   // always "in"
	LastFrom   string    `json:"last_from"`
	LastFromMe bool      `json:"last_from_me"`
	LastKind   string    `json:"last_kind"`
	LastText   string    `json:"last_text"`
	URL        string    `json:"url"`    // the page on GitHub
	Repo       string    `json:"repo"`   // owner/name
	Reason     string    `json:"reason"` // why you were told: mention, review_requested, author, …
}

func name(t github.Thread) string {
	repo := t.Repo
	if i := strings.LastIndex(repo, "/"); i >= 0 {
		repo = repo[i+1:]
	}
	if t.Number != "" {
		repo += "#" + t.Number
	}
	return repo + ": " + t.Title
}

func rowOf(login string, t github.Thread) chatRow {
	r := chatRow{
		Account: login, Name: name(t), ID: t.ID, Kind: t.Kind, Last: t.Updated, Unread: t.Unread, Screen: "in",
		LastFrom: t.From, LastFromMe: t.FromMe, LastText: t.Text, URL: t.URL, Repo: t.Repo, Reason: t.Reason,
	}
	if t.Text != "" {
		r.LastKind = "text"
	}
	return r
}

// messageOf is a thread's newest comment as the other tools give a message.
func messageOf(login string, t github.Thread) watch.Message {
	m := watch.Message{
		Account: login, ID: t.ID + ":" + strconv.FormatInt(t.Updated.Unix(), 10), Thread: t.ID, Chat: name(t),
		At: t.Updated.UnixMilli(), From: t.From, FromMe: t.FromMe, Kind: "text", Text: t.Text, Ref: t.URL,
	}
	if t.Text == "" {
		// Nothing GitHub gives the words of (a check, a discussion): the title stands for it.
		m.Kind, m.Text = "system", t.Title
	}
	return m
}

func threads(ctx context.Context) (string, []github.Thread, error) {
	login, err := client.Login(ctx)
	if err != nil {
		return "", nil, failure(err)
	}
	list, err := client.Threads(ctx, login)
	return login, list, failure(err)
}

// find is the listed thread of that ID.
func find(ctx context.Context, id string) (string, github.Thread, error) {
	login, list, err := threads(ctx)
	if err != nil {
		return "", github.Thread{}, err
	}
	for _, t := range list {
		if t.ID == id {
			return login, t, nil
		}
	}
	return "", github.Thread{}, out.NotFound(fmt.Errorf("no notification %q (`ghcli chats` lists them)", id))
}

func newChatsCmd(f *rootFlags) *cobra.Command {
	var query string
	cmd := &cobra.Command{
		Use:   "chats",
		Short: "List the notifications you take part in, the one written in last first",
		Long: `Lists the notifications you take part in that are not marked done, read or
not, 50 at most: the ID each command takes, whether it is unread, the
repository and title, and who wrote last.

--json gives each as the other tools give a chat (account, name, id, kind,
last, unread, muted, archived, screen, last_from, last_from_me, last_kind,
last_text), and url (its page on GitHub), repo and reason (why you were
told: mention, review_requested, author, assign, comment, …).`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			login, list, err := threads(cmd.Context())
			if err != nil {
				return err
			}
			rows := []chatRow{}
			for _, t := range list {
				r := rowOf(login, t)
				if query != "" && !strings.Contains(strings.ToLower(r.Name+" "+r.Repo), strings.ToLower(query)) {
					continue
				}
				rows = append(rows, r)
			}
			sources.Listed("ghcli", rows, func(r chatRow) sources.Item {
				return sources.Chat(r.Account, r.ID, r.Name, r.Last, r.LastFrom, r.LastText)
			})
			if f.asJSON {
				return f.mode.Write(stdout, out.Result{Data: rows, Summary: fmt.Sprintf("%d notifications", len(rows))})
			}
			t := out.NewTable(stdout, "ID\tUNREAD\tLAST\tNOTIFICATION\tFROM")
			for _, r := range rows {
				unread := ""
				if r.Unread {
					unread = "unread"
				}
				t.Row("%s\t%s\t%s\t%s\t%s", r.ID, unread, r.Last.Local().Format("2006-01-02 15:04"), out.SanitizeHuman(r.Name), out.SanitizeHuman(r.LastFrom))
			}
			return t.Flush()
		},
	}
	cmd.Flags().StringVar(&query, "query", "", "only the ones with this in their repository or title")
	return cmd
}

func addChatFlag(cmd *cobra.Command, chat *string) {
	cmd.Flags().StringVar(chat, "chat", "", "the notification: its ID, as `ghcli chats` lists it")
	_ = cmd.MarkFlagRequired("chat")
	// The other tools' flag, which the Messages app passes: there is one account, gh's.
	cmd.Flags().String("account", "", "the GitHub login (there is only gh's own)")
	_ = cmd.Flags().MarkHidden("account")
}

func newMessagesCmd(f *rootFlags) *cobra.Command {
	var chat string
	cmd := &cobra.Command{
		Use:   "messages",
		Short: "Print a notification's newest comment as JSON",
		Long: `Prints what was last said in a notification's issue, pull request or
release: one message, as the other tools give one (account, id, thread,
chat, at, from, from_me, kind, text, ref, where ref is its page on GitHub).
The rest of the conversation is on that page. It marks nothing read.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			login, t, err := find(cmd.Context(), chat)
			if err != nil {
				return err
			}
			msgs := []watch.Message{messageOf(login, t)}
			sources.Read("ghcli", msgs)
			if f.asJSON {
				return f.mode.Write(stdout, out.Result{Data: msgs, Summary: name(t)})
			}
			m := msgs[0]
			fmt.Fprintf(stdout, "%s\n%s\n\n%s: %s\n", out.SanitizeHuman(m.Chat), m.Ref, out.SanitizeHuman(m.From), out.SanitizeHuman(m.Text))
			return nil
		},
	}
	addChatFlag(cmd, &chat)
	cmd.Flags().Int("limit", 0, "accepted for the other tools' sake: there is one message")
	cmd.Flags().Int64("before", 0, "accepted for the other tools' sake: nothing older is given")
	_ = cmd.Flags().MarkHidden("limit")
	_ = cmd.Flags().MarkHidden("before")
	return cmd
}

func newMarkReadCmd(f *rootFlags) *cobra.Command {
	var chat string
	cmd := &cobra.Command{
		Use:   "mark-read",
		Short: "Tell GitHub you have read a notification, as opening it there does",
		Long: `Marks a notification read on GitHub: it stays in your inbox there, no
longer unread. Nobody is told.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := client.MarkRead(cmd.Context(), chat); err != nil {
				return failure(err)
			}
			if f.asJSON {
				return f.mode.Write(stdout, out.Result{Data: map[string]any{"chat": chat, "messages": 1}, Summary: "marked read"})
			}
			fmt.Fprintf(stdout, "Marked %s read\n", chat)
			return nil
		},
	}
	addChatFlag(cmd, &chat)
	return cmd
}

func newArchiveCmd(f *rootFlags) *cobra.Command {
	var chat string
	cmd := &cobra.Command{
		Use:   "archive",
		Short: "Mark a notification done, which takes it out of your inbox on GitHub",
		Long: `Marks a notification done on GitHub, as Done does there: it leaves your
inbox, and ghcli no longer lists it. GitHub brings it back when someone
writes in it again. There is no unarchive: GitHub has no way to undo it.
Nobody is told.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := client.Done(cmd.Context(), chat); err != nil {
				return failure(err)
			}
			if f.asJSON {
				return f.mode.Write(stdout, out.Result{Data: map[string]any{"chat": chat, "archived": true}, Summary: "done"})
			}
			fmt.Fprintf(stdout, "Marked %s done\n", chat)
			return nil
		},
	}
	addChatFlag(cmd, &chat)
	return cmd
}

func newWatchCmd() *cobra.Command {
	var since int64
	var mine bool
	cmd := &cobra.Command{
		Use:   "watch",
		Short: "Print notifications as JSON lines as they are written in",
		Long: `Asks GitHub once a minute and prints one JSON line for each unread
notification written in since the last time (or since --since), as
` + "`ghcli messages`" + ` gives its newest comment. It runs until stopped, and
ends at once when gh is not signed in.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, stop := cli.StopOnSignal(5*time.Second, func(string, ...any) {})
			defer stop()
			from := time.Now()
			if since > 0 {
				from = time.UnixMilli(since)
			}
			for {
				newest, err := watchOnce(ctx, from, mine)
				if ctx.Err() != nil {
					return nil
				}
				switch {
				case errors.Is(err, github.ErrSignedOut), errors.Is(err, github.ErrNoGH), errors.Is(err, errUnread):
					return err
				case err != nil:
					// GitHub out of reach for a moment: the next minute asks again.
					fmt.Fprintln(stderr, out.SanitizeHuman(err.Error()))
				}
				from = newest
				select {
				case <-ctx.Done():
					return nil
				case <-time.After(pollEvery):
				}
			}
		},
	}
	cmd.Flags().Int64Var(&since, "since", 0, "first print the unread notifications written in since this time (unix ms), to catch up")
	cmd.Flags().BoolVar(&mine, "include-mine", false, "also print the ones whose newest comment is yours")
	return cmd
}

// errUnread is nobody reading what `watch` prints any more.
var errUnread = errors.New("the watch's output is closed")

// watchOnce asks GitHub once and prints the unread notifications written in
// after from, oldest first: the time of the newest one seen, read or not.
func watchOnce(ctx context.Context, from time.Time, mine bool) (time.Time, error) {
	login, list, err := threads(ctx)
	if err != nil {
		return from, err
	}
	newest := from
	for i := len(list) - 1; i >= 0; i-- {
		t := list[i]
		if !t.Updated.After(from) {
			continue
		}
		if t.Updated.After(newest) {
			newest = t.Updated
		}
		if !t.Unread || (t.FromMe && !mine) {
			continue
		}
		if err := (&out.Mode{Quiet: true}).Write(stdout, out.Result{Data: messageOf(login, t)}); err != nil {
			return newest, errUnread
		}
	}
	return newest, nil
}

func newDoctorCmd(f *rootFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Show whether gh is installed and signed in",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			login, err := client.Login(cmd.Context())
			account := map[string]any{"account": login, "linked": err == nil, "connected": err == nil, "problems": []string{}}
			if err != nil {
				account["problems"] = []string{failure(err).Error()}
			}
			// sync_running: nothing runs between commands, and nothing needs to; it is what the other tools say
			// when new messages arrive, which they do here whenever gh is signed in.
			data := map[string]any{"sync_running": err == nil, "accounts": []any{account}}
			if f.asJSON {
				return f.mode.Write(stdout, out.Result{Data: data, Summary: "ghcli doctor"})
			}
			if err != nil {
				fmt.Fprintln(stdout, out.SanitizeHuman(failure(err).Error()))
				return nil
			}
			fmt.Fprintf(stdout, "gh is signed in to GitHub as %s\n", out.SanitizeHuman(login))
			return nil
		},
	}
}
