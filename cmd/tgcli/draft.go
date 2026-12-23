package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/draft"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tg"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgaccounts"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgarchiver"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
)

// newDraftCmd is `tgcli draft` (internal/draft). A draft of text is the
// chat's own draft on Telegram, which every device of the account shows:
// writing, changing and deleting one goes to Telegram first (through the
// running sync, or a connection of its own) and then into the account's
// drafts file, which is what `draft list` and `draft show` read. Telegram's
// draft holds no file tgcli could send later, so a draft with a file is in
// that file alone.
func newDraftCmd(f *rootFlags) *subcmd.Command {
	accounts := func(sel string) ([]draft.Account, error) {
		reg, list, err := savedAccounts(f, sel)
		if err != nil {
			return nil, err
		}
		var accts []draft.Account
		for _, a := range list {
			accts = append(accts, draft.Account{Name: a.Folder, Store: tgarchiver.OpenDrafts(reg.Root(a))})
		}
		return accts, nil
	}
	// store is the drafts of the account whose folder is name.
	store := func(name string) (*draft.Store, error) {
		accts, err := accounts(name)
		if err != nil {
			return nil, err
		}
		for _, a := range accts {
			if a.Name == name {
				return a.Store, nil
			}
		}
		return nil, out.NotFound(fmt.Errorf("no account folder %q", name))
	}
	return draft.Command{
		Tool: "tgcli", Messenger: "Telegram", AccountEnv: "TGCLI_ACCOUNT",
		ToUsage: "@username, phone number (+14155551212), saved chat name, folder, or id",
		JSON:    &f.asJSON, Mode: &f.mode, Out: stdout,
		Accounts: accounts,
		ListIPC: func(sel string) ([]draft.Row, bool, error) {
			var rows []draft.Row
			handled, err := cli.TryRead(context.Background(), f.storeDir, request{
				Op: "drafts", Account: sel, Dir: f.dir,
			}, &rows)
			return rows, handled, err
		},
		Find: func(sel, to string) (string, draft.Chat, error) {
			c, err := findSaved(f, sel, to)
			if err == nil {
				info, _ := c.store.Info(c.peer)
				return c.Folder, draft.Chat{ID: string(c.peer), Name: chatName(info)}, nil
			}
			if out.ExitCode(err) != out.ExitNotFound || errors.Is(err, tgaccounts.ErrNoSuch) {
				return "", draft.Chat{}, err
			}
			target, ok := normalizeDirectTelegramTarget(to)
			if !ok {
				return "", draft.Chat{}, err
			}
			reg, rerr := loadRegistry(f, false)
			if rerr != nil {
				return "", draft.Chat{}, rerr
			}
			a, aerr := selectAccount(reg, sel)
			if aerr != nil {
				return "", draft.Chat{}, aerr
			}
			return a.Folder, draft.Chat{ID: target, Name: target}, nil
		},
		CheckReplyTo: func(account, chat, id string) error {
			return checkReplyTarget(f, account, chat, id)
		},
		Save: func(account string, d draft.Draft, rev string) (draft.Draft, bool, error) {
			s, err := store(account)
			if err != nil {
				return d, false, err
			}
			// An unsaved target (@username or +phone) has no saved Telegram peer
			// yet, so its draft stays local-only until sent through resolveRecipient.
			if _, isSavedPeer := tgarchiver.TGPeer(tgexport.PeerID(d.Chat)); !isSavedPeer {
				d.Cloud = false
				_, replaced, err := s.SetIf(d, rev)
				return d, replaced, err
			}
			if d.File != "" {
				// On this computer alone: Telegram is only asked when it
				// holds the draft this one replaces.
				if had, _, err := s.Get(d.Chat); err != nil {
					return d, false, err
				} else if !had.Cloud {
					d.Cloud = false
					_, replaced, err := s.SetIf(d, rev)
					return d, replaced, err
				}
			}
			res, err := execute(f, request{Op: "draft", Account: account, Chat: d.Chat, Name: d.Name, Text: d.Text, File: d.File, ReplyTo: d.ReplyTo, Rev: rev})
			if err != nil {
				return d, false, err
			}
			var reply draftReply
			if b, err := json.Marshal(res); err != nil || json.Unmarshal(b, &reply) != nil || reply.Draft.Chat == "" {
				return d, false, errors.New("the draft was saved, but tgcli's answer could not be read")
			}
			return reply.Draft, reply.Replaced, nil
		},
		Remove: func(account string, d draft.Draft) error {
			if !d.Cloud {
				s, err := store(account)
				if err != nil {
					return err
				}
				_, err = s.Delete(d.Chat)
				return err
			}
			_, err := execute(f, request{Op: "undraft", Account: account, Chat: d.Chat})
			return err
		},
		Send: func(account string, d draft.Draft) (any, error) {
			return execute(f, request{Op: "send", Account: account, To: d.Chat, Text: d.Text, File: d.File, Caption: d.Text, ReplyTo: d.ReplyTo, Undraft: d.Cloud})
		},
	}.Cmd()
}

