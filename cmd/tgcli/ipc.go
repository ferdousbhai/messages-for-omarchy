package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/delegate"
	"github.com/ferdousbhai/messages-for-omarchy/internal/draft"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgaccounts"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgarchiver"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
)

// request is a unit of work a command can run itself or hand to a running
// `tgcli sync --follow`, which owns the Telegram connections.
type request struct {
	Op      string `json:"op"`                // send | edit | react | draft | undraft | backfill | read | block | archive | delete-chat | report-spam | watch | chats | messages | drafts
	Account string `json:"account,omitempty"` // --account: a number or account folder; "" with one account (all, for watch/chats/messages/drafts)
	Dir     string `json:"dir,omitempty"`     // chats, messages, drafts: archive folder the caller expects

	To      string `json:"to,omitempty"`
	Text    string `json:"text,omitempty"`
	File    string `json:"file,omitempty"`
	Caption string `json:"caption,omitempty"`
	ReplyTo string `json:"reply_to,omitempty"`
	Undraft bool   `json:"undraft,omitempty"` // send: what is sent is the chat's draft on Telegram, which goes with it
	Name    string `json:"name,omitempty"`    // draft: the chat's name
	Rev     string `json:"rev,omitempty"`     // draft: change only this revision of the chat's draft (draft.Draft.Rev)

	Chat     string `json:"chat,omitempty"`
	ID       string `json:"id,omitempty"`    // edit, react: the message's id
	Emoji    string `json:"emoji,omitempty"` // react: the emoji; "" takes yours away
	Undo     bool   `json:"undo,omitempty"`  // archive: take the chat out of the archive
	All      bool   `json:"all,omitempty"`
	Requests int    `json:"requests,omitempty"`

	Query  string `json:"query,omitempty"`  // chats: filter by name, folder or id
	Before int64  `json:"before,omitempty"` // messages: only messages sent at or before this time (unix ms)
	Limit  int    `json:"limit,omitempty"`  // messages: how many messages at most (0: all)
	Since  int64  `json:"since,omitempty"`  // watch: unix ms to catch up from
}

func (r request) run(ctx context.Context, s *session) (any, error) {
	switch r.Op {
	case "chats", "messages", "drafts":
		if r.Dir != "" && s.f != nil && filepath.Clean(r.Dir) != filepath.Clean(s.f.dir) {
			return nil, cli.ErrDirMismatch
		}
		switch r.Op {
		case "chats":
			return doChats(s, r)
		case "messages":
			return doMessages(s, r)
		case "drafts":
			return doDrafts(s, r)
		}
	case "send", "edit", "react", "draft", "undraft", "backfill", "read", "block", "archive", "delete-chat", "report-spam":
	default:
		return nil, fmt.Errorf("unknown op %q", r.Op)
	}
	a, err := s.account(r.Account)
	if err != nil {
		return nil, err
	}
	switch r.Op {
	case "send":
		return doSend(ctx, a, r)
	case "edit":
		return doEdit(ctx, a, r)
	case "react":
		return doReact(ctx, a, r)
	case "draft", "undraft":
		return doDraft(ctx, a, r)
	case "read":
		return doMarkRead(ctx, a, r)
	case "block":
		return doBlock(ctx, a, r)
	case "archive":
		return doArchive(ctx, a, r)
	case "delete-chat", "report-spam":
		return doDeleteChat(ctx, a, r)
	}
	return doBackfill(ctx, a, r)
}

// selectAccounts returns the open accounts sel names (all for ""), matching
// savedAccounts for read-only IPC operations.
func (s *session) selectAccounts(sel string) ([]*account, error) {
	list, err := s.reg.Filter(sel)
	if errors.Is(err, tgaccounts.ErrNone) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]*account, len(s.accounts))
	for _, a := range s.accounts {
		byID[a.ID] = a
	}
	accts := make([]*account, 0, len(list))
	for _, a := range list {
		if acct, ok := byID[a.ID]; ok {
			accts = append(accts, acct)
		}
	}
	return accts, nil
}

func doChats(s *session, r request) ([]chatRow, error) {
	accts, err := s.selectAccounts(r.Account)
	if err != nil {
		return nil, err
	}
	rows := []chatRow{}
	now := time.Now()
	for _, a := range accts {
		var unread, quiet, archived map[tgexport.PeerID]bool
		if a.arc != nil {
			a.arc.Flush()
			unread, quiet, archived = a.arc.ReadState(now)
		} else {
			if unread, quiet, archived, err = tgarchiver.SavedReadState(a.store.Root(), now); err != nil {
				return nil, fmt.Errorf("%s: %w", a.Label(), err)
			}
		}
		rows = appendChatRows(rows, a.Account, a.store, unread, quiet, archived, r.Query)
	}
	return rows, nil
}

