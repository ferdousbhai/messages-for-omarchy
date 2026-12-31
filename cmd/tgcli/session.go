package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/bar"
	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
	"github.com/ferdousbhai/messages-for-omarchy/internal/lock"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tg"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgaccounts"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgarchiver"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
)

// client is an account's connection: what tgcli uses of *tg.Client. Tests
// put a made-up one in its place; nothing else does.
type client interface {
	tgarchiver.Conn
	IsAuthed() bool
	IsConnected() bool
	Run(ctx context.Context, handler tg.Handler, fn func(ctx context.Context) error) error
	LoginQR(ctx context.Context, l tg.QRLogin) error
	LoginPhone(ctx context.Context, l tg.PhoneLogin) error
	Logout(ctx context.Context) error
	Resolve(ctx context.Context, target string) (tg.Peer, error)
	SendText(ctx context.Context, to tg.PeerID, text string, replyTo int) (tg.Message, error)
	SendFile(ctx context.Context, to tg.PeerID, path, caption string, replyTo int) (tg.Message, error)
	EditText(ctx context.Context, to tg.PeerID, id int, text string) (tg.Message, error)
	React(ctx context.Context, to tg.PeerID, id int, emoji string) (*tg.ReactionsChanged, error)
	SaveDraft(ctx context.Context, to tg.PeerID, text string, replyTo int) error
	Draft(ctx context.Context, of tg.PeerID) (string, int, time.Time, error)
}

var newClient = func(opts tg.Options) (client, error) {
	c, err := tg.New(opts)
	if err != nil {
		return nil, err
	}
	return c, nil
}

// session holds the store and the accounts a command works with. Only one
// process holds it at a time (the store LOCK); others talk to it over IPC.
type session struct {
	f        *rootFlags
	lock     *lock.Lock
	reg      *tgaccounts.Registry
	key      apiKey
	channels *bool // --include-channels, when given
	accounts []*account
}

// account is one Telegram account: its connection saving into its folder.
type account struct {
	tgaccounts.Account
	tg    client
	store *tgexport.Store
	arc   *tgarchiver.Archiver
	said  bar.Newest // what the bar's line last said of its unread chats

	cancel context.CancelFunc
	done   chan struct{} // closed when its run ended

	mu    sync.Mutex
	ended error // why its run ended for good, if it did
}

var errBusy = out.WithHint(errors.New("another tgcli is running (the tgcli-sync service? `systemctl --user stop tgcli-sync` first)"), "Try: systemctl --user stop tgcli-sync")

// picker chooses the accounts a command opens.
type picker func(*tgaccounts.Registry) ([]tgaccounts.Account, error)

// isLinked reads an account's store folder without changing it or
// connecting: for showing and choosing.
func isLinked(dir string) bool {
	_, ok := tg.SignedIn(dir)
	return ok
}

// one opens the account sel names (which may be "" with one linked).
func one(sel string) picker {
	return func(r *tgaccounts.Registry) ([]tgaccounts.Account, error) {
		a, err := selectAccount(r, sel)
		if err != nil {
			return nil, err
		}
		return []tgaccounts.Account{a}, nil
	}
}

// every opens all accounts. One that is logged out is opened only while
// its folder is kept (opening it would make it again): it is then shown as
// unlinked.
func every(r *tgaccounts.Registry) ([]tgaccounts.Account, error) {
	all, err := r.Filter("")
	if errors.Is(err, tgaccounts.ErrNone) {
		return nil, errUnlinked
	}
	var list []tgaccounts.Account
	var missing []string
	for _, a := range all {
		if r.Missing(a) {
			// Left out, as an unlinked one is: the others keep saving, and
			// doctor says what is wrong with this one.
			logf("%s is left out: %s", a.Label(), missingFolder(r.Root(a)))
			missing = append(missing, r.Root(a))
			continue
		}
		if _, statErr := os.Stat(r.Root(a)); statErr == nil || isLinked(r.SessionDir(a)) {
			list = append(list, a)
		}
	}
	if len(list) == 0 && len(missing) > 0 {
		return nil, fmt.Errorf("%w: %s", errFolderMissing, missingFolder(missing[0]))
	}
	return list, err
}

