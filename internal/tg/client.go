package tg

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/downloader"
	"github.com/gotd/td/tg"
)

var (
	// ErrNotAuthed: no account is signed in in this directory.
	ErrNotAuthed = errors.New("not signed in to Telegram")
	// ErrLoggedOut: the session that was signed in is no longer accepted
	// (terminated from another device, or the account is gone).
	ErrLoggedOut = errors.New("telegram session was terminated; sign in again")
	// ErrNotConnected is a request made outside Run.
	ErrNotConnected = errors.New("not connected to Telegram")
	// ErrBusy: Run or a login is already using this account's connection.
	ErrBusy = errors.New("telegram client is already running")
)

// Client is one Telegram account in one directory. Requests (Dialogs,
// History, SendText, …) work while Run is running.
type Client struct {
	opts      Options
	peers     *peerStore
	limiter   *rateLimiter
	flood     *floodWaiter
	downloads chan struct{}

	// busy is held by Run and by a login: gotd keeps one connection per
	// session, and two would fight over the session file.
	busy atomic.Bool

	mu     sync.Mutex
	self   Self
	authed bool
	live   *live

	// tune adjusts gotd's options in tests (a local server, a fake clock).
	tune func(*telegram.Options)
}

// live is what exists only while connected.
type live struct {
	api      *tg.Client
	download func(tg.InputFileLocationClass) *downloader.Builder
	// logOut ends the session on the server and wipes it locally.
	logOut func(ctx context.Context) error
}

// New opens the account kept in opts.Dir, creating the directory if needed.
// It does not connect. It fails without the user's own api_id and api_hash
// and without honest identity strings: see Options.
func New(opts Options) (*Client, error) {
	if err := opts.validate(); err != nil {
		return nil, err
	}
	opts.setDefaults()
	if err := fsutil.EnsurePrivateDir(opts.Dir); err != nil {
		return nil, err
	}
	peers, err := openPeerStore(opts.Dir, opts.Logf)
	if err != nil {
		return nil, err
	}
	c := &Client{
		opts:      opts,
		peers:     peers,
		downloads: make(chan struct{}, opts.DownloadParallelism),
		limiter: &rateLimiter{
			interval: opts.RequestInterval, burst: requestBurst, now: time.Now, sleep: sleepContext,
		},
		flood: &floodWaiter{max: opts.MaxFloodWait, sleep: sleepContext, logf: opts.Logf},
	}
	c.self, c.authed = loadAccount(opts.Dir)
	return c, nil
}

// IsAuthed reports whether an account is signed in here, as far as the
// files say. A session terminated from another device is only found out on
// the next Run, which then returns ErrLoggedOut.
func (c *Client) IsAuthed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.authed
}

// Self returns the signed-in account as of the last connect.
func (c *Client) Self() (Self, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.self, c.authed
}

// IsConnected reports whether Run is up and signed in.
func (c *Client) IsConnected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.live != nil
}

func (c *Client) api() (*tg.Client, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.live == nil {
		return nil, ErrNotConnected
	}
	return c.live.api, nil
}

func (c *Client) selfID() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.self.ID
}

// middlewares is what every request passes, outermost first: the passive
// guard, then the flood-wait handler around the rate limiter, so that a
// retry after a wait is paced like any other request.
func (c *Client) middlewares() []telegram.Middleware {
	return []telegram.Middleware{passiveGuard{}, c.flood, c.limiter}
}

// clientOptions are the options every gotd client of this account is built
// with. No option sets the account online and none is needed: gotd only
// sends what the application calls.
func (c *Client) clientOptions(handler telegram.UpdateHandler) telegram.Options {
	opts := telegram.Options{
		Device:         c.opts.device(),
		SessionStorage: newSessionStorage(c.opts.Dir),
		Logger:         gotdLogger{logf: c.opts.Logf},
		Middlewares:    c.middlewares(),
		UpdateHandler:  handler,
		// Without a handler Telegram is told not to push updates to this
		// connection at all (invokeWithoutUpdates).
		NoUpdates: handler == nil,
	}
	if c.tune != nil {
		c.tune(&opts)
	}
	return opts
}

// session runs f on a connected gotd client. gotd's client is single-use,
// so each Run and each login builds its own.
func (c *Client) session(ctx context.Context, opts telegram.Options, f func(ctx context.Context, tgc *telegram.Client) error) error {
	if !c.busy.CompareAndSwap(false, true) {
		return ErrBusy
	}
	defer c.busy.Store(false)
	tgc := telegram.NewClient(c.opts.APIID, c.opts.APIHash, opts)
	return tgc.Run(ctx, func(ctx context.Context) error { return f(ctx, tgc) })
}

// setSelf records the signed-in user in memory, in account.json and in the
// peer store.
func (c *Client) setSelf(u *tg.User) {
	p, _ := convertUser(u)
	self := Self{ID: u.ID, FirstName: p.FirstName, LastName: p.LastName, Username: p.Username, Phone: p.Phone}
	c.mu.Lock()
	c.self, c.authed = self, true
	c.mu.Unlock()
	if err := saveAccount(c.opts.Dir, self); err != nil {
		c.opts.Logf("telegram: save account: %v", err)
	}
	c.remember([]tg.UserClass{u}, nil)
}

