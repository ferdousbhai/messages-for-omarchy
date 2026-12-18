package sigarchiver

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/ferdousbhai/messages-for-omarchy/internal/draft"
	"github.com/ferdousbhai/messages-for-omarchy/internal/screen"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/backuppb"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sig"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigexport"
)

// The Screener (the root's internal/screen): a chat that someone the
// account doesn't know begins while the sync runs waits for a yes or a no,
// kept in .sigcli/screener.json under the chat's id. It is saved like any
// other chat (and what sigcli never stores, it does not store of this one
// either); it is only left out of what is unread.
//
// Only a chat that is new to the file and made by a message Signal delivers
// is screened. What a phone's history brings is never screened, so linking
// screens nobody and every chat the file has stays in. Writing in a chat,
// on any of the account's devices, lets it in.
//
// Someone the account knows is someone in its own contact list (a name
// from the phone's address book, or a nickname given in Signal), or someone
// Signal's own records say it accepted messages from: Signal's "message
// request", answered. See knows.
//
// A group waits when the message that makes its chat shows that the account
// was only just added or invited to it, by someone else. See justAdded.

// OpenScreener is the Screener of the account folder at root: the file the
// sync and the `screener` command both change.
func OpenScreener(root string) *screen.List {
	return screen.Open(filepath.Join(root, sigexport.MetaDir))
}

// OpenDrafts is the drafts of the account whose folder is root, for the
// `draft` command.
func OpenDrafts(root string) *draft.Store {
	return draft.Open(filepath.Join(root, sigexport.MetaDir))
}

// chatKey is a chat as the Screener, `chats` and `watch` name it: its id in
// main.jsonl.
func chatKey(chat uint64) string { return strconv.FormatUint(chat, 10) }

// inContacts reports whether the account's own contact list names someone.
func inContacts(p sig.Person) bool {
	return strings.TrimSpace(p.ContactGiven+p.ContactFamily+p.Nickname) != ""
}

// knows reports whether the account knows the person a new one-to-one chat
// is with. It does when its contact list names them, or when Signal's
// records do not make them a stranger (sig.Person.Stranger: a message
// request not accepted, or, once the account's records have been read from
// Signal's storage, nobody they hold anything about). When nothing can be
// asked or nothing has been read yet, nothing is known either way, and
// nobody is held back on a guess.
func (a *Archiver) knows(aci string) bool {
	if strings.EqualFold(a.lookedUpACI, aci) && time.Since(a.lookedUpAt) < 2*time.Second {
		if !a.lookedUpOK {
			return true
		}
		return inContacts(a.lookedUpPerson) || !a.lookedUpPerson.Stranger
	}
	lctx, cancel := a.lookupCtx()
	p, err := a.conn.Contact(lctx, aci)
	cancel()
	return err != nil || inContacts(p) || !p.Stranger
}

// justAdded reports whether m, the message that made a group's chat, shows
// that the account was only just added or invited to the group: a group the
// account was in before sigcli first heard of it is not new to the account,
// and never waits. It was just added when
//
//   - m is a group change that adds or invites the account (by its ACI or
//     its PNI): an account only invited most likely cannot read the group
//     from Signal's servers, so the change has to say it,
//   - the group, as Signal's servers have it, lists the account as invited
//     and not yet joined,
//   - m is a group change sigcli could not read, at the very revision of
//     the group at which the account joined, or
//   - the group is at its first revision, with the account in it, and m
//     says nothing itself: the notice that a new group was made.
//
// Anything else (a group that could not be read from Signal, an ordinary
// message as the first thing heard from a group) lets the chat in.
func (a *Archiver) justAdded(m *sig.Message) bool {
	gc := m.GroupChange
	if gc != nil && slices.ContainsFunc(gc.Added, func(aci string) bool { return strings.EqualFold(aci, a.self.ACI) }) {
		return true
	}
	if gc != nil && slices.ContainsFunc(gc.Invited, func(id string) bool {
		return strings.EqualFold(id, a.self.ACI) || (a.self.PNI != "" && strings.EqualFold(id, "PNI:"+a.self.PNI))
	}) {
		return true
	}
	r, _ := a.store.Recipient(a.byGroup[m.Chat.GroupID])
	snap := r.GetGroup().GetSnapshot()
	me, myPNI := aciBytes(a.self.ACI), serviceID("PNI:"+a.self.PNI)
	for _, p := range snap.GetMembersPendingProfileKey() {
		if id := p.GetMember().GetUserId(); bytes.Equal(id, me) || (myPNI != nil && bytes.Equal(id, myPNI)) {
			return true
		}
	}
	for _, member := range snap.GetMembers() {
		if !bytes.Equal(member.UserId, me) {
			continue
		}
		if gc != nil {
			return member.JoinedAtVersion == gc.Revision
		}
		return snap.Version == 0 && member.JoinedAtVersion == 0 && m.GroupRevision == 0 && !visible(m) && a.updateOf(m) == nil
	}
	return false
}

