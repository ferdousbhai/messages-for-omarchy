package screen

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/sources"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
)

// Chat is a saved chat as the `screener` command names it.
type Chat struct {
	ID   string // as the tool's `chats` lists it
	Name string
}

// Account is one account as the `screener` command sees it: its list, and
// its saved chats.
type Account struct {
	Name string // the account's folder
	List *List
	// Find is the saved chat a name, number or ID names; ok is false when
	// the account has no such chat, and err says when several match.
	Find func(arg string) (c Chat, ok bool, err error)
	// Named is a chat's name by its ID; "" for one that isn't saved any
	// more.
	Named func(id string) string
}

// Command is a tool's `screener` command.
type Command struct {
	Tool string // "wacli"
	// Accounts is the accounts sel (--account) names: every one for "".
	Accounts func(sel string) ([]Account, error)
	// Block has the messenger block who the chat is with, through the
	// running sync or a connection of its own.
	Block func(account, id string) error
	JSON  *bool     // the result is for a program
	Mode  *out.Mode // how it is written then
	Out   io.Writer
}

// Row is one chat the Screener holds, as `screener` prints it.
type Row struct {
	Account string `json:"account"`
	ID      string `json:"id"`
	Name    string `json:"name"`
	State   string `json:"state"` // waiting | out
}

// Cmd is the command: `screener` lists who waits, and `approve`, `refuse`
// and `block` decide.
func (c Command) Cmd() *subcmd.Command {
	var account string
	var refused bool
	list := func(cmd *subcmd.Command, _ []string) error { return c.list(account, refused) }
	cmd := &subcmd.Command{
		Use:   "screener",
		Short: "List the chats waiting in the Screener, or let them in or refuse them",
		Long: `A chat that someone you don't know begins waits in the Screener: it is saved
in its folder like any other, but it is not counted as unread and the bar
does not light up for it until you say yes or no.

  ` + c.Tool + ` screener                  the chats that wait
  ` + c.Tool + ` screener approve <chat>   yes: it is a chat like any other from now on
  ` + c.Tool + ` screener refuse <chat>    no: it stays hidden, and is never unread
  ` + c.Tool + ` screener block <chat>     no, and block them on the messenger too

Someone you know is never screened, and nor is a chat that was there before:
only a new chat that arrives while the sync runs. Writing in a chat lets it
in. approve undoes a refuse (not a block: unblock on your phone).`,
		Args:    subcmd.NoArgs,
		RunE:    list,
		Example: "  " + c.Tool + " screener\n  " + c.Tool + " screener --refused --json\n  " + c.Tool + " screener approve \"Dana Lee\"",
	}
	cmd.PersistentFlags().StringVar(&account, "account", "", "only this account (default: all)")
	listCmd := &subcmd.Command{
		Use: "list", Short: "List the chats that wait (the default)", Args: subcmd.NoArgs, RunE: list,
		Example: "  " + c.Tool + " screener list\n  " + c.Tool + " screener list --refused --account Personal",
	}
	for _, l := range []*subcmd.Command{cmd, listCmd} {
		l.Flags().BoolVar(&refused, "refused", false, "list the refused chats instead")
	}
	decide := func(use, short, state string, block bool) *subcmd.Command {
		return &subcmd.Command{
			Use:     use + " <chat>...",
			Short:   short,
			Example: "  " + c.Tool + " screener " + use + " \"Dana Lee\"\n  " + c.Tool + " screener " + use + " <id> <id> --account Personal",
			Args:    subcmd.MinimumNArgs(1),
			RunE:    func(_ *subcmd.Command, args []string) error { return c.decide(account, args, state, block) },
		}
	}
	cmd.AddCommand(
		listCmd,
		decide("approve", "Let chats in: they are chats like any other from now on", In, false),
		decide("refuse", "Refuse chats: they stay hidden and are never unread (undo with approve)", Out, false),
		decide("block", "Refuse chats and block who they are with on the messenger", Out, true),
	)
	return cmd
}