// forget records that nobody is signed in any more. The update state and
// the peers stay: they are still right if the same account signs in again.
func (c *Client) forget() {
	c.mu.Lock()
	c.authed = false
	c.mu.Unlock()
	if err := removeAccount(c.opts.Dir); err != nil {
		c.opts.Logf("telegram: remove account file: %v", err)
	}
}

func (c *Client) setLive(l *live) {
	c.mu.Lock()
	c.live = l
	c.mu.Unlock()
}

// Handler receives events, one at a time. An error stops Run and is
// returned by it; the update that failed is not marked as received, so it
// and whatever came in the same batch are delivered again on the next Run.
// Handlers must therefore cope with seeing an event twice. ChannelGap,
// AccountGap, PeerChanged and ConnectionState are not repeated: a caller
// that fails on one should compare its chats with Dialogs on the next start.
type Handler func(ctx context.Context, ev Event) error

// Run connects, calls fn once signed in, and stays connected, reconnecting
// as needed, until fn returns or ctx is done. Requests work inside fn and
// from other goroutines while it runs. A nil fn waits for ctx. The ctx fn
// gets is cancelled when the connection is given up or the handler failed;
// fn must return then.
//
// With a handler, updates are delivered through gotd's updates manager with
// its state kept in Dir, so what arrived while the tool was not running is
// delivered first. With a nil handler no updates are requested and the
// saved state does not move: a one-shot command (send a message, list
// chats) then does not swallow updates the next full Run should see.
//
// Run returns ErrNotAuthed if nobody is signed in and ErrLoggedOut if the
// session was terminated; the handler sees ConnectionState{LoggedOut} first.
func (c *Client) Run(ctx context.Context, handler Handler, fn func(ctx context.Context) error) error {
	wasAuthed := c.IsAuthed()
	if !wasAuthed {
		// Nothing is sent: connecting with no session would only create a
		// new unauthorized key on Telegram's side.
		return ErrNotAuthed
	}
	if fn == nil {
		fn = func(ctx context.Context) error {
			<-ctx.Done()
			return nil
		}
	}

	var (
		d    *dispatcher
		opts telegram.Options
	)
	if handler == nil {
		opts = c.clientOptions(nil)
	} else {
		d = newDispatcher(c, handler)
		opts = c.clientOptions(d.mgr)
		// Updates that come back as the result of a request (a message
		// just sent) go through the manager too, or its counters would
		// fall behind and it would see a gap.
		opts.Middlewares = append(opts.Middlewares, resultUpdates{handle: d.mgr.Handle, logf: c.opts.Logf})
		opts.OnConnectionStateEvent = d.connection
	}
	// Returning the error stops Run with *telegram.AuthLostError: a
	// terminated session cannot come back by reconnecting.
	opts.OnAuthLost = func(_ context.Context, err error) error { return err }

	err := c.session(ctx, opts, func(ctx context.Context, tgc *telegram.Client) error {
		status, err := tgc.Auth().Status(ctx)
		if err != nil {
			return fmt.Errorf("check authorization: %w", err)
		}
		if !status.Authorized {
			return &telegram.AuthLostError{Err: ErrLoggedOut}
		}
		if status.User.Bot {
			return errors.New("this session belongs to a bot, not a user account")
		}
		c.setSelf(status.User)
		c.setLive(&live{
			api:      tgc.API(),
			download: tgc.Download,
			logOut: func(ctx context.Context) error {
				_, err := tgc.LogOut(ctx)
				return err
			},
		})
		defer c.setLive(nil)
		if d == nil {
			return fn(ctx)
		}
		return d.run(ctx, tgc.API(), status.User.ID, fn)
	})

	var lost *telegram.AuthLostError
	if errors.As(err, &lost) {
		c.forget()
		if d != nil {
			_ = d.emit(context.WithoutCancel(ctx), ConnectionState{State: LoggedOut, Err: lost.Err})
		}
		if errors.Is(lost.Err, ErrLoggedOut) {
			return ErrLoggedOut
		}
		return fmt.Errorf("%w (%v)", ErrLoggedOut, lost.Err)
	}
	if d != nil {
		if herr := d.failure(); herr != nil {
			return herr
		}
	}
	return err
}

// Logout terminates this session only: this device disappears from the
// account's device list, other devices stay signed in. Inside Run it uses
// the running connection (Run's fn should return afterwards); outside it
// connects for the purpose. The saved session is wiped either way.
func (c *Client) Logout(ctx context.Context) error {
	c.mu.Lock()
	l := c.live
	c.mu.Unlock()
	if l != nil {
		err := l.logOut(ctx)
		c.forget()
		return err
	}
	if !c.IsAuthed() {
		return ErrNotAuthed
	}
	err := c.session(ctx, c.clientOptions(nil), func(ctx context.Context, tgc *telegram.Client) error {
		_, err := tgc.LogOut(ctx)
		return err
	})
	if errors.Is(err, ErrBusy) {
		return err
	}
	c.forget()
	return err
}
