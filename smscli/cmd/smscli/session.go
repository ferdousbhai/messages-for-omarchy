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
	"github.com/ferdousbhai/messages-for-omarchy/smscli/internal/gm"
	"github.com/ferdousbhai/messages-for-omarchy/smscli/internal/iphone"
	"github.com/ferdousbhai/messages-for-omarchy/smscli/internal/smsaccounts"
	"github.com/ferdousbhai/messages-for-omarchy/smscli/internal/smsarchiver"
)

// client is a phone's connection: what smscli uses of *gm.Client. Tests
// put a made-up one in its place; nothing else does.
type client interface {
	smsarchiver.Conn
	Run(ctx context.Context, handle func(any)) error
	IsConnected() bool
	Unpair(ctx context.Context) error
}

var newClient = func(dir string, logf func(string, ...any)) (client, error) {
	if p, ok := iphone.Load(dir); ok && p.Mac {
		return iphone.OpenMac(dir, logf)
	} else if ok {
		return iphone.Open(dir, logf)
	}
	return gm.Open(dir, logf)
}

// pair makes a new pairing in dir (a variable for the tests).
var pair = gm.Pair

// isLinked reads an account's store folder without connecting: for showing
// and choosing. An iPhone known from a backup alone is not.
func isLinked(dir string) bool {
	p, ok := iphone.Load(dir)
	return ok && p.Linked() || gm.Paired(dir)
}

// session holds the store and the accounts a command works with. Only one
// process holds it at a time (the store LOCK); others talk to it over IPC.
type session struct {
	f        *rootFlags
	lock     *lock.Lock
	reg      *smsaccounts.Registry
	accounts []*account
}

// account is one phone: its connection saving into its folder.
type account struct {
	smsaccounts.Account
	root string
	conn client
	arc  *smsarchiver.Archiver // nil while the account is not paired
	said bar.Newest            // what the bar's line last said of its unread chats

	history bool // conn is a backup, not the phone

	cancel context.CancelFunc
	done   chan struct{} // closed when its run ended

	mu    sync.Mutex
	ended error // why its run ended for good, if it did
}

var errBusy = out.WithHint(errors.New("another smscli is running (the smscli-sync service? `systemctl --user stop smscli-sync` first)"), "Try: systemctl --user stop smscli-sync")

// picker chooses the accounts a command opens.
type picker func(*smsaccounts.Registry) ([]smsaccounts.Account, error)

// one opens the account sel names (which may be "" with one linked).
func one(sel string) picker {
	return func(r *smsaccounts.Registry) ([]smsaccounts.Account, error) {
		a, err := selectAccount(r, sel)
		if err != nil {
			return nil, err
		}
		return []smsaccounts.Account{a}, nil
	}
}

// every opens all accounts. One that is logged out is opened only while
// its folder is kept: it is then shown as unlinked.
func every(r *smsaccounts.Registry) ([]smsaccounts.Account, error) {
	all, err := r.Filter("")
	if errors.Is(err, smsaccounts.ErrNone) {
		return nil, errUnlinked
	}
	var list []smsaccounts.Account
	for _, a := range all {
		if _, statErr := os.Stat(r.Root(a)); statErr == nil || isLinked(r.SessionDir(a)) {
			list = append(list, a)
		}
	}
	return list, err
}

func selectAccount(reg *smsaccounts.Registry, sel string) (smsaccounts.Account, error) {
	a, err := reg.Select(sel, isLinked)
	if errors.Is(err, smsaccounts.ErrNone) {
		err = errUnlinked
	}
	return a, err
}

// savedAccounts is the registry and the accounts sel names (all for ""), to
// read what is saved: with no account linked yet there are none, which is
// not a failure.
func savedAccounts(f *rootFlags, sel string) (*smsaccounts.Registry, []smsaccounts.Account, error) {
	reg, err := loadRegistry(f, false)
	if err != nil {
		return nil, nil, err
	}
	list, err := reg.Filter(sel)
	if errors.Is(err, smsaccounts.ErrNone) {
		list, err = nil, nil
	}
	return reg, list, err
}

