package tg

import (
	"context"
	"errors"
	"sync"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/updates"
	"github.com/gotd/td/tg"
)

// dispatcher turns what gotd's updates manager delivers into events and
// hands them to the caller's handler, one at a time.
type dispatcher struct {
	c       *Client
	handler Handler
	mgr     *updates.Manager

	// mu serializes the handler: updates, gaps and connection changes come
	// from different goroutines.
	mu sync.Mutex

	// conn queues connection changes. gotd reports them from inside its
	// connection loop, which must not wait for the handler.
	conn chan ConnectionState

	failMu sync.Mutex
	failed error
	cancel context.CancelFunc
}

func newDispatcher(c *Client, handler Handler) *dispatcher {
	d := &dispatcher{c: c, handler: handler, conn: make(chan ConnectionState, 64)}
	d.mgr = d.manager()
	return d
}

func (d *dispatcher) emit(ctx context.Context, ev Event) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.handler(ctx, ev)
}

// fail records the first handler error from a path that cannot return one
// (a gap callback, a connection change) and stops the run.
func (d *dispatcher) fail(err error) {
	d.failMu.Lock()
	defer d.failMu.Unlock()
	if d.failed == nil {
		d.failed = err
	}
	if d.cancel != nil {
		d.cancel()
	}
}

func (d *dispatcher) failure() error {
	d.failMu.Lock()
	defer d.failMu.Unlock()
	return d.failed
}

// manager builds gotd's updates manager. Its state (pts, qts, seq, date and
// each channel's pts) is in updates.json and its access hashes come from the
// peer store, so after a restart it asks Telegram for exactly what was
// missed.
func (d *dispatcher) manager() *updates.Manager {
	logf := d.c.opts.Logf
	return updates.New(updates.Config{
		Handler: telegram.UpdateHandlerFunc(d.handle),
		// A handler error must not advance the saved state: the update
		// would be lost for good. Run stops instead and the update comes
		// again next time.
		StopOnApplyError: true,
		Storage:          openUpdateState(d.c.opts.Dir, logf),
		AccessHasher:     peerHasher{s: d.c.peers},
		Logger:           gotdLogger{logf: logf},
		// Catching up many channels at once is the burst Telegram
		// throttles; two at a time is plenty behind the rate limiter.
		MaxChannelDifferenceConcurrency: 2,
		// Updates that arrive between connecting and the manager's start
		// are kept and replayed in order, not passed through unchecked.
		BeforeRun:    updates.BeforeRunBuffer,
		OnChannelGap: d.channelGap,
		OnTooLong: func() {
			d.report(AccountGap{})
		},
		OnLoadUserStateFailed: func() {
			d.report(AccountGap{})
		},
		OnChannelInaccessible: func(channelID int64) {
			logf("telegram: lost access to channel %d; no more updates for it", channelID)
		},
	})
}

// report delivers an event from a callback that has no way to return an
// error.
func (d *dispatcher) report(ev Event) {
	if err := d.emit(context.Background(), ev); err != nil {
		d.fail(err)
	}
}

// channelGap is called when Telegram answers that too much happened in a
// channel to replay (updates.channelDifferenceTooLong). gotd moves the
// channel's pts past the gap whatever happens here, so this event is not
// delivered again after a failure.
func (d *dispatcher) channelGap(gap updates.ChannelGap) {
	peers, _ := d.c.remember(gap.Users, gap.Chats)
	d.report(ChannelGap{
		Channel:    PeerID{Type: PeerChannel, ID: gap.ChannelID},
		FromPts:    gap.LocalPts,
		ToPts:      gap.RemotePts,
		TopMessage: gap.TopMessage,
		Messages:   convertMessages(gap.Messages, d.c.selfID()),
		Peers:      peers,
	})
}

// connection is gotd's connection state callback. It must not block.
func (d *dispatcher) connection(e telegram.ConnectionStateEvent) {
	var ev ConnectionState
	switch e.State {
	case telegram.ConnectionStateReady:
		ev.State = Connected
	case telegram.ConnectionStateDisconnected:
		ev.State = Disconnected
	default:
		return
	}
	select {
	case d.conn <- ev:
	default:
		d.c.opts.Logf("telegram: connection events are backing up; dropped %q", ev.State)
	}
}

