package main

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/backuppb"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sig"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigarchiver"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigexport"
)

func newEditCmd(f *rootFlags) *subcmd.Command {
	var chat, id, message string
	var escapes bool
	cmd := &subcmd.Command{
		Use:   "edit",
		Short: "Change the text of a message you sent, as editing it on Signal does",
		Long: `Changes the text of one of your own text messages for everyone in the chat,
as "Edit" on Signal does: their clients show the new text, marked edited,
and so does main.jsonl here. Signal takes up to 10 edits within 24 hours
of when the message was first sent (no time or count limit in Note to Self);
older or over-edited messages are refused, as are someone else's messages,
deleted messages, messages with a file, and chats with disappearing messages on.

--id is the message's id, as ` + "`sigcli messages --chat <chat> --json`" + ` and
` + "`sigcli search`" + ` print it ("from_me": true).`,
		Args: subcmd.NoArgs,
		RunE: func(*subcmd.Command, []string) error {
			if escapes {
				message = cli.UnescapeMessage(message)
			}
			res, err := execute(f, request{Op: "edit", Account: f.account, Chat: chat, ID: id, Text: message})
			return cli.PrintEdited(stdout, &f.mode, f.asJSON, res, err)
		},
	}
	addAccountFlag(cmd, f, "the Signal account the chat is in, needed when several are linked")
	cmd.Flags().StringVar(&chat, "chat", "", "the chat: its id or its name (case does not matter)")
	cmd.Flags().StringVar(&id, "id", "", "the message's id")
	cmd.Flags().StringVar(&message, "message", "", "the new text")
	cmd.Flags().BoolVar(&escapes, "message-escapes", false, `interpret \n, \r and \t in --message`)
	_ = cmd.MarkFlagRequired("chat")
	_ = cmd.MarkFlagRequired("id")
	_ = cmd.MarkFlagRequired("message")
	return cmd
}

var editNow = time.Now

func parseItemKey(raw string) (sigexport.ItemKey, error) {
	raw = strings.TrimSpace(raw)
	left, right, ok := strings.Cut(raw, "-")
	if !ok {
		return sigexport.ItemKey{}, out.WithHint(out.NotFound(fmt.Errorf("no message %q in this chat (ids: `sigcli messages --chat <chat> --json`)", raw)), "Nothing was changed; Try: sigcli messages --chat \"<name>\" --json")
	}
	sent, err1 := strconv.ParseUint(left, 10, 64)
	author, err2 := strconv.ParseUint(right, 10, 64)
	if err1 != nil || err2 != nil || sent == 0 || author == 0 {
		return sigexport.ItemKey{}, out.WithHint(out.NotFound(fmt.Errorf("no message %q in this chat (ids: `sigcli messages --chat <chat> --json`)", raw)), "Nothing was changed; Try: sigcli messages --chat \"<name>\" --json")
	}
	return sigexport.ItemKey{Author: author, Sent: sent}, nil
}

type editPlan struct {
	chatID uint64
	to     sig.Chat
	label  string
	item   *backuppb.ChatItem
	isSelf bool
}

// editTarget resolves and validates the message r names at now. Called before
// connecting to Signal, and again once connected.
func editTarget(a *account, r request, now time.Time) (editPlan, error) {
	if !a.arc.Ready() {
		return editPlan{}, errors.New("the account's message history is still being transferred; try again when `sigcli doctor` no longer says so")
	}
	if strings.TrimSpace(r.Text) == "" {
		return editPlan{}, out.WithHint(out.Usage(errors.New("the new text is empty; to take a message back, delete it on your phone")), "Nothing was edited; pass non-empty --message text")
	}
	chatID, err := savedID(a, r.Chat)
	if err != nil {
		return editPlan{}, err
	}
	c, ok := a.store.Chat(chatID)
	if !ok {
		return editPlan{}, noSavedChat(r.Chat)
	}
	rec, ok := a.store.Recipient(c.RecipientId)
	if !ok {
		return editPlan{}, noSavedChat(r.Chat)
	}
	to, ok := sigarchiver.Target(a.store, rec, strings.ToLower(a.ID))
	if !ok {
		return editPlan{}, out.Usage(fmt.Errorf("chat %s can't be written to", sigarchiver.Name(rec)))
	}
	key, err := parseItemKey(r.ID)
	if err != nil {
		return editPlan{}, err
	}
	it, ok, err := a.store.Item(key)
	if err != nil {
		return editPlan{}, err
	}
	if !ok || it.ChatId != chatID {
		return editPlan{}, out.WithHint(out.NotFound(fmt.Errorf("no message %q in this chat (ids: `sigcli messages --chat <chat> --json`)", strings.TrimSpace(r.ID))), "Nothing was edited; Try: sigcli messages --chat \"<name>\" --json")
	}
	isSelf := rec.GetSelf() != nil
	if err := editable(it, a.store.SelfID(), isSelf, a.arc.TimerOn(chatID), now); err != nil {
		return editPlan{}, err
	}
	return editPlan{chatID: chatID, to: to, label: sigarchiver.Name(rec), item: it, isSelf: isSelf}, nil
}

