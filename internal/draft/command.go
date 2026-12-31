package draft

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/sources"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
)

// Chat is a saved chat as the `draft` command names it.
type Chat struct {
	ID   string // as the tool's `chats` lists it
	Name string
}

// Account is one account as the `draft` command sees it.
type Account struct {
	Name  string // the account's folder
	Store *Store
}

// Command is a tool's `draft` command.
type Command struct {
	Tool      string // "wacli"
	Messenger string // "WhatsApp"
	// ToUsage is the help text for `draft create --to`, and also signals
	// when a tool accepts direct unsaved recipients in addition to saved chats.
	ToUsage string
	// AccountEnv is the variable --account defaults to ("WACLI_ACCOUNT").
	AccountEnv string
	// Accounts is the accounts sel (--account) names: every one for "".
	Accounts func(sel string) ([]Account, error)
	// ListIPC, when set, tries to fetch draft rows from a running sync before
	// falling back to reading disk directly.
	ListIPC func(sel string) ([]Row, bool, error)
	// Find is the saved chat --to names, and the folder of the account it
	// is in: the one sel names, or the only one that has it.
	Find func(sel, to string) (account string, chat Chat, err error)
	// Send sends a draft as the tool's `send` does, through the running
	// sync or a connection of its own, and answers what `send` answers. A
	// draft whose send failed is put back, so a failure after the message
	// went out is one Sent marks, and one that found the messenger's own
	// draft taken away is one Gone marks.
	Send func(account string, d Draft) (any, error)
	// Save and Remove are for a tool whose draft is the messenger's too
	// (tgcli): they change the draft there and in the account's file, and
	// Save answers the draft as it was saved. With rev, Save changes only
	// that revision of the chat's draft (Store.SetIf) and fails as
	// IsChanged says otherwise, changing nothing. Without them the file is
	// all there is.
	Save   func(account string, d Draft, rev string) (saved Draft, replaced bool, err error)
	Remove func(account string, d Draft) error
	// CheckReplyTo, when set, enables `--reply-to` on `draft create` and
	// `draft edit` and validates that id is a replyable message in chat.
	CheckReplyTo func(account, chat, id string) error
	JSON         *bool     // the result is for a program
	Mode         *out.Mode // how it is written then
	Out          io.Writer
}

// Row is one draft as `draft` prints it.
type Row struct {
	ID      string `json:"id"` // <account folder>/<chat id>
	Account string `json:"account"`
	Chat    string `json:"chat"`
	Name    string `json:"name"`
	Text    string `json:"text"`
	File    string `json:"file"`
	ReplyTo string `json:"reply_to,omitempty"`
	At      int64  `json:"at"`
	Cloud   bool   `json:"cloud"`
	// Rev is the draft's revision (Draft.Rev): what `draft edit` and
	// `draft send` take as --rev, to act on this draft and no other.
	Rev string `json:"rev"`
}

// saved is what `draft create` and `draft edit` answer.
type saved struct {
	Row
	Replaced bool `json:"replaced"`
}

func row(account string, d Draft) Row {
	return Row{ID: account + "/" + d.Chat, Account: account, Chat: d.Chat, Name: d.Name, Text: d.Text, File: d.File, ReplyTo: d.ReplyTo, At: d.At, Cloud: d.Cloud, Rev: d.Rev()}
}

// local reports whether the tool's drafts are on this computer alone.
func (c Command) local() bool { return c.Save == nil }

func (c Command) where() string {
	if c.local() {
		return c.Messenger + ` has no draft that an account's devices share, so a draft is
kept on this computer alone: the phone does not show it.`
	}
	return `A draft of text is the chat's own draft on ` + c.Messenger + ` ("cloud": true): the account's
other devices show it in the chat, and what is drafted there shows here while
the sync runs. A draft with a file is kept on this computer alone.`
}

