// Package sigarchiver turns what Signal tells a linked device (sig's
// events, and the history a phone transfers when linking) into the
// account's folder (sigexport): messages become backup frames appended to
// main.jsonl, edits, reactions, deletes and read flags become changes to
// earlier lines, attachments are fetched into files/. It also keeps what
// the sync says of itself: unread chats, the Screener, status.json, the
// `watch` stream.
//
// Saving never tells Signal anything. What here does, each only when its
// command is run: MarkRead (`sigcli mark-read`), Block (`sigcli screener
// block`), DeleteChat (`sigcli delete-chat`) and ReportSpam (`sigcli
// report-spam`).
package sigarchiver

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	"github.com/ferdousbhai/messages-for-omarchy/internal/screen"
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
	FreshGroup(ctx context.Context, chat sig.Chat) (sig.Group, error) // never an earlier answer; wraps sig.ErrUnreachable when it could not ask
	Download(ctx context.Context, a sig.Attachment, into *os.File) error
	TransferPending() bool
	Transfer(ctx context.Context, fn func(info []byte, next func() ([]byte, error)) error) error
	SkipTransfer(ctx context.Context) error
	// MarkRead tells Signal the account read these messages of sender's;
	// Block has the account block someone. LeaveGroup, DeleteChat,
	// ReportSpam and Spam delete a chat and report it (see the sig.Client
	// methods of those names). Nothing but their commands calls them.
	MarkRead(ctx context.Context, sender string, sent []uint64) error
	Block(ctx context.Context, aci string) error
	LeaveGroup(ctx context.Context, chat sig.Chat) (bool, error)
	DeleteChat(ctx context.Context, chat sig.Chat, recent []sig.Target) error
	ReportSpam(ctx context.Context, sender, serverGUID string, token []byte) error
	Spam(ctx context.Context, chat sig.Chat) error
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

	mu        sync.Mutex        // one writer of frames at a time
	byACI     map[string]uint64 // lowercase ACI → recipient id
	byGroup   map[string]uint64 // group id (base64) → recipient id
	byPNI     map[string]uint64 // lowercase PNI → recipient id
	byNumber  map[uint64]uint64 // phone number → recipient id
	held      []*sig.Message    // own messages a failing disk refused, when not even the retry spool could be written
	retryDue  atomic.Bool
	caughtUp  atomic.Bool
	heldCount atomic.Int64
	failApply func(sig.Event) error // tests: the disk failing

	ready        atomic.Bool // the file exists and events are applied as they come
	historyGoing atomic.Bool
	started      atomic.Bool
	ctx          context.Context
	wg           sync.WaitGroup

	// Single-event contact lookup cache (guarded by a.mu) to avoid repeating
	// Contact() inside knows() right after contactID().
	lookedUpACI    string
	lookedUpPerson sig.Person
	lookedUpOK     bool
	lookedUpAt     time.Time

	// Background contact/group resolver for lookups that timed out inside
	// Signal's WebSocket callback so slow profile/group RPCs never block
	// incoming messages.
	resolveMu sync.Mutex
	resolving map[string]bool
	resolveCh chan resolveJob
	retryWake chan struct{}
	barWake   chan struct{}

	added        atomic.Int64
	lastActivity atomic.Int64 // unix nanoseconds
	media        *mediaQueue
	keys         *keyStore
	fetching     sync.Mutex
	carried      map[uint64]bool // the file's chats a merged history carried (nil: all of them)
	unread       *unread
	tokens       *reportTokens
	screen       *screen.List
	status       *statusTracker
	watch        *watch.Hub
	// What NewestMessage last read of every chat, and when.
	newestMu   sync.Mutex
	newest     map[uint64]watch.Message
	newestAt   time.Time
	newestLast map[uint64]uint64 // each chat's newest sent time, as the index had it then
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
		resolving: map[string]bool{}, resolveCh: make(chan resolveJob, 64),
		retryWake: make(chan struct{}, 1), barWake: make(chan struct{}, 1),
	}
	a.self.ACI = strings.ToLower(self.ACI)
	var err error
	if a.media, err = loadMediaQueue(a.store.MetaPath("media-queue.json")); err != nil {
		return nil, err
	}
	if a.keys, err = loadKeys(a.store.MetaPath(keysFile)); err != nil {
		return nil, err
	}
	if a.unread, err = loadUnread(a.store.MetaPath("unread.json")); err != nil {
		return nil, err
	}
	a.unread.onChange = a.notifyBar
	if a.tokens, err = loadTokens(a.store.MetaPath(tokensFile)); err != nil {
		return nil, err
	}
	for _, path := range []string{a.spoolPath(), a.retryPath()} {
		if _, err := readSpool(path); err != nil {
			return nil, err
		}
	}
	a.screen = OpenScreener(a.store.Root())
	a.status = newStatusTracker(a.store.Root())
	a.lastActivity.Store(time.Now().UnixNano())
	if _, err := os.Stat(a.retryPath()); err == nil {
		a.retryDue.Store(true)
	}
	if a.store.Exists() && !opts.Conn.TransferPending() {
		a.index()
		a.ready.Store(true)
	}
	return a, nil
}

