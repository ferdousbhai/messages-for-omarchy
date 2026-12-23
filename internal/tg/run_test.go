package tg

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"github.com/gotd/td/tgtest"
	"github.com/gotd/td/tgtest/cluster"
)

// These tests run the real connection code (key exchange, session file, the
// run loop) against gotd's in-process test server on a loopback listener.
// Nothing leaves the machine and no Telegram server is involved.

// localServer starts the test server and returns a client pointed at it,
// with a saved account as after a login.
func localServer(t *testing.T, setup func(common *tgtest.Dispatcher)) (*Client, context.Context) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	cl := cluster.NewCluster(cluster.Options{})
	setup(cl.Common())
	cl.Dispatch(2, "local") // the DC a new client connects to
	up := make(chan error, 1)
	go func() { up <- cl.Up(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-up
	})
	select {
	case <-cl.Ready():
	case err := <-up:
		t.Fatalf("test server did not start: %v", err)
	}

	dir := t.TempDir()
	if err := saveAccount(dir, Self{ID: testSelf, FirstName: "Stale"}); err != nil {
		t.Fatal(err)
	}
	c, err := New(testOptions(dir))
	if err != nil {
		t.Fatal(err)
	}
	c.limiter.interval = time.Millisecond
	c.tune = func(o *telegram.Options) {
		o.PublicKeys, o.Resolver, o.DCList = cl.Keys(), cl.Resolver(), cl.List()
	}
	return c, ctx
}

