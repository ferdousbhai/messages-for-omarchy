package sigarchiver

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
	"github.com/ferdousbhai/messages-for-omarchy/internal/screen"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/backuppb"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sig"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigexport"
)

// Deleting a chat (`sigcli delete-chat`, and a chat deleted on another of
// the account's devices) and reporting one as spam (`sigcli report-spam`).
// A chat deleted goes everywhere at once: from Signal, on every device of
// the account, and from the folder with everything kept of it beside the
// file. Nothing of it is kept: there is no undo.

// ---- report tokens ----

// tokensFile is where what reports a chat's messages as spam is kept, in
// the account's bookkeeping folder: never in main.jsonl, which is Signal's
// format and holds what people wrote.
const tokensFile = "report-tokens.json"

// reportKept is how many of a chat's newest messages from others can be
// reported: as many as Signal's own apps report.
const reportKept = 3

// reportToken is what Signal's server attached to a message from someone
// else as it delivered it, by which it can be reported as spam.
type reportToken struct {
	ACI   string `json:"aci"`             // who sent it
	GUID  string `json:"guid"`            // its id on Signal's server
	Token []byte `json:"token,omitempty"` // what the server gave with it to report it by
	Sent  uint64 `json:"sent"`            // when it was sent, unix ms
}

// reportTokens is every chat's: the newest reportKept, by when they were
// sent. Kept in .sigcli/report-tokens.json, written whole (as unread.json
// is) within seconds of a change, and when the sync stops.
type reportTokens struct {
	mu      sync.Mutex
	path    string
	chats   map[uint64][]reportToken
	dirty   bool
	dirtyCh chan struct{}
}

func loadTokens(path string) (*reportTokens, error) {
	t := &reportTokens{path: path, chats: map[uint64][]reportToken{}, dirtyCh: make(chan struct{}, 1)}
	if err := fsutil.ReadJSON(path, &t.chats); err != nil {
		return nil, err
	}
	return t, nil
}

func (t *reportTokens) markDirty() {
	t.dirty = true
	select {
	case t.dirtyCh <- struct{}{}:
	default:
	}
}

// note keeps tok among its chat's, if it is among the newest.
func (t *reportTokens) note(chat uint64, tok reportToken) {
	t.mu.Lock()
	defer t.mu.Unlock()
	list := t.chats[chat]
	if slices.ContainsFunc(list, func(have reportToken) bool { return have.GUID == tok.GUID }) {
		return // delivered twice
	}
	list = append(list, tok)
	sort.SliceStable(list, func(i, j int) bool { return list[i].Sent > list[j].Sent })
	list = list[:min(len(list), reportKept)]
	if slices.ContainsFunc(list, func(have reportToken) bool { return have.GUID == tok.GUID }) {
		t.chats[chat] = list
		t.markDirty()
	}
}

// of is a chat's, the newest first.
func (t *reportTokens) of(chat uint64) []reportToken {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Clone(t.chats[chat])
}

// forget drops a chat's: it is gone.
func (t *reportTokens) forget(chat uint64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.chats[chat]; ok {
		delete(t.chats, chat)
		t.markDirty()
	}
}

func (t *reportTokens) save() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.dirty {
		return nil
	}
	err := writeJSON(t.path, t.chats)
	t.dirty = err != nil
	return err
}

// ---- deleting a chat ----

// ErrOwnChat is DeleteChat's and ReportSpam's answer for Note to Self.
var ErrOwnChat = errors.New("that is Note to Self, the account's own chat: sigcli does not delete it")

// deletable is the conversation a chat is, as Signal names it, to delete
// it there, and its recipient: an error for Note to Self, and for a chat
// that is with nobody Signal can be told about. The caller holds a.mu.
func (a *Archiver) deletable(chat uint64) (sig.Chat, *backuppb.Recipient, error) {
	if !a.ready.Load() {
		return sig.Chat{}, nil, errors.New("the account's message history is still being transferred")
	}
	c, ok := a.store.Chat(chat)
	if !ok {
		return sig.Chat{}, nil, ErrUnknownChat
	}
	r, _ := a.store.Recipient(c.RecipientId)
	if r.GetSelf() != nil {
		return sig.Chat{}, nil, ErrOwnChat
	}
	target, ok := a.target(r)
	if !ok {
		return sig.Chat{}, nil, errors.New("this chat is with nobody Signal can be told about (" + Kind(r) + "): delete it on the phone")
	}
	return target, r, nil
}