// index maps the file's recipients by what Signal calls them.
func (a *Archiver) index() {
	a.byACI, a.byGroup = map[string]uint64{}, map[string]uint64{}
	a.byPNI, a.byNumber = map[string]uint64{}, map[uint64]uint64{}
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
		if u, err := uuid.FromBytes(d.Contact.GetPni()); err == nil {
			a.byPNI[u.String()] = r.Id
		}
		if d.Contact.E164 != nil {
			a.byNumber[d.Contact.GetE164()] = r.Id
		}
	case *backuppb.Recipient_Group:
		// Legacy main.jsonl files carry masterKey inline; backfill .sigcli/keys.json
		// so group routing survives once main.jsonl is sanitized.
		if inline := d.Group.GetMasterKey(); len(inline) == 32 {
			if err := a.keys.setGroup(r.Id, inline); err != nil {
				a.logf("warning: %v", err) // the file has it still
			}
		}
		if mk := a.keys.group(r.Id, d.Group.GetMasterKey()); len(mk) == 32 {
			if id, err := sig.GroupID(mk); err == nil {
				a.byGroup[id] = r.Id
			}
		}
	case *backuppb.Recipient_Self:
		a.byACI[a.self.ACI] = r.Id
	}
}

// Start runs the archiver's background work until ctx ends: folding queued
// changes into main.jsonl, fetching attachments, reporting status, and
// finishing deferred contact/group lookups.
func (a *Archiver) Start(ctx context.Context) {
	a.ctx = ctx
	a.started.Store(true)
	a.wg.Add(4)
	go func() { defer a.wg.Done(); a.foldLoop(ctx) }()
	go func() { defer a.wg.Done(); a.mediaLoop(ctx) }()
	go func() { defer a.wg.Done(); a.reportStatus(ctx) }()
	go func() { defer a.wg.Done(); a.resolveLoop(ctx) }()
}

// Close waits for the background work (its context must have ended) and
// saves what is kept in memory. The store is the caller's to close.
func (a *Archiver) Close() {
	a.wg.Wait()
	a.watch.Close()
	a.media.save()
	a.unread.save()
	a.tokens.save()
	if err := a.keys.save(); err != nil {
		a.logf("warning: %v", err)
	}
}

// Notify returns a channel signaled whenever the account's bar-visible state
// (connection, unread chats, or incoming messages) changes.
func (a *Archiver) Notify() <-chan struct{} { return a.barWake }

func (a *Archiver) notifyBar() {
	select {
	case a.barWake <- struct{}{}:
	default:
	}
}

func (a *Archiver) wakeRetry() {
	select {
	case a.retryWake <- struct{}{}:
	default:
	}
}

// foldTick is how long retry-queued messages wait between attempts.
var foldTick = 500 * time.Millisecond

