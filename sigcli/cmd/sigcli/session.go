package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/bar"
	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
	"github.com/ferdousbhai/messages-for-omarchy/internal/lock"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sig"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigaccounts"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigarchiver"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigexport"
)

// client is an account's connection: what sigcli uses of *sig.Client.
// Tests put a made-up one in its place; nothing else does.
type client interface {
	sigarchiver.Conn
	Link(ctx context.Context, o sig.LinkOptions) (sig.Self, error)
	Run(ctx context.Context, handle func(sig.Event) error) error
	IsConnected() bool
	FindNumber(ctx context.Context, e164 string) (sig.Person, bool)
	Send(ctx context.Context, to sig.Chat, m sig.Outgoing) (sig.Sent, error)
	Edit(ctx context.Context, to sig.Chat, targetSent uint64, m sig.Outgoing) (sig.Sent, error)
	React(ctx context.Context, to sig.Chat, target sig.Target, emoji string, remove bool) (sig.Sent, error)
	Logout(ctx context.Context) error
	Close() error
}

var newClient = func(dir string, logf func(string, ...any)) (client, error) {
	c, err := sig.Open(sig.Options{Dir: dir, Logf: logf})
	if err != nil {
		return nil, err
	}
	return c, nil
}

// isLinked reads an account's store folder without opening its database
// or connecting: for showing and choosing.
func isLinked(dir string) bool {
	_, ok := sig.Linked(dir)
	return ok
}

// session holds the store and the accounts a command works with. Only one
// process holds it at a time (the store LOCK); others talk to it over IPC.
type session struct {
	f        *rootFlags
	lock     *lock.Lock
	reg      *sigaccounts.Registry
	accounts []*account
}

// account is one Signal account: its connection saving into its folder.
type account struct {
	sigaccounts.Account
	sig   client
	store *sigexport.Store
	arc   *sigarchiver.Archiver // nil while the account is not linked
	said  bar.Newest            // what the bar's line last said of its unread chats

	cancel context.CancelFunc
	done   chan struct{} // closed when its run ended

	mu    sync.Mutex
	ended error // why its run ended for good, if it did
}

var errBusy = out.WithHint(errors.New("another sigcli is running (the sigcli-sync service? `systemctl --user stop sigcli-sync` first)"), "Try: systemctl --user stop sigcli-sync")

// picker chooses the accounts a command opens.
type picker func(*sigaccounts.Registry) ([]sigaccounts.Account, error)

// one opens the account sel names (which may be "" with one linked).
func one(sel string) picker {
	return func(r *sigaccounts.Registry) ([]sigaccounts.Account, error) {
		a, err := selectAccount(r, sel)
		if err != nil {
			return nil, err
		}
		return []sigaccounts.Account{a}, nil
	}
}

// every opens all accounts. One that is logged out is opened only while
// its folder is kept: it is then shown as unlinked.
func every(r *sigaccounts.Registry) ([]sigaccounts.Account, error) {
	all, err := r.Filter("")
	if errors.Is(err, sigaccounts.ErrNone) {
		return nil, errUnlinked
	}
	var list []sigaccounts.Account
	for _, a := range all {
		if _, statErr := os.Stat(r.Root(a)); statErr == nil || isLinked(r.SessionDir(a)) {
			list = append(list, a)
		}
	}
	return list, err
}

func selectAccount(reg *sigaccounts.Registry, sel string) (sigaccounts.Account, error) {
	a, err := reg.Select(sel, isLinked)
	if errors.Is(err, sigaccounts.ErrNone) {
		err = errUnlinked
	}
	return a, err
}

// savedAccounts is the registry and the accounts sel names (all for ""), to
// read what is saved: with no account linked yet there are none, which is
// not a failure.
func savedAccounts(f *rootFlags, sel string) (*sigaccounts.Registry, []sigaccounts.Account, error) {
	reg, err := loadRegistry(f, false)
	if err != nil {
		return nil, nil, err
	}
	list, err := reg.Filter(sel)
	if errors.Is(err, sigaccounts.ErrNone) {
		list, err = nil, nil
	}
	return reg, list, err
}