// Cmd is the command: `draft create`, `list`, `show`, `edit`, `send` and
// `delete`.
func (c Command) Cmd() *subcmd.Command {
	t := c.Tool
	var account string
	whoCan := "Only a chat that `" + t + " chats` lists can have one."
	createShort := "Write a chat's draft, in place of the one it has"
	createLong := `Writes the draft of one saved chat: a message, or a file with an optional
caption. A draft the chat already has is replaced, and the answer says so
("replaced"). Nothing is sent.`
	toUsage := "the chat: its name or its id from " + t + " chats"
	if c.ToUsage != "" {
		whoCan = "A saved chat, or a new recipient (" + c.ToUsage + "), can have one."
		createLong = `Writes a draft for a chat or new recipient: a message, or a file with an
optional caption. A draft the chat already has is replaced, and the answer
says so ("replaced"). Nothing is sent.`
		toUsage = c.ToUsage
	}
	cmd := &subcmd.Command{
		Use:    "draft",
		Hidden: true,
		Short:  "Write a message that waits to be read, changed and sent",
		Long: `A draft is a message written for a chat and not sent: it waits until it is
sent (here, or from the chat's message box in the Messages app, which shows
it there), changed or deleted. A chat has one draft: writing another replaces
it. ` + whoCan + `

` + c.where() + `

Nothing is sent before ` + "`" + t + ` draft send` + "`" + `.`,
		Example: ex(t+` draft create --to "Dana Lee" --message "Lunch at one?"`, t+" draft list", t+" draft send <id>"),
	}
	cmd.PersistentFlags().StringVar(&account, "account", os.Getenv(c.AccountEnv), "only this account, or the one the chat is in when several have it (number or account folder name; env "+c.AccountEnv+")")

	var to, message, file, caption, replyTo string
	create := &subcmd.Command{
		Use:   "create",
		Short: createShort,
		Long:  createLong,
		Example: ex(
			t+` draft create --to "Dana Lee" --message "Lunch at one?"`,
			t+` draft create --to "Book club" --file ./minutes.pdf --caption "Minutes"`,
			t+` draft create --to <chat id> --message "On my way" --account Personal`),
		Args: subcmd.NoArgs,
		RunE: func(*subcmd.Command, []string) error {
			d, err := content(Draft{}, message, caption, file, true)
			if err != nil {
				return out.WithHint(err, fmt.Sprintf("Nothing was drafted; Try: %s draft create --to %s --message \"...\"", t, out.Quote(to)))
			}
			acct, chat, err := c.Find(account, to)
			if err != nil {
				return err
			}
			if replyTo = strings.TrimSpace(replyTo); replyTo != "" && c.CheckReplyTo != nil {
				if err := c.CheckReplyTo(acct, chat.ID, replyTo); err != nil {
					return err
				}
				d.ReplyTo = replyTo
			}
			d.Chat, d.Name = chat.ID, chat.Name
			return c.save(acct, d, "Drafted", "")
		},
	}
	create.Flags().StringVar(&to, "to", "", toUsage)
	create.Flags().StringVar(&message, "message", "", "message text")
	create.Flags().StringVar(&file, "file", "", "a file to send, in place of a message")
	create.Flags().StringVar(&caption, "caption", "", "the file's caption")
	if c.CheckReplyTo != nil {
		create.Flags().StringVar(&replyTo, "reply-to", "", "message id to reply to (quotes that message)")
	}
	_ = create.MarkFlagRequired("to")

	list := &subcmd.Command{
		Use:     "list",
		Short:   "List the drafts that wait",
		Example: ex(t+" draft list", t+" draft list --account Personal --json", t+" draft list --ids-only"),
		Args:    subcmd.NoArgs,
		RunE:    func(*subcmd.Command, []string) error { return c.list(account) },
	}

	show := &subcmd.Command{
		Use:     "show <id>",
		Short:   "Read a draft back",
		Example: ex(t+" draft show <id>", t+" draft show <id> --json"),
		Args:    subcmd.ExactArgs(1),
		RunE:    func(_ *subcmd.Command, args []string) error { return c.show(account, args[0]) },
	}

	var editMessage, editFile, editCaption, editReplyTo, editRev string
	edit := &subcmd.Command{
		Use:   "edit <id>",
		Short: "Change a draft",
		Long: `Changes a draft: --message (or --caption, for a draft with a file) replaces
its text, --file its file. What is not given stays. A draft loses its file by
being written again with ` + "`" + t + ` draft create` + "`" + `.

With --rev (the "rev" ` + "`" + t + ` draft list --json` + "`" + ` or ` + "`" + `show --json` + "`" + ` gave), only that
draft is changed: one written anew since then is left as it is, and the
command fails with the code "changed". The answer's "rev" is the draft's
revision as it was written, for ` + "`" + t + ` draft send --rev` + "`" + `.`,
		Example: ex(t+` draft edit <id> --message "Lunch at two?"`, t+` draft edit <id> --file ./minutes-v2.pdf`, t+` draft edit <id> --rev <rev> --message "Lunch at two?" --json`),
		Args:    subcmd.ExactArgs(1),
		RunE: func(cmd *subcmd.Command, args []string) error {
			replyChanged := c.CheckReplyTo != nil && cmd.Flags().Changed("reply-to")
			if !cmd.Flags().Changed("message") && !cmd.Flags().Changed("caption") && !cmd.Flags().Changed("file") && !replyChanged {
				hint := fmt.Sprintf("Nothing was changed; Try: %s draft edit %s --message \"...\"", t, out.Quote(args[0]))
				if c.CheckReplyTo != nil {
					return out.WithHint(out.Usage(errors.New("nothing to change: pass --message, --caption, --file or --reply-to")), hint)
				}
				return out.WithHint(out.Usage(errors.New("nothing to change: pass --message, --caption or --file")), hint)
			}
			a, d, err := c.find(account, args[0])
			if err != nil {
				return err
			}
			// What is written is the draft that was read, with the change,
			// and only while the chat's draft is still the one read: the
			// check here fails early, and the save checks again as it
			// writes (Store.SetIf), so a draft written anew meanwhile is
			// left as it is. The revision this answers is that edit's, so
			// a send by it sends nothing that was not shown.
			if editRev != "" && d.Rev() != editRev {
				return c.changed("not changed", row(a.Name, d).ID)
			}
			if !cmd.Flags().Changed("message") && !cmd.Flags().Changed("caption") {
				editMessage = d.Text // only the file or reply-to changes
			}
			d, err = content(d, editMessage, editCaption, editFile, false)
			if err != nil {
				return err
			}
			if replyChanged {
				editReplyTo = strings.TrimSpace(editReplyTo)
				if editReplyTo != "" {
					if err := c.CheckReplyTo(a.Name, d.Chat, editReplyTo); err != nil {
						return err
					}
				}
				d.ReplyTo = editReplyTo
			}
			return c.save(a.Name, d, "Changed the draft", editRev)
		},
	}
	edit.Flags().StringVar(&editMessage, "message", "", "the text in place of the draft's")
	edit.Flags().StringVar(&editFile, "file", "", "the file in place of the draft's")
	edit.Flags().StringVar(&editCaption, "caption", "", "the caption in place of the draft's")
	if c.CheckReplyTo != nil {
		edit.Flags().StringVar(&editReplyTo, "reply-to", "", "message id to reply to (empty clears it)")
	}
	edit.Flags().StringVar(&editRev, "rev", "", "change it only if it is this revision of the draft (its \"rev\")")

	var sendRev string
	send := &subcmd.Command{
		Use:   "send <id>",
		Short: "Send a draft; it is a message like any other then",
		Long: `Sends a draft as ` + "`" + t + ` send` + "`" + ` would (through the running sync, or a
connection of its own) and removes it. A draft that could not be sent stays
a draft: send it again, never write it anew. A failure that begins "sent"
(code "sent") is of a message that went out and could not be saved here: its
draft is gone, and it must not be sent again.

With --rev (the "rev" ` + "`" + t + ` draft list --json` + "`" + ` or ` + "`" + `show --json` + "`" + ` gave), only the
draft that was shown is sent: one written anew since then (by the sync,
another device or another program) is not sent, and the command fails with
the code "changed". Show the draft again before sending it.

Only run it when the person the account belongs to asked for the message to
be sent.`,
		Example: ex(t+" draft send <id>", t+" draft send <id> --rev <rev> --json"),
		Args:    subcmd.ExactArgs(1),
		RunE:    func(_ *subcmd.Command, args []string) error { return c.send(account, args[0], sendRev) },
	}
	send.Flags().StringVar(&sendRev, "rev", "", "send it only if it is this revision of the draft (its \"rev\")")

	del := &subcmd.Command{
		Use:     "delete <id>...",
		Short:   "Delete drafts; nothing is sent",
		Example: ex(t+" draft delete <id>", t+" draft delete <id> <id>"),
		Args:    subcmd.MinimumNArgs(1),
		RunE:    func(_ *subcmd.Command, args []string) error { return c.delete(account, args) },
	}

	cmd.AddCommand(create, list, show, edit, send, del)
	return cmd
}