func (a *Archiver) foldLoop(ctx context.Context) {
	var notBefore time.Time // a fold that failed is not tried again before backoff
	wait := foldRetry
	var foldT, retryT *time.Timer
	var foldC, retryC <-chan time.Time
	defer func() {
		if foldT != nil {
			foldT.Stop()
		}
		if retryT != nil {
			retryT.Stop()
		}
	}()
	armFold := func(now time.Time) {
		d, ok := a.store.NextFold(now)
		if !ok {
			if foldT != nil {
				foldT.Stop()
			}
			foldC = nil
			return
		}
		if rem := notBefore.Sub(now); rem > d {
			d = rem
		}
		if foldT == nil {
			foldT = time.NewTimer(d)
		} else {
			foldT.Stop()
			foldT.Reset(d)
		}
		foldC = foldT.C
	}
	armRetry := func() {
		if !a.retryDue.Load() {
			if retryT != nil {
				retryT.Stop()
			}
			retryC = nil
			return
		}
		if retryC != nil {
			return
		}
		if retryT == nil {
			retryT = time.NewTimer(foldTick)
		} else {
			retryT.Reset(foldTick)
		}
		retryC = retryT.C
	}
	armFold(time.Now())
	armRetry()
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.store.Dirty():
			armFold(time.Now())
		case <-a.retryWake:
			armRetry()
		case <-retryC:
			retryC = nil
			a.retry()
			armRetry()
		case now := <-foldC:
			foldC = nil
			if now.Before(notBefore) {
				armFold(now)
				continue
			}
			if a.store.Pending() == 0 {
				a.store.SaveIndex()
				armFold(now)
				continue
			}
			if err := a.store.MaybeFold(now); err != nil {
				a.logf("folding changes into %s: %v (they stay queued; trying again in %s)", sigexport.MainFile, err, wait)
				notBefore, wait = now.Add(wait), min(wait*2, 5*time.Minute)
				armFold(now)
				continue
			}
			wait = foldRetry
			armFold(now)
		}
	}
}

// foldRetry is the first wait after a fold that failed; it doubles up to
// five minutes.
var foldRetry = 5 * time.Second

// Added is how many messages this run saved.
func (a *Archiver) Added() int64 { return a.added.Load() }

// Idle is how long nothing has been saved or fetched.
func (a *Archiver) Idle() time.Duration {
	return time.Since(time.Unix(0, a.lastActivity.Load()))
}

// CaughtUp reports whether Signal has said, on this connection, that it
// holds nothing more for this device: until then "nothing new for a while"
// may only mean that the backlog has not started to arrive.
func (a *Archiver) CaughtUp() bool { return a.caughtUp.Load() }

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
		a.caughtUp.Store(false) // what Signal holds for this device is not known to be here yet
		if e.State == sig.Connected {
			a.startHistory()
		}
		return nil
	case *sig.QueueEmpty:
		// Everything Signal held for this device while it was away has been
		// handed over (and, the handler being synchronous, saved).
		a.caughtUp.Store(true)
		a.touch()
		return nil
	case *sig.DecryptionError:
		a.logf("a message from %s could not be decrypted (%v); Signal is asked to send it again", e.SenderACI, e.Err)
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	defer a.touch() // any event is activity, a reaction or an edit as much as a message
	m, isMessage := ev.(*sig.Message)
	own := isMessage && strings.EqualFold(m.SenderACI, a.self.ACI)
	if !a.ready.Load() {
		err := a.spool(ev)
		if err != nil && own { // handed over once (see below): never refused
			a.keepForRetry(ev, err)
			return nil
		}
		return err
	}
	// Messages kept for a failing disk come first, or what follows them
	// would be applied to a file that does not have them yet (an edit of a
	// message still waiting would find nothing to edit, and be lost).
	if a.retryDue.Load() {
		if a.retryNow(); a.retryDue.Load() && isMessage {
			if own {
				a.keepForRetry(ev, errors.New("earlier messages are still waiting for the disk"))
				return nil
			}
			if targeted(m) {
				return errors.New("a change to a message arrived while earlier messages wait for the disk: left with Signal for now")
			}
		}
	}
	err := a.apply(ev)
	// A message the account sent from another device is handed over once:
	// Signal does not deliver it again if saving it fails. Kept, then.
	if err != nil && ioFailure(err) && own {
		a.keepForRetry(ev, err)
		return nil
	}
	return err
}