// editable says why it can't be edited at now, if it can't.
func editable(it *backuppb.ChatItem, selfID uint64, isSelf, timerOn bool, now time.Time) error {
	switch {
	case it == nil:
		return out.WithHint(out.Usage(errors.New("that message can't be edited here")), "Nothing was edited")
	case it.AuthorId != selfID:
		return out.WithHint(out.Usage(errors.New("only your own messages can be edited")), "Nothing was edited; pick one of your own messages (from_me: true)")
	case it.GetRemoteDeletedMessage() != nil || it.GetAdminDeletedMessage() != nil:
		return out.WithHint(out.Usage(errors.New("that message was deleted")), "Nothing was edited")
	case it.GetUpdateMessage() != nil:
		return out.WithHint(out.Usage(errors.New("that line is not a message")), "Nothing was edited")
	}
	std := it.GetStandardMessage()
	if std == nil {
		return out.WithHint(out.Usage(errors.New("only a text message can be edited here")), "Nothing was edited")
	}
	if len(std.Attachments) > 0 || std.LongText != nil {
		return out.WithHint(out.Usage(errors.New("that message has a file; only a text message can be edited here")), "Nothing was edited")
	}
	if timerOn {
		return out.WithHint(out.Usage(sig.ErrDisappearing), "Nothing was edited")
	}
	if !isSelf {
		orig := time.UnixMilli(int64(sigarchiver.OrigSent(it)))
		if now.Sub(orig) > sig.EditWindow {
			return out.WithHint(out.Usage(fmt.Errorf("that message was sent at %s, more than %v hours ago: Signal no longer takes an edit to it",
				orig.Format("2006-01-02 15:04"), sig.EditWindow.Hours())), "Nothing was edited; send a follow-up with `sigcli send text` instead")
		}
		if len(it.Revisions) >= sig.MaxEdits {
			return out.WithHint(out.Usage(fmt.Errorf("Signal allows at most %d edits to a message", sig.MaxEdits)), "Nothing was edited; send a follow-up with `sigcli send text` instead")
		}
	}
	return nil
}

// authorACI is the ACI of recipient id of the account's file, as Signal
// names a message's author: "" for one that has none (a group, a release
// notes chat).
func authorACI(a *account, id uint64) string {
	return authorACIInStore(a.store, a.ID, id)
}

func quoteForEdit(a *account, std *backuppb.StandardMessage) *sig.Quote {
	q := std.GetQuote()
	if q == nil || q.GetTargetSentTimestamp() == 0 {
		return nil
	}
	aci := authorACI(a, q.GetAuthorId())
	if aci == "" {
		return nil
	}
	return &sig.Quote{
		Target: sig.Target{AuthorACI: aci, Sent: q.GetTargetSentTimestamp()},
		Text:   q.GetText().GetBody(),
	}
}

func doEdit(ctx context.Context, a *account, r request) (any, error) {
	if _, err := editTarget(a, r, editNow()); err != nil {
		return nil, err
	}
	if err := a.waitConnected(ctx); err != nil {
		return nil, err
	}
	// Checked again: waiting to connect may have crossed the edit window.
	plan, err := editTarget(a, r, editNow())
	if err != nil {
		return nil, err
	}
	msg := sig.Outgoing{
		Text:  r.Text,
		Quote: quoteForEdit(a, plan.item.GetStandardMessage()),
	}
	if !plan.to.IsGroup() {
		var known bool
		if msg.ExpireTimer, msg.ExpireTimerVersion, known = a.arc.ChatTimer(plan.to); !known {
			return nil, fmt.Errorf("not edited: sigcli has not yet seen whether the chat with %s has disappearing messages on, and an edit without the chat's timer could turn the timer off for both of you", out.SanitizeHuman(plan.label))
		}
		if msg.ExpireTimer > 0 {
			return nil, out.Usage(sig.ErrDisappearing)
		}
	}
	targetSent := plan.item.DateSent
	sent, err := a.sig.Edit(ctx, plan.to, targetSent, msg)
	if err != nil {
		if errors.Is(err, sig.ErrDisappearing) {
			return nil, out.Usage(err)
		}
		return nil, err
	}
	if err := a.arc.RecordEdit(plan.to, targetSent, r.Text, sent); err != nil {
		return nil, fmt.Errorf("edited on Signal, but not saved: %w", err)
	}
	stableID := fmt.Sprintf("%d-%d", sigarchiver.OrigSent(plan.item), plan.item.AuthorId)
	return map[string]any{"chat": strconv.FormatUint(plan.chatID, 10), "id": stableID, "edited": true}, nil
}