func ex(lines ...string) string { return "  " + strings.Join(lines, "\n  ") }

// content is d with the text and file a command line gave: message and
// caption are two names of the one text, and a file is checked to be one.
// create refuses a draft with nothing in it.
func content(d Draft, message, caption, file string, create bool) (Draft, error) {
	if message != "" && caption != "" {
		return d, out.Usage(errors.New("pass --message or --caption, not both: a file's caption is its message"))
	}
	d.Text = message + caption
	if file != "" {
		abs, err := filepath.Abs(file)
		if err != nil {
			return d, err
		}
		st, err := os.Stat(abs)
		switch {
		case err != nil:
			return d, err
		case !st.Mode().IsRegular():
			return d, fmt.Errorf("%s is not a regular file", abs)
		}
		d.File = abs
	}
	if d.File == "" && strings.TrimSpace(d.Text) == "" {
		if create {
			return d, out.Usage(errors.New("a draft needs --message, or --file"))
		}
		return d, out.Usage(errors.New("a draft without a file needs text; to drop it, delete it"))
	}
	d.At = time.Now().UnixMilli()
	return d, nil
}

func (c Command) account(name string) (Account, error) {
	accts, err := c.Accounts(name)
	if err != nil {
		return Account{}, err
	}
	for _, a := range accts {
		if a.Name == name {
			return a, nil
		}
	}
	return Account{}, out.NotFound(fmt.Errorf("no account folder %q", name))
}