func doMessages(s *session, r request) ([]watch.Line, error) {
	accts, err := s.selectAccounts(r.Account)
	if err != nil {
		return nil, err
	}
	type hit struct {
		acct *account
		peer tgexport.PeerID
	}
	var found []hit
	var names []string
	var ambiguous, firstErr error
	for _, a := range accts {
		peer, err := resolveChat(a.store, r.Chat)
		switch {
		case errors.Is(err, errSeveral):
			ambiguous = errors.Join(ambiguous, fmt.Errorf("%s: %w", a.Folder, err))
			names = append(names, a.Folder)
			continue
		case err != nil:
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		found = append(found, hit{a, peer})
		names = append(names, a.Folder)
	}
	switch {
	case len(names) > 1:
		return nil, out.WithHint(
			out.Ambiguous(fmt.Errorf("%q is a chat in several accounts (%s): pass --account", r.Chat, strings.Join(names, ", "))),
			"pass --account <account> (Try: tgcli chats --json)",
		)
	case ambiguous != nil:
		return nil, ambiguous
	case len(found) == 1:
	case firstErr != nil:
		return nil, firstErr
	default:
		return nil, out.WithHint(out.NotFound(fmt.Errorf("no saved chat %q; use its name, folder or id (see `tgcli chats`)", r.Chat)), "Try: tgcli chats")
	}
	a := found[0].acct
	if a.arc != nil {
		a.arc.Flush()
	}
	saved, err := a.store.Chat(found[0].peer)
	if err != nil {
		return nil, err
	}
	msgs := tgarchiver.ChatMessagesPage(a.store, a.ID, saved, r.Before, r.Limit)
	lines := make([]watch.Line, len(msgs))
	for i, m := range msgs {
		lines[i] = watch.Line{Source: "telegram", Message: m}
	}
	return lines, nil
}

func doDrafts(s *session, r request) ([]draft.Row, error) {
	accts, err := s.selectAccounts(r.Account)
	if err != nil {
		return nil, err
	}
	list := make([]draft.Account, 0, len(accts))
	for _, a := range accts {
		var st *draft.Store
		if a.arc != nil {
			st = a.arc.Drafts()
		} else {
			st = tgarchiver.OpenDrafts(a.store.Root())
		}
		list = append(list, draft.Account{Name: a.Folder, Store: st})
	}
	return draft.ListRows(list)
}

// execute runs r in this process under the store lock, or in the running
// sync if it holds the store, so the two never write at once.
func execute(f *rootFlags, r request) (any, error) {
	ctx, cancel := signalContext()
	defer cancel()
	s, err := openSession(f, one(r.Account), nil)
	if errors.Is(err, errBusy) {
		return cli.Forward(ctx, f.storeDir, "tgcli", r.Op, r)
	}
	if err != nil {
		return nil, err
	}
	defer s.close()
	a := s.accounts[0]
	if !a.tg.IsAuthed() {
		return nil, fmt.Errorf("%s: %w", a.Label(), errUnlinked)
	}
	switch r.Op {
	case "read", "block", "archive", "draft", "undraft":
		// A chat that isn't saved is told without connecting to Telegram.
		if _, err := resolveChat(a.store, r.Chat); err != nil {
			return nil, err
		}
	case "delete-chat", "report-spam":
		// And one that can't be deleted.
		if _, err := deletable(a.store, r.Chat); err != nil {
			return nil, err
		}
	case "edit":
		if _, _, _, _, err := editTarget(a, r, editNow()); err != nil {
			return nil, err
		}
	case "react":
		if _, _, _, err := reactTarget(a, r); err != nil {
			return nil, err
		}
	case "send":
		if strings.TrimSpace(r.ReplyTo) != "" {
			if _, err := replyTargetInStore(a.store, r.To, r.ReplyTo); err != nil {
				return nil, err
			}
		}
	}
	// Connected for this one request, without following updates: what
	// arrives meanwhile is left for the sync, which then sees all of it.
	var res any
	err = a.tg.Run(ctx, nil, func(ctx context.Context) error {
		if r.Op == "backfill" || (r.Op == "send" && r.File != "") {
			fetching, stop := context.WithCancel(ctx)
			done := make(chan struct{})
			go func() { defer close(done); a.arc.Fetch(fetching) }()
			defer func() { stop(); <-done }()
		}
		var err error
		res, err = r.run(ctx, s)
		return err
	})
	return res, err
}

// serveIPC takes requests on the store's socket. The stop it returns lets
// requests in flight finish (they end with ctx) before the session shuts
// down.
func serveIPC(ctx context.Context, f *rootFlags, s *session) (func(), error) {
	stop, err := delegate.Serve(f.storeDir, func(conn net.Conn, quit <-chan struct{}) {
		handleConn(ctx, s, conn, quit)
	})
	if err != nil {
		return nil, fmt.Errorf("listen for send requests: %w", err)
	}
	return stop, nil
}

func handleConn(ctx context.Context, s *session, conn net.Conn, quit <-chan struct{}) {
	var r request
	// If the client goes away (Ctrl+C), stop the work it asked for.
	ctx, cancel, err := delegate.Receive(ctx, conn, &r)
	if err != nil {
		return
	}
	defer cancel()
	if r.Op == "watch" {
		src, err := s.watchSource(r.Account)
		if err != nil {
			_ = json.NewEncoder(conn).Encode(watch.Frame{Error: redact(err.Error())})
			return
		}
		watch.Serve(ctx, quit, src, conn, r.Since)
		return
	}
	resp := cli.Respond(r.run(ctx, s))
	resp.Error = redact(resp.Error)
	_ = json.NewEncoder(conn).Encode(resp)
}
