// Package sigarchiver turns what Signal tells a linked device (sig's
// events, and the history a phone transfers when linking) into the
// account's folder (sigexport): messages become backup frames appended to
// main.jsonl, edits, reactions, deletes and read flags become changes to
// earlier lines, attachments are fetched into files/. It also keeps what
// the sync says of itself: unread chats, status.json, the `watch` stream.
//
// It never tells Signal anything: nothing here marks a message read.
package sigarchiver

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/backuppb"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sig"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigexport"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigjson"
)

// Conn is what the archiver asks of the connection (*sig.Client; tests use
// a made-up one).
type Conn interface {
	Self() (sig.Self, bool)
	Contact(ctx context.Context, aci string) (sig.Person, error)
	Group(ctx context.Context, chat sig.Chat) (sig.Group, error)
	Download(ctx context.Context, a sig.Attachment, into *os.File) error
	TransferPending() bool
	Transfer(ctx context.Context, fn func(info []byte, next func() ([]byte, error)) error) error
}

// Options makes an Archiver.
type Options struct {
	Store        *sigexport.Store
	Conn         Conn
	Version      string // sigcli's, for line 1 of a new file
	MaxFileBytes int64  // larger attachments are not fetched (0: no limit)
	Logf         func(format string, args ...any)
}

// Archiver saves one account.
type Archiver struct {
	store *sigexport.Store
	conn  Conn
	opts  Options
	logf  func(string, ...any)
	self  sig.Self

	mu      sync.Mutex        // one writer of frames at a time
	byACI   map[string]uint64 // lowercase ACI → recipient id
	byGroup map[string]uint64 // group id (base64) → recipient id

	ready        atomic.Bool // the file exists and events are applied as they come
	historyOnce  sync.Mutex
	historyGoing bool
	ctx          context.Context
	wg           sync.WaitGroup

	added        atomic.Int64
	lastActivity atomic.Int64 // unix nanoseconds
	media        *mediaQueue
	fetching     sync.Mutex
	unread       *unread
	status       *statusTracker
	watch        *watch.Hub
}

// New makes the archiver of an account whose connection is linked.
func New(opts Options) (*Archiver, error) {
	self, ok := opts.Conn.Self()
	if !ok {
		return nil, sig.ErrLoggedOut
	}
	if opts.Logf == nil {
		opts.Logf = func(string, ...any) {}
	}
	a := &Archiver{
		store: opts.Store, conn: opts.Conn, opts: opts, logf: opts.Logf, self: self,
		watch: watch.NewHub(), ctx: context.Background(),
	}
	a.self.ACI = strings.ToLower(self.ACI)
	a.media = loadMediaQueue(a.store.MetaPath("media-queue.json"))
	a.unread = loadUnread(a.store.MetaPath("unread.json"))
	a.status = newStatusTracker(a.store.Root())
	a.lastActivity.Store(time.Now().UnixNano())
	if a.store.Exists() && !opts.Conn.TransferPending() {
		a.index()
		a.ready.Store(true)
	}
	return a, nil
}

// index maps the file's recipients by what Signal calls them.
func (a *Archiver) index() {
	a.byACI, a.byGroup = map[string]uint64{}, map[string]uint64{}
	for _, r := range a.store.Recipients() {
		a.note(r)
	}
}

func (a *Archiver) note(r *backuppb.Recipient) {
	switch d := r.Destination.(type) {
	case *backuppb.Recipient_Contact:
		if u, err := uuid.FromBytes(d.Contact.GetAci()); err == nil {
			a.byACI[u.String()] = r.Id
		}
	case *backuppb.Recipient_Group:
		if id, err := sig.GroupID(d.Group.GetMasterKey()); err == nil {
			a.byGroup[id] = r.Id
		}
	case *backuppb.Recipient_Self:
		a.byACI[a.self.ACI] = r.Id
	}
}

// Start runs the archiver's background work until ctx ends: folding queued
// changes into main.jsonl, fetching attachments, reporting status.
func (a *Archiver) Start(ctx context.Context) {
	a.ctx = ctx
	a.wg.Add(3)
	go func() { defer a.wg.Done(); a.foldLoop(ctx) }()
	go func() { defer a.wg.Done(); a.mediaLoop(ctx) }()
	go func() { defer a.wg.Done(); a.reportStatus(ctx) }()
}