// handle receives the updates the manager has put in order.
func (d *dispatcher) handle(ctx context.Context, u tg.UpdatesClass) error {
	switch u := u.(type) {
	case *tg.Updates:
		return d.apply(ctx, u.Updates, u.Users, u.Chats)
	case *tg.UpdatesCombined:
		return d.apply(ctx, u.Updates, u.Users, u.Chats)
	case *tg.UpdateShort:
		return d.apply(ctx, []tg.UpdateClass{u.Update}, nil, nil)
	}
	return nil
}

func (d *dispatcher) apply(ctx context.Context, ups []tg.UpdateClass, users []tg.UserClass, chats []tg.ChatClass) error {
	// Peers first: an event's sender must be known by the time the handler
	// sees the event.
	peers, changes := d.c.remember(users, chats)
	for _, ch := range changes {
		if err := d.emit(ctx, ch); err != nil {
			return err
		}
	}
	selfID := d.c.selfID()
	for _, u := range ups {
		var events []Event
		if name, ok := u.(*tg.UpdateUserName); ok {
			events = d.renamed(name)
		} else {
			events = convertUpdate(u, selfID, peers)
		}
		for _, ev := range events {
			if err := d.emit(ctx, ev); err != nil {
				return err
			}
		}
	}
	return nil
}

// renamed applies a user's new name to the peer store. The update carries
// only the name, so the rest of the record is the one already kept.
func (d *dispatcher) renamed(u *tg.UpdateUserName) []Event {
	id := PeerID{Type: PeerUser, ID: u.UserID}
	p, ok := d.c.peers.get(id)
	if !ok {
		p = Peer{PeerID: id, Kind: KindUser}
	}
	p.FirstName, p.LastName, p.Username = u.FirstName, u.LastName, activeUsername("", u.Usernames)
	changes, err := d.c.peers.upsert([]Peer{p})
	if err != nil {
		d.c.opts.Logf("telegram: save peers: %v", err)
	}
	events := make([]Event, 0, len(changes))
	for _, ch := range changes {
		events = append(events, ch)
	}
	return events
}

// run starts the manager, then fn, and waits for whichever ends first.
func (d *dispatcher) run(ctx context.Context, api *tg.Client, selfID int64, fn func(ctx context.Context) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	d.failMu.Lock()
	d.cancel = cancel
	d.failMu.Unlock()

	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Go(func() {
		for {
			select {
			case ev := <-d.conn:
				if err := d.emit(ctx, ev); err != nil {
					d.fail(err)
				}
			case <-ctx.Done():
				return
			}
		}
	})

	ready := make(chan struct{})
	mgrDone := make(chan error, 1)
	go func() {
		mgrDone <- d.mgr.Run(ctx, api, selfID, updates.AuthOptions{
			OnStart: func(context.Context) { close(ready) },
		})
	}()
	select {
	case <-ready:
	case err := <-mgrDone:
		if err == nil {
			err = errors.New("updates manager stopped")
		}
		return err
	}

	fnDone := make(chan error, 1)
	go func() { fnDone <- fn(ctx) }()
	select {
	case err := <-fnDone:
		cancel()
		<-mgrDone
		return err
	case err := <-mgrDone:
		// The manager stopped on its own: a handler or storage error.
		cancel()
		<-fnDone
		if err == nil {
			err = errors.New("updates manager stopped")
		}
		return err
	}
}

// resultUpdates passes updates returned as the result of a request to the
// updates manager. Unlike gotd's hook.UpdateHook it never fails the request:
// the request did succeed, and reporting an error would make a caller send
// its message twice.
type resultUpdates struct {
	handle func(ctx context.Context, u tg.UpdatesClass) error
	logf   func(string, ...any)
}

func (r resultUpdates) Handle(next tg.Invoker) telegram.InvokeFunc {
	return func(ctx context.Context, input bin.Encoder, output bin.Decoder) error {
		if err := next.Invoke(ctx, input, output); err != nil {
			return err
		}
		if box, ok := output.(*tg.UpdatesBox); ok {
			if err := r.handle(ctx, box.Updates); err != nil && !errors.Is(err, updates.ErrStopped) {
				r.logf("telegram: pass request result to updates: %v", err)
			}
		}
		return nil
	}
}