// arrived notes the chat a message from someone else just made.
func (a *Archiver) arrived(chat uint64, m *sig.Message) {
	if m.Chat.IsGroup() {
		if !a.justAdded(m) {
			return
		}
	} else if a.knows(m.Chat.ACI) {
		return
	}
	if err := a.screen.Arrived(chatKey(chat)); err != nil {
		a.logf("warning: screener: %v", err)
	}
}

// answered notes that the account wrote in the chat.
func (a *Archiver) answered(chat uint64) {
	if err := a.screen.Answered(chatKey(chat)); err != nil {
		a.logf("warning: screener: %v", err)
	}
}

// nowKnown lets the chat with a person in if it waits and the account has
// come to know them since: it accepted their message request on a device,
// or put them in its contacts. waiting is the chats that wait.
func (a *Archiver) nowKnown(recipient uint64, p sig.Person, waiting map[string]bool) {
	if len(waiting) == 0 || (p.Stranger && !inContacts(p)) {
		return
	}
	c, ok := a.store.ChatOf(recipient)
	if !ok || !waiting[chatKey(c.Id)] {
		return
	}
	// Only a chat that still waits: one refused meanwhile stays refused.
	if a.screen.State(chatKey(c.Id)) != screen.Waiting {
		return
	}
	if err := a.screen.Set(chatKey(c.Id), screen.In); err != nil {
		a.logf("warning: screener: %v", err)
	}
}

// groupAccepted lets a group's chat in if it waits: the account accepted
// the group's invitation on one of its devices. One refused stays refused.
func (a *Archiver) groupAccepted(groupID string) {
	recipient, ok := a.byGroup[groupID]
	if !ok {
		return
	}
	c, ok := a.store.ChatOf(recipient)
	if !ok || a.screen.State(chatKey(c.Id)) != screen.Waiting {
		return
	}
	if err := a.screen.Set(chatKey(c.Id), screen.In); err != nil {
		a.logf("warning: screener: %v", err)
	}
}

// screened is the chats the Screener holds back or refused, by key.
func (a *Archiver) screened() map[string]bool {
	out := map[string]bool{}
	for _, key := range a.screen.Waiting() {
		out[key] = true
	}
	for _, key := range a.screen.Refused() {
		out[key] = true
	}
	return out
}

// WaitingChats is the chats waiting in the Screener by name, the one
// written to last first: for the bar, which shows who wrote and nothing of
// what.
func (a *Archiver) WaitingChats() []Named {
	waiting := a.screen.Waiting()
	if len(waiting) == 0 {
		return nil
	}
	set := make(map[string]bool, len(waiting))
	for _, key := range waiting {
		set[key] = true
	}
	var chats []sigexport.ChatStat
	for _, st := range a.store.Chats() {
		if set[chatKey(st.Chat.Id)] {
			chats = append(chats, st)
		}
	}
	out := a.named(chats)
	sort.SliceStable(out, func(i, j int) bool { return out[i].At > out[j].At })
	return out
}

// ErrUnknownChat is MarkRead's and Block's answer for a chat the file does
// not have.
var ErrUnknownChat = errors.New("no such chat")