// draftReply is what the "draft" request answers.
type draftReply struct {
	Draft    draft.Draft `json:"draft"`
	Replaced bool        `json:"replaced"`
}

// doDraft writes a chat's draft ("draft") or takes it away ("undraft"): text
// is Telegram's draft too, and a draft with a file takes Telegram's away, as
// one draft a chat is the rule. A draft is written in the account's file
// first, and only while the chat's draft is still revision r.Rev of it when
// that is given (the check and the writing are one step, draft.Store.SetIf),
// then on Telegram: one the sync wrote meanwhile is left as it is, here and
// there. If Telegram refuses it, the draft it replaced is put back.
func doDraft(ctx context.Context, a *account, r request) (any, error) {
	peer, err := connectedChat(ctx, a, r)
	if err != nil {
		return nil, err
	}
	id, ok := tgarchiver.TGPeer(peer)
	if !ok {
		return nil, fmt.Errorf("%s is no chat a draft can be saved for", peer)
	}
	replyID := 0
	if rawReply := strings.TrimSpace(r.ReplyTo); r.Op == "draft" && rawReply != "" {
		replyID, err = replyTargetForAccount(a, peer, rawReply)
		if err != nil {
			return nil, err
		}
	}
	replyStr := ""
	if replyID > 0 {
		replyStr = strconv.Itoa(replyID)
	}
	d := draft.Draft{Chat: string(peer), Name: r.Name, Text: r.Text, File: r.File, ReplyTo: replyStr, At: time.Now().UnixMilli()}
	cloud, cloudReply := "", 0
	if r.Op == "draft" && r.File == "" {
		cloud, cloudReply, d.Cloud = r.Text, replyID, true
	}
	done := a.arc.DraftWriting(tgexport.PeerID(d.Chat))
	defer done()
	if r.Op == "undraft" {
		if err := a.tg.SaveDraft(ctx, id, "", 0); err != nil {
			return nil, err
		}
		_, err := a.arc.Drafts().Delete(d.Chat)
		return map[string]any{"chat": d.Chat}, err
	}
	drafts := a.arc.Drafts()
	was, replaced, err := drafts.SetIf(d, r.Rev)
	if errors.Is(err, draft.ErrChanged) {
		return nil, draft.Changed()
	}
	if err != nil {
		return nil, err
	}
	if err := a.tg.SaveDraft(ctx, id, cloud, cloudReply); err != nil {
		// Put back only over this draft: one written since stays.
		var back error
		if replaced {
			_, _, back = drafts.SetIf(was, d.Rev())
		} else {
			_, _, back = drafts.Take(d.Chat, d.Rev())
		}
		if back != nil && !errors.Is(back, draft.ErrChanged) {
			return nil, fmt.Errorf("%w (and the draft before it could not be put back: %v)", err, back)
		}
		return nil, err
	}
	return draftReply{Draft: d, Replaced: replaced}, nil
}

// undraft takes Telegram's draft of a chat away once it was sent, and what
// the sync wrote down of it meanwhile. A draft Telegram keeps would come
// back here as one still to send, so that is said.
func undraft(ctx context.Context, a *account, res map[string]any, chat string) {
	id, ok := tgarchiver.TGPeer(tgexport.PeerID(chat))
	if !ok {
		return
	}
	done := a.arc.DraftWriting(tgexport.PeerID(chat))
	defer done()
	if err := a.tg.SaveDraft(ctx, id, "", 0); err != nil {
		res["warning"] = fmt.Sprintf("sent, but the draft is still on Telegram (%v): delete it there, or it shows as a draft again", err)
		return
	}
	if _, err := a.arc.Drafts().Seen(chat, "", "", time.Now()); err != nil {
		res["warning"] = fmt.Sprintf("sent, but the draft could not be removed here: %v", err)
	}
}

// draftIsCurrent refuses to send a draft of Telegram's that is not the one
// Telegram has now. The account's file is only as new as the last sync: a
// draft rewritten on the phone since must not go out as it was, and one
// that went there (sent, or deleted) must not go out at all. What Telegram
// has instead is written down, to be read before it is sent.
func draftIsCurrent(ctx context.Context, a *account, peer tg.PeerID, text string, replyTo int) error {
	now, nowReply, at, err := a.tg.Draft(ctx, peer)
	if err != nil {
		return err
	}
	switch {
	case strings.TrimSpace(now) == strings.TrimSpace(text) && nowReply == replyTo:
		return nil
	case now == "":
		return draft.Gone(errors.New("the chat has no draft on Telegram any more: it was sent or deleted on another device"))
	}
	if at.IsZero() {
		at = time.Now()
	}
	a.arc.DraftSeen(peer, now, nowReply, at)
	return errors.New("the draft was changed on another device since tgcli last saw it; what it says now is the draft here too: read it (`tgcli draft show`) before sending it")
}