func (c Command) list(sel string, refused bool) error {
	accts, err := c.Accounts(sel)
	if err != nil {
		return err
	}
	rows := []Row{}
	for _, a := range accts {
		ids, state := a.List.Waiting(), Waiting
		if refused {
			ids, state = a.List.Refused(), Out
		}
		for _, id := range ids {
			if name := a.Named(id); name != "" {
				rows = append(rows, Row{Account: a.Name, ID: id, Name: name, State: state})
			}
		}
	}
	// Named and no more: nothing of what a chat in the Screener said.
	sources.Listed(c.Tool, rows, func(r Row) sources.Item {
		return sources.Chat(r.Account, r.ID, r.Name, time.Time{}, "", "")
	})
	if *c.JSON {
		summary := out.Plural(len(rows), "chat") + " waiting"
		if refused {
			summary = out.Plural(len(rows), "chat") + " refused"
		}
		return c.Mode.Write(c.Out, out.Result{Data: rows, Summary: summary, Breadcrumbs: []out.Crumb{
			{Action: "approve", Command: c.Tool + " screener approve <id>", Description: "Let a chat in"},
			{Action: "refuse", Command: c.Tool + " screener refuse <id>", Description: "Hide a chat for good"},
			{Action: "read", Command: c.Tool + " messages --chat <id>", Description: "What a chat says (marks nothing read)"},
		}})
	}
	if len(rows) == 0 {
		if refused {
			fmt.Fprintln(c.Out, "No chat is refused.")
		} else {
			fmt.Fprintln(c.Out, "Nobody is waiting.")
		}
		return nil
	}
	w := out.NewTable(c.Out, "ACCOUNT\tNAME\tID")
	for _, r := range rows {
		w.Row("%s\t%s\t%s", out.SanitizeHuman(r.Account), out.SanitizeHuman(r.Name), out.SanitizeHuman(r.ID))
	}
	return w.Flush()
}

func (c Command) decide(sel string, args []string, state string, block bool) error {
	accts, err := c.Accounts(sel)
	if err != nil {
		return err
	}
	// Every chat is found before any is decided: a name that is wrong
	// changes nothing.
	type found struct {
		a Account
		c Chat
	}
	var all []found
	for _, arg := range args {
		var in []found
		for _, a := range accts {
			chat, ok, err := a.Find(arg)
			if err != nil {
				return err
			}
			if ok {
				in = append(in, found{a, chat})
			}
		}
		switch len(in) {
		case 0:
			return out.WithHint(
				out.NotFound(fmt.Errorf("no saved chat is %q (see `%s screener` and `%s chats`)", arg, c.Tool, c.Tool)),
				fmt.Sprintf("Nothing was changed; Try: %s screener (or %s chats)", c.Tool, c.Tool),
			)
		case 1:
			all = append(all, in[0])
		default:
			var names []string
			for _, f := range in {
				names = append(names, f.a.Name)
			}
			return out.WithHint(
				out.Ambiguous(fmt.Errorf("%q is a chat in several accounts (%s): pass --account", arg, strings.Join(names, ", "))),
				fmt.Sprintf("Nothing was changed; pass --account (Try: %s screener --json)", c.Tool),
			)
		}
	}
	rows := []Row{}
	for _, f := range all {
		if block {
			if c.Block == nil {
				return errors.New(c.Tool + " can't block on the messenger; `screener refuse` hides a chat here")
			}
			if err := c.Block(f.a.Name, f.c.ID); err != nil {
				return fmt.Errorf("%s: %w", f.c.Name, err)
			}
		}
		if err := f.a.List.Set(f.c.ID, state); err != nil {
			return err
		}
		rows = append(rows, Row{Account: f.a.Name, ID: f.c.ID, Name: f.c.Name, State: state})
	}
	if *c.JSON {
		did := map[string]string{In: "let in", Out: "refused"}[state]
		if block {
			did = "blocked and refused"
		}
		return c.Mode.Write(c.Out, out.Result{Data: rows, Summary: out.Plural(len(rows), "chat") + " " + did})
	}
	for _, r := range rows {
		switch {
		case block:
			fmt.Fprintf(c.Out, "Blocked and refused %s.\n", out.SanitizeHuman(r.Name))
		case state == In:
			fmt.Fprintf(c.Out, "Let %s in.\n", out.SanitizeHuman(r.Name))
		default:
			fmt.Fprintf(c.Out, "Refused %s.\n", out.SanitizeHuman(r.Name))
		}
	}
	return nil
}