// MarkRead tells Signal the account has read the chat, as opening it in
// Signal does, and reports how many messages it named: the people who wrote
// them get read receipts (where Signal's apps would send them: see
// sig.Client.MarkRead), the account's other devices stop showing them
// unread, and the chat stops being unread here.
//
// The messages named are the ones from others that the file has as unread.
// A disappearing message is not in the file: in a one-to-one chat the
// newest one is still named (its time is what makes the chat unread); in a
// group, where who sent it is not kept, none is. A chat only marked unread
// on the phone stops counting here, and stays marked there.
func (a *Archiver) MarkRead(ctx context.Context, chat uint64) (int, error) {
	if !a.ready.Load() {
		return 0, errors.New("the account's message history is still being transferred")
	}
	a.mu.Lock()
	keys, bySender, senders, upTo, err := a.unreadOf(chat)
	a.mu.Unlock()
	if err != nil {
		return 0, err
	}
	// Signal is told without the archiver held: events keep being saved,
	// and the connection they come over is the one this is sent on.
	n := 0
	told := map[string]bool{}
	for _, s := range senders {
		if err := a.conn.MarkRead(ctx, s, bySender[s]); err != nil {
			if n == 0 {
				return 0, err
			}
			// Those told already are marked here, so that trying again does
			// not tell them twice; the chat stays unread for the rest.
			a.mu.Lock()
			defer a.mu.Unlock()
			if merr := a.markItems(keys, told); merr != nil {
				return n, errors.Join(err, merr)
			}
			return n, err
		}
		told[s] = true
		n += len(bySender[s])
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.store.Chat(chat); !ok {
		return n, nil // deleted while MarkRead was in flight
	}
	if err := a.markItems(keys, nil); err != nil {
		return n, err
	}
	a.unread.read(chat, upTo)
	a.unread.save()
	return n, a.store.UpdateChat(chat, func(c *backuppb.Chat) bool {
		c.MarkedUnread = false
		return true
	})
}

// markItems gives the messages keys name their read flag in the file: all
// of them, or, with only, those whose sender's ACI it holds. The caller
// holds a.mu.
func (a *Archiver) markItems(keys []sigexport.ItemKey, only map[string]bool) error {
	target := keys
	if only != nil {
		target = make([]sigexport.ItemKey, 0, len(keys))
		for _, k := range keys {
			r, _ := a.store.Recipient(k.Author)
			u, err := uuid.FromBytes(r.GetContact().GetAci())
			if err != nil || !only[u.String()] {
				continue
			}
			target = append(target, k)
		}
	}
	return a.store.UpdateItems(target, func(it *backuppb.ChatItem) (*backuppb.ChatItem, error) {
		in := it.GetIncoming()
		if in == nil || in.Read {
			return nil, sigexport.ErrUnchanged
		}
		in.Read = true
		return it, nil
	})
}

// unreadOf is what a MarkRead of chat names: the file's unread messages
// from others (keys), their sent times by sender's ACI, the senders in the
// order of their newest message, and the time the chat is read up to after
// it. The caller holds a.mu.
func (a *Archiver) unreadOf(chat uint64) (keys []sigexport.ItemKey, bySender map[string][]uint64, senders []string, upTo uint64, err error) {
	c, ok := a.store.Chat(chat)
	if !ok {
		return nil, nil, nil, 0, ErrUnknownChat
	}
	// What the account read on another device a moment ago is in the file
	// first: nobody is told twice.
	if err := a.store.Flush(false); err != nil {
		return nil, nil, nil, 0, err
	}
	err = a.store.ScanItems(inChat(chat), func(it *backuppb.ChatItem) error {
		upTo = max(upTo, it.DateSent)
		if in := it.GetIncoming(); in != nil && !in.Read {
			keys = append(keys, sigexport.ItemKey{Author: it.AuthorId, Sent: it.DateSent})
		}
		return nil
	})
	if err != nil {
		return nil, nil, nil, 0, err
	}
	a.unread.mu.Lock()
	lastIn, readTo := a.unread.lastIn(chat), uint64(0)
	if r, ok := a.unread.chats[chat]; ok {
		readTo = r.ReadTo
	}
	a.unread.mu.Unlock()
	upTo = max(upTo, lastIn)
	// The newest message of a one-to-one chat, when the file does not hold
	// it (it disappears): who sent it is who the chat is with.
	if r, ok := a.store.Recipient(c.RecipientId); ok && r.GetContact() != nil && lastIn > readTo && !a.store.Has(sigexport.ItemKey{Author: r.Id, Sent: lastIn}) {
		keys = append(keys, sigexport.ItemKey{Author: r.Id, Sent: lastIn})
	}
	sort.SliceStable(keys, func(i, j int) bool { return keys[i].Sent > keys[j].Sent })
	bySender = map[string][]uint64{}
	for _, k := range keys {
		r, _ := a.store.Recipient(k.Author)
		u, err := uuid.FromBytes(r.GetContact().GetAci())
		if err != nil {
			continue // someone the file knows by number only: nobody to tell
		}
		s := u.String()
		if _, ok := bySender[s]; !ok {
			senders = append(senders, s)
		}
		bySender[s] = append(bySender[s], k.Sent)
	}
	for _, sent := range bySender {
		slices.Sort(sent)
	}
	return keys, bySender, senders, upTo, nil
}

// Block has Signal block the person a one-to-one chat is with (see
// sig.Client.Block), and notes it in their frame. A group has nobody to
// block here.
func (a *Archiver) Block(ctx context.Context, chat uint64) error {
	c, ok := a.store.Chat(chat)
	if !ok {
		return ErrUnknownChat
	}
	r, _ := a.store.Recipient(c.RecipientId)
	if r.GetGroup() != nil {
		return errors.New("sigcli blocks people, not groups: leave or block a group on the phone; `screener refuse` hides it here")
	}
	u, err := uuid.FromBytes(r.GetContact().GetAci())
	if err != nil {
		return errors.New("this chat is not with someone Signal can be told to block; `screener refuse` hides it here")
	}
	if err := a.conn.Block(ctx, u.String()); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.store.UpdateRecipient(r.Id, func(r *backuppb.Recipient) bool {
		r.GetContact().Blocked = true
		return true
	})
}
