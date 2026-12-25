package main

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tg"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgarchiver"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
)

func newReactCmd(f *rootFlags) *subcmd.Command {
	cmd := cli.ReactCommand{
		Long: `Puts an emoji on a message for everyone in the chat, as reacting on Telegram
does. It takes the place of your reaction on that message, and --remove
takes it away. Anyone's message can be reacted to, your own too, but not a
line that is not a message (a service message). Telegram takes only the
emoji a chat allows: its usual set (👍 ❤️ 🔥 🤣 😢 🙏 and more), unless
the chat chose fewer or none. It refuses any other.

The message's reactions in result.json change at once, to what Telegram
then has: "reactions", and in "recent" who chose them where Telegram says.

--id is the message's id, as ` + "`tgcli messages --chat <chat> --json`" + ` and
` + "`tgcli search`" + ` print it.`,
		ChatUsage: "the chat: its title, folder name or id (user…, chat…, channel…)",
		Run: func(chat, id, emoji string) (any, error) {
			return execute(f, request{Op: "react", Account: f.account, Chat: chat, ID: id, Emoji: emoji})
		},
		JSON: &f.asJSON, Mode: &f.mode, Out: stdout,
	}.Cmd()
	addAccountFlag(cmd, f, oneAccountUsage)
	return cmd
}

// reactTarget is the saved chat and message r names, if it can be reacted
// to. Checked before connecting to Telegram, and again once connected.
func reactTarget(a *account, r request) (tgexport.PeerID, tg.PeerID, int64, error) {
	peer, err := resolveChat(a.store, r.Chat)
	if err != nil {
		return "", tg.PeerID{}, 0, err
	}
	tgPeer, ok := tgarchiver.TGPeer(peer)
	if !ok {
		return "", tg.PeerID{}, 0, fmt.Errorf("chat %s has no Telegram id", peer)
	}
	msgID, err := parseMessageID(r.ID)
	if err != nil {
		return "", tg.PeerID{}, 0, err
	}
	m, _, err := a.arc.Message(peer, msgID)
	if errors.Is(err, tgexport.ErrNotFound) {
		return "", tg.PeerID{}, 0, out.WithHint(out.NotFound(fmt.Errorf("no message %d in this chat (ids: `tgcli messages --chat <chat> --json`)", msgID)), "Nothing was changed; Try: tgcli messages --chat \"<name>\" --json")
	}
	if err != nil {
		return "", tg.PeerID{}, 0, err
	}
	if m == nil || m.Type != tgexport.TypeMessage || m.Actor != nil {
		return "", tg.PeerID{}, 0, out.WithHint(out.Usage(errors.New("that line is not a message")), "Nothing was changed")
	}
	return peer, tgPeer, msgID, nil
}

func doReact(ctx context.Context, a *account, r request) (any, error) {
	if _, _, _, err := reactTarget(a, r); err != nil {
		return nil, err
	}
	if err := a.waitConnected(ctx); err != nil {
		return nil, err
	}
	// Checked again: the message may have gone while connecting.
	peer, tgPeer, msgID, err := reactTarget(a, r)
	if err != nil {
		return nil, err
	}
	now, err := a.tg.React(ctx, tgPeer, int(msgID), r.Emoji)
	switch {
	case errors.Is(err, tg.ErrEditNotFound):
		return nil, out.NotFound(err)
	case errors.Is(err, tg.ErrReactionInvalid), errors.Is(err, tg.ErrReactNotAllowed):
		return nil, out.Usage(err)
	case err != nil:
		return nil, err
	}
	if now != nil {
		if err := a.arc.RecordReactions(*now); err != nil {
			return nil, fmt.Errorf("reacted on Telegram, but not saved: %w", err)
		}
	}
	return map[string]any{"chat": string(peer), "id": strconv.FormatInt(msgID, 10), "emoji": r.Emoji}, nil
}