// save writes d, the chat's draft, in place of revision rev of it when rev
// is given (see Store.SetIf).
func (c Command) save(account string, d Draft, did, rev string) error {
	var replaced bool
	var err error
	if c.Save != nil {
		d, replaced, err = c.Save(account, d, rev)
	} else {
		var a Account
		if a, err = c.account(account); err == nil {
			_, replaced, err = a.Store.SetIf(d, rev)
		}
	}
	if IsChanged(err) {
		return c.changed("not changed", row(account, d).ID)
	}
	if err != nil {
		return err
	}
	r := saved{row(account, d), replaced}
	if *c.JSON {
		summary := "draft saved for " + d.Name
		if replaced {
			summary += ", in place of the one it had"
		}
		return c.Mode.Write(c.Out, out.Result{Data: r, Summary: summary, Breadcrumbs: c.crumbs(r.ID)})
	}
	fmt.Fprintf(c.Out, "%s for %s: %s (%s)\n", did, out.SanitizeHuman(d.Name), out.SanitizeHuman(r.ID), c.kept(d))
	if replaced && did == "Drafted" {
		fmt.Fprintln(c.Out, "It replaced the draft the chat had.")
	}
	fmt.Fprintf(c.Out, "Nothing was sent. To send it: %s draft send %s\n", c.Tool, out.Quote(r.ID))
	return nil
}

// kept says where a draft is.
func (c Command) kept(d Draft) string {
	if d.Cloud {
		return "on " + c.Messenger + " too"
	}
	return "on this computer only"
}

func (c Command) crumbs(id string) []out.Crumb {
	id = out.Quote(id)
	return []out.Crumb{
		{Action: "show", Command: c.Tool + " draft show " + id, Description: "Read it back"},
		{Action: "edit", Command: c.Tool + " draft edit " + id + " --message <text>", Description: "Change it"},
		{Action: "send", Command: c.Tool + " draft send " + id, Description: "Send it, when asked to"},
		{Action: "delete", Command: c.Tool + " draft delete " + id, Description: "Drop it"},
	}
}

// ListRows reads every draft of accts, newest first.
func ListRows(accts []Account) ([]Row, error) {
	rows := []Row{}
	for _, a := range accts {
		list, err := a.Store.List()
		if err != nil {
			return nil, err
		}
		for _, d := range list {
			rows = append(rows, row(a.Name, d))
		}
	}
	slices.SortStableFunc(rows, func(a, b Row) int { return cmp.Compare(b.At, a.At) })
	return rows, nil
}

// rows is every draft of the accounts sel names, the one written last
// first.
func (c Command) rows(sel string) ([]Account, []Row, error) {
	accts, err := c.Accounts(sel)
	if err != nil {
		return nil, nil, err
	}
	rows, err := ListRows(accts)
	if err != nil {
		return nil, nil, err
	}
	return accts, rows, nil
}

