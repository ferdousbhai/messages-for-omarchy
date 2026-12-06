package cli

import (
	"fmt"
	"io"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/spf13/cobra"
)

// ChatCommand is a command that does one thing to one saved chat and says
// so: `mark-read`, `archive`, `unarchive`. Every tool has them with the
// same flag and the same output; what each says of its messenger is its
// own (Short, Long, ChatUsage).
type ChatCommand struct {
	Use, Short, Long string
	ChatUsage        string // what --chat takes
	// Run does it, in the running sync or with a connection of its own, and
	// returns what the command prints for a program; its "chat" is the
	// chat's id.
	Run func(chat string) (any, error)
	// Done is the word a person reads before the chat ("Archived"), After
	// the one after it, if any ("read"), and Summary what a program is
	// told was done.
	Done, After, Summary string
	JSON                 *bool     // the result is for a program
	Mode                 *out.Mode // how it is written then
	Out                  io.Writer
}

// Cobra is the command, with its required --chat.
func (c ChatCommand) Cobra() *cobra.Command {
	var chat string
	cmd := &cobra.Command{
		Use: c.Use, Short: c.Short, Long: c.Long,
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			res, err := c.Run(chat)
			if err != nil {
				return err
			}
			if *c.JSON {
				return c.Mode.Write(c.Out, out.Result{Data: res, Summary: c.Summary})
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
