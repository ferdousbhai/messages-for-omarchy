package main

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sig"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigarchiver"
)

func newReactCmd(f *rootFlags) *subcmd.Command {
	cmd := cli.ReactCommand{
		Long: `Puts an emoji on a message for everyone in the chat, as reacting on Signal
does. It takes the place of your reaction on that message, and --remove
takes it away. Anyone's message can be reacted to, your own too, but not a
deleted message or a line that is not a message.

The message's "reactions" in main.jsonl change at once.

--id is the message's id, as ` + "`sigcli messages --chat <chat> --json`" + ` and
` + "`sigcli search`" + ` print it.`,
		ChatUsage: "the chat: its id or its name (case does not matter)",
		Run: func(chat, id, emoji string) (any, error) {
			return execute(f, request{Op: "react", Account: f.account, Chat: chat, ID: id, Emoji: emoji})
		},
		JSON: &f.asJSON, Mode: &f.mode, Out: stdout,
	}.Cmd()
	addAccountFlag(cmd, f, "the Signal account the chat is in, needed when several are linked")
	return cmd
}

// reactPlan is a message to react to, as Signal names it.
type reactPlan struct {
	chatID uint64
	to     sig.Chat
	target sig.Target
	id     string // as `messages` prints it
	mine   string // the account's reaction on it now; "" for none
}

// reactTarget resolves the message r names, if it can be reacted to.
// Called before connecting to Signal, and again once connected.
func reactTarget(a *account, r request) (reactPlan, error) {
	if !a.arc.Ready() {
		return reactPlan{}, errors.New("the account's message history is still being transferred; try again when `sigcli doctor` no longer says so")
	}
	chatID, err := savedID(a, r.Chat)
	if err != nil {
		return reactPlan{}, err
	}
	c, ok := a.store.Chat(chatID)
	if !ok {
		return reactPlan{}, noSavedChat(r.Chat)
	}
	rec, ok := a.store.Recipient(c.RecipientId)
	if !ok {
		return reactPlan{}, noSavedChat(r.Chat)
	}
	to, ok := sigarchiver.Target(a.store, rec, strings.ToLower(a.ID))
	if !ok {
		return reactPlan{}, out.Usage(fmt.Errorf("chat %s can't be written to", sigarchiver.Name(rec)))
	}
	key, err := parseItemKey(r.ID)
	if err != nil {
		return reactPlan{}, err
	}
	it, ok, err := a.store.Item(key)
	if err != nil {
		return reactPlan{}, err
	}
	if !ok || it.ChatId != chatID {
		return reactPlan{}, out.WithHint(out.NotFound(fmt.Errorf("no message %q in this chat (ids: `sigcli messages --chat <chat> --json`)", strings.TrimSpace(r.ID))), "Nothing was changed; Try: sigcli messages --chat \"<name>\" --json")
	}
	list := sigarchiver.Reactions(it)
	switch {
	case it.GetRemoteDeletedMessage() != nil || it.GetAdminDeletedMessage() != nil:
		return reactPlan{}, out.WithHint(out.Usage(errors.New("that message was deleted")), "Nothing was changed")
	case list == nil:
		return reactPlan{}, out.WithHint(out.Usage(errors.New("that line is not a message")), "Nothing was changed")
	}
	aci := authorACI(a, it.AuthorId)
	if aci == "" {
		return reactPlan{}, errors.New("who wrote that message is not saved, and Signal needs it to place a reaction")
	}
	plan := reactPlan{
		chatID: chatID, to: to,
		target: sig.Target{AuthorACI: aci, Sent: sigarchiver.OrigSent(it)},
		id:     fmt.Sprintf("%d-%d", sigarchiver.OrigSent(it), it.AuthorId),
	}
	for _, re := range *list {
		if re.AuthorId == a.store.SelfID() {
			plan.mine = re.Emoji
		}
	}
	return plan, nil
}

func doReact(ctx context.Context, a *account, r request) (any, error) {
	if _, err := reactTarget(a, r); err != nil {
		return nil, err
	}
	if err := a.waitConnected(ctx); err != nil {
		return nil, err
	}
	// Checked again: the message may have gone while connecting.
	plan, err := reactTarget(a, r)
	if err != nil {
		return nil, err
	}
	done := map[string]any{"chat": strconv.FormatUint(plan.chatID, 10), "id": plan.id, "emoji": r.Emoji}
	// Signal takes a reaction away by naming it: none of yours, none to take.
	emoji, remove := r.Emoji, r.Emoji == ""
	if remove {
		if plan.mine == "" {
			return done, nil
		}
		emoji = plan.mine
	}
	sent, err := a.sig.React(ctx, plan.to, plan.target, emoji, remove)
	if err != nil {
		return nil, err
	}
	if err := a.arc.RecordReaction(plan.to, plan.target, emoji, remove, sent); err != nil {
		return nil, fmt.Errorf("reacted on Signal, but not saved: %w", err)
	}
	return done, nil
}