// find is the draft an id names: as `draft list` prints it, or the chat's
// id alone where one account has a draft for it.
func (c Command) find(sel, id string) (Account, Draft, error) {
	accts, rows, err := c.rows(sel)
	if err != nil {
		return Account{}, Draft{}, err
	}
	var found []Row
	for _, r := range rows {
		if r.ID == id {
			found = []Row{r}
			break
		}
		if r.Chat == id {
			found = append(found, r)
		}
	}
	switch len(found) {
	case 0:
		return Account{}, Draft{}, out.WithHint(out.NotFound(fmt.Errorf("no draft is %q (see `%s draft list`)", id, c.Tool)), "Try: "+c.Tool+" draft list")
	case 1:
	default:
		return Account{}, Draft{}, out.WithHint(out.Ambiguous(fmt.Errorf("%q has a draft in several accounts: pass the id as `%s draft list` prints it", id, c.Tool)), "Try: "+c.Tool+" draft list --json")
	}
	r := found[0]
	for _, a := range accts {
		if a.Name == r.Account {
			return a, Draft{Chat: r.Chat, Name: r.Name, Text: r.Text, File: r.File, ReplyTo: r.ReplyTo, At: r.At, Cloud: r.Cloud}, nil
		}
	}
	return Account{}, Draft{}, out.NotFound(fmt.Errorf("no draft is %q", id))
}

func item(r Row) sources.Item {
	return sources.Chat(r.Account, r.Chat, r.Name, time.UnixMilli(r.At), "", r.Text)
}

func (c Command) list(sel string) error {
	var rows []Row
	var handled bool
	var err error
	if c.ListIPC != nil {
		rows, handled, err = c.ListIPC(sel)
		if err != nil {
			return err
		}
	}
	if !handled {
		_, rows, err = c.rows(sel)
		if err != nil {
			return err
		}
	}
	sources.Listed(c.Tool, rows, item)
	if *c.JSON {
		return c.Mode.Write(c.Out, out.Result{Data: rows, Summary: out.Plural(len(rows), "draft"), Breadcrumbs: []out.Crumb{
			{Action: "show", Command: c.Tool + " draft show <id>", Description: "Read a draft back"},
			{Action: "send", Command: c.Tool + " draft send <id>", Description: "Send a draft, when asked to"},
			{Action: "delete", Command: c.Tool + " draft delete <id>", Description: "Drop a draft"},
		}})
	}
	if len(rows) == 0 {
		fmt.Fprintln(c.Out, "No drafts (0).")
		return nil
	}
	w := out.NewTable(c.Out, "ID\tTO\tDRAFT")
	for _, r := range rows {
		what := clip(out.SanitizeHuman(r.Text), 60)
		if r.File != "" {
			what = strings.TrimSpace("[" + out.SanitizeHuman(filepath.Base(r.File)) + "] " + what)
		}
		w.Row("%s\t%s\t%s", out.SanitizeHuman(r.ID), out.SanitizeHuman(r.Name), what)
	}
	return w.Flush()
}

func clip(s string, n int) string {
	for i := range s {
		if n == 0 {
			return s[:i] + "…"
		}
		n--
	}
	return s
}

func (c Command) show(sel, id string) error {
	a, d, err := c.find(sel, id)
	if err != nil {
		return err
	}
	r := row(a.Name, d)
	sources.Shown(c.Tool, item(r))
	if *c.JSON {
		return c.Mode.Write(c.Out, out.Result{Data: r, Summary: "draft for " + d.Name, Breadcrumbs: c.crumbs(r.ID)})
	}
	fmt.Fprintf(c.Out, "Draft for %s (%s, %s)\n", out.SanitizeHuman(d.Name), out.SanitizeHuman(r.ID), c.kept(d))
	fmt.Fprintf(c.Out, "Written %s\n", time.UnixMilli(d.At).Format("2006-01-02 15:04"))
	if d.File != "" {
		fmt.Fprintf(c.Out, "File: %s\n", out.SanitizeHuman(d.File))
	}
	if d.ReplyTo != "" {
		fmt.Fprintf(c.Out, "Reply to: %s\n", out.SanitizeHuman(d.ReplyTo))
	}
	if d.Text != "" {
		fmt.Fprintln(c.Out)
		for line := range strings.SplitSeq(d.Text, "\n") {
			fmt.Fprintln(c.Out, out.SanitizeHuman(line))
		}
	}
	return nil
}

