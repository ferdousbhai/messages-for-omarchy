package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"unicode"

	"github.com/ferdousbhai/messages-for-omarchy/internal/accounts"
	"github.com/ferdousbhai/messages-for-omarchy/internal/archiver"
	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/draft"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/subcmd"

	"go.mau.fi/whatsmeow/types"
)

// newDraftCmd is `wacli draft` (internal/draft): WhatsApp has no draft its
// devices share, so a draft is in the account's bookkeeping folder alone.
func newDraftCmd(f *rootFlags) *subcmd.Command {
	return draft.Command{
		Tool: "wacli", Messenger: "WhatsApp", AccountEnv: "WACLI_ACCOUNT",
		ToUsage: "phone number (+14155551212), JID, or saved chat name",
		JSON:    &f.asJSON, Mode: &f.mode, Out: os.Stdout,
		ListIPC: func(sel string) ([]draft.Row, bool, error) {
			var rows []draft.Row
			handled, err := cli.TryRead(context.Background(), f.storeDir, request{
				Op: "drafts", Account: sel, Dir: f.archiveDir,
			}, &rows)
			return rows, handled, err
		},
		Accounts: func(sel string) ([]draft.Account, error) {
			reg, list, err := savedAccounts(f, sel)
			if err != nil {
				return nil, err
			}
			var accts []draft.Account
			for _, a := range list {
				accts = append(accts, draft.Account{Name: a.Folder, Store: archiver.OpenDrafts(reg.ArchiveRoot(a))})
			}
			return accts, nil
		},
		Find: func(sel, to string) (string, draft.Chat, error) {
			return findDraftTarget(f, sel, to)
		},
		CheckReplyTo: func(account, chat, id string) error {
			return checkReplyTarget(f, account, chat, id)
		},
		Send: func(account string, d draft.Draft) (any, error) {
			r := request{Op: "send", Account: account, To: d.Chat, Text: d.Text, ReplyTo: d.ReplyTo}
			if d.File != "" {
				r.Text, r.File, r.Caption = "", d.File, d.Text
			}
			return sendDraft(f, r)
		},
	}.Cmd()
}

// findDraftTarget resolves a saved chat first, and falls back to an unsaved
// phone number or JID (as `wacli send` accepts) in the selected account.
func findDraftTarget(f *rootFlags, sel, to string) (string, draft.Chat, error) {
	c, err := findSaved(f, sel, to)
	if err == nil {
		info, _ := c.ar.Info(c.jid.String())
		return c.Folder, draft.Chat{ID: info.JID, Name: info.Name}, nil
	}
	if out.ExitCode(err) != out.ExitNotFound || errors.Is(err, accounts.ErrNoSuch) {
		return "", draft.Chat{}, err
	}
	reg, rerr := readRegistry(f)
	if rerr != nil {
		return "", draft.Chat{}, rerr
	}
	a, aerr := selectAccount(reg, sel)
	if aerr != nil {
		return "", draft.Chat{}, aerr
	}
	ar, oerr := f.openArchive(reg, a, true)
	if oerr != nil {
		return "", draft.Chat{}, fmt.Errorf("%s: %w", a.Label(), oerr)
	}
	jid, jerr := resolveChat(ar, to, nil)
	if jerr != nil {
		return "", draft.Chat{}, jerr
	}
	id := jid.String()
	if jid.User == "" || jid.Server == "" || strings.ContainsAny(id, "/#") || strings.ContainsFunc(id, unicode.IsControl) {
		return "", draft.Chat{}, out.Usage(fmt.Errorf("invalid recipient %q", to))
	}
	name := id
	if info, ok := ar.Info(id); ok {
		name = info.Name
	} else if jid.Server == types.DefaultUserServer && jid.User != "" {
		name = "+" + jid.User
	}
	return a.Folder, draft.Chat{ID: id, Name: name}, nil
}

// sendDraft is how a draft goes out: as `wacli send` sends (a variable for
// tests, which never connect).
var sendDraft = execute
