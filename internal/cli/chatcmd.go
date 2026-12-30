package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
)

// ChatCommand is a command that does one thing to one saved chat and says
// so: `mark-read`, `archive`, `delete-chat`, `report-spam`.
// Every tool has them with the same flag and the same output; what each
// says of its messenger is its own (Short, Long, ChatUsage).
type ChatCommand struct {
	Use, Short, Long string
	ChatUsage        string // what --chat takes
	// Run does it, in the running sync or with a connection of its own, and
	// returns what the command prints for a program; its "chat" is the
	// chat's id.
	Run func(chat string) (any, error)
	// Done is the word a person reads before the chat ("Archived"), After
	// the one after it, if any ("read"), and Summary what a program is
	// told was done (or SummaryOf when it depends on the result).
	Done, After, Summary string
	SummaryOf            func(res any) string
	// Text, if set, is what a person reads in place of Done and After, made
	// from what Run returned: for a command whose result says more than
	// that it was done (`report-spam`: whether the messenger was told).
	Text func(res any) string
	JSON *bool     // the result is for a program
	Mode *out.Mode // how it is written then
	Out  io.Writer
}

// Cmd is the command, with its required --chat.
func (c ChatCommand) Cmd() *subcmd.Command {
	var chat string
	cmd := &subcmd.Command{
		Use: c.Use, Short: c.Short, Long: c.Long,
		Args: subcmd.NoArgs,
		RunE: func(*subcmd.Command, []string) error {
			res, err := c.Run(chat)
			if err != nil {
				return err
			}
			if *c.JSON {
				summary := c.Summary
				if c.SummaryOf != nil {
					summary = c.SummaryOf(res)
				}
				return c.Mode.Write(c.Out, out.Result{Data: res, Summary: summary})
			}
			if c.Text != nil {
				fmt.Fprintln(c.Out, c.Text(res))
				return nil
			}
			if m, ok := res.(map[string]any); ok {
				after := ""
				if c.After != "" {
					after = " " + c.After
				}
				fmt.Fprintf(c.Out, "%s %s%s\n", c.Done, out.SanitizeHuman(fmt.Sprint(m["chat"])), after)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&chat, "chat", "", c.ChatUsage)
	_ = cmd.MarkFlagRequired("chat")
	return cmd
}

// ArchiveText is what `archive` tells a person, from its result
// ({"chat", "archived"}).
func ArchiveText(res any) string {
	m, _ := res.(map[string]any)
	verb := "Archived"
	if m["archived"] == false {
		verb = "Unarchived"
	}
	return verb + " " + out.SanitizeHuman(fmt.Sprint(m["chat"]))
}

// ArchiveSummary is the JSON summary for `archive`.
func ArchiveSummary(res any) string {
	m, _ := res.(map[string]any)
	if m["archived"] == false {
		return "unarchived"
	}
	return "archived"
}

// SpamText is what `report-spam` tells a person, from its result
// ({"chat", "reported", "blocked", "deleted", "left"}): what was done, and,
// when the messenger was not told, that it was not.
func SpamText(messenger string) func(res any) string {
	return func(res any) string {
		m, _ := res.(map[string]any)
		var did []string
		for _, f := range []struct{ key, word string }{{"reported", "reported"}, {"blocked", "blocked"}, {"left", "left"}} {
			if m[f.key] == true {
				did = append(did, f.word)
			}
		}
		did = append(did, "deleted")
		text := did[0]
		if len(did) > 1 {
			text = strings.Join(did[:len(did)-1], ", ") + " and " + did[len(did)-1]
		}
		text = strings.ToUpper(text[:1]) + text[1:] + " " + out.SanitizeHuman(fmt.Sprint(m["chat"]))
		if m["reported"] != true {
			text += "; " + messenger + " was not told it was spam"
		}
		return text
	}
}
