package screen

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/sources"
	"github.com/spf13/cobra"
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
	JSON  *bool
	Out   io.Writer
}

// Row is one chat the Screener holds, as `screener` prints it.
type Row struct {
	Account string `json:"account"`
	ID      string `json:"id"`
	Name    string `json:"name"`
	State   string `json:"state"` // waiting | out
}

// Cobra is the command: `screener` lists who waits, and `approve`, `refuse`
// and `block` decide.
func (c Command) Cobra() *cobra.Command {
	var account string
	var refused bool
	list := func(cmd *cobra.Command, _ []string) error { return c.list(account, refused) }
	cmd := &cobra.Command{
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
		Args: cobra.NoArgs,
		RunE: list,
	}
	cmd.PersistentFlags().StringVar(&account, "account", "", "only this account (default: all)")
	listCmd := &cobra.Command{Use: "list", Short: "List the chats that wait (the default)", Args: cobra.NoArgs, RunE: list}
	for _, l := range []*cobra.Command{cmd, listCmd} {
		l.Flags().BoolVar(&refused, "refused", false, "list the refused chats instead")
	}
	decide := func(use, short, state string, block bool) *cobra.Command {
		return &cobra.Command{
			Use:   use + " <chat>...",
			Short: short,
			Args:  cobra.MinimumNArgs(1),
			RunE:  func(_ *cobra.Command, args []string) error { return c.decide(account, args, state, block) },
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
		return out.WriteJSON(c.Out, rows)
	}
	if len(rows) == 0 {
		if refused {
			fmt.Fprintln(c.Out, "No chat is refused.")
		} else {
			fmt.Fprintln(c.Out, "Nobody is waiting.")
		}
		return nil
	}
	w := tabwriter.NewWriter(c.Out, 0, 2, 2, ' ', 0)
	fmt.Fprintln(w, "ACCOUNT\tNAME\tID")
	for _, r := range rows {
		fmt.Fprintf(w, "%s\t%s\t%s\n", r.Account, out.SanitizeHuman(r.Name), r.ID)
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
			return fmt.Errorf("no saved chat is %q (see `%s screener` and `%s chats`)", arg, c.Tool, c.Tool)
		case 1:
			all = append(all, in[0])
		default:
			var names []string
			for _, f := range in {
				names = append(names, f.a.Name)
			}
			return fmt.Errorf("%q is a chat in several accounts (%s): pass --account", arg, strings.Join(names, ", "))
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
		return out.WriteJSON(c.Out, rows)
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