// DeleteChat deletes a chat as "Delete chat" on a phone does, and then its
// saved copy here. A group is left first (left says whether the account was
// in it, and left: sig.Client.LeaveGroup; its only administrator can't). Then the account's other devices
// are told to delete the chat, up to its newest messages (recentOf), and
// then the chat goes from the folder: every message and file of it, its
// frame, and what is kept of it beside the file (dropChat). Nothing is
// removed here unless Signal took the delete. Note to Self is refused
// (ErrOwnChat).
func (a *Archiver) DeleteChat(ctx context.Context, chat uint64) (left bool, err error) {
	a.mu.Lock()
	target, _, err := a.deletable(chat)
	a.mu.Unlock()
	if err != nil {
		return false, err
	}
	if left, err = a.leave(ctx, target); err != nil {
		return false, err
	}
	return left, a.deleteChat(ctx, chat, target)
}

// leave has the account leave a group before it is deleted, as a phone
// does; nothing for a person.
func (a *Archiver) leave(ctx context.Context, target sig.Chat) (bool, error) {
	if !target.IsGroup() {
		return false, nil
	}
	return a.conn.LeaveGroup(ctx, target)
}

// deleteChat is DeleteChat of a chat found deletable, and left. Signal is
// told without the archiver held: events keep being saved, and the
// connection they come over is the one this is sent on.
func (a *Archiver) deleteChat(ctx context.Context, chat uint64, target sig.Chat) error {
	a.mu.Lock()
	recent, err := a.recentOf(chat, target)
	a.mu.Unlock()
	if err != nil {
		return err
	}
	if err := a.conn.DeleteChat(ctx, target, recent); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.store.Chat(chat); !ok {
		return nil // deleted meanwhile, on another device
	}
	// All of it: a message that came while Signal was told goes too.
	_, err = a.clearChat(chat, 0, true)
	return err
}

// recentMost is how many of a chat's newest messages a delete names, as
// Signal's own apps do.
const recentMost = 5