func (a *Archiver) apply(ev sig.Event) error {
	if a.failApply != nil {
		if err := a.failApply(ev); err != nil {
			return err
		}
	}
	switch e := ev.(type) {
	case *sig.Message:
		return a.save(e, true)
	case *sig.Read:
		return a.read(e)
	case *sig.DeleteForMe:
		return a.deleteForMe(e)
	case *sig.GroupAccepted:
		a.groupAccepted(e.GroupID)
	case *sig.Contacts:
		waitingList := a.screen.Waiting()
		var waiting map[string]bool
		if len(waitingList) > 0 {
			waiting = make(map[string]bool, len(waitingList))
			for _, key := range waitingList {
				waiting[key] = true
			}
		}
		for _, p := range e.People {
			if id, ok := a.byACI[strings.ToLower(p.ACI)]; ok && id != a.store.SelfID() {
				if err := a.store.UpdateRecipient(id, func(r *backuppb.Recipient) bool { fillContact(r.GetContact(), p, a.numberFree(p, id)); return true }); err != nil {
					return err
				}
				a.renote(id)
				a.nowKnown(id, p, waiting)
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
	if !a.historyGoing.CompareAndSwap(false, true) {
		return
	}
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		defer a.historyGoing.Store(false)
		for a.ctx.Err() == nil {
			err := a.history(a.ctx)
			if err == nil {
				return
			}
			a.logf("preparing %s: %v (trying again in %s)", sigexport.MainFile, err, transferRetry)
			select {
			case <-a.ctx.Done():
			case <-time.After(transferRetry):
			}
		}
	}()
}

func (a *Archiver) history(ctx context.Context) error {
	if a.conn.TransferPending() {
		since := a.transferSince()
		a.status.set(func(s *Status) {
			s.History = "awaited: waiting for the phone to transfer message history (since " + since.Format(time.RFC3339) + ", for up to " + transferWait.String() + ")"
		})
		a.logf("waiting for the phone to transfer message history (this can take a while)…")
		err := a.conn.Transfer(ctx, func(info []byte, next func() ([]byte, error)) error {
			err := a.importHistory(info, next)
			if err != nil && ctx.Err() == nil {
				// Frames that cannot be saved cannot be the next time
				// either, unless it was the disk that failed (below).
				err = fmt.Errorf("%w: %w", sig.ErrBadArchive, err)
			}
			return err
		})
		switch {
		case errors.Is(err, sig.ErrNoTransfer):
			a.logf("the phone transferred no history: saving starts now")
			a.status.set(func(s *Status) { s.HistoryDone = "the phone sent none" })
		case err != nil && ctx.Err() != nil:
			return err
		case err != nil:
			// Two things can be wrong, and they are told apart. The
			// history is not here yet (the phone is preparing it, the
			// connection dropped, the computer slept), or the disk failed
			// while it was read or saved: that is waited out, across
			// restarts, for transferWait from the first asking, and costs
			// nothing. Or it came and cannot be used: that fails the same
			// way every time, so after a few tries it is given up.
			// Either way the account must not go unsaved for good: when
			// the transfer is given up it is said, and saving starts
			// without the history.
			if errors.Is(err, sig.ErrBadArchive) && !ioFailure(err) {
				if n := a.countTransferFailure(); n < transferTries {
					return fmt.Errorf("the history transfer failed (try %d of %d): %w", n, transferTries, err)
				}
			} else if waited := time.Since(a.transferSince()); waited < transferWait {
				return err
			} else {
				err = fmt.Errorf("the phone did not deliver it within %s: %w", transferWait, err)
			}
			if skipErr := a.conn.SkipTransfer(ctx); skipErr != nil {
				return skipErr
			}
			why := "history was not transferred (" + err.Error() + "): link again and choose Transfer to try once more"
			a.status.set(func(s *Status) { s.HistoryFailed, s.HistoryDone = why, "given up" })
			a.logf("%s", why)
		default:
			a.status.set(func(s *Status) { s.HistoryFailed, s.HistoryDone = "", "transferred" })
		}
		for _, name := range []string{"transfer-failures", "transfer-since"} {
			_ = os.Remove(a.store.MetaPath(name))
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
	// What arrived before the file existed. A message the transferred
	// history already holds is not written twice.
	if err := a.replay(a.spoolPath()); err != nil {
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
	a.status.set(func(s *Status) { s.History = "in progress: reading the transferred message history" })
	var importedJobs []job
	if a.store.Exists() {
		a.index()
		var err error
		if importedJobs, err = a.mergeHistory(next); err != nil {
			return err
		}
	} else {
		info, err := sigjson.DecodeInfo(infoBytes)
		if err != nil {
			return err
		}
		// Tap raw protobuf frames before store.Import hands them to libsignal's
		// BackupJsonExporter, which strips group masterKeys and attachment keys.
		groupKeys := map[uint64][]byte{}
		tapped := func() ([]byte, error) {
			raw, err := next()
			if err != nil {
				return nil, err
			}
			f := &backuppb.Frame{}
			if proto.Unmarshal(raw, f) == nil {
				switch it := f.Item.(type) {
				case *backuppb.Frame_Recipient:
					if mk := it.Recipient.GetGroup().GetMasterKey(); len(mk) == 32 {
						groupKeys[it.Recipient.Id] = bytes.Clone(mk)
					}
				case *backuppb.Frame_ChatItem:
					importedJobs = append(importedJobs, pendingJobsOf(it.ChatItem)...)
				}
			}
			return raw, nil
		}
		if err := a.store.Import(info, tapped); err != nil {
			return err
		}
		if err := a.keys.setGroups(groupKeys); err != nil {
			return err
		}
		a.index()
	}
	return a.afterImport(importedJobs)
}

// pendingJobsOf extracts downloadable attachment jobs from a raw (pre-sanitization)
// ChatItem that libsignal's export policy keeps (non-disappearing, non-view-once).
func pendingJobsOf(it *backuppb.ChatItem) []job {
	if it == nil || it.ExpiresInMs != nil || it.GetViewOnceMessage() != nil {
		return nil
	}
	var out []job
	for _, p := range pointers(it) {
		loc := p.fp.GetLocatorInfo()
		if loc.GetTransitCdnKey() == "" || len(loc.GetKey()) == 0 {
			continue
		}
		out = append(out, job{Author: it.AuthorId, Sent: it.DateSent, Att: attachmentOf(p.fp)})
	}
	return out
}

// afterImport reads the file once for what the import brought: which chats
// hold unread messages, and which attachments can still be fetched.
func (a *Archiver) afterImport(importedJobs []job) error {
	n := 0
	cutoff := uint64(time.Now().Add(-transitWindow).UnixMilli())
	err := a.store.ScanItems(nil, func(it *backuppb.ChatItem) error {
		n++
		if in := it.GetIncoming(); in != nil {
			a.unread.seed(it.ChatId, it.DateSent, in.Read)
		} else if it.GetOutgoing() != nil {
			a.unread.seed(it.ChatId, it.DateSent, true)
		}
		// Legacy unsanitized files may still carry inline keys.
		for _, p := range pointers(it) {
			loc := p.fp.GetLocatorInfo()
			if loc.GetTransitCdnKey() == "" || len(loc.GetKey()) == 0 {
				continue // never uploaded where this device can reach it, or sanitized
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
	for _, j := range importedJobs {
		if ts := j.Att.UploadTimestamp; ts != 0 && ts < cutoff {
			continue
		}
		if _, have := a.store.MediaFile(j.Att.PlaintextHash); have {
			continue
		}
		a.media.add(j)
	}
	// The phone's chats came with their timers: those the history carried,
	// and no others (a chat the file has from before, which the phone did
	// not send, says nothing of its timer now).
	for _, c := range a.store.Chats() {
		if a.carried == nil || a.carried[c.Chat.Id] {
			a.unread.timerSeen(c.Chat.Id)
		}
	}
	a.carried = nil
	a.media.save()
	a.unread.save()
	a.logf("message history: %d messages; %d attachments from the last %d days to fetch", n, a.media.len(), int(transitWindow.Hours()/24))
	a.touch()
	return err
}

// How a history transfer is waited for: asked again every transferRetry
// for as long as it is not here, for transferWait in all from the first
// asking (the count survives restarts); and given up after transferTries
// times of having come and being unusable.
var (
	transferTries = 3
	transferRetry = time.Minute
	transferWait  = 24 * time.Hour
)

// transferSince is when the history was first asked for, noted in the
// folder so that a restart does not start the wait anew.
func (a *Archiver) transferSince() time.Time {
	path := a.store.MetaPath("transfer-since")
	if data, err := os.ReadFile(path); err == nil {
		if sec, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64); err == nil {
			return time.Unix(sec, 0)
		}
	}
	now := time.Now()
	_ = os.WriteFile(path, []byte(strconv.FormatInt(now.Unix(), 10)+"\n"), 0o600)
	return now
}

// countTransferFailure notes one more failed transfer, across restarts, and
// returns how many there have been.
func (a *Archiver) countTransferFailure() int {
	path := a.store.MetaPath("transfer-failures")
	data, _ := os.ReadFile(path)
	n, _ := strconv.Atoi(strings.TrimSpace(string(data)))
	n++
	_ = os.WriteFile(path, []byte(strconv.Itoa(n)+"\n"), 0o600)
	return n
}

// transitWindow is about how long Signal's servers keep an attachment.
const transitWindow = 45 * 24 * time.Hour

// lookupTimeout bounds blocking Contact/Group RPCs made synchronously inside
// Handle (Signal's WebSocket receive callback). Lookups that exceed it fall
// back to a placeholder frame immediately and finish asynchronously in
// resolveLoop.
var (
	lookupTimeout      = 5 * time.Second
	asyncLookupTimeout = 30 * time.Second
)

func (a *Archiver) lookupCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(a.ctx, lookupTimeout)
}

type resolveJob struct {
	key         string
	recipientID uint64
	aci         string
	chat        sig.Chat
}

func (a *Archiver) queueContactResolve(id uint64, aci string) {
	a.enqueueResolve(resolveJob{key: "c:" + aci, recipientID: id, aci: aci})
}

func (a *Archiver) queueGroupResolve(id uint64, chat sig.Chat) {
	a.enqueueResolve(resolveJob{key: "g:" + chat.GroupID, recipientID: id, chat: chat})
}

func (a *Archiver) enqueueResolve(j resolveJob) {
	if !a.started.Load() {
		return
	}
	a.resolveMu.Lock()
	if a.resolving[j.key] {
		a.resolveMu.Unlock()
		return
	}
	a.resolving[j.key] = true
	a.resolveMu.Unlock()
	select {
	case a.resolveCh <- j:
	default:
		a.resolveMu.Lock()
		delete(a.resolving, j.key)
		a.resolveMu.Unlock()
	}
}

func (a *Archiver) resolveLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case j := <-a.resolveCh:
			a.finishResolve(ctx, j)
			a.resolveMu.Lock()
			delete(a.resolving, j.key)
			a.resolveMu.Unlock()
		}
	}
}

func (a *Archiver) finishResolve(ctx context.Context, j resolveJob) {
	rctx, cancel := context.WithTimeout(ctx, asyncLookupTimeout)
	defer cancel()
	if j.aci != "" {
		p, err := a.conn.Contact(rctx, j.aci)
		if err != nil {
			return
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		id, ok := a.byACI[j.aci]
		if !ok || id == a.store.SelfID() {
			return
		}
		if err := a.store.UpdateRecipient(id, func(r *backuppb.Recipient) bool {
			fillContact(r.GetContact(), p, a.numberFree(p, id))
			return true
		}); err != nil {
			return
		}
		a.renote(id)
		if waitingList := a.screen.Waiting(); len(waitingList) > 0 {
			waiting := make(map[string]bool, len(waitingList))
			for _, key := range waitingList {
				waiting[key] = true
			}
			a.nowKnown(id, p, waiting)
		}
		return
	}
	g, err := a.conn.Group(rctx, j.chat)
	if err != nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	id, ok := a.byGroup[j.chat.GroupID]
	if !ok {
		return
	}
	_ = a.store.UpdateRecipient(id, func(r *backuppb.Recipient) bool {
		fillGroup(r.GetGroup(), g)
		return true
	})
}

// contactID returns the recipient for a person, adding one if the file has
// none: with their names if the connection can tell within lookupTimeout, else
// with only their ACI (resolved asynchronously in the background).
func (a *Archiver) contactID(aci string) (uint64, error) {
	aci = strings.ToLower(aci)
	if id, ok := a.byACI[aci]; ok {
		return id, nil
	}
	u, err := uuid.Parse(aci)
	if err != nil {
		return 0, fmt.Errorf("sender %q: %w", aci, err)
	}
	lctx, cancel := a.lookupCtx()
	p, perr := a.conn.Contact(lctx, aci)
	cancel()
	a.lookedUpACI, a.lookedUpPerson, a.lookedUpOK, a.lookedUpAt = aci, p, perr == nil, time.Now()
	if perr != nil {
		a.logf("names of %s not known yet: %v", aci, perr)
	} else if id, ok := a.knownByNumber(p); ok {
		// The file knows this person already, by number only (a contact of
		// the phone's who had not written from this account before): the
		// same recipient, which now gets its ACI. A second recipient with
		// the same number would not be a valid export.
		err := a.store.UpdateRecipient(id, func(r *backuppb.Recipient) bool {
			r.GetContact().Aci = u[:]
			fillContact(r.GetContact(), p, true)
			return true
		})
		if err != nil {
			return 0, err
		}
		a.renote(id)
		return id, nil
	}
	c := &backuppb.Contact{Aci: u[:], Registration: &backuppb.Contact_Registered_{Registered: &backuppb.Contact_Registered{}}}
	if perr == nil {
		fillContact(c, p, a.numberFree(p, 0))
	}
	r := &backuppb.Recipient{Destination: &backuppb.Recipient_Contact{Contact: c}}
	id, err := a.store.AddRecipient(r)
	if err != nil {
		return 0, err
	}
	a.note(r)
	if errors.Is(perr, context.DeadlineExceeded) {
		a.queueContactResolve(id, aci)
	}
	return id, nil
}

func numberOf(p sig.Person) uint64 {
	n, _ := strconv.ParseUint(strings.TrimPrefix(p.Number, "+"), 10, 64)
	return n
}

// knownByNumber finds a recipient the file has without an ACI whose PNI
// or number is this person's.
func (a *Archiver) knownByNumber(p sig.Person) (uint64, bool) {
	id, ok := a.byPNI[strings.ToLower(p.PNI)]
	if !ok {
		id, ok = a.byNumber[numberOf(p)]
	}
	if !ok {
		return 0, false
	}
	r, _ := a.store.Recipient(id)
	return id, r.GetContact() != nil && len(r.GetContact().GetAci()) == 0
}

// numberFree reports whether this person's number and PNI may go into the
// frame of recipient id: no other recipient has them. (A number that moved
// to someone else stays with whoever the file had it for.)
func (a *Archiver) numberFree(p sig.Person, id uint64) bool {
	if other, ok := a.byNumber[numberOf(p)]; ok && other != id {
		return false
	}
	other, ok := a.byPNI[strings.ToLower(p.PNI)]
	return !ok || other == id
}

// renote takes a recipient's changed frame into the maps.
func (a *Archiver) renote(id uint64) {
	if r, ok := a.store.Recipient(id); ok {
		a.note(r)
	}
}

// fillContact puts what is known of a person into their frame. What the
// person says nothing of stays as the frame has it.
func fillContact(c *backuppb.Contact, p sig.Person, withNumber bool) {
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
	if n, err := strconv.ParseUint(strings.TrimPrefix(p.Number, "+"), 10, 64); err == nil && n > 0 && withNumber {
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
	if err := a.keys.save(); err != nil {
		return 0, err
	}
	id, known := a.byGroup[chat.GroupID]
	if known {
		if r, ok := a.store.Recipient(id); ok && len(r.GetGroup().GetSnapshot().GetMembers()) > 0 {
			return id, nil
		}
	}
	if !known && len(chat.GroupMasterKey) != 32 {
		return 0, fmt.Errorf("group %s is not in the file and its key is not known", chat.GroupID)
	}
	lctx, cancel := a.lookupCtx()
	g, err := a.conn.Group(lctx, chat)
	cancel()
	if err != nil {
		a.logf("group %s could not be read from Signal (%v); only its key is recorded for now", chat.GroupID, err)
		if known {
			if errors.Is(err, context.DeadlineExceeded) {
				a.queueGroupResolve(id, chat)
			}
			return id, nil
		}
		g = sig.Group{MasterKey: chat.GroupMasterKey}
	}
	if known {
		if err := a.keys.setGroup(id, g.MasterKey); err != nil {
			return 0, err
		}
		return id, a.store.UpdateRecipient(id, func(r *backuppb.Recipient) bool { fillGroup(r.GetGroup(), g); return true })
	}
	frame := &backuppb.Group{MasterKey: g.MasterKey, Whitelisted: true}
	fillGroup(frame, g)
	id, addErr := a.store.AddRecipient(&backuppb.Recipient{Destination: &backuppb.Recipient_Group{Group: frame}})
	if addErr != nil {
		return 0, addErr
	}
	a.byGroup[chat.GroupID] = id // first: the group is in the file, whatever becomes of its key
	if err := a.keys.setGroup(id, g.MasterKey); err != nil {
		return 0, err
	}
	if errors.Is(err, context.DeadlineExceeded) {
		a.queueGroupResolve(id, chat)
	}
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

// chatID returns the conversation's chat, adding one if the file has none:
// created then says so.
func (a *Archiver) chatID(chat sig.Chat) (id uint64, created bool, err error) {
	rid, err := a.chatRecipient(chat)
	if err != nil {
		return 0, false, err
	}
	if c, ok := a.store.ChatOf(rid); ok {
		return c.Id, false, nil
	}
	id, err = a.store.AddChat(&backuppb.Chat{RecipientId: rid})
	return id, err == nil, err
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
	newestGone := map[uint64]bool{} // chats whose newest message was removed
	droppedMedia := false
	remove := func(k sigexport.ItemKey) error {
		var gone *backuppb.ChatItem
		_, err := a.store.UpdateItem(k, func(it *backuppb.ChatItem) (*backuppb.ChatItem, error) {
			gone = it
			return nil, nil
		})
		if err != nil {
			return err
		}
		if gone != nil {
			hashes = append(hashes, mediaHashes(gone)...)
			a.media.drop(gone.AuthorId, gone.DateSent)
			for _, rev := range gone.Revisions {
				a.media.drop(rev.AuthorId, rev.DateSent)
			}
			droppedMedia = true
			a.notifyChange(gone, "delete", time.Now())
			if st, ok := a.store.ChatStat(gone.ChatId); ok && gone.DateSent >= st.Last {
				newestGone[gone.ChatId] = true
			}
		}
		return nil
	}
	for _, t := range e.Messages {
		if k, ok := a.key(t.Target); ok {
			if err := remove(k); err != nil {
				if droppedMedia {
					a.media.save()
				}
				return err
			}
		}
	}
	if droppedMedia {
		a.media.save()
	}
	if err := a.newestAgain(newestGone); err != nil {
		return err
	}
	if err := a.dropMedia(hashes); err != nil {
		return err
	}
	for _, conv := range e.Conversations {
		chat, ok := a.findChat(conv.Chat)
		if !ok {
			continue
		}
		if _, err := a.clearChat(chat, conv.UpTo, conv.Full); err != nil {
			return err
		}
	}
	return nil
}

// newestAgain finds the newest message left in each of these chats, whose
// newest was deleted for the account, so that the bar shows what is now
// the newest (rare: one pass over the file for them all).
func (a *Archiver) newestAgain(chats map[uint64]bool) error {
	if len(chats) == 0 {
		return nil
	}
	if err := a.store.Flush(false); err != nil {
		return err
	}
	left := map[uint64]uint64{}
	err := a.store.ScanLines(func(line []byte) error {
		if chat, sent, ok := sigexport.LineChatSent(line); ok && chats[chat] {
			left[chat] = max(left[chat], sent)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for chat := range chats {
		a.store.LowerLast(chat, left[chat])
	}
	return nil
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
	var paths []string
	var needles [][]byte
	for _, h := range hashes {
		if path, ok := a.store.MediaFile(h); ok {
			paths = append(paths, path)
			needles = append(needles, []byte(`"plaintextHash":"`+base64.StdEncoding.EncodeToString(h)+`"`))
		}
	}
	if len(paths) == 0 {
		return nil
	}
	held, err := a.store.Mentions(needles) // read line by line, never whole
	if err != nil {
		return err
	}
	for i, path := range paths {
		if held[i] {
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
func Name(r *backuppb.Recipient) string { return sigexport.RecipientName(r) }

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
// that takes no messages. Pass store so group master keys kept in
// .sigcli/keys.json are resolved after libsignal strips them from main.jsonl.
func Target(store *sigexport.Store, r *backuppb.Recipient, selfACI string) (sig.Chat, bool) {
	return targetWithMasterKey(r, selfACI, groupMasterKeyInStore(store, r))
}

func (a *Archiver) target(r *backuppb.Recipient) (sig.Chat, bool) {
	var mk []byte
	if r.GetGroup() != nil {
		mk = a.keys.group(r.Id, r.GetGroup().GetMasterKey())
	}
	return targetWithMasterKey(r, a.self.ACI, mk)
}

func targetWithMasterKey(r *backuppb.Recipient, selfACI string, groupMasterKey []byte) (sig.Chat, bool) {
	switch d := r.GetDestination().(type) {
	case *backuppb.Recipient_Contact:
		if u, err := uuid.FromBytes(d.Contact.GetAci()); err == nil {
			return sig.Chat{ACI: u.String()}, true
		}
	case *backuppb.Recipient_Group:
		if id, err := sig.GroupID(groupMasterKey); err == nil {
			return sig.Chat{GroupID: id, GroupMasterKey: groupMasterKey}, true
		}
	case *backuppb.Recipient_Self:
		return sig.Chat{ACI: selfACI}, selfACI != ""
	}
	return sig.Chat{}, false
}