func TestRunAgainstLocalServer(t *testing.T) {
	t.Parallel()
	owner := &tg.User{ID: testSelf, AccessHash: 1, Self: true, FirstName: "Owner", Username: "owner", Phone: "15550100"}
	var (
		mu       sync.Mutex
		received []string
	)
	c, ctx := localServer(t, func(d *tgtest.Dispatcher) {
		// Connecting, running and sending must never produce a read
		// receipt, a typing notice or an online status on the wire.
		for name, id := range map[string]uint32{
			"account.updateStatus":         tg.AccountUpdateStatusRequestTypeID,
			"messages.setTyping":           tg.MessagesSetTypingRequestTypeID,
			"messages.readHistory":         tg.MessagesReadHistoryRequestTypeID,
			"channels.readHistory":         tg.ChannelsReadHistoryRequestTypeID,
			"messages.readMessageContents": tg.MessagesReadMessageContentsRequestTypeID,
		} {
			d.HandleFunc(id, func(server *tgtest.Server, req *tgtest.Request) error {
				t.Errorf("the client sent %s", name)
				return server.SendBool(req, true)
			})
		}
		d.Vector(tg.UsersGetUsersRequestTypeID, owner)
		d.Result(tg.UpdatesGetStateRequestTypeID, &tg.UpdatesState{Pts: 1, Date: 1700000000, Seq: 1})
		d.Result(tg.UpdatesGetDifferenceRequestTypeID, &tg.UpdatesDifferenceEmpty{Date: 1700000000, Seq: 1})
		d.HandleFunc(tg.MessagesSendMessageRequestTypeID, func(server *tgtest.Server, req *tgtest.Request) error {
			var m tg.MessagesSendMessageRequest
			if err := m.Decode(req.Buf); err != nil {
				return err
			}
			mu.Lock()
			received = append(received, m.Message)
			mu.Unlock()
			return server.SendResult(req, &tg.UpdateShortSentMessage{Out: true, ID: 9, Pts: 2, PtsCount: 1, Date: 1700000001})
		})
	})

	var (
		evMu      sync.Mutex
		events    []Event
		connected = make(chan struct{})
		once      sync.Once
	)
	handler := func(_ context.Context, ev Event) error {
		evMu.Lock()
		events = append(events, ev)
		evMu.Unlock()
		if s, ok := ev.(ConnectionState); ok && s.State == Connected {
			once.Do(func() { close(connected) })
		}
		return nil
	}
	var sent Message
	err := c.Run(ctx, handler, func(ctx context.Context) error {
		if !c.IsConnected() {
			t.Error("not connected inside Run")
		}
		// A second Run or a login on the same account is refused.
		if err := c.Run(ctx, nil, nil); !errors.Is(err, ErrBusy) {
			t.Errorf("nested Run = %v, want ErrBusy", err)
		}
		var err error
		sent, err = c.SendText(ctx, chat(10), "over the wire", 0)
		if err != nil {
			return err
		}
		select {
		case <-connected:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if c.IsConnected() {
		t.Error("still connected after Run")
	}
	if sent.ID != 9 || sent.Text != "over the wire" || !sent.Out {
		t.Errorf("sent = %+v", sent)
	}
	mu.Lock()
	diff(t, received, []string{"over the wire"})
	mu.Unlock()

	// The account on file is refreshed from the server, and the session
	// (the auth key just negotiated) is saved privately.
	self, ok := c.Self()
	if !ok || self != (Self{ID: testSelf, FirstName: "Owner", Username: "owner", Phone: "15550100"}) {
		t.Errorf("self = %+v %v", self, ok)
	}
	if got, ok := loadAccount(c.opts.Dir); !ok || got != self {
		t.Errorf("account file = %+v %v", got, ok)
	}
	for _, name := range []string{sessionFile, accountFile, updatesFile, peersFile} {
		if got := mode(t, filepath.Join(c.opts.Dir, name)); got != 0o600 {
			t.Errorf("%s mode %o, want 600", name, got)
		}
	}
	if p, ok := c.Peer(user(testSelf)); !ok || p.Name() != "Owner" {
		t.Errorf("self not in the peer store: %+v %v", p, ok)
	}

	evMu.Lock()
	defer evMu.Unlock()
	var sawGap, sawConnected bool
	for _, ev := range events {
		switch ev := ev.(type) {
		case AccountGap:
			sawGap = true
		case ConnectionState:
			sawConnected = sawConnected || ev.State == Connected
		}
	}
	if !sawGap || !sawConnected {
		t.Errorf("events: %+v", events)
	}
}

// With no handler nothing subscribes to updates and the saved update state
// is left alone, so a one-shot command cannot swallow what the next full
// run should see.
func TestRunWithoutHandlerLeavesStateAlone(t *testing.T) {
	t.Parallel()
	owner := &tg.User{ID: testSelf, AccessHash: 1, Self: true, FirstName: "Owner"}
	c, ctx := localServer(t, func(d *tgtest.Dispatcher) {
		d.Vector(tg.UsersGetUsersRequestTypeID, owner)
		// No updates.* handlers: asking for state would fail the run.
	})
	ran := false
	if err := c.Run(ctx, nil, func(context.Context) error { ran = true; return nil }); err != nil || !ran {
		t.Fatalf("Run: ran=%v err=%v", ran, err)
	}
	if left, _ := filepath.Glob(filepath.Join(c.opts.Dir, updatesFile+"*")); len(left) != 0 {
		t.Errorf("update state written by a run without a handler: %v", left)
	}
}

func TestRunWithRevokedSession(t *testing.T) {
	t.Parallel()
	c, ctx := localServer(t, func(d *tgtest.Dispatcher) {
		d.HandleFunc(tg.UsersGetUsersRequestTypeID, func(server *tgtest.Server, req *tgtest.Request) error {
			return server.SendErr(req, tgerr.New(401, "AUTH_KEY_UNREGISTERED"))
		})
	})
	var events []Event
	called := false
	err := c.Run(ctx, func(_ context.Context, ev Event) error {
		events = append(events, ev)
		return nil
	}, func(context.Context) error { called = true; return nil })
	if !errors.Is(err, ErrLoggedOut) {
		t.Fatalf("Run = %v, want ErrLoggedOut", err)
	}
	if called {
		t.Error("fn ran on a session that is not signed in")
	}
	last, ok := events[len(events)-1].(ConnectionState)
	if !ok || last.State != LoggedOut {
		t.Errorf("events: %+v", events)
	}
	if c.IsAuthed() {
		t.Error("still counted as signed in")
	}
	if _, ok := loadAccount(c.opts.Dir); ok {
		t.Error("account file kept after the session was revoked")
	}
	// The next attempt does not even dial.
	if err := c.Run(ctx, nil, nil); !errors.Is(err, ErrNotAuthed) {
		t.Errorf("Run after logout = %v", err)
	}
}

func TestLogout(t *testing.T) {
	t.Parallel()
	owner := &tg.User{ID: testSelf, AccessHash: 1, Self: true, FirstName: "Owner"}
	for _, inside := range []bool{false, true} {
		name := "outside Run"
		if inside {
			name = "inside Run"
		}
		t.Run(name, func(t *testing.T) {
			var logOuts atomic.Int32
			c, ctx := localServer(t, func(d *tgtest.Dispatcher) {
				d.Vector(tg.UsersGetUsersRequestTypeID, owner)
				d.HandleFunc(tg.AuthLogOutRequestTypeID, func(server *tgtest.Server, req *tgtest.Request) error {
					logOuts.Add(1)
					return server.SendResult(req, &tg.AuthLoggedOut{})
				})
			})
			var err error
			if inside {
				err = c.Run(ctx, nil, func(ctx context.Context) error { return c.Logout(ctx) })
			} else {
				// A session must exist for there to be one to end.
				if err := c.Run(ctx, nil, func(context.Context) error { return nil }); err != nil {
					t.Fatal(err)
				}
				err = c.Logout(ctx)
			}
			if err != nil {
				t.Fatalf("Logout: %v", err)
			}
			// Only this session is ended: one auth.logOut, nothing that
			// would terminate the account's other devices.
			if logOuts.Load() != 1 {
				t.Errorf("%d auth.logOut requests", logOuts.Load())
			}
			if c.IsAuthed() {
				t.Error("still signed in")
			}
			if _, ok := loadAccount(c.opts.Dir); ok {
				t.Error("account file kept")
			}
			if err := c.Run(ctx, nil, nil); !errors.Is(err, ErrNotAuthed) {
				t.Errorf("Run after logout = %v", err)
			}
		})
	}
}