// IsChanged says err is ErrChanged: here, or as a running sync answered it
// (its code, "changed").
func IsChanged(err error) bool {
	return err != nil && (errors.Is(err, ErrChanged) || out.Describe(err).Code == "changed")
}

// Changed is ErrChanged as a tool's sync answers it, so the command that
// asked can tell it (IsChanged).
func Changed() error {
	return &out.Error{Code: "changed", Kind: "other", Exit: out.ExitError, Err: ErrChanged}
}

// changed is the failure of an edit or a send asked for a revision of a
// draft (--rev) that is not the chat's draft any more: nothing was done.
func (c Command) changed(done, id string) error {
	nothing := "Nothing was changed."
	if done == "not sent" {
		nothing = "Nothing was sent."
	}
	return &out.Error{Code: "changed", Kind: "other", Exit: out.ExitError,
		Err:  fmt.Errorf("%s: the draft %s changed since it was read", done, id),
		Hint: nothing + " Read it again (Try: " + c.Tool + " draft show " + out.Quote(id) + ") and act on what it says now"}
}

func (c Command) send(sel, id, rev string) error {
	a, d, err := c.find(sel, id)
	if err != nil {
		return err
	}
	// Taken out first: asked for twice at once, it is sent once. With a
	// revision, it is taken only if it is still that draft, in the same
	// step.
	d, ok, err := a.Store.Take(d.Chat, rev)
	if errors.Is(err, ErrChanged) {
		return c.changed("not sent", row(a.Name, d).ID)
	}
	if err != nil {
		return err
	}
	if !ok {
		return out.WithHint(out.NotFound(fmt.Errorf("no draft is %q any more (see `%s draft list`)", id, c.Tool)), "Nothing was sent; Try: "+c.Tool+" draft list")
	}
	res, err := c.Send(a.Name, d)
	switch {
	case WasSent(err):
		// Not put back: sent again, it would be delivered twice.
		return &out.Error{Code: "sent", Kind: "other", Exit: out.ExitError, Err: fmt.Errorf("sent, and no longer a draft: %w", err),
			Hint: "the message went out: do not send it again"}
	case IsGone(err):
		return out.WithHint(out.NotFound(fmt.Errorf("not sent, and no longer a draft: %w", err)), "Nothing was sent; Try: "+c.Tool+" draft list")
	case err != nil:
		hint := out.Describe(err).Hint
		if hint == "" {
			hint = "Nothing was sent and the draft was kept; Try: " + c.Tool + " draft list"
		}
		if back := a.Store.Restore(d); back != nil {
			return out.WithHint(fmt.Errorf("not sent: %w (and the draft could not be put back: %v)", err, back), hint)
		}
		return out.WithHint(fmt.Errorf("not sent, and still a draft: %w", err), hint)
	}
	if *c.JSON {
		return c.Mode.Write(c.Out, out.Result{Data: res, Summary: "sent the draft for " + d.Name})
	}
	if m, ok := res.(map[string]any); ok {
		for _, k := range []string{"warning", "note"} {
			if w, ok := m[k]; ok {
				fmt.Fprintf(c.Out, "%s: %s\n", k, out.SanitizeHuman(fmt.Sprint(w)))
			}
		}
	}
	fmt.Fprintf(c.Out, "Sent the draft for %s.\n", out.SanitizeHuman(d.Name))
	return nil
}

func (c Command) delete(sel string, ids []string) error {
	// Every draft is found before any is deleted: an id that is wrong
	// changes nothing.
	type found struct {
		a Account
		d Draft
	}
	var all []found
	for _, id := range ids {
		a, d, err := c.find(sel, id)
		if err != nil {
			return err
		}
		all = append(all, found{a, d})
	}
	rows := []Row{}
	for _, f := range all {
		var err error
		if c.Remove != nil {
			err = c.Remove(f.a.Name, f.d)
		} else {
			_, err = f.a.Store.Delete(f.d.Chat)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", f.d.Name, err)
		}
		rows = append(rows, row(f.a.Name, f.d))
	}
	if *c.JSON {
		return c.Mode.Write(c.Out, out.Result{Data: rows, Summary: out.Plural(len(rows), "draft") + " deleted"})
	}
	for _, r := range rows {
		fmt.Fprintf(c.Out, "Deleted the draft for %s.\n", out.SanitizeHuman(r.Name))
	}
	return nil
}