// Close waits for the background work (its context must have ended) and
// saves what is kept in memory. The store is the caller's to close.
func (a *Archiver) Close() {
	a.wg.Wait()
	a.watch.Close()
	a.media.save()
	a.unread.save()
}

// foldTick is how often queued changes are looked at.
var foldTick = 500 * time.Millisecond

func (a *Archiver) foldLoop(ctx context.Context) {
	t := time.NewTicker(foldTick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			if err := a.store.MaybeFold(now); err != nil {
				a.logf("folding changes into %s: %v (they stay queued)", sigexport.MainFile, err)
			}
		}
	}
}

// Added is how many messages this run saved.
func (a *Archiver) Added() int64 { return a.added.Load() }

// Idle is how long nothing has been saved or fetched.
func (a *Archiver) Idle() time.Duration {
	return time.Since(time.Unix(0, a.lastActivity.Load()))
}

// Ready reports whether the account's file exists and events are being
// applied: false while the history a phone transfers is awaited or read.
func (a *Archiver) Ready() bool { return a.ready.Load() }

func (a *Archiver) touch() { a.lastActivity.Store(time.Now().UnixNano()) }

// Handle takes one event from the connection. An error means the event was
// not saved: Signal delivers it again.
func (a *Archiver) Handle(ev sig.Event) error {
	switch e := ev.(type) {
	case *sig.Connection:
		a.connected(e.State == sig.Connected)
		if e.State == sig.Connected {
			a.startHistory()
		}
		return nil
	case *sig.QueueEmpty, *sig.Call:
		// A call's outcome is not told to a linked device this way, and a
		// line that guessed would be wrong: calls are left to the phone.
		return nil
	case *sig.DecryptionError:
		a.logf("a message from %s could not be decrypted (%v); Signal is asked to send it again", e.SenderACI, e.Err)
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.ready.Load() {
		return a.spool(ev)
	}
	return a.apply(ev)
}

func (a *Archiver) apply(ev sig.Event) error {
	switch e := ev.(type) {
	case *sig.Message:
		return a.message(e)
	case *sig.Read:
		return a.read(e)
	case *sig.DeleteForMe:
		return a.deleteForMe(e)
	case *sig.Contacts:
		for _, p := range e.People {
			if id, ok := a.byACI[strings.ToLower(p.ACI)]; ok && id != a.store.SelfID() {
				if err := a.store.UpdateRecipient(id, func(r *backuppb.Recipient) bool { fillContact(r.GetContact(), p); return true }); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// startHistory makes the account's file if it has none, in the background:
// from the history the phone transfers, if its owner chose that when
// linking, else as an empty export. Events that arrive meanwhile are kept
// in a spool and applied after.
func (a *Archiver) startHistory() {
	if a.ready.Load() {
		return
	}
	a.historyOnce.Lock()
	defer a.historyOnce.Unlock()
	if a.historyGoing {
		return
	}
	a.historyGoing = true
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		defer func() {
			a.historyOnce.Lock()
			a.historyGoing = false
			a.historyOnce.Unlock()
		}()
		if err := a.history(a.ctx); err != nil && a.ctx.Err() == nil {
			a.logf("preparing %s: %v (tried again at the next connection)", sigexport.MainFile, err)
		}
	}()
}

func (a *Archiver) history(ctx context.Context) error {
	if a.conn.TransferPending() {
		a.status.set(func(s *Status) { s.History = "waiting for the phone to transfer message history" })
		a.logf("waiting for the phone to transfer message history (this can take a while)…")
		err := a.conn.Transfer(ctx, a.importHistory)
		switch {
		case errors.Is(err, sig.ErrNoTransfer):
			a.logf("the phone transferred no history: saving starts now")
		case err != nil:
			return err
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.store.Exists() {
		info := &backuppb.BackupInfo{
			Version: 1, BackupTimeMs: uint64(time.Now().UnixMilli()),
			MediaRootBackupKey: a.self.MediaRootBackupKey, CurrentAppVersion: "sigcli " + a.opts.Version,
		}
		key := a.self.ProfileKey
		if len(key) != 32 {
			// The format wants one; nothing reads it back.
			a.logf("the account's profile key is not known yet: the account frame gets an empty one")
			key = make([]byte, 32)
		}
		if err := a.store.Create(info, sigexport.Skeleton(key, a.self.GivenName, a.self.FamilyName)); err != nil {
			return err
		}
	}
	a.index()
	if err := a.replaySpool(); err != nil {
		return err
	}
	a.status.set(func(s *Status) { s.History = "" })
	a.ready.Store(true)
	return nil
}

// importHistory writes the transferred backup. Into a folder without a
// file the phone's frames go as they are. Into one that has a file (the
// account was linked before) only what the file lacks is added, under the
// file's own ids.
func (a *Archiver) importHistory(infoBytes []byte, next func() ([]byte, error)) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.status.set(func(s *Status) { s.History = "reading the transferred message history" })
	if a.store.Exists() {
		a.index()
		if err := a.mergeHistory(next); err != nil {
			return err
		}
	} else {
		info, err := decodeInfo(infoBytes)
		if err != nil {
			return err
		}
		if err := a.store.Import(info, next); err != nil {
			return err
		}
		a.index()
	}
	return a.afterImport()
}

// afterImport reads the file once for what the import brought: which chats
// hold unread messages, and which attachments can still be fetched.
func (a *Archiver) afterImport() error {
	n := 0
	cutoff := uint64(time.Now().Add(-transitWindow).UnixMilli())
	err := a.store.ScanItems(nil, func(it *backuppb.ChatItem) error {
		n++
		if in := it.GetIncoming(); in != nil {
			a.unread.seed(it.ChatId, it.DateSent, in.Read)
		} else if it.GetOutgoing() != nil {
			a.unread.seed(it.ChatId, it.DateSent, true)
		}
		for _, p := range pointers(it) {
			loc := p.fp.GetLocatorInfo()
			if loc.GetTransitCdnKey() == "" || len(loc.GetKey()) == 0 {
				continue // never uploaded where this device can reach it
			}
			if ts := loc.GetTransitTierUploadTimestamp(); ts != 0 && ts < cutoff {
				continue // Signal's servers have dropped it by now
			}
			if _, have := a.store.MediaFile(loc.GetPlaintextHash()); have {
				continue
			}
			a.media.add(job{Author: it.AuthorId, Sent: it.DateSent, Att: attachmentOf(p.fp)})
		}
		return nil
	})
	a.media.save()
	a.unread.save()
	a.logf("message history: %d messages; %d attachments from the last %d days to fetch", n, a.media.len(), int(transitWindow.Hours()/24))
	a.touch()
	return err
}

// transitWindow is about how long Signal's servers keep an attachment.
const transitWindow = 45 * 24 * time.Hour

// contactID returns the recipient for a person, adding one if the file has
// none: with their names if the connection can tell, else with only their
// ACI (names follow with the contact list).
func (a *Archiver) contactID(aci string) (uint64, error) {
	aci = strings.ToLower(aci)
	if id, ok := a.byACI[aci]; ok {
		return id, nil
	}
	u, err := uuid.Parse(aci)
	if err != nil {
		return 0, fmt.Errorf("sender %q: %w", aci, err)
	}
	c := &backuppb.Contact{Aci: u[:], Registration: &backuppb.Contact_Registered_{Registered: &backuppb.Contact_Registered{}}}
	if p, err := a.conn.Contact(a.ctx, aci); err == nil {
		fillContact(c, p)
	} else {
		a.logf("names of %s not known yet: %v", aci, err)
	}
	id, err := a.store.AddRecipient(&backuppb.Recipient{Destination: &backuppb.Recipient_Contact{Contact: c}})
	if err != nil {
		return 0, err
	}
	a.byACI[aci] = id
	return id, nil
}

// fillContact puts what is known of a person into their frame. What the
// person says nothing of stays as the frame has it.
func fillContact(c *backuppb.Contact, p sig.Person) {
	if c == nil {
		return
	}
	set := func(dst **string, v string) {
		if v != "" {
			*dst = &v
		}
	}
	set(&c.ProfileGivenName, p.ProfileGiven)
	set(&c.ProfileFamilyName, p.ProfileFamily)
	if p.ContactGiven != "" || p.ContactFamily != "" {
		c.SystemGivenName, c.SystemFamilyName = p.ContactGiven, p.ContactFamily
	}
	if p.Nickname != "" {
		c.Nickname = &backuppb.Contact_Name{Given: p.Nickname}
	}
	if n, err := strconv.ParseUint(strings.TrimPrefix(p.Number, "+"), 10, 64); err == nil && n > 0 {
		c.E164 = &n
		if u, err := uuid.Parse(p.PNI); err == nil {
			c.Pni = u[:] // only with a number: the format has no PNI without one
		}
	}
	if len(p.ProfileKey) == 32 {
		c.ProfileKey = p.ProfileKey
	}
	c.Blocked = p.Blocked
	c.ProfileSharing = p.Accepted
}

// groupID returns the recipient for a group, adding one if the file has
// none. A group Signal's servers cannot be asked about right now is added
// with its key alone and filled in at its next message.
func (a *Archiver) groupID(chat sig.Chat) (uint64, error) {
	id, known := a.byGroup[chat.GroupID]
	if known {
		if r, ok := a.store.Recipient(id); ok && len(r.GetGroup().GetSnapshot().GetMembers()) > 0 {
			return id, nil
		}
	}
	if !known && len(chat.GroupMasterKey) != 32 {
		return 0, fmt.Errorf("group %s is not in the file and its key is not known", chat.GroupID)
	}
	g, err := a.conn.Group(a.ctx, chat)
	if err != nil {
		a.logf("group %s could not be read from Signal (%v); only its key is recorded for now", chat.GroupID, err)
		if known {
			return id, nil
		}
		g = sig.Group{MasterKey: chat.GroupMasterKey}
	}
	if known {
		return id, a.store.UpdateRecipient(id, func(r *backuppb.Recipient) bool { fillGroup(r.GetGroup(), g); return true })
	}
	frame := &backuppb.Group{MasterKey: g.MasterKey, Whitelisted: true}
	fillGroup(frame, g)
	id, err = a.store.AddRecipient(&backuppb.Recipient{Destination: &backuppb.Recipient_Group{Group: frame}})
	if err != nil {
		return 0, err
	}
	a.byGroup[chat.GroupID] = id
	return id, nil
}

var accessLevels = map[string]backuppb.Group_AccessControl_AccessRequired{
	"any": backuppb.Group_AccessControl_ANY, "member": backuppb.Group_AccessControl_MEMBER,
	"administrator": backuppb.Group_AccessControl_ADMINISTRATOR, "unsatisfiable": backuppb.Group_AccessControl_UNSATISFIABLE,
}

// serviceID is a service id's bytes as the format wants them: 16 for an
// ACI, 17 (a leading 1) for a PNI.
func serviceID(s string) []byte {
	if rest, ok := strings.CutPrefix(s, "PNI:"); ok {
		if u, err := uuid.Parse(rest); err == nil {
			return append([]byte{1}, u[:]...)
		}
		return nil
	}
	if u, err := uuid.Parse(s); err == nil {
		return u[:]
	}
	return nil
}

func role(admin bool) backuppb.Group_Member_Role {
	if admin {
		return backuppb.Group_Member_ADMINISTRATOR
	}
	return backuppb.Group_Member_DEFAULT
}

// fillGroup puts a group's state, as Signal's servers gave it, into its
// frame.
func fillGroup(f *backuppb.Group, g sig.Group) {
	level := func(s string, unknown backuppb.Group_AccessControl_AccessRequired) backuppb.Group_AccessControl_AccessRequired {
		if l, ok := accessLevels[s]; ok {
			return l
		}
		return unknown // the format has no "not known": a new group's setting
	}
	snap := &backuppb.Group_GroupSnapshot{
		AvatarUrl: g.AvatarURL, Version: g.Revision, InviteLinkPassword: g.InviteLinkPass, AnnouncementsOnly: g.AnnouncementsOnly,
		AccessControl: &backuppb.Group_AccessControl{
			Attributes:        level(g.AccessAttributes, backuppb.Group_AccessControl_MEMBER),
			Members:           level(g.AccessMembers, backuppb.Group_AccessControl_MEMBER),
			AddFromInviteLink: level(g.AccessInviteLink, backuppb.Group_AccessControl_UNSATISFIABLE),
		},
	}
	if g.Title != "" {
		snap.Title = &backuppb.Group_GroupAttributeBlob{Content: &backuppb.Group_GroupAttributeBlob_Title{Title: g.Title}}
	}
	if g.Description != "" {
		snap.Description = &backuppb.Group_GroupAttributeBlob{Content: &backuppb.Group_GroupAttributeBlob_DescriptionText{DescriptionText: g.Description}}
	}
	if g.Timer > 0 {
		snap.DisappearingMessagesTimer = &backuppb.Group_GroupAttributeBlob{Content: &backuppb.Group_GroupAttributeBlob_DisappearingMessagesDuration{DisappearingMessagesDuration: g.Timer}}
	}
	for _, m := range g.Members {
		if id := serviceID(m.ServiceID); len(id) == 16 {
			snap.Members = append(snap.Members, &backuppb.Group_Member{UserId: id, Role: role(m.Admin), JoinedAtVersion: m.JoinedAt})
		}
	}
	for _, m := range g.Pending {
		if id := serviceID(m.ServiceID); id != nil {
			snap.MembersPendingProfileKey = append(snap.MembersPendingProfileKey, &backuppb.Group_MemberPendingProfileKey{
				Member: &backuppb.Group_Member{UserId: id, Role: role(m.Admin)}, AddedByUserId: serviceID(m.AddedByACI), Timestamp: m.Timestamp,
			})
		}
	}
	for _, m := range g.Requesting {
		if id := serviceID(m.ServiceID); len(id) == 16 {
			snap.MembersPendingAdminApproval = append(snap.MembersPendingAdminApproval, &backuppb.Group_MemberPendingAdminApproval{UserId: id, Timestamp: m.Timestamp})
		}
	}
	for _, m := range g.Banned {
		if id := serviceID(m.ServiceID); id != nil {
			snap.MembersBanned = append(snap.MembersBanned, &backuppb.Group_MemberBanned{UserId: id, Timestamp: m.Timestamp})
		}
	}
	f.Snapshot = snap
}

// chatRecipient is the recipient a conversation is with.
func (a *Archiver) chatRecipient(chat sig.Chat) (uint64, error) {
	if chat.IsGroup() {
		return a.groupID(chat)
	}
	return a.contactID(chat.ACI)
}

// chatID returns the conversation's chat, adding one if the file has none.
func (a *Archiver) chatID(chat sig.Chat) (uint64, error) {
	rid, err := a.chatRecipient(chat)
	if err != nil {
		return 0, err
	}
	if c, ok := a.store.ChatOf(rid); ok {
		return c.Id, nil
	}
	return a.store.AddChat(&backuppb.Chat{RecipientId: rid})
}

// findChat is the conversation's chat if the file has one: for events that
// only make sense for a chat that is there.
func (a *Archiver) findChat(chat sig.Chat) (uint64, bool) {
	rid, ok := a.byACI[strings.ToLower(chat.ACI)]
	if chat.IsGroup() {
		rid, ok = a.byGroup[chat.GroupID]
	}
	if !ok {
		return 0, false
	}
	c, ok := a.store.ChatOf(rid)
	if !ok {
		return 0, false
	}
	return c.Id, true
}

// key is a message's key in the file, if its author is in it.
func (a *Archiver) key(t sig.Target) (sigexport.ItemKey, bool) {
	id, ok := a.byACI[strings.ToLower(t.AuthorACI)]
	return sigexport.ItemKey{Author: id, Sent: t.Sent}, ok
}

func (a *Archiver) read(e *sig.Read) error {
	for _, t := range e.Messages {
		k, ok := a.key(t)
		if !ok {
			continue
		}
		var chat uint64
		_, err := a.store.UpdateItem(k, func(it *backuppb.ChatItem) (*backuppb.ChatItem, error) {
			chat = it.ChatId
			if in := it.GetIncoming(); in != nil {
				in.Read = true
			}
			return it, nil
		})
		if err != nil {
			return err
		}
		// A message the file does not hold (a disappearing one) was read
		// all the same: its chat is read up to it.
		if chat == 0 {
			if c, ok := a.store.ChatOf(k.Author); ok {
				chat = c.Id
			}
		}
		a.unread.read(chat, t.Sent)
	}
	return nil
}

func (a *Archiver) deleteForMe(e *sig.DeleteForMe) error {
	var hashes [][]byte
	remove := func(k sigexport.ItemKey) error {
		var gone *backuppb.ChatItem
		_, err := a.store.UpdateItem(k, func(it *backuppb.ChatItem) (*backuppb.ChatItem, error) {
			hashes = append(hashes, mediaHashes(it)...)
			a.media.drop(it.AuthorId, it.DateSent)
			gone = it
			return nil, nil
		})
		if gone != nil {
			a.notifyChange(gone, "delete", time.Now())
		}
		return err
	}
	for _, t := range e.Messages {
		if k, ok := a.key(t.Target); ok {
			if err := remove(k); err != nil {
				return err
			}
		}
	}
	for _, conv := range e.Conversations {
		chat, ok := a.findChat(conv)
		if !ok {
			continue
		}
		if err := a.store.Flush(false); err != nil {
			return err
		}
		var keys []sigexport.ItemKey
		prefix := []byte(fmt.Sprintf(`{"chatItem":{"chatId":"%d",`, chat))
		err := a.store.ScanItems(func(line []byte) bool { return bytes.HasPrefix(line, prefix) }, func(it *backuppb.ChatItem) error {
			keys = append(keys, sigexport.ItemKey{Author: it.AuthorId, Sent: it.DateSent})
			return nil
		})
		if err != nil {
			return err
		}
		for _, k := range keys {
			if err := remove(k); err != nil {
				return err
			}
		}
		a.unread.read(chat, ^uint64(0)>>1)
	}
	return a.dropMedia(hashes)
}

// dropMedia removes the files of content that was deleted, unless another
// message has the same file (files are named by their content, so two
// messages with the same picture share one).
func (a *Archiver) dropMedia(hashes [][]byte) error {
	if len(hashes) == 0 {
		return nil
	}
	if err := a.store.Flush(false); err != nil {
		return err
	}
	f, err := os.Open(a.store.MainPath())
	if err != nil {
		return err
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		return err
	}
	for _, h := range hashes {
		path, ok := a.store.MediaFile(h)
		if !ok || bytes.Contains(data, []byte(`"plaintextHash":"`+base64.StdEncoding.EncodeToString(h)+`"`)) {
			continue
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// Name is what a recipient is called: for people, the name the account's
// own contact list gives them, else their nickname, else the name they
// gave themselves, else their number.
func Name(r *backuppb.Recipient) string {
	join := func(parts ...string) string { return strings.TrimSpace(strings.Join(parts, " ")) }
	switch d := r.GetDestination().(type) {
	case *backuppb.Recipient_Contact:
		c := d.Contact
		for _, n := range []string{
			join(c.GetSystemGivenName(), c.GetSystemFamilyName()), join(c.GetNickname().GetGiven(), c.GetNickname().GetFamily()),
			join(c.GetProfileGivenName(), c.GetProfileFamilyName()), c.GetUsername(),
		} {
			if n != "" {
				return n
			}
		}
		if c.E164 != nil {
			return "+" + strconv.FormatUint(c.GetE164(), 10)
		}
		if u, err := uuid.FromBytes(c.GetAci()); err == nil {
			return u.String()
		}
	case *backuppb.Recipient_Group:
		if t := d.Group.GetSnapshot().GetTitle().GetTitle(); t != "" {
			return t
		}
		return "Group"
	case *backuppb.Recipient_Self:
		return "Note to Self"
	case *backuppb.Recipient_ReleaseNotes:
		return "Signal"
	case *backuppb.Recipient_DistributionList:
		return d.DistributionList.GetDistributionList().GetName()
	case *backuppb.Recipient_CallLink:
		return d.CallLink.GetName()
	}
	return ""
}

// Kind is what a recipient is: contact, group, self, or another of the
// format's kinds.
func Kind(r *backuppb.Recipient) string {
	switch r.GetDestination().(type) {
	case *backuppb.Recipient_Contact:
		return "contact"
	case *backuppb.Recipient_Group:
		return "group"
	case *backuppb.Recipient_Self:
		return "self"
	case *backuppb.Recipient_ReleaseNotes:
		return "release-notes"
	case *backuppb.Recipient_DistributionList:
		return "distribution-list"
	case *backuppb.Recipient_CallLink:
		return "call-link"
	}
	return ""
}

// Target is the conversation of a recipient, for sending: false for one
// that takes no messages.
func Target(r *backuppb.Recipient, selfACI string) (sig.Chat, bool) {
	switch d := r.GetDestination().(type) {
	case *backuppb.Recipient_Contact:
		if u, err := uuid.FromBytes(d.Contact.GetAci()); err == nil {
			return sig.Chat{ACI: u.String()}, true
		}
	case *backuppb.Recipient_Group:
		if id, err := sig.GroupID(d.Group.GetMasterKey()); err == nil {
			return sig.Chat{GroupID: id, GroupMasterKey: d.Group.GetMasterKey()}, true
		}
	case *backuppb.Recipient_Self:
		return sig.Chat{ACI: selfACI}, selfACI != ""
	}
	return sig.Chat{}, false
}

func decodeInfo(b []byte) (*backuppb.BackupInfo, error) {
	return sigjson.DecodeInfo(b)
}

func base(path string) string { return filepath.Base(path) }