// recentOf is a chat's newest messages as a delete names them to the
// account's other devices: who wrote each, and when; the newest recentMost
// that were sent or received (never a line that only says what happened,
// such as a group's change, which no device can look up by its author). In
// a chat with one person whose newest message is not saved (it disappears),
// that one is named too: the read state has when it was sent, and who sent
// it is who the chat is with. The caller holds a.mu.
func (a *Archiver) recentOf(chat uint64, target sig.Chat) ([]sig.Target, error) {
	if err := a.store.Flush(false); err != nil {
		return nil, err
	}
	var out []sig.Target
	err := a.store.ScanItems(inChat(chat), func(it *backuppb.ChatItem) error {
		if it.GetIncoming() == nil && it.GetOutgoing() == nil {
			return nil
		}
		if aci := a.aciOf(it.AuthorId); aci != "" {
			out = append(out, sig.Target{AuthorACI: aci, Sent: it.DateSent})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !target.IsGroup() {
		a.unread.mu.Lock()
		lastIn := a.unread.lastIn(chat)
		a.unread.mu.Unlock()
		if latest := (sig.Target{AuthorACI: target.ACI, Sent: lastIn}); lastIn > 0 && !slices.Contains(out, latest) {
			out = append(out, latest)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Sent > out[j].Sent })
	return out[:min(len(out), recentMost)], nil
}

// aciOf is the ACI of the recipient with this id (the account's own for
// itself); "" for someone the file knows by number only.
func (a *Archiver) aciOf(id uint64) string {
	if id == a.store.SelfID() {
		return a.self.ACI
	}
	r, ok := a.store.Recipient(id)
	if !ok {
		return ""
	}
	u, err := uuid.FromBytes(r.GetContact().GetAci())
	if err != nil {
		return ""
	}
	return u.String()
}

// clearChat takes a chat's messages sent up to upTo (all of them, for 0)
// out of the folder, with their files and what waited to be fetched for
// them. When that leaves none and full is set, the chat goes too
// (dropChat), and gone says so; else it stays, read up to what went (when
// someone writes again, it is unread again). The caller holds a.mu.
func (a *Archiver) clearChat(chat, upTo uint64, full bool) (gone bool, err error) {
	if err := a.store.Flush(false); err != nil {
		return false, err
	}
	var keys []sigexport.ItemKey
	left := 0
	err = a.store.ScanItems(inChat(chat), func(it *backuppb.ChatItem) error {
		if upTo != 0 && it.DateSent > upTo {
			left++
			return nil
		}
		keys = append(keys, sigexport.ItemKey{Author: it.AuthorId, Sent: it.DateSent})
		return nil
	})
	if err != nil {
		return false, err
	}
	gone = full && left == 0
	removed, err := a.store.RemoveItems(keys)
	now := time.Now()
	var hashes [][]byte
	newest := uint64(0)
	for _, it := range removed {
		hashes = append(hashes, mediaHashes(it)...)
		a.media.drop(it.AuthorId, it.DateSent)
		for _, rev := range it.Revisions {
			a.media.drop(rev.AuthorId, rev.DateSent)
		}
		newest = max(newest, it.DateSent)
		if !gone { // a chat that goes says so once (dropChat)
			a.notifyChange(it, "delete", now)
		}
	}
	a.media.save()
	if err != nil {
		return false, err
	}
	if gone {
		if err := a.dropChat(chat); err != nil {
			return false, err
		}
		return true, a.dropMedia(hashes)
	}
	readTo := upTo
	if readTo == 0 {
		a.unread.mu.Lock()
		readTo = max(uint64(now.UnixMilli()), a.unread.lastIn(chat))
		a.unread.mu.Unlock()
	}
	a.unread.read(chat, max(readTo, newest))
	if left == 0 && len(removed) > 0 {
		a.store.LowerLast(chat, 0)
	}
	return false, a.dropMedia(hashes)
}

// dropChat takes away a chat whose messages are out of the folder: what is
// kept of it beside the file (its Screener entry, its draft, its report
// tokens, what is unread of it) and its frame (its recipient stays: other
// chats' lines may name it); `watch` is told it is gone. The bar's line,
// made anew every moment from the chats there are, no longer names it. The
// caller holds a.mu.
func (a *Archiver) dropChat(chat uint64) error {
	c, ok := a.store.Chat(chat)
	if !ok {
		return nil
	}
	name := ""
	if r, ok := a.store.Recipient(c.RecipientId); ok {
		name = Name(r)
	}
	key := chatKey(chat)
	// What is kept beside the file goes first: should that fail, the chat
	// is still there to be deleted again. Nothing of it may stay, as a
	// chat's id is free again once the file no longer has it, and a new
	// chat must not be taken for this one.
	if err := a.screen.Set(key, screen.In); err != nil { // a chat the Screener does not name is in
		return err
	}
	if _, err := OpenDrafts(a.store.Root()).Delete(key); err != nil {
		return err
	}
	a.tokens.forget(chat)
	a.tokens.save()
	a.unread.forget(chat)
	a.unread.save()
	if err := a.store.RemoveChat(chat); err != nil {
		return err
	}
	if err := a.store.Flush(true); err != nil {
		return err
	}
	a.newestMu.Lock()
	delete(a.newest, chat)
	a.newestMu.Unlock()
	a.watch.Send(watch.Gone(filepath.Base(a.store.Root()), key, name, a.store.MainPath(), time.Now()))
	return nil
}

// ---- reporting spam ----

// Spammed is what ReportSpam did.
type Spammed struct {
	Reported bool // Signal was told of at least one of the chat's messages
	Blocked  bool // the person a one-to-one chat is with is blocked
	Left     bool // the account left the group
}

// ReportSpam reports a chat as spam, as "Report spam" on a phone does, and
// deletes it as DeleteChat does. A group is left first (so that an
// administrator who can't leave it has reported nothing yet). Then Signal
// is told of the chat's newest messages from others whose report tokens
// were kept (reportKept at most), and the account's other devices that it
// was reported: for a person, blocked and reported, and they are blocked as
// Block blocks; for a group, reported. A chat with no token kept (nothing
// came from others while sigcli ran) is blocked and deleted unreported. A
// report Signal refuses is said in the log and does not stop the rest.
func (a *Archiver) ReportSpam(ctx context.Context, chat uint64) (Spammed, error) {
	var did Spammed
	a.mu.Lock()
	target, r, err := a.deletable(chat)
	a.mu.Unlock()
	if err != nil {
		return did, err
	}
	if did.Left, err = a.leave(ctx, target); err != nil {
		return did, err
	}
	for _, t := range a.tokens.of(chat) {
		if err := a.conn.ReportSpam(ctx, t.ACI, t.GUID, t.Token); err != nil {
			if ctx.Err() != nil {
				return did, ctx.Err()
			}
			a.logf("Signal was not told of the message of %d as spam: %v", t.Sent, err)
			continue
		}
		did.Reported = true
	}
	if err := a.conn.Spam(ctx, target); err != nil {
		return did, err
	}
	if !target.IsGroup() {
		did.Blocked = true
		a.mu.Lock()
		err := a.store.UpdateRecipient(r.Id, func(r *backuppb.Recipient) bool {
			r.GetContact().Blocked = true
			return true
		})
		a.mu.Unlock()
		if err != nil {
			return did, err
		}
	}
	return did, a.deleteChat(ctx, chat, target)
}