// loadRegistry reads the accounts and follows renamed account folders;
// with the store lock held (save) it records what it found.
func loadRegistry(f *rootFlags, save bool) (*sigaccounts.Registry, error) {
	reg, err := sigaccounts.Load(f.storeDir, f.dir)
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
// opens the accounts pick chooses (none if pick is nil).
func openSession(f *rootFlags, pick picker) (*session, error) {
	l, err := lock.Acquire(f.storeDir)
	if err != nil {
		if lock.IsLocked(err) {
			return nil, errBusy
		}
		return nil, err
	}
	s := &session{f: f, lock: l}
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
	for _, a := range list {
		if _, err := s.open(a); err != nil {
			s.close()
			return nil, fmt.Errorf("account %s: %w", a.Label(), err)
		}
	}
	return s, nil
}

// open opens a's connection and, if it is linked, its folder (claiming it)
// and its archiver; the caller starts it.
func (s *session) open(a sigaccounts.Account) (*account, error) {
	acct := &account{Account: a, done: make(chan struct{})}
	var err error
	if acct.sig, err = newClient(s.reg.SessionDir(a), accountLog(a)); err != nil {
		return nil, err
	}
	s.accounts = append(s.accounts, acct)
	if _, ok := acct.sig.Self(); !ok {
		return acct, nil
	}
	root := s.reg.Root(a)
	if acct.store, err = sigexport.Open(sigexport.Options{Root: root, Logf: accountLog(a)}); err != nil {
		return nil, err
	}
	if err := sigaccounts.Claim(root, a.ID); err != nil {
		return nil, err
	}
	s.f.noSync() // the first account made the folder
	acct.arc, err = sigarchiver.New(sigarchiver.Options{
		Store: acct.store, Conn: acct.sig, Version: version, MaxFileBytes: cli.MaxFileBytes("SIGCLI_MAX_FILE_MB", logf), Logf: accountLog(a),
	})
	return acct, err
}

// accountLog prefixes messages with the account's folder.
func accountLog(a sigaccounts.Account) func(string, ...any) {
	return func(format string, args ...any) { logf("%s: "+format, append([]any{a.Folder}, args...)...) }
}

// account returns the open, linked account sel names ("" with one linked).
func (s *session) account(sel string) (*account, error) {
	a, err := selectAccount(s.reg, sel)
	if err != nil {
		return nil, err
	}
	for _, acct := range s.accounts {
		if acct.ID == a.ID && acct.arc != nil {
			return acct, nil
		}
	}
	return nil, fmt.Errorf("%s: %w", a.Label(), errUnlinked)
}

// linked is the open accounts that are linked.
func (s *session) linked() []*account {
	var out []*account
	for _, a := range s.accounts {
		if a.arc != nil {
			out = append(out, a)
		}
	}
	return out
}

// close shuts down in the order that loses nothing: the connections end
// and their handlers finish, what is queued is folded into the files, then
// the lock goes.
func (s *session) close() {
	for _, a := range s.accounts {
		if a.cancel != nil {
			a.cancel()
			<-a.done
		}
	}
	for _, a := range s.accounts {
		if a.arc != nil {
			a.arc.Close()
		}
		if a.store != nil {
			if err := a.store.Close(); err != nil {
				logf("%s: closing its folder: %v", a.Label(), err)
			}
		}
		_ = a.sig.Close()
	}
	if s.lock != nil {
		_ = s.lock.Release()
	}
}

// reconnectAfter is the first wait before connecting again; it doubles up
// to five minutes.
var reconnectAfter = 5 * time.Second

// start runs the account until ctx ends, in the background: connected and
// its events saved. A connection that fails is made again; a device Signal
// dropped, or a sigcli too old for Signal's servers, ends the run for good
// (see ended).
func (a *account) start(ctx context.Context) {
	ctx, a.cancel = context.WithCancel(ctx)
	a.arc.Start(ctx)
	go func() {
		defer close(a.done)
		wait := reconnectAfter
		for {
			began := time.Now()
			err := a.sig.Run(ctx, a.arc.Handle)
			if ctx.Err() != nil {
				return
			}
			switch {
			case errors.Is(err, sig.ErrLoggedOut):
				a.arc.MarkLoggedOut()
				a.end(errUnlinked)
				return
			case errors.Is(err, sig.ErrKeysCleared):
				why := fmt.Sprintf("this device's keys were cleared by Signal's library after the server rejected a key upload; nothing more can be saved for this account until it is linked again: run `sigcli auth logout --account %s`, then `sigcli auth`; your saved folder is kept and the new link merges into it", a.Key)
				a.arc.Halt(why)
				a.end(fmt.Errorf("%w: %s", errHalted, why))
				return
			case errors.Is(err, sig.ErrOutdated):
				a.arc.Halt(sig.ErrOutdated.Error())
				a.end(fmt.Errorf("%w: %v", errHalted, sig.ErrOutdated))
				return
			}
			_ = a.arc.Handle(&sig.Connection{State: sig.Disconnected, Err: err})
			if time.Since(began) > time.Minute {
				wait = reconnectAfter
			}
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
	t := time.NewTicker(50 * time.Millisecond)
	defer t.Stop()
	timeout := time.After(30 * time.Second)
	for !a.sig.IsConnected() {
		if err := a.endedWith(); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timeout:
			return sig.ErrNotConnected
		case <-t.C:
		}
	}
	return nil
}

// markReadCatchUp is how long mark-read, connected for the one request,
// waits for Signal to hand over what it held for the device (the phone's
// own read syncs among it) before it marks anything; delete-chat and
// report-spam wait as long before they delete.
var markReadCatchUp = 10 * time.Second

// waitCaughtUp waits, for up to d, until Signal has said that it holds
// nothing more for this device. Past d it goes on regardless: a backlog
// that does not end must not stop the request.
func (a *account) waitCaughtUp(ctx context.Context, d time.Duration) error {
	t := time.NewTicker(50 * time.Millisecond)
	defer t.Stop()
	timeout := time.After(d)
	for !a.arc.CaughtUp() {
		if err := a.endedWith(); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timeout:
			return nil
		case <-t.C:
		}
	}
	return nil
}

// catchUpWait is how long a one-shot sync waits, connected, for Signal to
// say that its backlog is delivered, before quiet alone is enough.
var catchUpWait = 5 * time.Minute

// tick is how often a running command looks at its accounts.
var tick = time.Second

// runUntilIdle returns once every account has its file (the history a
// phone transfers included), Signal has delivered what it held for the
// device, nothing has been handled or fetched for idle, and the attachments that can be fetched right now are on disk. An
// account whose run ended is left out; the error is returned when it was
// the last. It returns the accounts still running.
func runUntilIdle(ctx context.Context, live []*account, idle time.Duration) ([]*account, error) {
	t := time.NewTicker(tick)
	defer t.Stop()
	start := map[*account]time.Time{} // idle counts from the connection
	quiet := func() bool {
		for _, a := range live {
			s, ok := start[a]
			if !ok || !a.arc.Ready() || min(a.arc.Idle(), time.Since(s)) < idle {
				return false
			}
			// Quiet only counts once Signal has said its backlog for this
			// device is delivered: before that, silence may be the backlog
			// not having started. (catchUpWait bounds the wait for that
			// word, should it never come.)
			if !a.arc.CaughtUp() && time.Since(s) < catchUpWait {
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
		pending := 0
		for _, a := range live {
			if _, ok := start[a]; !ok && a.sig.IsConnected() {
				start[a] = time.Now()
			}
			n += a.arc.Added()
			pending += a.arc.PendingMedia()
		}
		if i%10 == 0 && n != last {
			if out.Terminal(stderr) {
				fmt.Fprintf(stderr, "\rsaved %d messages, %d attachments pending   ", n, pending)
			} else {
				fmt.Fprintf(stderr, "saved %d messages, %d attachments pending\n", n, pending)
			}
			last = n
		}
		if quiet() {
			for _, a := range live {
				a.arc.Fetch(ctx)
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
	messages := 0
	chats := a.store.Chats()
	for _, c := range chats {
		messages += c.Items
	}
	return map[string]any{
		"account":       a.Folder,
		"dir":           a.store.Root(),
		"file":          a.store.MainPath(),
		"chats":         len(chats),
		"messages":      messages,
		"new_messages":  a.arc.Added(),
		"pending_media": a.arc.PendingMedia(),
	}
}

// noSync leaves an empty .nosync file at the top of the Signal folder, which
// has Omacloud leave the folder out: Signal keeps these messages itself, so
// they are not synced or backed up a second time. Each command that holds
// the store puts it back, so a folder from before has it too; a folder it
// can't be written into is only worth a note.
func (f *rootFlags) noSync() {
	if err := fsutil.NoSync(f.dir); err != nil {
		logf("note: no %s in %s, so a file sync may take the folder too: %v", fsutil.NoSyncFile, f.dir, err)
	}
}