// loadRegistry reads the accounts and follows renamed account folders;
// with the store lock held (save) it records what it found.
func loadRegistry(f *rootFlags, save bool) (*smsaccounts.Registry, error) {
	reg, err := smsaccounts.Load(f.storeDir, f.dir)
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
func (s *session) open(a smsaccounts.Account) (*account, error) {
	acct := &account{Account: a, root: s.reg.Root(a), done: make(chan struct{})}
	s.accounts = append(s.accounts, acct)
	if !isLinked(s.reg.SessionDir(a)) {
		return acct, nil
	}
	return acct, s.connect(acct, newClient)
}

// openHistory is open for an iPhone whose backup h reads, linked or not.
func (s *session) openHistory(a smsaccounts.Account, h *iphone.History) (*account, error) {
	acct := &account{Account: a, root: s.reg.Root(a), history: true, done: make(chan struct{})}
	s.accounts = append(s.accounts, acct)
	return acct, s.connect(acct, func(string, func(string, ...any)) (client, error) { return h, nil })
}

func (s *session) connect(acct *account, conn func(dir string, logf func(string, ...any)) (client, error)) (err error) {
	a, dir := acct.Account, s.reg.SessionDir(acct.Account)
	if s.reg.Missing(a) {
		return fmt.Errorf("its folder %s is gone (a disk not mounted?); put it back, or make an empty folder there to begin anew", acct.root)
	}
	if acct.conn, err = conn(dir, accountLog(a)); err != nil {
		return err
	}
	if err := os.MkdirAll(acct.root, 0o700); err != nil {
		return err
	}
	if err := smsaccounts.Claim(acct.root, a.ID); err != nil {
		return err
	}
	if err := s.reg.SetMade(a.ID); err != nil {
		return err
	}
	s.f.noSync() // the first account made the folder
	acct.arc, err = smsarchiver.New(smsarchiver.Options{
		Root: acct.root, Phone: phoneID(dir), Conn: acct.conn, History: acct.history,
		MaxFileBytes: cli.MaxFileBytes("SMSCLI_MAX_FILE_MB", logf), Logf: accountLog(a),
	})
	return err
}

// phoneID names the phone a pairing is with (a variable for the tests).
var phoneID = func(dir string) string {
	if p, ok := iphone.Load(dir); ok {
		return p.ID
	}
	return gm.PhoneID(dir)
}

// accountLog prefixes messages with the account's folder.
func accountLog(a smsaccounts.Account) func(string, ...any) {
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
// and their handlers finish, what is queued is saved, then the
// lock goes.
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
	}
	if s.lock != nil {
		_ = s.lock.Release()
	}
}

// reconnectAfter is the first wait before connecting again; it doubles up
// to five minutes.
var reconnectAfter = 5 * time.Second

// start runs the account until ctx ends, in the background: connected and
// what comes in saved. A connection that fails is made again; a pairing
// that is over ends the run for good (see endedWith).
func (a *account) start(ctx context.Context) {
	ctx, a.cancel = context.WithCancel(ctx)
	a.arc.Start(ctx)
	go func() {
		defer close(a.done)
		wait := reconnectAfter
		for {
			began := time.Now()
			err := a.conn.Run(ctx, a.arc.Handle)
			if ctx.Err() != nil {
				return
			}
			if errors.Is(err, gm.ErrUnpaired) {
				a.arc.Unpaired()
				a.end(errUnlinked)
				return
			}
			if err == nil {
				err = errors.New("the connection ended")
			}
			a.arc.Handle(gm.Connection{Why: err.Error()})
			if time.Since(began) > time.Minute {
				wait = reconnectAfter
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
	for !a.conn.IsConnected() {
		if err := a.endedWith(); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timeout:
			return gm.ErrNotConnected
		case <-t.C:
		}
	}
	return nil
}

// tick is how often a running command looks at its accounts.
var tick = time.Second

// runUntilIdle returns once every phone's chats have been compared with
// what is saved, nothing has happened for idle, and the files that can be
// fetched now are there. An account whose run ended is left out; the error
// is returned when it was the last. It returns the accounts still running.
func runUntilIdle(ctx context.Context, live []*account, idle time.Duration) ([]*account, error) {
	t := time.NewTicker(tick)
	defer t.Stop()
	began := time.Now()
	quiet := func() bool {
		for _, a := range live {
			if !a.arc.CaughtUp() || a.arc.Idle() < idle {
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
			if out.Terminal(stderr) {
				fmt.Fprintln(stderr)
			}
			return live, nil
		}
		for _, a := range live {
			if !a.arc.CaughtUp() && !a.conn.IsConnected() && time.Since(began) > answerWait {
				return nil, fmt.Errorf("%s: %w", a.Label(), gm.ErrNotConnected)
			}
		}
	}
}

// answerWait is how long a one-shot sync waits for a phone that is off.
var answerWait = 2 * time.Minute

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
	chats := a.arc.Archive().Chats()
	for _, info := range chats {
		if c, err := a.arc.Archive().Chat(info.JID); err == nil {
			messages += c.Len()
		}
	}
	return map[string]any{
		"account": a.Folder, "dir": a.root, "chats": len(chats), "messages": messages,
		"new_messages": a.arc.Added(), "pending_media": a.arc.PendingMedia(),
	}
}

// noSync leaves an empty .nosync file at the top of the SMS folder, which
// has Omacloud leave the folder out: the phone keeps these messages itself, so
// they are not synced or backed up a second time. Each command that holds
// the store puts it back, so a folder from before has it too; a folder it
// can't be written into is only worth a note.
func (f *rootFlags) noSync() {
	if err := fsutil.NoSync(f.dir); err != nil {
		logf("note: no %s in %s, so a file sync may take the folder too: %v", fsutil.NoSyncFile, f.dir, err)
	}
}