// selectAccount is reg.Select, telling linked accounts by their store
// folder.
func selectAccount(reg *tgaccounts.Registry, sel string) (tgaccounts.Account, error) {
	a, err := reg.Select(sel, isLinked)
	if errors.Is(err, tgaccounts.ErrNone) {
		err = errUnlinked
	}
	return a, err
}

// savedAccounts is the registry and the accounts sel names (all for ""), to
// read what is saved: with no account linked yet there are none, which is
// not a failure.
func savedAccounts(f *rootFlags, sel string) (*tgaccounts.Registry, []tgaccounts.Account, error) {
	reg, err := loadRegistry(f, false)
	if err != nil {
		return nil, nil, err
	}
	list, err := reg.Filter(sel)
	if errors.Is(err, tgaccounts.ErrNone) {
		list, err = nil, nil
	}
	return reg, list, err
}

// loadRegistry reads the accounts and follows renamed account folders;
// with the store lock held (save) it records what it found.
func loadRegistry(f *rootFlags, save bool) (*tgaccounts.Registry, error) {
	reg, err := tgaccounts.Load(f.storeDir, f.dir)
	if err != nil {
		return nil, err
	}
	notes, err := reg.Locate(save)
	if save {
		for _, n := range notes {
			logf("%s", n)
		}
	}
	return reg, err
}

// openSession takes the store lock, follows renamed account folders and
// opens the accounts pick chooses (none if pick is nil). channels is the
// --include-channels choice, nil when none was made.
func openSession(f *rootFlags, pick picker, channels *bool) (*session, error) {
	l, err := lock.Acquire(f.storeDir)
	if err != nil {
		if lock.IsLocked(err) {
			return nil, errBusy
		}
		return nil, err
	}
	s := &session{f: f, lock: l, channels: channels}
	if s.reg, err = loadRegistry(f, true); err != nil {
		s.close()
		return nil, err
	}
	f.noSync() // a folder from before gets it here
	if pick == nil {
		return s, nil
	}
	list, err := pick(s.reg)
	if err != nil {
		s.close()
		return nil, err
	}
	if s.key, err = lookupAPIKey(); err != nil {
		s.close()
		return nil, err
	}
	for _, a := range list {
		if _, err := s.open(a); err != nil {
			s.close()
			return nil, fmt.Errorf("account %s: %w", a.Label(), err)
		}
	}
	return s, nil
}

// open opens a's folder, claiming it, its connection and its archiver; the
// caller starts it.
func (s *session) open(a tgaccounts.Account) (*account, error) {
	root := s.reg.Root(a)
	if s.reg.Missing(a) {
		return nil, fmt.Errorf("%w: %s", errFolderMissing, missingFolder(root))
	}
	acct := &account{Account: a, done: make(chan struct{})}
	var err error
	if acct.store, err = tgexport.Open(tgexport.Options{Root: root, Location: time.Local, Logf: accountLog(a)}); err != nil {
		return nil, err
	}
	if err := tgaccounts.Claim(root, a.ID); err != nil {
		return nil, err
	}
	s.f.noSync() // the first account made the folder
	if err := s.reg.SetMade(a.ID); err != nil {
		return nil, err
	}
	settings, err := tgarchiver.LoadSettings(root)
	if err != nil {
		return nil, err
	}
	if s.channels != nil && *s.channels != settings.IncludeChannels {
		settings.IncludeChannels = *s.channels
		if err := tgarchiver.SaveSettings(root, settings); err != nil {
			return nil, err
		}
	}
	if acct.tg, err = newClient(clientOptions(s.key, s.reg.SessionDir(a), accountLog(a))); err != nil {
		return nil, err
	}
	acct.arc, err = tgarchiver.New(tgarchiver.Options{
		Store: acct.store, Conn: acct.tg, IncludeChannels: settings.IncludeChannels,
		MaxFileBytes: cli.MaxFileBytes("TGCLI_MAX_FILE_MB", logf), Logf: accountLog(a), PagePause: pagePause, FlushEvery: flushEvery,
	})
	if err != nil {
		return nil, err
	}
	s.accounts = append(s.accounts, acct)
	return acct, nil
}

// pagePause is the rest between two pages of older history; flushEvery is
// how long a change to a saved message may wait to be written with the
// chat's others (variables for tests).
var (
	pagePause  = time.Second
	flushEvery = 3 * time.Second
)

