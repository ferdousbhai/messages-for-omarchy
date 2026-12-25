package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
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

// Cmd is the command, with its required --chat and --id, and one of
// --emoji and --remove.
func (c ReactCommand) Cmd() *subcmd.Command {
	var chat, id, emoji string
	var remove bool
	cmd := &subcmd.Command{
		Use:   "react",
		Short: "React to a message with an emoji, or take your reaction back",
		Long:  c.Long,
		Args:  subcmd.NoArgs,
		RunE: func(cmd *subcmd.Command, _ []string) error {
			hint := fmt.Sprintf("Nothing was changed; Try: %s --chat \"<name>\" --id <msg-id> --emoji 👍 (or --remove)", cmd.CommandPath())
			switch {
			case remove && emoji != "":
				return out.WithHint(out.Usage(errors.New("--emoji and --remove don't go together: one emoji replaces your reaction, --remove takes it away")), hint)
			case !remove:
				var err error
				if emoji, err = Emoji(emoji); err != nil {
					return out.WithHint(err, hint)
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
// the space around it trimmed. Words, multiple emoji, and anything empty are
// refused; the messenger has the last word on which emoji it takes.
func Emoji(s string) (string, error) {
	s = strings.TrimSpace(s)
	bad := func() (string, error) {
		return "", out.Usage(fmt.Errorf("%q is not an emoji: give one emoji, such as --emoji 👍, or --remove to take your reaction back", s))
	}
	if s == "" {
		return "", out.Usage(errors.New("no emoji: give one, such as --emoji 👍, or --remove to take your reaction back"))
	}
	if !utf8.ValidString(s) || !isSingleEmoji([]rune(s)) {
		return bad()
	}
	return s, nil
}

func isRegionalIndicator(r rune) bool { return r >= 0x1f1e6 && r <= 0x1f1ff }
func isSkinTone(r rune) bool          { return r >= 0x1f3fb && r <= 0x1f3ff }
func isKeycapBase(r rune) bool        { return (r >= '0' && r <= '9') || r == '#' || r == '*' }

func isEmojiBase(r rune) bool {
	if r == utf8.RuneError || isRegionalIndicator(r) {
		return false
	}
	if unicode.Is(unicode.So, r) {
		return true
	}
	// The Unicode Emoji characters outside category So (besides keycap bases).
	switch r {
	case '\u203c', '\u2049', '\u2139', '\u2194', '\u25fb', '\u25fc', '\u25fd', '\u25fe', '\u3030', '\u303d':
		return true
	}
	return false
}

// isSingleEmoji reports whether rs is one emoji cluster: a keycap sequence,
// a two-indicator country flag, or one or more emoji parts joined by ZWJ
// (each with optional skin tone, variation selector, or subdivision tags).
func isSingleEmoji(rs []rune) bool {
	if len(rs) == 0 {
		return false
	}
	if isKeycapBase(rs[0]) {
		switch len(rs) {
		case 2:
			return rs[1] == '\u20e3'
		case 3:
			return rs[1] == '\ufe0f' && rs[2] == '\u20e3'
		default:
			return false
		}
	}
	if isRegionalIndicator(rs[0]) {
		return len(rs) == 2 && isRegionalIndicator(rs[1])
	}
	for i := 0; ; {
		if i >= len(rs) || !isEmojiBase(rs[i]) {
			return false
		}
		i++
		for i < len(rs) && (isSkinTone(rs[i]) || unicode.Is(unicode.Mn, rs[i])) {
			i++
		}
		if i < len(rs) && rs[i] >= 0xe0020 && rs[i] <= 0xe007e {
			for i < len(rs) && rs[i] >= 0xe0020 && rs[i] <= 0xe007e {
				i++
			}
			if i >= len(rs) || rs[i] != 0xe007f {
				return false
			}
			i++
		}
		if i == len(rs) {
			return true
		}
		if rs[i] != '\u200d' {
			return false
		}
		i++
	}
}
