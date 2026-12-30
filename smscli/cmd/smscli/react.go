package main

import (
	"context"

	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
	"github.com/ferdousbhai/messages-for-omarchy/smscli/internal/smsarchiver"
)

func newReactCmd(f *rootFlags) *subcmd.Command {
	cmd := cli.ReactCommand{
		Long: `Puts an emoji on a message for everyone in the chat, as reacting in Google
Messages does. It takes the place of your reaction on that message, and
--remove takes it away. Only an RCS message takes one: on a text message it
would go out as a message of its own, so that is refused.

--id is the message's id, as ` + "`smscli messages --chat <chat> --json`" + ` and
` + "`smscli search`" + ` print it.`,
		ChatUsage: "the chat: its id or its name (case does not matter)",
		Run: func(chat, id, emoji string) (any, error) {
			return execute(f, request{Op: "react", Account: f.account, Chat: chat, ID: id, Emoji: emoji})
		},
		JSON: &f.asJSON, Mode: &f.mode, Out: stdout,
	}.Cmd()
	addAccountFlag(cmd, f, "the phone the chat is on, needed when several are paired")
	return cmd
}

// reactTarget is the chat of the message r names, if it takes a reaction,
// and the one you have on it.
func (s saved) reactTarget(r request) (chat, had string, err error) {
	if chat, err = s.chatID(r.Chat); err != nil {
		return "", "", err
	}
	had, err = smsarchiver.CheckReact(s.ar, s.state, chat, r.ID)
	return chat, had, err
}

func doReact(ctx context.Context, a *account, r request) (any, error) {
	chat, _, err := a.saved().reactTarget(r)
	if err != nil {
		return nil, err
	}
	if err := a.waitConnected(ctx); err != nil {
		return nil, err
	}
	if err := a.arc.React(ctx, chat, r.ID, r.Emoji); err != nil {
		return nil, err
	}
	return map[string]any{"chat": chat, "id": r.ID, "emoji": r.Emoji}, nil
}