// closeWait is how long closing a session waits for its connections to
// end (a variable for tests).
var closeWait = 15 * time.Second

// errFolderMissing: an account that was saved before has no folder now.
// Nothing is saved for it: a fresh, empty folder in its place would look
// like its history, and would be in the way when the real one is back.
var errFolderMissing = errors.New("the account's folder is missing")

func missingFolder(root string) string {
	return root + " was saved into before and is not there now (a disk that is not mounted? moved?); nothing is saved until it is back. To start it afresh on purpose, make the empty folder yourself: mkdir " + strconv.Quote(root)
}

// accountLog prefixes messages with the account's folder.
func accountLog(a tgaccounts.Account) func(string, ...any) {
	return func(format string, args ...any) { logf("%s: "+format, append([]any{a.Folder}, args...)...) }
}

// account returns the open account sel names ("" with one linked).
func (s *session) account(sel string) (*account, error) {
	a, err := selectAccount(s.reg, sel)
	if err != nil {
		return nil, err
	}
	for _, acct := range s.accounts {
		if acct.ID == a.ID {
			return acct, nil
		}
	}
	return nil, fmt.Errorf("%s: %w", a.Label(), errUnlinked)
}

// linked is the open accounts that are signed in.
func (s *session) linked() []*account {
	var out []*account
	for _, a := range s.accounts {
		if a.tg.IsAuthed() {
			out = append(out, a)
		}
	}
	return out
}

// close shuts down in the order that loses nothing: the connections end
// and their handlers finish, what is kept in memory is saved, then the lock
// goes.
func (s *session) close() {
	for _, a := range s.accounts {
		if a.cancel != nil {
			a.cancel()
		}
	}
	// Each connection is given a while to end; one that does not is left
	// behind (what it had saved is on disk as it was made), not waited for
	// without end.
	for _, a := range s.accounts {
		if a.cancel == nil {
			continue
		}
		t := time.NewTimer(closeWait)
		select {
		case <-a.done:
			t.Stop()
		case <-t.C:
			logf("%s: its connection did not end within %s; going on without it", a.Label(), closeWait)
		}
	}
	for _, a := range s.accounts {
		a.arc.Close()
	}
	if s.lock != nil {
		_ = s.lock.Release()
	}
}

// Telegram's answers that no restart gets past, and what they mean.
var permanent = map[string]string{
	"API_ID_INVALID":         "Telegram refused the app key (api_id and api_hash): check them",
	"API_ID_PUBLISHED_FLOOD": "Telegram refused the app key: it is a published one",
	"UPDATE_APP_TO_LOGIN":    "Telegram wants a newer tgcli: update it",
}

func permanentReason(err error) string {
	for code, reason := range permanent {
		if strings.Contains(err.Error(), code) {
			return reason
		}
	}
	return ""
}

// reconnectAfter is the first wait before connecting again; it doubles up
// to five minutes.
var reconnectAfter = 5 * time.Second

// start runs the account until ctx ends, in the background: connected, its
// events saved and its history paged. A connection that fails is made
// again; a session Telegram ended, or an answer no restart gets past, ends
// the run for good (see ended).
func (a *account) start(ctx context.Context) {
	ctx, a.cancel = context.WithCancel(ctx)
	a.arc.Start(ctx)
	go func() {
		defer close(a.done)
		wait := reconnectAfter
		for {
			began := time.Now()
			err := a.tg.Run(ctx, a.arc.Handle, a.arc.Work)
			if ctx.Err() != nil {
				return
			}
			switch {
			case errors.Is(err, tg.ErrLoggedOut), errors.Is(err, tg.ErrNotAuthed):
				a.arc.MarkLoggedOut()
				a.end(errUnlinked)
				return
			case err != nil && permanentReason(err) != "":
				a.arc.Halt(permanentReason(err))
				a.end(fmt.Errorf("%w: %s", errHalted, permanentReason(err)))
				return
			}
			if time.Since(began) > time.Minute {
				wait = reconnectAfter
			}
			// A handler that failed stops the connection on purpose: what
			// it could not save is delivered again.
			if err == nil {
				err = errors.New("the connection ended")
			}
			delay := cli.Jitter(wait)
			logf("%s: %v; connecting again in %s", a.Label(), err, delay.Round(time.Millisecond))
			t := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				t.Stop()
				return
			case <-t.C:
			}
			wait = min(wait*2, 5*time.Minute)
		}
	}()
}

