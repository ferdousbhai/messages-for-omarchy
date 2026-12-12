package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/spf13/cobra"
)

// ReactCommand is `react`: your emoji on one message, or none. Every tool
// has it with the same flags and the same output; what each says of its
// messenger is its own (Long, ChatUsage).
type ReactCommand struct {
	Long      string
	ChatUsage string // what --chat takes
	// Run puts emoji on message id of chat in place of any reaction of
	// yours there, or with emoji "" takes yours away, in the running sync
	// or with a connection of its own. It returns what a program is told:
	// {"chat", "id", "emoji"}, the chat by its id.
	Run  func(chat, id, emoji string) (any, error)
	JSON *bool     // the result is for a program
	Mode *out.Mode // how it is written then
	Out  io.Writer
}

// Cobra is the command, with its required --chat and --id, and one of
// --emoji and --remove.
func (c ReactCommand) Cobra() *cobra.Command {
	var chat, id, emoji string
	var remove bool
	cmd := &cobra.Command{
		Use:   "react",
		Short: "React to a message with an emoji, or take your reaction back",
		Long:  c.Long,
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			switch {
			case remove && emoji != "":
				return out.Usage(errors.New("--emoji and --remove don't go together: one emoji replaces your reaction, --remove takes it away"))
			case !remove:
				var err error
				if emoji, err = Emoji(emoji); err != nil {
					return err
				}
			}
			res, err := c.Run(chat, id, emoji)
			if err != nil {
				return err
			}
			m, _ := res.(map[string]any)
			what := fmt.Sprintf("%v in %v", m["id"], m["chat"])
			if *c.JSON {
				summary := "took back the reaction to " + what
				if emoji != "" {
					summary = "reacted " + emoji + " to " + what
				}
				return c.Mode.Write(c.Out, out.Result{Data: res, Summary: summary})
			}
			text := "Took back your reaction to " + what
			if emoji != "" {
				text = "Reacted " + emoji + " to " + what
			}
			_, err = fmt.Fprintln(c.Out, out.SanitizeHuman(text))
			return err
		},
	}
	cmd.Flags().StringVar(&chat, "chat", "", c.ChatUsage)
	cmd.Flags().StringVar(&id, "id", "", "the message's id")
	cmd.Flags().StringVar(&emoji, "emoji", "", "the emoji, as a phone's picker gives it (👍)")
	cmd.Flags().BoolVar(&remove, "remove", false, "take your reaction away")
	_ = cmd.MarkFlagRequired("chat")
	_ = cmd.MarkFlagRequired("id")
	return cmd
}

// Emoji is s as a reaction: one emoji, as a phone's picker gives it, with
// the space around it trimmed. Words, and anything empty, are refused; the
// messenger has the last word on which emoji it takes.
func Emoji(s string) (string, error) {
	s = strings.TrimSpace(s)
	bad := func() (string, error) {
		return "", out.Usage(fmt.Errorf("%q is not an emoji: give one emoji, such as --emoji 👍, or --remove to take your reaction back", s))
	}
	if s == "" {
		return "", out.Usage(errors.New("no emoji: give one, such as --emoji 👍, or --remove to take your reaction back"))
	}
	if len(s) > 32 { // the longest emoji (a family, a tagged flag) are under 30 bytes
		return bad()
	}
	symbol := false
	for _, r := range s {
		switch {
		case unicode.Is(unicode.So, r), r == '\u20e3': // an emoji, or the keycap around a digit
			symbol = true
		case unicode.In(r, unicode.Sk, unicode.Mn), // skin tones, variation selectors
			r == '\u200d',                            // joins the parts of one emoji
			r >= 0xe0020 && r <= 0xe007f,             // tags, as a subdivision's flag has
			r >= '0' && r <= '9', r == '#', r == '*': // keycaps
		default:
			return bad()
		}
	}
	if !symbol {
		return bad()
	}
	return s, nil
}