func (a *account) end(err error) {
	a.mu.Lock()
	a.ended = err
	a.mu.Unlock()
}

// endedWith is the error the account's run stopped for good with, if it
// did.
func (a *account) endedWith() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.ended
}

// waitConnected waits for the connection, which a sync that is
// reconnecting does not have for a moment.
func (a *account) waitConnected(ctx context.Context) error {
	t := time.NewTicker(100 * time.Millisecond)
	defer t.Stop()
	timeout := time.After(30 * time.Second)
	for !a.tg.IsConnected() {
		if err := a.endedWith(); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timeout:
			return tg.ErrNotConnected
		case <-t.C:
		}
	}
	return nil
}

// runUntilIdle returns once every account's chat list was compared and its
// history paged, nothing new has been saved or downloaded for idle, and the
// files that can be fetched right now are on disk. An account whose run ended is left out (and said so);
// the error is returned when it was the last. It returns the accounts still
// running.
func runUntilIdle(ctx context.Context, live []*account, idle time.Duration) ([]*account, error) {
	t := time.NewTicker(tick)
	defer t.Stop()
	// Idle counts from the connection: signing in can take a while.
	start := map[*account]time.Time{}
	quiet := func() bool {
		for _, a := range live {
			if s, ok := start[a]; !ok || !a.arc.Listed() || a.arc.HistoryLeft() > 0 || min(a.arc.Idle(), time.Since(s)) < idle {
				return false
			}
		}
		return true
	}
	var last int64 = -1
	for i := 0; ; i++ {
		select {
		case <-ctx.Done():
			return live, nil
		case <-t.C:
		}
		var err error
		if live, err = dropEnded(live); err != nil {
			return nil, err
		}
		var n int64
		pending, left := 0, 0
		for _, a := range live {
			if _, ok := start[a]; !ok && a.tg.IsConnected() {
				start[a] = time.Now()
			}
			n += a.arc.Added()
			pending += a.arc.PendingMedia()
			left += a.arc.HistoryLeft()
		}
		if i%10 == 0 && n != last {
			if out.Terminal(stderr) {
				fmt.Fprintf(stderr, "\rsaved %d messages, %d attachments pending, %d chats with older history to go   ", n, pending, left)
			} else {
				fmt.Fprintf(stderr, "saved %d messages, %d attachments pending, %d chats with older history to go\n", n, pending, left)
			}
			last = n
		}
		if quiet() {
			for _, a := range live {
				a.arc.WaitMedia(ctx)
			}
			if quiet() {
				if out.Terminal(stderr) {
					fmt.Fprintln(stderr)
				}
				return live, nil
			}
		}
	}
}

// tick is how often a running command looks at its accounts.
var tick = time.Second

// dropEnded leaves out accounts whose run ended for good, saying so; with
// none left it returns why the last one ended.
func dropEnded(live []*account) ([]*account, error) {
	var kept []*account
	var last error
	for _, a := range live {
		if err := a.endedWith(); err != nil {
			if len(live) > 1 {
				logf("%s: %v; the other accounts carry on", a.Label(), err)
			}
			last = err
			continue
		}
		kept = append(kept, a)
	}
	if len(kept) == 0 {
		return nil, last
	}
	return kept, nil
}

func (a *account) summary() map[string]any {
	return map[string]any{
		"account":            a.Folder,
		"dir":                a.store.Root(),
		"chats":              len(a.store.Chats()),
		"new_messages":       a.arc.Added(),
		"pending_media":      a.arc.PendingMedia(),
		"chats_history_left": a.arc.HistoryLeft(),
	}
}

// noSync leaves an empty .nosync file at the top of the Telegram folder, which
// has Omacloud leave the folder out: Telegram keeps these messages itself, so
// they are not synced or backed up a second time. Each command that holds
// the store puts it back, so a folder from before has it too; a folder it
// can't be written into is only worth a note.
func (f *rootFlags) noSync() {
	if err := fsutil.NoSync(f.dir); err != nil {
		logf("note: no %s in %s, so a file sync may take the folder too: %v", fsutil.NoSyncFile, f.dir, err)
	}
}
